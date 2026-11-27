package server

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/feelmypain/sentry/db"
	"github.com/feelmypain/sentry/llmrec"
	"github.com/feelmypain/sentry/traffic"
)

func almostEqualFloat(a, b, eps float64) bool {
	return math.Abs(a-b) <= eps
}

func TestFindingDTOPreservesStructuredFields(t *testing.T) {
	tid := int64(42)
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	f := &db.DBFinding{
		ID:                  7,
		TaskID:              &tid,
		VulnClass:           "SQLi",
		Name:                "SQL Injection in /api/orders",
		Severity:            db.SeverityCritical,
		Status:              db.FindingConfirmed,
		Summary:             "Boolean-based SQL injection via order_id parameter",
		Evidence:            "HTTP 200 vs 500 differential response",
		CreatedAt:           now,
		TaskDescription:     "Order API pentest",
		CVSSVector:          "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H",
		CVSSScore:           9.8,
		CWE:                 "CWE-89",
		CVE:                 "CVE-2026-12345",
		Confidence:          "high",
		ConfidenceRationale: "Verified via boolean differential and timing side-channel",
		Counterevidence:     "Tested clean input and WAF bypass; no cache interference",
		Remediation:         "Use parameterized SQL queries for order_id lookup",
		Assumptions:         "Requires reachable /api/orders endpoint",
		PoCScript:           "curl -s 'https://target.example/api/orders?order_id=1%27+OR+1=1--'",
	}

	dto := findingFromDB(f, nil)
	raw, err := json.Marshal(dto)
	if err != nil {
		t.Fatalf("marshal FindingDTO: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal FindingDTO: %v", err)
	}

	wantStrings := map[string]string{
		"cvss_vector":          f.CVSSVector,
		"cwe":                  f.CWE,
		"cve":                  f.CVE,
		"confidence":           f.Confidence,
		"confidence_rationale": f.ConfidenceRationale,
		"counterevidence":      f.Counterevidence,
		"remediation":          f.Remediation,
		"assumptions":          f.Assumptions,
		"poc_script":           f.PoCScript,
	}
	for k, want := range wantStrings {
		if got, _ := m[k].(string); got != want {
			t.Errorf("findingFromDB JSON %q = %q, want %q", k, got, want)
		}
	}
	if score, _ := m["cvss_score"].(float64); !almostEqualFloat(score, 9.8, 1e-9) {
		t.Errorf("findingFromDB JSON cvss_score = %v, want 9.8", m["cvss_score"])
	}

	// Empty structured fields must be omitted via omitempty.
	minimal := findingFromDB(&db.DBFinding{ID: 8, VulnClass: "XSS", Severity: db.SeverityMedium, CreatedAt: now}, nil)
	minRaw, _ := json.Marshal(minimal)
	var minMap map[string]any
	_ = json.Unmarshal(minRaw, &minMap)
	for _, k := range []string{
		"cvss_vector", "cvss_score", "cwe", "cve", "confidence",
		"confidence_rationale", "counterevidence", "remediation", "assumptions", "poc_script",
	} {
		if _, exists := minMap[k]; exists {
			t.Errorf("empty FindingDTO unexpectedly emitted key %q", k)
		}
	}

	// Node-based findingDTO (per-task view) must also preserve all 10 structured fields.
	nodePayload, _ := json.Marshal(map[string]any{
		"vulnclass":            f.VulnClass,
		"name":                 f.Name,
		"severity":             f.Severity,
		"summary":              f.Summary,
		"evidence":             map[string]any{"by": "worker-1", "poc": f.Evidence},
		"cvss_vector":          f.CVSSVector,
		"cvss_score":           f.CVSSScore,
		"cwe":                  f.CWE,
		"cve":                  f.CVE,
		"confidence":           f.Confidence,
		"confidence_rationale": f.ConfidenceRationale,
		"counterevidence":      f.Counterevidence,
		"remediation":          f.Remediation,
		"assumptions":          f.Assumptions,
		"poc_script":           f.PoCScript,
	})
	nodeDTO := findingDTO(&db.Node{ID: 99, Kind: db.KindFinding, Payload: nodePayload, CreatedAt: now})
	if nodeDTO.CVSSVector != f.CVSSVector || !almostEqualFloat(nodeDTO.CVSSScore, f.CVSSScore, 1e-9) ||
		nodeDTO.CWE != f.CWE || nodeDTO.CVE != f.CVE || nodeDTO.Confidence != f.Confidence ||
		nodeDTO.ConfidenceRationale != f.ConfidenceRationale || nodeDTO.Counterevidence != f.Counterevidence ||
		nodeDTO.Remediation != f.Remediation || nodeDTO.Assumptions != f.Assumptions || nodeDTO.PoCScript != f.PoCScript {
		t.Fatalf("findingDTO dropped structured fields: %+v", nodeDTO)
	}
}

