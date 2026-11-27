package report

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/feelmypain/sentry/db"
)

func TestCalculateCVSS31OfficialVectors(t *testing.T) {
	cases := []struct {
		vector   string
		score    float64
		severity string
	}{
		{"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H", 9.8, "critical"},
		{"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:C/C:H/I:H/A:H", 10.0, "critical"},
		{"CVSS:3.1/AV:N/AC:L/PR:N/UI:R/S:C/C:L/I:L/A:N", 6.1, "medium"},
		{"CVSS:3.1/AV:N/AC:L/PR:L/UI:N/S:U/C:H/I:N/A:N", 6.5, "medium"},
		{"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:C/C:H/I:N/A:N", 8.6, "high"},
		{"CVSS:3.1/AV:L/AC:H/PR:H/UI:R/S:U/C:L/I:N/A:N", 1.8, "low"},
		{"CVSS:3.1/AV:P/AC:H/PR:H/UI:R/S:U/C:N/I:N/A:L", 1.6, "low"},
		{"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:N/I:N/A:N", 0.0, "info"},
		// Changed scope PR:H weight (0.50) vs Unchanged (0.27)
		{"CVSS:3.1/AV:N/AC:L/PR:H/UI:N/S:C/C:H/I:H/A:H", 9.1, "critical"},
		{"CVSS:3.1/AV:N/AC:L/PR:H/UI:N/S:U/C:H/I:H/A:H", 7.2, "high"},
	}
	for _, tc := range cases {
		m, err := ParseCVSS31Vector(strings.ToLower(tc.vector))
		if err != nil {
			t.Fatalf("ParseCVSS31Vector(%q): %v", tc.vector, err)
		}
		res, err := CalculateCVSS31(m)
		if err != nil {
			t.Fatalf("CalculateCVSS31(%q): %v", tc.vector, err)
		}
		if res.Score != tc.score || res.Severity != tc.severity || res.Vector != tc.vector {
			t.Errorf("vector %q: got score=%.1f sev=%q vec=%q; want score=%.1f sev=%q",
				tc.vector, res.Score, res.Severity, res.Vector, tc.score, tc.severity)
		}
	}

	if _, err := CalculateCVSS31(CVSS31Metrics{AV: "X", AC: "L", PR: "N", UI: "N", S: "U", C: "H", I: "H", A: "H"}); err == nil {
		t.Fatal("expected error for invalid AV metric")
	}
	if _, err := ParseCVSS31Vector("CVSS:3.0/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"); err == nil {
		t.Fatal("expected error for CVSS:3.0 prefix")
	}
}

func TestNormalizeCWEAndCVEAndSTRIDE(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		wantErr  bool
	}{
		{"", "", false},
		{"79", "CWE-79", false},
		{"CWE-79", "CWE-79", false},
		{"cwe-079", "CWE-79", false},
		{" cwe-00089 ", "CWE-89", false},
		{"CWE-0", "", true},
		{"CWE-abc", "", true},
	} {
		got, err := NormalizeCWE(tc.in)
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Errorf("NormalizeCWE(%q) = (%q, %v), want (%q, err=%v)", tc.in, got, err, tc.want, tc.wantErr)
		}
	}

	for _, tc := range []struct {
		in, want string
		wantErr  bool
	}{
		{"", "", false},
		{"CVE-2024-1234", "CVE-2024-1234", false},
		{"cve-2025-123456", "CVE-2025-123456", false},
		{"CVE-2024-123", "", true},
		{"2024-1234", "", true},
	} {
		got, err := NormalizeCVE(tc.in)
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Errorf("NormalizeCVE(%q) = (%q, %v), want (%q, err=%v)", tc.in, got, err, tc.want, tc.wantErr)
		}
	}

	contains := func(list []string, target string) bool {
		for _, v := range list {
			if v == target {
				return true
			}
		}
		return false
	}
	checks := map[string]string{
		"CWE-287":  "spoofing",
		"89":       "tampering",
		"CWE-778":  "repudiation",
		"CWE-639":  "information-disclosure",
		"CWE-1333": "denial-of-service",
		"CWE-862":  "elevation-of-privilege",
	}
	for cwe, wantCat := range checks {
		got := CWEToSTRIDE(cwe)
		if !contains(got, wantCat) {
			t.Errorf("CWEToSTRIDE(%q) = %v, expected to include %q", cwe, got, wantCat)
		}
	}
}

