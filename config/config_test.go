package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPostgresDSNPrecedence(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	os.WriteFile(cfgPath, []byte(`{"database":{"host":"10.1.2.3","port":6000,"user":"u","password":"p","dbname":"d","sslmode":"require"}}`), 0o644)
	t.Setenv("SENTRY_CONFIG", cfgPath)

	// no env DSN → built from config file fields
	t.Setenv("SENTRY_PG_DSN", "")
	got, _, err := PostgresDSN()
	want := "postgres://u:p@10.1.2.3:6000/d?sslmode=require"
	if err != nil || got != want {
		t.Fatalf("from file: got %q err %v want %q", got, err, want)
	}

	// env wins over config file
	t.Setenv("SENTRY_PG_DSN", "postgres://envwins/x")
	if got, _, err := PostgresDSN(); err != nil || got != "postgres://envwins/x" {
		t.Fatalf("env should win, got %q err %v", got, err)
	}

	// no env, no file → error (no built-in default)
	t.Setenv("SENTRY_PG_DSN", "")
	t.Setenv("SENTRY_CONFIG", filepath.Join(dir, "nope.json"))
	if got, _, err := PostgresDSN(); err == nil {
		t.Fatalf("missing config should error, got %q", got)
	}

	// full dsn in config file is used verbatim
	os.WriteFile(cfgPath, []byte(`{"database":{"dsn":"postgres://full/dsn"}}`), 0o644)
	t.Setenv("SENTRY_CONFIG", cfgPath)
	if got, _, err := PostgresDSN(); err != nil || got != "postgres://full/dsn" {
		t.Fatalf("file dsn verbatim, got %q err %v", got, err)
	}
}

func TestRedactMasksDSNPasswords(t *testing.T) {
	cases := []struct {
		name   string
		in     string
		secret string
		keep   string
	}{
		{
			name:   "url userinfo",
			in:     "postgres://admin:supersecret@127.0.0.1:5432/sentry?sslmode=require",
			secret: "supersecret",
			keep:   "admin",
		},
		{
			name:   "url query ?password",
			in:     "postgresql://127.0.0.1:5432/sentry?password=querysecret&sslmode=require",
			secret: "querysecret",
			keep:   "sslmode=require",
		},
		{
			name:   "url query &password",
			in:     "postgres://admin@127.0.0.1:5432/sentry?sslmode=require&password=ampsecret",
			secret: "ampsecret",
			keep:   "sslmode=require",
		},
		{
			name:   "url userinfo and query password",
			in:     "postgres://admin:firstpass@127.0.0.1/sentry?Password=secondpass",
			secret: "secondpass",
			keep:   "admin",
		},
		{
			name:   "libpq unquoted",
			in:     "host=localhost port=5432 user=sentry password=plainsecret dbname=sentry",
			secret: "plainsecret",
			keep:   "dbname=sentry",
		},
		{
			name:   "libpq single quoted with spaces",
			in:     "host=localhost user=sentry password='my spaced secret' dbname=sentry",
			secret: "spaced",
			keep:   "dbname=sentry",
		},
		{
			name:   "libpq single quoted with backslash escapes",
			in:     `host=localhost password='p\'a\\ss word' dbname=sentry`,
			secret: "ss word",
			keep:   "dbname=sentry",
		},
		{
			name:   "libpq single quoted with doubled single quotes",
			in:     "host=localhost password='it''s a secret' dbname=sentry",
			secret: "secret",
			keep:   "dbname=sentry",
		},
		{
			name:   "libpq double quoted with escapes",
			in:     `host=localhost password="foo \"bar\" secret" dbname=sentry`,
			secret: "bar",
			keep:   "dbname=sentry",
		},
		{
			name:   "libpq uppercase keyword with spaces around equals",
			in:     "host=localhost PASSWORD = 'top secret' dbname=sentry",
			secret: "top secret",
			keep:   "dbname=sentry",
		},
		{
			name:   "unparseable fallback",
			in:     "not a dsn password=stillsecret",
			secret: "stillsecret",
			keep:   "not a dsn",
		},
		{
			name:   "malformed url percent in password",
			in:     "postgres://u:bad%secret@localhost:5432/d?password=qsecret",
			secret: "secret",
			keep:   "localhost:5432",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Redact(tc.in)
			if strings.Contains(got, tc.secret) {
				t.Fatalf("Redact(%q) = %q still exposes %q", tc.in, got, tc.secret)
			}
			if tc.keep != "" && !strings.Contains(got, tc.keep) {
				t.Fatalf("Redact(%q) = %q lost expected fragment %q", tc.in, got, tc.keep)
			}
		})
	}

	// Ensure unrelated keys containing "password" as a suffix are not mangled, and empty stays empty.
	if got := Redact(""); got != "" {
		t.Fatalf("Redact(\"\") = %q", got)
	}
	if got := Redact("host=localhost mypassword=keep dbname=d"); !strings.Contains(got, "mypassword=keep") {
		t.Fatalf("Redact mangled non-password key: %q", got)
	}
}
