package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/feelmypain/sentry/db"
	"github.com/feelmypain/sentry/egress"
	"github.com/feelmypain/sentry/traffic"
)

func TestNoiseStatusEndpoint(t *testing.T) {
	orig := egress.CurrentProfile()
	t.Cleanup(func() { _ = egress.SetProfile(orig) })
	if err := egress.SetProfile(egress.ProfileQuiet); err != nil {
		t.Fatal(err)
	}
	s := &Server{}
	rec := httptest.NewRecorder()
	s.noiseStatus(rec, httptest.NewRequest(http.MethodGet, "/api/settings/noise", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d want 200 body=%s", rec.Code, rec.Body.String())
	}
	var snap egress.Snapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Profile != egress.ProfileQuiet {
		t.Fatalf("profile=%q want quiet", snap.Profile)
	}
	if snap.Limits.MaxInFlightHost != 1 || snap.Limits.MaxInFlightGlobal != 4 {
		t.Fatalf("unexpected limits: %+v", snap.Limits)
	}
}

func TestTrafficHARImportExportAndReplay(t *testing.T) {
	tr, err := traffic.Open(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()

	s := &Server{m: &Manager{traffic: tr}}

	harDoc := `{
		"log": {
			"version": "1.2",
			"creator": {"name": "test", "version": "1.0"},
			"entries": [{
				"startedDateTime": "2026-01-02T03:04:05Z",
				"time": 12,
				"request": {
					"method": "GET",
					"url": "https://target.example/api/ping",
					"httpVersion": "HTTP/1.1",
					"headers": [{"name": "Accept", "value": "application/json"}],
					"queryString": [],
					"cookies": [],
					"headersSize": -1,
					"bodySize": 0
				},
				"response": {
					"status": 200,
					"statusText": "OK",
					"httpVersion": "HTTP/1.1",
					"headers": [{"name": "Content-Type", "value": "application/json"}],
					"cookies": [],
					"content": {"size": 11, "mimeType": "application/json", "text": "{\"ok\":true}"},
					"redirectURL": "",
					"headersSize": -1,
					"bodySize": 11
				},
				"cache": {},
				"timings": {"send": 1, "wait": 10, "receive": 1}
			}]
		}
	}`

	// Import HAR
	impRec := httptest.NewRecorder()
	s.importTrafficHAR(impRec, httptest.NewRequest(http.MethodPost, "/api/traffic/import/har", strings.NewReader(harDoc)))
	if impRec.Code != http.StatusOK {
		t.Fatalf("import status=%d want 200 body=%s", impRec.Code, impRec.Body.String())
	}
	var impRes traffic.HARImportResult
	if err := json.Unmarshal(impRec.Body.Bytes(), &impRes); err != nil {
		t.Fatal(err)
	}
	if impRes.Imported != 1 {
		t.Fatalf("imported=%d want 1", impRes.Imported)
	}

	// Export HAR
	expRec := httptest.NewRecorder()
	s.exportTrafficHAR(expRec, httptest.NewRequest(http.MethodGet, "/api/traffic/export/har?host=target.example", nil))
	if expRec.Code != http.StatusOK {
		t.Fatalf("export status=%d want 200 body=%s", expRec.Code, expRec.Body.String())
	}
	if got := expRec.Header().Get("X-Sentry-HAR-Count"); got != "1" {
		t.Fatalf("X-Sentry-HAR-Count=%q want 1", got)
	}
	if got := expRec.Header().Get("X-Sentry-HAR-Truncated"); got != "false" {
		t.Fatalf("X-Sentry-HAR-Truncated=%q want false", got)
	}

	// Replay against local httptest server (direct, record=false)
	var seenHeader string
	var seenBody []byte
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHeader = r.Header.Get("X-Custom")
		buf := new(bytes.Buffer)
		_, _ = buf.ReadFrom(r.Body)
		seenBody = buf.Bytes()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte{0x00, 0xff, 0x10})
	}))
	defer targetSrv.Close()

	replayPayload, _ := json.Marshal(map[string]any{
		"method":      "POST",
		"url":         targetSrv.URL + "/echo",
		"headers":     map[string]string{"X-Custom": "sentry-replay"},
		"body_base64": base64.StdEncoding.EncodeToString([]byte("hello-bin")),
		"record":      false,
	})
	repRec := httptest.NewRecorder()
	s.replayTraffic(repRec, httptest.NewRequest(http.MethodPost, "/api/traffic/replay", bytes.NewReader(replayPayload)))
	if repRec.Code != http.StatusOK {
		t.Fatalf("replay status=%d want 200 body=%s", repRec.Code, repRec.Body.String())
	}
	if seenHeader != "sentry-replay" || string(seenBody) != "hello-bin" {
		t.Fatalf("upstream got header=%q body=%q", seenHeader, string(seenBody))
	}
	var repOut struct {
		StatusCode int    `json:"status_code"`
		Body       string `json:"body"`
		BodyBase64 string `json:"body_base64"`
	}
	if err := json.Unmarshal(repRec.Body.Bytes(), &repOut); err != nil {
		t.Fatal(err)
	}
	if repOut.StatusCode != http.StatusCreated {
		t.Fatalf("replay status_code=%d want 201", repOut.StatusCode)
	}
	rawResp, err := base64.StdEncoding.DecodeString(repOut.BodyBase64)
	if err != nil || !bytes.Equal(rawResp, []byte{0x00, 0xff, 0x10}) {
		t.Fatalf("replay binary body_base64=%q decoded=%x err=%v", repOut.BodyBase64, rawResp, err)
	}
}