func TestCSVSafeAndFindingsMarkdownEnrichment(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"=CMD|'/C calc'!A0", "'=CMD|'/C calc'!A0"},
		{"+1+1", "'+1+1"},
		{"-2+3", "'-2+3"},
		{"@SUM(1+1)", "'@SUM(1+1)"},
		{"\t=HYPERLINK(\"http://evil\")", "'\t=HYPERLINK(\"http://evil\")"},
		{"\r+evil", "'\r+evil"},
		{"  =leading-space", "'  =leading-space"},
		{"Safe finding title", "Safe finding title"},
		{"", ""},
	} {
		if got := csvSafe(tc.in); got != tc.want {
			t.Errorf("csvSafe(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	f := &db.DBFinding{
		ID:                  42,
		Name:                "=HYPERLINK(\"http://evil\")",
		VulnClass:           "SQLi",
		Severity:            "critical",
		Status:              "confirmed",
		Summary:             "+SUM(A1:A2)",
		Evidence:            "```sql\n' OR 1=1--\n```",
		CVSSScore:           9.8,
		CVSSVector:          "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H",
		CWE:                 "CWE-89",
		CVE:                 "CVE-2025-99999",
		Confidence:          "high",
		ConfidenceRationale: "Verified via boolean and time-based extraction",
		Counterevidence:     "Tested clean input; baseline returned 200 without delay",
		Assumptions:         "Endpoint exposed without WAF",
		Remediation:         "=Use parameterized queries",
		PoCScript:           "curl 'https://example.test/item?id=1%27'\n````nested````",
		CreatedAt:           now,
	}

	rawCSV := FindingsCSV([]*db.DBFinding{f})
	if !bytes.HasPrefix(rawCSV, []byte("\xEF\xBB\xBF")) {
		t.Fatal("CSV missing UTF-8 BOM")
	}
	rows, err := csv.NewReader(bytes.NewReader(rawCSV[3:])).ReadAll()
	if err != nil || len(rows) != 2 {
		t.Fatalf("CSV parse err=%v rows=%d", err, len(rows))
	}
	header := rows[0]
	row := rows[1]
	col := map[string]string{}
	for i, h := range header {
		col[h] = row[i]
	}
	for _, wantCol := range []string{"CVSS Score", "CVSS Vector", "CWE", "CVE", "Confidence", "Remediation"} {
		if _, ok := col[wantCol]; !ok {
			t.Errorf("CSV missing column %q", wantCol)
		}
	}
	if !strings.HasPrefix(col["Name"], "'=") || !strings.HasPrefix(col["Overview"], "'+") || !strings.HasPrefix(col["Remediation"], "'=") {
		t.Fatalf("CSV failed formula neutralization: name=%q overview=%q remediation=%q", col["Name"], col["Overview"], col["Remediation"])
	}
	if col["CVSS Score"] != "9.8" || col["CWE"] != "CWE-89" || col["CVE"] != "CVE-2025-99999" || col["Confidence"] != "high" {
		t.Fatalf("CSV metadata mismatch: %+v", col)
	}

	md := FindingsMarkdown([]*db.DBFinding{f}, now)
	for _, want := range []string{
		"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H",
		"CWE-89",
		"CVE-2025-99999",
		"**Counterevidence:**",
		"**Assumptions:**",
		"**Remediation:**",
		"**PoC Script:**",
		"````\n```sql", // safeFence > 3 backticks
		"`````\ncurl", // safeFence > 4 backticks
	} {
		if !strings.Contains(md, want) {
			t.Errorf("FindingsMarkdown missing %q", want)
		}
	}
}

func TestFindingsSARIFSchemaAndPoCStripping(t *testing.T) {
	secretPoC := "SECRET_EXPLOIT_PAYLOAD_DO_NOT_LEAK_TO_SARIF"
	fs := []*db.DBFinding{
		{
			ID:        1,
			Name:      "Reflected XSS in search",
			VulnClass: "XSS",
			Severity:  "medium",
			Summary:   "Unescaped q parameter reflected in HTML response",
			CVSSScore: 6.1,
			CWE:       "79",
			AssetIDs:  []int64{101, 202},
			PoCScript: secretPoC,
			CreatedAt: time.Now().UTC(),
		},
		{
			ID:        2,
			Name:      "Second XSS same class",
			VulnClass: "XSS",
			Severity:  "high",
			Summary:   "Stored XSS in profile bio",
			CWE:       "CWE-79",
			CreatedAt: time.Now().UTC(),
		},
	}
	cov := []db.CoverageEntry{
		{ID: 10, Surface: "/api/admin", RiskArea: "BFLA", Outcome: db.CoverageRuledOut, Evidence: "Enforced by RequireAdmin middleware"},
		{ID: 11, Surface: "/api/upload", RiskArea: "XXE", Outcome: db.CoverageNotApplicable, Evidence: "JSON-only parser"},
		{ID: 12, Surface: "/api/export", RiskArea: "SSRF", Outcome: db.CoverageNeedsFollowUp, Evidence: "Needs OAST callback verification"},
	}

	raw, err := FindingsSARIF(fs, cov, SARIFOptions{ToolName: "SentryTest", ToolVersion: "2.0.0", BaseURI: "https://target.example"})
	if err != nil {
		t.Fatalf("FindingsSARIF: %v", err)
	}
	if strings.Contains(string(raw), secretPoC) {
		t.Fatal("SARIF output leaked raw poc_script")
	}

	var doc struct {
		Schema  string `json:"$schema"`
		Version string `json:"version"`
		Runs    []struct {
			Tool struct {
				Driver struct {
					Name    string `json:"name"`
					Version string `json:"version"`
					Rules   []struct {
						ID         string         `json:"id"`
						Properties map[string]any `json:"properties"`
					} `json:"rules"`
				} `json:"driver"`
			} `json:"tool"`
			Results []struct {
				RuleID              string            `json:"ruleId"`
				Kind                string            `json:"kind"`
				Level               string            `json:"level"`
				PartialFingerprints map[string]string `json:"partialFingerprints"`
				Locations           []struct {
					PhysicalLocation *struct {
						ArtifactLocation struct {
							URI string `json:"uri"`
						} `json:"artifactLocation"`
					} `json:"physicalLocation"`
					LogicalLocations []struct {
						Name string `json:"name"`
					} `json:"logicalLocations"`
					Properties map[string]any `json:"properties"`
				} `json:"locations"`
				Properties map[string]any `json:"properties"`
			} `json:"results"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("invalid SARIF JSON: %v", err)
	}
	if doc.Version != "2.1.0" || doc.Schema == "" || len(doc.Runs) != 1 {
		t.Fatalf("bad SARIF envelope: version=%q schema=%q runs=%d", doc.Version, doc.Schema, len(doc.Runs))
	}
	run := doc.Runs[0]
	// Both XSS/CWE-79 findings must deduplicate into one finding rule, plus 3 coverage rules = 4 total rules.
	if len(run.Tool.Driver.Rules) != 4 {
		t.Fatalf("expected 4 deduplicated rules (1 finding + 3 coverage), got %d", len(run.Tool.Driver.Rules))
	}
	xssRule := run.Tool.Driver.Rules[0]
	if xssRule.Properties["security-severity"] != "8.0" {
		t.Errorf("expected rule security-severity 8.0 (max of high fallback 8.0 and 6.1), got %v", xssRule.Properties["security-severity"])
	}
	tagsRaw, _ := json.Marshal(xssRule.Properties["tags"])
	if !strings.Contains(string(tagsRaw), "CWE-79") || !strings.Contains(string(tagsRaw), "stride:tampering") {
		t.Errorf("rule tags missing CWE/STRIDE: %s", tagsRaw)
	}

	if len(run.Results) != 5 {
		t.Fatalf("expected 5 results (2 findings + 3 coverage), got %d", len(run.Results))
	}
	// Sorted by severity desc -> finding #2 (high, no assets -> synthetic SECURITY.md) is first; finding #1 (medium, assets -> logicalLocations + poc_script_available) is second.
	rHigh := run.Results[0]
	if rHigh.Level != "error" || len(rHigh.Locations) != 1 || rHigh.Locations[0].PhysicalLocation == nil ||
		rHigh.Locations[0].PhysicalLocation.ArtifactLocation.URI != "SECURITY.md" ||
		rHigh.Locations[0].Properties["synthetic_location"] != true {
		t.Fatalf("synthetic location mismatch: %+v", rHigh)
	}
	rMed := run.Results[1]
	if rMed.Level != "warning" || len(rMed.Locations) != 1 || len(rMed.Locations[0].LogicalLocations) != 2 {
		t.Fatalf("logical locations mismatch: %+v", rMed)
	}
	if rMed.Properties["poc_script_available"] != true {
		t.Fatalf("expected poc_script_available=true, got %+v", rMed.Properties)
	}
	if rMed.PartialFingerprints["primaryLocationLineHash"] == "" || rMed.PartialFingerprints["sentryVulnClassHash"] == "" {
		t.Fatalf("missing partialFingerprints: %+v", rMed.PartialFingerprints)
	}

	// Coverage attestations: pass, notApplicable, open
	wantKinds := []string{"pass", "notApplicable", "open"}
	for i, wantKind := range wantKinds {
		got := run.Results[2+i].Kind
		if got != wantKind {
			t.Errorf("coverage result %d kind=%q want %q", i, got, wantKind)
		}
	}
}

func TestFindingsPDFValidAndMultiPage(t *testing.T) {
	now := time.Now().UTC()
	var fs []*db.DBFinding
	for i := 1; i <= 12; i++ {
		fs = append(fs, &db.DBFinding{
			ID:          int64(i),
			Name:        fmt.Sprintf("Finding #%d (Parentheses & Backslash \\ test)", i),
			VulnClass:   "IDOR",
			Severity:    []string{"critical", "high", "medium", "low"}[i%4],
			Status:      "confirmed",
			CVSSScore:   7.5,
			CVSSVector:  "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:N/A:N",
			CWE:         "CWE-639",
			Summary:     strings.Repeat("Unauthorized object access allows reading another tenant's records. ", 6),
			Evidence:    strings.Repeat("GET /api/v1/orders/9999 HTTP/1.1 -> 200 OK {\"owner\":\"victim\"}\n", 5),
			Remediation: "Verify authenticated subject owns the requested order before returning it.",
			CreatedAt:   now,
		})
	}

	pdf, err := FindingsPDF(fs, "Engagement Executive Report")
	if err != nil {
		t.Fatalf("FindingsPDF: %v", err)
	}
	if !bytes.HasPrefix(pdf, []byte("%PDF-1.4\n")) {
		t.Fatalf("PDF missing %%PDF-1.4 header: %q", string(pdf[:min(32, len(pdf))]))
	}
	if !bytes.HasSuffix(pdf, []byte("%%EOF\n")) {
		t.Fatalf("PDF missing %%%%EOF trailer")
	}
	if !bytes.Contains(pdf, []byte("xref\n")) || !bytes.Contains(pdf, []byte("startxref\n")) {
		t.Fatal("PDF missing xref table")
	}
	pageCount := bytes.Count(pdf, []byte("/Type /Page "))
	if pageCount < 2 {
		t.Fatalf("expected multi-page PDF for 12 findings, got %d page(s)", pageCount)
	}
	if !bytes.Contains(pdf, []byte("Page 2 of ")) {
		t.Fatal("expected Page 2 footer in multi-page PDF")
	}

	// Empty findings list must also produce a valid PDF.
	emptyPDF, err := FindingsPDF(nil, "")
	if err != nil || !bytes.HasPrefix(emptyPDF, []byte("%PDF-1.4\n")) || !bytes.HasSuffix(emptyPDF, []byte("%%EOF\n")) {
		t.Fatalf("empty FindingsPDF invalid: err=%v len=%d", err, len(emptyPDF))
	}
}