func TestFindingsExportSARIFAndPDFHelpers(t *testing.T) {
	tid := int64(15)
	fs := []*db.DBFinding{
		{
			ID:          101,
			TaskID:      &tid,
			VulnClass:   "IDOR",
			Name:        "Cross-Tenant Invoice Read",
			Severity:    db.SeverityHigh,
			Status:      db.FindingConfirmed,
			Summary:     "User A can read User B invoices via /api/invoices/{id}",
			CVSSVector:  "CVSS:3.1/AV:N/AC:L/PR:L/UI:N/S:U/C:H/I:N/A:N",
			CVSSScore:   6.5,
			CWE:         "CWE-639",
			Remediation: "Enforce tenant ownership checks on invoice fetch",
			PoCScript:   "curl -H 'Authorization: Bearer SECRET_TOKEN' https://target/api/invoices/2",
		},
	}
	cov := []db.CoverageEntry{
		{
			ID:       1,
			TaskID:   tid,
			Surface:  "/api/invoices/{id}",
			RiskArea: "IDOR",
			Outcome:  db.CoverageReported,
			Evidence: "Confirmed finding #101",
		},
		{
			ID:       2,
			TaskID:   tid,
			Surface:  "/api/health",
			RiskArea: "SQLi",
			Outcome:  db.CoverageRuledOut,
			Evidence: "Static health handler with no DB access",
		},
	}

	// Single-task filter parsing helper.
	if got := exportTaskID(db.FindingFilter{TaskID: "15"}); got != 15 {
		t.Fatalf("exportTaskID(15) = %d, want 15", got)
	}
	if got := exportTaskID(db.FindingFilter{TaskID: db.FindingUnassignedTask}); got != 0 {
		t.Fatalf("exportTaskID(unassigned) = %d, want 0", got)
	}
	if got := exportTaskID(db.FindingFilter{}); got != 0 {
		t.Fatalf("exportTaskID(empty) = %d, want 0", got)
	}

	// SARIF export helper: content-type, disposition, valid SARIF 2.1.0, coverage included, PoC stripped.
	sarifRec := httptest.NewRecorder()
	if err := writeFindingsSARIFExport(sarifRec, fs, cov); err != nil {
		t.Fatalf("writeFindingsSARIFExport: %v", err)
	}
	if ct := sarifRec.Header().Get("Content-Type"); ct != "application/sarif+json; charset=utf-8" {
		t.Errorf("SARIF Content-Type = %q, want application/sarif+json; charset=utf-8", ct)
	}
	if cd := sarifRec.Header().Get("Content-Disposition"); cd != `attachment; filename="sentry-findings.sarif"` {
		t.Errorf("SARIF Content-Disposition = %q", cd)
	}
	bodyStr := sarifRec.Body.String()
	if strings.Contains(bodyStr, "SECRET_TOKEN") {
		t.Fatalf("SARIF export leaked raw PoC script")
	}
	var sarifDoc struct {
		Version string `json:"version"`
		Runs    []struct {
			Tool struct {
				Driver struct {
					Name    string `json:"name"`
					Version string `json:"version"`
				} `json:"driver"`
			} `json:"tool"`
			Results []struct {
				RuleID     string         `json:"ruleId"`
				Kind       string         `json:"kind"`
				Properties map[string]any `json:"properties"`
			} `json:"results"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(sarifRec.Body.Bytes(), &sarifDoc); err != nil {
		t.Fatalf("invalid SARIF JSON: %v", err)
	}
	if sarifDoc.Version != "2.1.0" || len(sarifDoc.Runs) != 1 {
		t.Fatalf("unexpected SARIF envelope: version=%q runs=%d", sarifDoc.Version, len(sarifDoc.Runs))
	}
	if sarifDoc.Runs[0].Tool.Driver.Name != "Sentry" || sarifDoc.Runs[0].Tool.Driver.Version != BuildVersion {
		t.Errorf("SARIF tool driver = %+v, want Sentry/%s", sarifDoc.Runs[0].Tool.Driver, BuildVersion)
	}
	// 1 finding + 2 coverage entries = 3 SARIF results.
	if len(sarifDoc.Runs[0].Results) != 3 {
		t.Fatalf("SARIF results len = %d, want 3 (1 finding + 2 coverage)", len(sarifDoc.Runs[0].Results))
	}
	if avail, _ := sarifDoc.Runs[0].Results[0].Properties["poc_script_available"].(bool); !avail {
		t.Errorf("expected poc_script_available=true in SARIF finding properties")
	}

	// PDF export helper: content-type, disposition, valid PDF header & trailer.
	pdfRec := httptest.NewRecorder()
	if err := writeFindingsPDFExport(pdfRec, fs); err != nil {
		t.Fatalf("writeFindingsPDFExport: %v", err)
	}
	if ct := pdfRec.Header().Get("Content-Type"); ct != "application/pdf" {
		t.Errorf("PDF Content-Type = %q, want application/pdf", ct)
	}
	if cd := pdfRec.Header().Get("Content-Disposition"); cd != `attachment; filename="sentry-findings.pdf"` {
		t.Errorf("PDF Content-Disposition = %q", cd)
	}
	pdfBytes := pdfRec.Body.Bytes()
	if !bytes.HasPrefix(pdfBytes, []byte("%PDF-1.4")) || !bytes.Contains(pdfBytes, []byte("%%EOF")) {
		t.Fatalf("PDF output missing valid PDF 1.4 header/trailer (len=%d)", len(pdfBytes))
	}
}

func TestProfileCostDecodeAndDTO(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/llm/profiles", strings.NewReader(`{
		"name": "local-vllm",
		"format": "openai",
		"model": "qwen2.5-72b",
		"api_key": "sk-test",
		"input_cost_per_mtok": 1.25,
		"output_cost_per_mtok": 5.5,
		"cached_input_cost_per_mtok": -2.0,
		"zero_cost": true
	}`))
	p, err := decodeSaveProfileBody(req)
	if err != nil {
		t.Fatalf("decodeSaveProfileBody: %v", err)
	}
	if !almostEqualFloat(p.InputCostPerMTok, 1.25, 1e-9) ||
		!almostEqualFloat(p.OutputCostPerMTok, 5.5, 1e-9) ||
		p.CachedInputCostPerMTok != 0 || !p.ZeroCost {
		t.Fatalf("decoded profile costs = (%v, %v, %v, %v), want (1.25, 5.5, 0, true)",
			p.InputCostPerMTok, p.OutputCostPerMTok, p.CachedInputCostPerMTok, p.ZeroCost)
	}

	dto := llmProfileDTO(&p)
	raw, _ := json.Marshal(dto)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	if got, _ := m["input_cost_per_mtok"].(float64); !almostEqualFloat(got, 1.25, 1e-9) {
		t.Errorf("LLMProfileDTO input_cost_per_mtok = %v, want 1.25", m["input_cost_per_mtok"])
	}
	if got, _ := m["output_cost_per_mtok"].(float64); !almostEqualFloat(got, 5.5, 1e-9) {
		t.Errorf("LLMProfileDTO output_cost_per_mtok = %v, want 5.5", m["output_cost_per_mtok"])
	}
	if got, _ := m["zero_cost"].(bool); !got {
		t.Errorf("LLMProfileDTO zero_cost = %v, want true", m["zero_cost"])
	}
}

func TestTelemetryCostAndCacheHitEnrichment(t *testing.T) {
	pricingByProfile := map[string]*llmrec.ProfilePricing{
		"builtin-sonnet": {},
		"custom-gateway": {InputPerMTok: 10.0, OutputPerMTok: 20.0, CachedInputPerMTok: 1.0},
		"local-zero":     {InputPerMTok: 10.0, OutputPerMTok: 20.0, ZeroCost: true},
	}
	modelByProfile := map[string]string{
		"builtin-sonnet": "claude-sonnet-4-20250514",
		"custom-gateway": "my-custom-model",
		"local-zero":     "gpt-4o",
	}

	// 1. enrichProfileUsage: built-in fallback, custom override, zero_cost=true
	// claude-sonnet-4: in=$3/M, out=$15/M, cacheRead=$0.30/M, cacheWrite=$3.75/M.
	// 1M total input = 300K non-cached ($0.90) + 600K cache read ($0.18) + 100K cache write ($0.375) + 200K out ($3.00) = $4.455.
	builtinUsage := enrichProfileUsage(db.ProfileUsage{
		ProfileName:      "builtin-sonnet",
		Calls:            10,
		Tasks:            2,
		InputTokens:      1_000_000,
		OutputTokens:     200_000,
		CacheReadTokens:  600_000,
		CacheWriteTokens: 100_000,
	}, pricingByProfile, modelByProfile)
	if !almostEqualFloat(builtinUsage.EstimatedCostUSD, 4.455, 1e-6) {
		t.Errorf("builtin profile cost = %v, want 4.455", builtinUsage.EstimatedCostUSD)
	}
	if !almostEqualFloat(builtinUsage.CacheHitRate, 60.0, 1e-6) {
		t.Errorf("builtin profile cache_hit_rate = %v, want 60.0", builtinUsage.CacheHitRate)
	}
	// Verify JSON backward compatibility: original keys preserved alongside new telemetry keys.
	usageJSON, _ := json.Marshal(builtinUsage)
	var usageMap map[string]any
	_ = json.Unmarshal(usageJSON, &usageMap)
	for _, key := range []string{"profile_name", "calls", "tasks", "input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens", "estimated_cost_usd", "cache_hit_rate"} {
		if _, ok := usageMap[key]; !ok {
			t.Errorf("enrichedProfileUsage JSON missing key %q", key)
		}
	}

	// custom-gateway: 1M total input (500K non-cached @ $10 = $5, 500K cache read @ $1 = $0.50) + 100K out @ $20 = $2 => $7.50.
	customUsage := enrichProfileUsage(db.ProfileUsage{
		ProfileName:     "custom-gateway",
		InputTokens:     1_000_000,
		OutputTokens:    100_000,
		CacheReadTokens: 500_000,
	}, pricingByProfile, modelByProfile)
	if !almostEqualFloat(customUsage.EstimatedCostUSD, 7.50, 1e-6) {
		t.Errorf("custom profile cost = %v, want 7.50", customUsage.EstimatedCostUSD)
	}
	if !almostEqualFloat(customUsage.CacheHitRate, 50.0, 1e-6) {
		t.Errorf("custom profile cache_hit_rate = %v, want 50.0", customUsage.CacheHitRate)
	}

	// zero_cost=true must always produce $0 even when model/custom rates are non-zero.
	zeroUsage := enrichProfileUsage(db.ProfileUsage{
		ProfileName:     "local-zero",
		InputTokens:     1_000_000,
		OutputTokens:    500_000,
		CacheReadTokens: 250_000,
	}, pricingByProfile, modelByProfile)
	if zeroUsage.EstimatedCostUSD != 0 {
		t.Errorf("zero_cost profile cost = %v, want 0", zeroUsage.EstimatedCostUSD)
	}
	if !almostEqualFloat(zeroUsage.CacheHitRate, 25.0, 1e-6) {
		t.Errorf("zero_cost profile cache_hit_rate = %v, want 25.0", zeroUsage.CacheHitRate)
	}

	// 2. enrichModelTokenStat: built-in rate, custom profile override, zero_cost override
	builtinModel := enrichModelTokenStat(db.ModelTokenStat{
		Model:            "claude-sonnet-4-20250514",
		Calls:            5,
		InputTokens:      1_000_000,
		OutputTokens:     200_000,
		CacheReadTokens:  600_000,
		CacheWriteTokens: 100_000,
	}, pricingByProfile, modelByProfile)
	if !almostEqualFloat(builtinModel.EstimatedCostUSD, 4.455, 1e-6) || !almostEqualFloat(builtinModel.CacheHitRate, 60.0, 1e-6) {
		t.Errorf("builtin model stat = (%v, %v), want (4.455, 60.0)", builtinModel.EstimatedCostUSD, builtinModel.CacheHitRate)
	}

	customModel := enrichModelTokenStat(db.ModelTokenStat{
		Model:           "my-custom-model",
		Calls:           3,
		InputTokens:     1_000_000,
		OutputTokens:    100_000,
		CacheReadTokens: 500_000,
	}, pricingByProfile, modelByProfile)
	if !almostEqualFloat(customModel.EstimatedCostUSD, 7.50, 1e-6) || !almostEqualFloat(customModel.CacheHitRate, 50.0, 1e-6) {
		t.Errorf("custom model stat = (%v, %v), want (7.50, 50.0)", customModel.EstimatedCostUSD, customModel.CacheHitRate)
	}

	zeroModel := enrichModelTokenStat(db.ModelTokenStat{
		Model:           "gpt-4o",
		Calls:           4,
		InputTokens:     1_000_000,
		OutputTokens:    500_000,
		CacheReadTokens: 400_000,
	}, pricingByProfile, modelByProfile)
	if zeroModel.EstimatedCostUSD != 0 || !almostEqualFloat(zeroModel.CacheHitRate, 40.0, 1e-6) {
		t.Errorf("zero_cost model stat = (%v, %v), want (0, 40.0)", zeroModel.EstimatedCostUSD, zeroModel.CacheHitRate)
	}

	// 3. enrichLLMRecord: built-in rate, custom profile override, zero_cost=true
	builtinRec := enrichLLMRecord(db.LLMRecord{
		ID:           1,
		Model:        "claude-sonnet-4-20250514",
		ProfileName:  "builtin-sonnet",
		InputTokens:  1_000_000,
		OutputTokens: 200_000,
		CacheRead:    600_000,
		CacheWrite:   100_000,
	}, pricingByProfile, modelByProfile)
	if !almostEqualFloat(builtinRec.EstimatedCostUSD, 4.455, 1e-6) || !almostEqualFloat(builtinRec.CacheHitRate, 60.0, 1e-6) {
		t.Errorf("builtin record = (%v, %v), want (4.455, 60.0)", builtinRec.EstimatedCostUSD, builtinRec.CacheHitRate)
	}

	customRec := enrichLLMRecord(db.LLMRecord{
		ID:           2,
		Model:        "my-custom-model",
		ProfileName:  "custom-gateway",
		InputTokens:  1_000_000,
		OutputTokens: 100_000,
		CacheRead:    500_000,
	}, pricingByProfile, modelByProfile)
	if !almostEqualFloat(customRec.EstimatedCostUSD, 7.50, 1e-6) || !almostEqualFloat(customRec.CacheHitRate, 50.0, 1e-6) {
		t.Errorf("custom record = (%v, %v), want (7.50, 50.0)", customRec.EstimatedCostUSD, customRec.CacheHitRate)
	}

	zeroRec := enrichLLMRecord(db.LLMRecord{
		ID:           3,
		Model:        "gpt-4o",
		ProfileName:  "local-zero",
		InputTokens:  1_000_000,
		OutputTokens: 500_000,
		CacheRead:    800_000,
	}, pricingByProfile, modelByProfile)
	if zeroRec.EstimatedCostUSD != 0 || !almostEqualFloat(zeroRec.CacheHitRate, 80.0, 1e-6) {
		t.Errorf("zero_cost record = (%v, %v), want (0, 80.0)", zeroRec.EstimatedCostUSD, zeroRec.CacheHitRate)
	}

	// Verify record JSON keeps existing keys and adds telemetry fields.
	recJSON, _ := json.Marshal(customRec)
	var recMap map[string]any
	_ = json.Unmarshal(recJSON, &recMap)
	for _, key := range []string{"id", "model", "profile_name", "input_tokens", "output_tokens", "cache_read", "cache_write", "estimated_cost_usd", "cache_hit_rate"} {
		if _, ok := recMap[key]; !ok {
			t.Errorf("enrichedLLMRecord JSON missing key %q", key)
		}
	}
}

func TestDefaultTrafficToolAgentsSeeding(t *testing.T) {
	seenSitemap := false
	seenRepeat := false
	for _, tool := range traffic.SeedToolMetas() {
		agents := defaultTrafficToolAgents(tool.Name())
		switch tool.Name() {
		case "traffic_sitemap":
			seenSitemap = true
			if len(agents) != 2 || agents[0] != "planner" || agents[1] != "worker" {
				t.Errorf("traffic_sitemap default agents = %v, want [planner worker]", agents)
			}
		default:
			if tool.Name() == "traffic_repeat" {
				seenRepeat = true
			}
			if len(agents) != 1 || agents[0] != "worker" {
				t.Errorf("%s default agents = %v, want [worker]", tool.Name(), agents)
			}
		}
	}
	if !seenSitemap || !seenRepeat {
		t.Fatalf("expected traffic_sitemap (%v) and traffic_repeat (%v) in SeedToolMetas()", seenSitemap, seenRepeat)
	}
}

func TestStrixTaskEndpointsAuthAndIsolation(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	m := &Manager{
		dir: t.TempDir(),
		tasks: map[string]*Task{
			"10": {ID: "10", Owner: "alice"},
			"20": {ID: "20", Owner: "bob"},
		},
		active: "20",
	}
	s := &Server{
		m:      m,
		engine: NewEngine(m),
		ctx:    context.Background(),
		jwtKey: key,
	}
	h := s.Handler()

	aliceTok, err := signJWT(key, "alice", "user")
	if err != nil {
		t.Fatal(err)
	}
	ownerTok, err := signJWT(key, "Sentry", "owner")
	if err != nil {
		t.Fatal(err)
	}

	endpoints := []string{"coverage-ledger", "threat-model", "test-objects"}
	for _, ep := range endpoints {
		// 1. Unauthenticated request → 401.
		unauthReq := httptest.NewRequest(http.MethodGet, "/api/tasks/10/"+ep, nil)
		unauthRec := httptest.NewRecorder()
		h.ServeHTTP(unauthRec, unauthReq)
		if unauthRec.Code != http.StatusUnauthorized {
			t.Errorf("unauth GET /api/tasks/10/%s status=%d, want 401", ep, unauthRec.Code)
		}

		// 2. Non-owner accessing another user's task by numeric ID → 404 (taskOwnerAllows).
		crossReq := httptest.NewRequest(http.MethodGet, "/api/tasks/20/"+ep, nil)
		crossReq.Header.Set("Authorization", "Bearer "+aliceTok)
		crossRec := httptest.NewRecorder()
		h.ServeHTTP(crossRec, crossReq)
		if crossRec.Code != http.StatusNotFound {
			t.Errorf("alice GET /api/tasks/20/%s status=%d body=%s, want 404", ep, crossRec.Code, crossRec.Body.String())
		}

		// 3. Non-owner accessing "active" (which points to bob's task 20) → 404 (resolveAuthorizedTask).
		activeReq := httptest.NewRequest(http.MethodGet, "/api/tasks/active/"+ep, nil)
		activeReq.Header.Set("Authorization", "Bearer "+aliceTok)
		activeRec := httptest.NewRecorder()
		h.ServeHTTP(activeRec, activeReq)
		if activeRec.Code != http.StatusNotFound {
			t.Errorf("alice GET /api/tasks/active/%s status=%d body=%s, want 404", ep, activeRec.Code, activeRec.Body.String())
		}

		// 4. Non-owner accessing own task passes auth and hits PG availability gate (503 in non-PG unit test).
		ownReq := httptest.NewRequest(http.MethodGet, "/api/tasks/10/"+ep, nil)
		ownReq.Header.Set("Authorization", "Bearer "+aliceTok)
		ownRec := httptest.NewRecorder()
		h.ServeHTTP(ownRec, ownReq)
		if ownRec.Code != http.StatusServiceUnavailable {
			t.Errorf("alice GET /api/tasks/10/%s status=%d body=%s, want 503 (authorized, no PG)", ep, ownRec.Code, ownRec.Body.String())
		}

		// 5. Owner accessing bob's task passes auth and hits PG availability gate (503 in non-PG unit test).
		ownerReq := httptest.NewRequest(http.MethodGet, "/api/tasks/20/"+ep, nil)
		ownerReq.Header.Set("Authorization", "Bearer "+ownerTok)
		ownerRec := httptest.NewRecorder()
		h.ServeHTTP(ownerRec, ownerReq)
		if ownerRec.Code != http.StatusServiceUnavailable {
			t.Errorf("owner GET /api/tasks/20/%s status=%d body=%s, want 503 (authorized, no PG)", ep, ownerRec.Code, ownerRec.Body.String())
		}
	}
}
