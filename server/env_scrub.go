package server

import "os"

// secretEnv lists credentials read from the environment only at startup:
// SENTRY_PG_DSN and SENTRY_SECRET_KEY by NewManager, LLM API keys and proxy/base
// URLs (which may embed credentials in userinfo) by agent.FromEnv inside New,
// and standard AWS credential variables.
var secretEnv = []string{
	"SENTRY_PG_DSN", "SENTRY_SECRET_KEY", "ANTHROPIC_API_KEY", "OPENAI_API_KEY",
	"SENTRY_LLM_PROXY", "SENTRY_LLM_BASE_URL",
	"AWS_ACCESS_KEY_ID", "AWS_ACCESS_KEY", "AWS_SECRET_ACCESS_KEY", "AWS_SECRET_KEY", "AWS_SESSION_TOKEN",
	"AWS_CONTAINER_CREDENTIALS_FULL_URI", "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI",
	"AWS_CONTAINER_AUTHORIZATION_TOKEN", "AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE",
	"AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_ROLE_ARN",
}

// ScrubSecretEnv removes secretEnv from the process environment once startup has
// read it so child processes (agent shells, custom tools, MCP stdio servers)
// cannot inherit database DSNs or provider API keys.
func ScrubSecretEnv() {
	for _, k := range secretEnv {
		_ = os.Unsetenv(k)
	}
}

// Option configures Server construction in New. Keeping scrubbing opt-in lets
// tests construct multiple servers in one process while still reading SENTRY_PG_DSN.
type Option func(*Server)

// WithSecretScrub instructs New to scrub startup secrets from the process
// environment after reading them and before spawning background workers or MCPs.
func WithSecretScrub() Option { return func(s *Server) { s.scrubSecrets = true } }