func TestBulkUpdateFindingsStatusValidation(t *testing.T) {
	s := &Server{m: &Manager{}}
	cases := []struct {
		name string
		body string
	}{
		{"empty body", `{}`},
		{"empty ids", `{"ids":[],"status":"confirmed"}`},
		{"bad status", `{"ids":[1],"status":"bogus"}`},
		{"bad report_state", `{"ids":[1],"report_state":"bogus"}`},
		{"invalid id string", `{"ids":["abc"],"status":"confirmed"}`},
		{"zero id", `{"ids":[0],"status":"confirmed"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			s.bulkUpdateFindingsStatus(rec, httptest.NewRequest(http.MethodPost, "/api/findings/bulk-status", strings.NewReader(tc.body)))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("%s: got %d, want 400 (%s)", tc.name, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestInterceptArgvRuleValidationAndPendingDTO(t *testing.T) {
	// Valid allow rule with plain command prefix normalizes to JSON array.
	req := interceptRuleReq{
		Name:        "allow nmap",
		MatchTarget: "tool_input",
		MatchType:   "argv",
		Pattern:     "nmap",
		Action:      "allow",
	}
	if err := validateInterceptRuleReq(&req); err != nil {
		t.Fatalf("expected valid argv allow rule, got: %v", err)
	}
	if req.Pattern != `["nmap"]` {
		t.Fatalf("canonical pattern=%q want [\"nmap\"]", req.Pattern)
	}

	// Denylisted shell/interpreter must be rejected for action=allow.
	for _, cmd := range []string{"bash", "python3", "rm", "sudo"} {
		bad := interceptRuleReq{
			Name:        "bad allow",
			MatchTarget: "tool_input",
			MatchType:   "argv",
			Pattern:     cmd,
			Action:      "allow",
		}
		if err := validateInterceptRuleReq(&bad); err == nil {
			t.Fatalf("expected denylisted command %q to be rejected for allow", cmd)
		}
	}

	// Same command IS permitted for action=deny so operators can block it.
	denyReq := interceptRuleReq{
		Name:        "deny rm",
		MatchTarget: "tool_input",
		MatchType:   "argv",
		Pattern:     "rm",
		Action:      "deny",
	}
	if err := validateInterceptRuleReq(&denyReq); err != nil {
		t.Fatalf("expected deny argv rule for rm to succeed, got: %v", err)
	}

	// Flags are rejected in argv prefixes.
	flagReq := interceptRuleReq{
		Name:        "flag prefix",
		MatchTarget: "tool_input",
		MatchType:   "argv",
		Pattern:     "nmap -sV",
		Action:      "allow",
	}
	if err := validateInterceptRuleReq(&flagReq); err == nil {
		t.Fatal("expected flag token in argv pattern to be rejected")
	}

	// Pending DTO computes risk_level and suggested_argv_prefix for safe Bash calls.
	safePending := db.InterceptPending{
		ID:        1,
		ToolName:  "Bash",
		ToolInput: json.RawMessage(`{"command":"nmap -sV 10.0.0.1"}`),
		Status:    "pending",
	}
	dto := pendingDTO(safePending)
	if dto.RiskLevel != "medium" {
		t.Fatalf("nmap risk_level=%q want medium", dto.RiskLevel)
	}
	if dto.SuggestedArgvPrefix != "nmap" {
		t.Fatalf("suggested_argv_prefix=%q want nmap", dto.SuggestedArgvPrefix)
	}

	// Destructive / shell commands get high risk and NO suggested_argv_prefix.
	dangerPending := db.InterceptPending{
		ID:        2,
		ToolName:  "Bash",
		ToolInput: json.RawMessage(`{"command":"rm -rf /tmp/foo"}`),
		Status:    "pending",
	}
	ddto := pendingDTO(dangerPending)
	if ddto.RiskLevel != "high" {
		t.Fatalf("rm -rf risk_level=%q want high", ddto.RiskLevel)
	}
	if ddto.SuggestedArgvPrefix != "" {
		t.Fatalf("expected empty suggested_argv_prefix for rm, got %q", ddto.SuggestedArgvPrefix)
	}
}

func TestInterceptBatchDecideValidation(t *testing.T) {
	s := &Server{m: &Manager{}}
	for _, body := range []string{
		`{"ids":[],"decision":"allow"}`,
		`{"ids":[1],"decision":"maybe"}`,
		`{"ids":[0],"decision":"allow"}`,
	} {
		rec := httptest.NewRecorder()
		s.interceptBatchDecide(rec, httptest.NewRequest(http.MethodPost, "/api/intercept/approvals/batch", strings.NewReader(body)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body=%s: got %d, want 400", body, rec.Code)
		}
	}
}
