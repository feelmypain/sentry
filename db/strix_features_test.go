package db

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestValidCoverageOutcome(t *testing.T) {
	valid := []string{
		CoverageReported,
		CoverageNoIssue,
		CoverageRuledOut,
		CoverageNotApplicable,
		CoverageNeedsFollowUp,
	}
	for _, outcome := range valid {
		if !ValidCoverageOutcome(outcome) {
			t.Errorf("ValidCoverageOutcome(%q) = false, want true", outcome)
		}
	}
	invalid := []string{"", "REPORTED", " reported ", "unknown", "confirmed", "pending"}
	for _, outcome := range invalid {
		if ValidCoverageOutcome(outcome) {
			t.Errorf("ValidCoverageOutcome(%q) = true, want false", outcome)
		}
	}
}

func TestCoverageOutcomeRequiresEvidence(t *testing.T) {
	cases := []struct {
		outcome string
		want    bool
	}{
		{CoverageReported, false},
		{CoverageNoIssue, false},
		{CoverageRuledOut, true},
		{CoverageNotApplicable, true},
		{CoverageNeedsFollowUp, true},
		{"", false},
		{"unknown", false},
	}
	for _, tc := range cases {
		if got := CoverageOutcomeRequiresEvidence(tc.outcome); got != tc.want {
			t.Errorf("CoverageOutcomeRequiresEvidence(%q) = %v, want %v", tc.outcome, got, tc.want)
		}
	}
}

func TestSummarizeCoverageEntries(t *testing.T) {
	if got := SummarizeCoverageEntries(nil); got != (CoverageLedgerSummary{}) {
		t.Fatalf("SummarizeCoverageEntries(nil) = %+v, want zero summary", got)
	}

	entries := []CoverageEntry{
		{Outcome: CoverageReported},
		{Outcome: CoverageReported},
		{Outcome: CoverageNoIssue},
		{Outcome: CoverageRuledOut},
		{Outcome: CoverageNotApplicable},
		{Outcome: CoverageNeedsFollowUp},
		{Outcome: CoverageNeedsFollowUp},
		{Outcome: "unrecognized"},
	}
	got := SummarizeCoverageEntries(entries)
	want := CoverageLedgerSummary{
		Total:         8,
		Reported:      2,
		NoIssueFound:  1,
		RuledOut:      1,
		NotApplicable: 1,
		NeedsFollowUp: 2,
	}
	if got != want {
		t.Fatalf("SummarizeCoverageEntries = %+v, want %+v", got, want)
	}
}

func TestNormalizeThreatTargetKey(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "default"},
		{"   \t\n ", "default"},
		{"/", "default"},
		{"///", "default"},
		{"Example.COM", "example.com"},
		{"  HTTPS://API.Example.COM/  ", "https://api.example.com"},
		{"https://Example.COM/v1/users///", "https://example.com/v1/users"},
		{"github.com/Acme/Service/", "github.com/acme/service"},
	}
	for _, tc := range cases {
		if got := NormalizeThreatTargetKey(tc.in); got != tc.want {
			t.Errorf("NormalizeThreatTargetKey(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSanitizeTestObjectDetails(t *testing.T) {
	if got := SanitizeTestObjectDetails(nil); got == nil || len(got) != 0 {
		t.Fatalf("SanitizeTestObjectDetails(nil) = %#v, want non-nil empty map", got)
	}

	orig := map[string]any{
		"username":      "alice",
		"role":          "tenant_admin",
		"tenant_id":     42,
		"password":      "p1",
		"UserPasswd":    "p2",
		"client_secret": "s1",
		"accessToken":   "t1",
		"api_key":       "k1",
		"APIKey":        "k2",
		"X-API-Key":     "k3",
		"private_key":   "pk1",
		"Private-Key":   "pk2",
		"sessionCookie": "c1",
		"Authorization": "Bearer abc",
		"nested": map[string]any{
			"safe":          "ok",
			"refresh_token": "drop-me",
			"auth_cookie":   "drop-me-too",
		},
		"items": []any{
			map[string]any{
				"id":          "obj-1",
				"user_secret": "drop-nested",
			},
			"plain-string",
		},
	}

	sanitized := SanitizeTestObjectDetails(orig)

	// Input must not be mutated.
	if orig["password"] != "p1" || orig["Authorization"] != "Bearer abc" {
		t.Fatalf("input map was mutated: %#v", orig)
	}

	// Safe top-level keys remain.
	if sanitized["username"] != "alice" || sanitized["role"] != "tenant_admin" || sanitized["tenant_id"] != 42 {
		t.Fatalf("safe keys missing or altered: %#v", sanitized)
	}

	// Sensitive keys must be stripped.
	stripped := []string{
		"password", "UserPasswd", "client_secret", "accessToken",
		"api_key", "APIKey", "X-API-Key", "private_key", "Private-Key",
		"sessionCookie", "Authorization",
	}
	for _, k := range stripped {
		if _, ok := sanitized[k]; ok {
			t.Errorf("sensitive key %q was not stripped", k)
		}
	}

	// Nested map sanitized.
	nested, ok := sanitized["nested"].(map[string]any)
	if !ok {
		t.Fatalf("nested map missing or wrong type: %T", sanitized["nested"])
	}
	if nested["safe"] != "ok" {
		t.Fatalf("nested safe key missing: %#v", nested)
	}
	if _, exists := nested["refresh_token"]; exists {
		t.Errorf("nested refresh_token was not stripped")
	}
	if _, exists := nested["auth_cookie"]; exists {
		t.Errorf("nested auth_cookie was not stripped")
	}

	// Slice containing map sanitized.
	items, ok := sanitized["items"].([]any)
	if !ok || len(items) != 2 {
		t.Fatalf("items slice malformed: %#v", sanitized["items"])
	}
	item0, ok := items[0].(map[string]any)
	if !ok || item0["id"] != "obj-1" {
		t.Fatalf("items[0] safe key missing: %#v", items[0])
	}
	if _, exists := item0["user_secret"]; exists {
		t.Errorf("slice item user_secret was not stripped")
	}
	if items[1] != "plain-string" {
		t.Fatalf("items[1] altered: %#v", items[1])
	}
}

func TestBuiltinSkillVisibilityDefaults(t *testing.T) {
	expected := map[string][]string{
		"api-recon":             {"auto", "pentest", "worker"},
		"severity-calibration":  {"pentest", "planner", "worker"},
		"counterevidence":       {"pentest", "planner", "worker"},
		"threat-modeling":       {"pentest", "planner", "worker"},
		"api-spec-testing":      {"pentest", "worker"},
		"access-control-review": {"pentest", "worker"},
		"auth-oauth-review":     {"pentest", "worker"},
		"graphql-review":        {"pentest", "worker"},
		"framework-web-review":  {"pentest", "worker"},
		"baas-cloud-review":     {"pentest", "worker"},
		"source-aware-review":   {"pentest", "worker"},
		"asset-discovery":       {"pentest", "planner", "worker"},
		"llm-app-review":        {"pentest", "worker"},
	}
	for skill, want := range expected {
		got, ok := builtinSkillVisibility[skill]
		if !ok {
			t.Errorf("missing default visibility binding for skill %q", skill)
			continue
		}
		if !slices.Equal(got, want) {
			t.Errorf("skill %q default agents = %v, want %v", skill, got, want)
		}
	}
}

func TestStructuredMetadataAndCostJSONTags(t *testing.T) {
	emptyFinding, err := json.Marshal(DBFinding{ID: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, omitted := range []string{
		"cvss_vector", "cvss_score", "cwe", "cve", "confidence",
		"confidence_rationale", "counterevidence", "remediation", "assumptions", "poc_script",
	} {
		if strings.Contains(string(emptyFinding), `"`+omitted+`"`) {
			t.Errorf("empty DBFinding JSON should omit %q: %s", omitted, emptyFinding)
		}
	}

	fullFinding, err := json.Marshal(DBFinding{
		ID:                  2,
		CVSSVector:          "CVSS:3.1/AV:N/AC:L/PR:L/UI:N/S:U/C:H/I:H/A:N",
		CVSSScore:           8.1,
		CWE:                 "CWE-639",
		CVE:                 "CVE-2026-0001",
		Confidence:          "high",
		ConfidenceRationale: "verified cross-tenant read",
		Counterevidence:     "none observed",
		Remediation:         "enforce tenant ownership check",
		Assumptions:         "authenticated user session",
		PoCScript:           "curl -s https://target/api/orders/2",
	})
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(fullFinding, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["cvss_vector"] != "CVSS:3.1/AV:N/AC:L/PR:L/UI:N/S:U/C:H/I:H/A:N" || decoded["cvss_score"] != 8.1 || decoded["cwe"] != "CWE-639" {
		t.Fatalf("unexpected finding metadata JSON: %s", fullFinding)
	}

	emptyProfile, err := json.Marshal(LLMProfile{ID: 1, Name: "p", Format: "openai", Model: "m", APIKey: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(emptyProfile), "secret") {
		t.Fatalf("APIKey leaked in LLMProfile JSON: %s", emptyProfile)
	}
	for _, omitted := range []string{"input_cost_per_mtok", "output_cost_per_mtok", "cached_input_cost_per_mtok", "zero_cost"} {
		if strings.Contains(string(emptyProfile), `"`+omitted+`"`) {
			t.Errorf("empty LLMProfile JSON should omit %q: %s", omitted, emptyProfile)
		}
	}

	pricedProfile, err := json.Marshal(LLMProfile{
		ID:                     2,
		Name:                   "priced",
		Format:                 "anthropic",
		Model:                  "claude",
		InputCostPerMTok:       3.0,
		OutputCostPerMTok:      15.0,
		CachedInputCostPerMTok: 0.3,
		ZeroCost:               true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var pDecoded map[string]any
	if err := json.Unmarshal(pricedProfile, &pDecoded); err != nil {
		t.Fatal(err)
	}
	if pDecoded["input_cost_per_mtok"] != 3.0 || pDecoded["output_cost_per_mtok"] != 15.0 || pDecoded["cached_input_cost_per_mtok"] != 0.3 || pDecoded["zero_cost"] != true {
		t.Fatalf("unexpected profile cost JSON: %s", pricedProfile)
	}
}

func TestStrixFeaturesRoundTripPG(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	suffix := fmt.Sprintf("strix-%d", time.Now().UnixNano())
	tk, err := d.CreateTask("strix roundtrip "+suffix, "test goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(tk.ID)

	// 1. Structured finding metadata round-trip (InsertFinding, GetFinding, ListFindingsPage, ListFindingsForExport, UpdateFinding, SetFindingMetadata, RecordFinding).
	tid := tk.ID
	fid, err := d.InsertFinding(&DBFinding{
		TaskID:              &tid,
		VulnClass:           "IDOR-" + suffix,
		Name:                "Cross-tenant order read",
		Severity:            SeverityHigh,
		Summary:             "User A can read User B order",
		Evidence:            "HTTP 200 with User B email",
		Worker:              "worker-1",
		CVSSVector:          "CVSS:3.1/AV:N/AC:L/PR:L/UI:N/S:U/C:H/I:N/A:N",
		CVSSScore:           6.5,
		CWE:                 "CWE-639",
		CVE:                 "CVE-2026-1234",
		Confidence:          "high",
		ConfidenceRationale: "reproduced across two accounts",
		Counterevidence:     "admin-only fields redacted",
		Remediation:         "scope query by authenticated tenant_id",
		Assumptions:         "valid low-priv token",
		PoCScript:           "curl -H 'Authorization: Bearer $A' https://target/orders/2",
	})
	if err != nil {
		t.Fatalf("InsertFinding: %v", err)
	}
	defer d.DeleteFinding(fid)

	gotFinding, err := d.GetFinding(fid)
	if err != nil || gotFinding == nil {
		t.Fatalf("GetFinding: %+v err=%v", gotFinding, err)
	}
	if gotFinding.CVSSScore != 6.5 || gotFinding.CWE != "CWE-639" || gotFinding.CVE != "CVE-2026-1234" ||
		gotFinding.Confidence != "high" || gotFinding.Remediation != "scope query by authenticated tenant_id" ||
		gotFinding.PoCScript == "" {
		t.Fatalf("GetFinding metadata mismatch: %+v", gotFinding)
	}

	page, total, err := d.ListFindingsPage(FindingFilter{VulnClass: "IDOR-" + suffix}, 1, 10)
	if err != nil || total != 1 || len(page) != 1 || page[0].CWE != "CWE-639" || page[0].CVSSScore != 6.5 {
		t.Fatalf("ListFindingsPage metadata mismatch: len=%d total=%d err=%v", len(page), total, err)
	}
	exported, err := d.ListFindingsForExport(FindingFilter{}, []int64{fid})
	if err != nil || len(exported) != 1 || exported[0].ConfidenceRationale != "reproduced across two accounts" {
		t.Fatalf("ListFindingsForExport metadata mismatch: %+v err=%v", exported, err)
	}

	gotFinding.CVSSScore = 8.1
	gotFinding.Confidence = "confirmed"
	if n, err := d.UpdateFinding(gotFinding); err != nil || n != 1 {
		t.Fatalf("UpdateFinding: n=%d err=%v", n, err)
	}
	if n, err := d.SetFindingMetadata(fid, FindingMetadata{
		CVSSVector: "CVSS:3.1/AV:N/AC:L/PR:L/UI:N/S:U/C:H/I:H/A:N",
		CVSSScore:  8.1,
		CWE:        "CWE-639",
		Confidence: "confirmed",
		Assumptions: "updated assumption",
	}); err != nil || n != 1 {
		t.Fatalf("SetFindingMetadata: n=%d err=%v", n, err)
	}
	gotFinding, err = d.GetFinding(fid)
	if err != nil || gotFinding.CVSSScore != 8.1 || gotFinding.Assumptions != "updated assumption" {
		t.Fatalf("after metadata update: %+v err=%v", gotFinding, err)
	}

	rec, err := d.Exploration(tk.ExplorationID).RecordFinding(t.Context(), RecordFindingInput{
		TaskID:     tk.ID,
		VulnClass:  "SQLI-" + suffix,
		Name:       "Boolean SQLi",
		Severity:   SeverityCritical,
		Summary:    "Boolean SQL injection",
		Evidence:   "1=1 vs 1=2 diff",
		Worker:     "worker-2",
		CVSSScore:  9.8,
		CWE:        "CWE-89",
		Confidence: "high",
	})
	if err != nil {
		t.Fatalf("RecordFinding: %v", err)
	}
	defer d.DeleteFinding(rec.FindingID)
	recRow, err := d.GetFinding(rec.FindingID)
	if err != nil || recRow == nil || recRow.CWE != "CWE-89" || recRow.CVSSScore != 9.8 {
		t.Fatalf("RecordFinding metadata mismatch: %+v err=%v", recRow, err)
	}

	// 2. Risk-class coverage ledger round-trip.
	emptyCov, err := d.ListCoverageEntries(tk.ID)
	if err != nil || emptyCov == nil || len(emptyCov) != 0 {
		t.Fatalf("initial ListCoverageEntries = %#v err=%v, want non-nil empty", emptyCov, err)
	}
	if _, _, err := d.RecordCoverageEntry(tk.ID, "/api/orders", "IDOR", CoverageRuledOut, "", "worker-1"); err == nil {
		t.Fatal("expected error when ruled_out omits evidence")
	}
	ce, dup, err := d.RecordCoverageEntry(tk.ID, "/api/orders", "IDOR", CoverageNeedsFollowUp, "needs second account", "worker-1")
	if err != nil || dup || ce == nil || len(ce.History) != 0 {
		t.Fatalf("RecordCoverageEntry: entry=%+v dup=%v err=%v", ce, dup, err)
	}
	dupEntry, dup, err := d.RecordCoverageEntry(tk.ID, "/API/ORDERS", "idor", CoverageReported, "should not overwrite", "worker-2")
	if err != nil || !dup || dupEntry == nil || dupEntry.ID != ce.ID || dupEntry.Outcome != CoverageNeedsFollowUp {
		t.Fatalf("duplicate RecordCoverageEntry: entry=%+v dup=%v err=%v", dupEntry, dup, err)
	}
	updatedCE, err := d.UpdateCoverageEntry(tk.ID, ce.ID, CoverageReported, "verified finding", "worker-2")
	if err != nil || updatedCE.Outcome != CoverageReported || len(updatedCE.History) != 1 || updatedCE.History[0].Outcome != CoverageNeedsFollowUp {
		t.Fatalf("UpdateCoverageEntry: %+v err=%v", updatedCE, err)
	}
	covList, err := d.ListCoverageEntries(tk.ID)
	if err != nil || len(covList) != 1 {
		t.Fatalf("ListCoverageEntries: %+v err=%v", covList, err)
	}
	if sum := SummarizeCoverageEntries(covList); sum.Total != 1 || sum.Reported != 1 {
		t.Fatalf("SummarizeCoverageEntries: %+v", sum)
	}

	// 3. Shared target threat model round-trip.
	if absent, err := d.GetThreatModel(tk.ID, "https://Example.COM/"); err != nil || absent != nil {
		t.Fatalf("absent GetThreatModel: %+v err=%v", absent, err)
	}
	if emptyTM, err := d.ListThreatModels(tk.ID); err != nil || emptyTM == nil || len(emptyTM) != 0 {
		t.Fatalf("initial ListThreatModels = %#v err=%v, want non-nil empty", emptyTM, err)
	}
	tm1, err := d.AmendThreatModel(tk.ID, "https://Example.COM/", "GraphQL endpoint at /graphql", "worker-1")
	if err != nil || tm1.TargetKey != "https://example.com" || len(tm1.Amendments) != 1 {
		t.Fatalf("first AmendThreatModel: %+v err=%v", tm1, err)
	}
	tm2, err := d.AmendThreatModel(tk.ID, "https://example.com///", "JWT alg=none rejected", "worker-2")
	if err != nil || len(tm2.Amendments) != 2 {
		t.Fatalf("second AmendThreatModel: %+v err=%v", tm2, err)
	}
	tmSaved, err := d.SaveThreatModel(tk.ID, "https://example.com", "# Threat Model\nBaseline", "planner", false)
	if err != nil || tmSaved.ContentMD != "# Threat Model\nBaseline" || len(tmSaved.Amendments) != 2 {
		t.Fatalf("SaveThreatModel(clear=false): %+v err=%v", tmSaved, err)
	}
	tmCleared, err := d.SaveThreatModel(tk.ID, "https://example.com", "# Threat Model\nRefreshed", "planner", true)
	if err != nil || tmCleared.ContentMD != "# Threat Model\nRefreshed" || len(tmCleared.Amendments) != 0 {
		t.Fatalf("SaveThreatModel(clear=true): %+v err=%v", tmCleared, err)
	}
	tmList, err := d.ListThreatModels(tk.ID)
	if err != nil || len(tmList) != 1 {
		t.Fatalf("ListThreatModels: %+v err=%v", tmList, err)
	}

	// 4. Test-object registry round-trip.
	if emptyObj, err := d.ListTestObjects(tk.ID); err != nil || emptyObj == nil || len(emptyObj) != 0 {
		t.Fatalf("initial ListTestObjects = %#v err=%v, want non-nil empty", emptyObj, err)
	}
	obj, err := d.RegisterTestObject(tk.ID, "user:alice@example.com", "account", "agent", map[string]any{
		"role":     "member",
		"password": "super-secret-password",
		"token":    "jwt-should-not-persist",
	}, "worker-1")
	if err != nil || obj.Details["role"] != "member" {
		t.Fatalf("RegisterTestObject: %+v err=%v", obj, err)
	}
	if _, leaked := obj.Details["password"]; leaked {
		t.Fatalf("password leaked into test_objects: %#v", obj.Details)
	}
	objUpd, err := d.RegisterTestObject(tk.ID, "USER:ALICE@EXAMPLE.COM", "account", "agent", map[string]any{
		"tenant": "acme",
		"cookie": "drop-me",
	}, "worker-2")
	if err != nil || objUpd.ID != obj.ID || objUpd.Details["role"] != "member" || objUpd.Details["tenant"] != "acme" {
		t.Fatalf("upsert RegisterTestObject: %+v err=%v", objUpd, err)
	}
	if _, leaked := objUpd.Details["cookie"]; leaked {
		t.Fatalf("cookie leaked into test_objects: %#v", objUpd.Details)
	}
	objs, err := d.ListTestObjects(tk.ID)
	if err != nil || len(objs) != 1 {
		t.Fatalf("ListTestObjects: %+v err=%v", objs, err)
	}

	// 5. LLM profile cost rates round-trip.
	pid, err := d.SaveProfile(&LLMProfile{
		Name:                   "t-cost-" + suffix,
		Format:                 "anthropic",
		Model:                  "claude-sonnet",
		APIKey:                 "sk-cost-test",
		InputCostPerMTok:       3.0,
		OutputCostPerMTok:      15.0,
		CachedInputCostPerMTok: 0.3,
		ZeroCost:               false,
	})
	if err != nil {
		t.Fatalf("SaveProfile insert: %v", err)
	}
	defer d.Exec(`DELETE FROM llm_profiles WHERE id=$1`, pid)

	prof, err := d.ProfileByID(pid)
	if err != nil || prof == nil || prof.InputCostPerMTok != 3.0 || prof.OutputCostPerMTok != 15.0 || prof.CachedInputCostPerMTok != 0.3 || prof.ZeroCost {
		t.Fatalf("ProfileByID cost mismatch: %+v err=%v", prof, err)
	}
	// Update without APIKey (empty key preserves existing key) and set ZeroCost=true.
	prof.APIKey = ""
	prof.InputCostPerMTok = 0
	prof.OutputCostPerMTok = 0
	prof.CachedInputCostPerMTok = 0
	prof.ZeroCost = true
	if _, err := d.SaveProfile(prof); err != nil {
		t.Fatalf("SaveProfile update (empty key): %v", err)
	}
	prof2, err := d.ProfileByID(pid)
	if err != nil || prof2 == nil || prof2.APIKey != "sk-cost-test" || !prof2.ZeroCost || prof2.InputCostPerMTok != 0 {
		t.Fatalf("ProfileByID after empty-key update: %+v err=%v", prof2, err)
	}
	// Update with APIKey and new rates.
	prof2.APIKey = "sk-cost-updated"
	prof2.InputCostPerMTok = 2.5
	prof2.OutputCostPerMTok = 10.0
	prof2.CachedInputCostPerMTok = 0.25
	prof2.ZeroCost = false
	if _, err := d.SaveProfile(prof2); err != nil {
		t.Fatalf("SaveProfile update (with key): %v", err)
	}
	list, err := d.ListProfiles()
	if err != nil {
		t.Fatalf("ListProfiles: %v", err)
	}
	found := false
	for _, item := range list {
		if item.ID == pid {
			found = true
			if item.InputCostPerMTok != 2.5 || item.OutputCostPerMTok != 10.0 || item.CachedInputCostPerMTok != 0.25 || item.ZeroCost {
				t.Fatalf("ListProfiles cost mismatch: %+v", item)
			}
		}
	}
	if !found {
		t.Fatalf("profile %d missing from ListProfiles", pid)
	}
}
