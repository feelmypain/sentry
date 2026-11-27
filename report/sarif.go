package report

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/feelmypain/sentry/db"
)

const sarifSchemaURL = "https://json.schemastore.org/sarif-2.1.0.json"

// SARIFOptions configures tool metadata and optional URI base for SARIF 2.1.0 export.
type SARIFOptions struct {
	ToolName    string
	ToolVersion string
	BaseURI     string
}

type sarifLog struct {
	Schema  string     `json:"$schema"`
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool              sarifTool                   `json:"tool"`
	OriginalURIBaseID map[string]sarifArtifactLoc `json:"originalUriBaseIds,omitempty"`
	Results           []sarifResult               `json:"results"`
}

type sarifTool struct {
	Driver sarifDriver `json:"driver"`
}

type sarifDriver struct {
	Name    string      `json:"name"`
	Version string      `json:"version"`
	Rules   []sarifRule `json:"rules"`
}

type sarifRule struct {
	ID               string         `json:"id"`
	Name             string         `json:"name,omitempty"`
	ShortDescription *sarifMessage  `json:"shortDescription,omitempty"`
	FullDescription  *sarifMessage  `json:"fullDescription,omitempty"`
	Help             *sarifMessage  `json:"help,omitempty"`
	Properties       map[string]any `json:"properties,omitempty"`
}

type sarifResult struct {
	RuleID              string            `json:"ruleId"`
	RuleIndex           int               `json:"ruleIndex"`
	Kind                string            `json:"kind,omitempty"`
	Level               string            `json:"level,omitempty"`
	Message             sarifMessage      `json:"message"`
	Locations           []sarifLocation   `json:"locations,omitempty"`
	PartialFingerprints map[string]string `json:"partialFingerprints,omitempty"`
	Properties          map[string]any    `json:"properties,omitempty"`
}

type sarifMessage struct {
	Text string `json:"text"`
}

type sarifLocation struct {
	PhysicalLocation *sarifPhysicalLocation `json:"physicalLocation,omitempty"`
	LogicalLocations []sarifLogicalLocation `json:"logicalLocations,omitempty"`
	Properties       map[string]any         `json:"properties,omitempty"`
}

type sarifPhysicalLocation struct {
	ArtifactLocation sarifArtifactLoc `json:"artifactLocation"`
}

type sarifArtifactLoc struct {
	URI       string `json:"uri"`
	URIBaseID string `json:"uriBaseId,omitempty"`
}

type sarifLogicalLocation struct {
	Name               string `json:"name"`
	FullyQualifiedName string `json:"fullyQualifiedName,omitempty"`
	Kind               string `json:"kind,omitempty"`
}

var sarifSlugRe = regexp.MustCompile(`[^A-Za-z0-9]+`)

func sarifRuleSlug(s string) string {
	slug := strings.Trim(sarifSlugRe.ReplaceAllString(strings.TrimSpace(s), "-"), "-")
	if slug == "" {
		return "UNCATEGORIZED"
	}
	return strings.ToUpper(slug)
}

func sarifSecuritySeverity(score float64, severity string) float64 {
	if score > 0 {
		return score
	}
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "critical":
		return 9.5
	case "high":
		return 8.0
	case "medium":
		return 5.5
	case "low":
		return 2.5
	default:
		return 0.0
	}
}

func sarifLevel(severity string) string {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "critical", "high":
		return "error"
	case "medium":
		return "warning"
	default:
		return "note"
	}
}

func sha256Hex(parts ...string) string {
	h := sha256.New()
	for i, p := range parts {
		if i > 0 {
			h.Write([]byte{'\x00'})
		}
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// FindingsSARIF serializes findings and optional coverage ledger attestations
// into OASIS SARIF 2.1.0 JSON. Raw PoC scripts are intentionally stripped from
// SARIF output for CI safety, replaced by properties.poc_script_available=true.
func FindingsSARIF(fs []*db.DBFinding, cov []db.CoverageEntry, opts SARIFOptions) ([]byte, error) {
	toolName := strings.TrimSpace(opts.ToolName)
	if toolName == "" {
		toolName = "Sentry"
	}
	toolVersion := strings.TrimSpace(opts.ToolVersion)
	if toolVersion == "" {
		toolVersion = "1.0.0"
	}

	items := append([]*db.DBFinding(nil), fs...)
	sortFindingsForExport(items)

	rules := make([]sarifRule, 0)
	ruleIndexByKey := make(map[string]int)
	ruleMaxScore := make(map[string]float64)

	ensureFindingRule := func(f *db.DBFinding) (string, int) {
		vc := strings.TrimSpace(f.VulnClass)
		cweNorm := strings.TrimSpace(f.CWE)
		if n, err := NormalizeCWE(cweNorm); err == nil && n != "" {
			cweNorm = n
		}
		dedupeKey := strings.ToLower(vc) + "|" + strings.ToUpper(cweNorm)
		secScore := sarifSecuritySeverity(f.CVSSScore, f.Severity)

		if idx, ok := ruleIndexByKey[dedupeKey]; ok {
			if secScore > ruleMaxScore[dedupeKey] {
				ruleMaxScore[dedupeKey] = secScore
				rules[idx].Properties["security-severity"] = fmt.Sprintf("%.1f", secScore)
			}
			return rules[idx].ID, idx
		}

		ruleID := "SENTRY-" + sarifRuleSlug(vc)
		if cweNorm != "" {
			ruleID += "-" + cweNorm
		}
		tags := []string{"security"}
		if cweNorm != "" {
			tags = append(tags, cweNorm)
			for _, st := range CWEToSTRIDE(cweNorm) {
				tags = append(tags, "stride:"+st)
			}
		}
		shortDesc := nz(vc, "Security Finding")
		if cweNorm != "" {
			shortDesc = fmt.Sprintf("%s (%s)", shortDesc, cweNorm)
		}
		props := map[string]any{
			"tags":              tags,
			"security-severity": fmt.Sprintf("%.1f", secScore),
		}
		rule := sarifRule{
			ID:               ruleID,
			Name:             sarifRuleSlug(vc),
			ShortDescription: &sarifMessage{Text: shortDesc},
			Properties:       props,
		}
		if rem := strings.TrimSpace(f.Remediation); rem != "" {
			rule.Help = &sarifMessage{Text: rem}
		}
		idx := len(rules)
		rules = append(rules, rule)
		ruleIndexByKey[dedupeKey] = idx
		ruleMaxScore[dedupeKey] = secScore
		return ruleID, idx
	}

	results := make([]sarifResult, 0, len(items)+len(cov))
	for _, f := range items {
		if f == nil {
			continue
		}
		ruleID, ruleIdx := ensureFindingRule(f)
		cweNorm := strings.TrimSpace(f.CWE)
		if n, err := NormalizeCWE(cweNorm); err == nil && n != "" {
			cweNorm = n
		}

		title := findingTitle(f)
		msgText := title
		if sum := strings.TrimSpace(f.Summary); sum != "" && sum != title {
			msgText = title + ": " + sum
		}

		var locs []sarifLocation
		var locKey string
		var sortedAssets []string
		if len(f.AssetIDs) > 0 {
			ids := append([]int64(nil), f.AssetIDs...)
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
			logical := make([]sarifLogicalLocation, 0, len(ids))
			for _, id := range ids {
				s := strconv.FormatInt(id, 10)
				sortedAssets = append(sortedAssets, s)
				logical = append(logical, sarifLogicalLocation{
					Name:               "asset-" + s,
					FullyQualifiedName: "asset:" + s,
					Kind:               "resource",
				})
			}
			locs = append(locs, sarifLocation{LogicalLocations: logical})
			locKey = strings.Join(sortedAssets, ",")
		} else {
			art := sarifArtifactLoc{URI: "SECURITY.md"}
			if strings.TrimSpace(opts.BaseURI) != "" {
				art.URIBaseID = "TARGETROOT"
			}
			locs = append(locs, sarifLocation{
				PhysicalLocation: &sarifPhysicalLocation{ArtifactLocation: art},
				Properties:       map[string]any{"synthetic_location": true},
			})
			locKey = "SECURITY.md"
		}

		props := map[string]any{
			"finding_id": f.ID,
			"severity":   nz(f.Severity, "info"),
			"status":     nz(f.Status, "pending"),
		}
		if len(f.AssetIDs) == 0 {
			props["synthetic_location"] = true
		}
		if f.CVSSScore > 0 || strings.TrimSpace(f.CVSSVector) != "" {
			props["cvss_score"] = f.CVSSScore
			if vec := strings.TrimSpace(f.CVSSVector); vec != "" {
				props["cvss_vector"] = vec
			}
		}
		if cweNorm != "" {
			props["cwe"] = cweNorm
			if stride := CWEToSTRIDE(cweNorm); len(stride) > 0 {
				props["stride"] = stride
			}
		}
		if cve := strings.TrimSpace(f.CVE); cve != "" {
			props["cve"] = cve
		}
		if conf := strings.TrimSpace(f.Confidence); conf != "" {
			props["confidence"] = conf
		}
		if rat := strings.TrimSpace(f.ConfidenceRationale); rat != "" {
			props["confidence_rationale"] = rat
		}
		if ce := strings.TrimSpace(f.Counterevidence); ce != "" {
			props["counterevidence"] = ce
		}
		if asmp := strings.TrimSpace(f.Assumptions); asmp != "" {
			props["assumptions"] = asmp
		}
		if rem := strings.TrimSpace(f.Remediation); rem != "" {
			props["remediation"] = rem
		}
		// CI safety: never emit raw PoC script into SARIF; expose only boolean indicator.
		if strings.TrimSpace(f.PoCScript) != "" {
			props["poc_script_available"] = true
		}

		results = append(results, sarifResult{
			RuleID:    ruleID,
			RuleIndex: ruleIdx,
			Kind:      "fail",
			Level:     sarifLevel(f.Severity),
			Message:   sarifMessage{Text: msgText},
			Locations: locs,
			PartialFingerprints: map[string]string{
				"primaryLocationLineHash": sha256Hex(ruleID, locKey, strings.ToLower(strings.TrimSpace(title)), strings.ToLower(strings.TrimSpace(f.Summary))),
				"sentryVulnClassHash":     sha256Hex(strings.ToLower(strings.TrimSpace(f.VulnClass)), strings.ToUpper(cweNorm), strings.Join(sortedAssets, ",")),
			},
			Properties: props,
		})
	}

	if len(cov) > 0 {
		ensureCoverageRule := func(riskArea string) (string, int) {
			key := "coverage|" + strings.ToLower(strings.TrimSpace(riskArea))
			if idx, ok := ruleIndexByKey[key]; ok {
				return rules[idx].ID, idx
			}
			ruleID := "SENTRY-COVERAGE-" + sarifRuleSlug(riskArea)
			rule := sarifRule{
				ID:               ruleID,
				Name:             "COVERAGE_" + sarifRuleSlug(riskArea),
				ShortDescription: &sarifMessage{Text: "Coverage ledger attestation: " + nz(riskArea, "general")},
				Properties:       map[string]any{"tags": []string{"security", "coverage-ledger"}},
			}
			idx := len(rules)
			rules = append(rules, rule)
			ruleIndexByKey[key] = idx
			return ruleID, idx
		}

		for _, e := range cov {
			var kind, level string
			switch e.Outcome {
			case db.CoverageRuledOut, db.CoverageNoIssue:
				kind = "pass"
				level = "none"
			case db.CoverageNotApplicable:
				kind = "notApplicable"
				level = "none"
			case db.CoverageNeedsFollowUp:
				kind = "open"
				level = "note"
			case db.CoverageReported:
				kind = "informational"
				level = "none"
			default:
				continue
			}
			ruleID, ruleIdx := ensureCoverageRule(e.RiskArea)
			msg := fmt.Sprintf("[%s] %s on %s", e.Outcome, e.RiskArea, e.Surface)
			if ev := strings.TrimSpace(e.Evidence); ev != "" {
				msg += " — " + ev
			}
			props := map[string]any{
				"coverage_entry_id": e.ID,
				"surface":           e.Surface,
				"risk_area":         e.RiskArea,
				"outcome":           e.Outcome,
			}
			if e.Worker != "" {
				props["worker"] = e.Worker
			}
			results = append(results, sarifResult{
				RuleID:    ruleID,
				RuleIndex: ruleIdx,
				Kind:      kind,
				Level:     level,
				Message:   sarifMessage{Text: msg},
				Locations: []sarifLocation{{
					LogicalLocations: []sarifLogicalLocation{{
						Name:               e.Surface,
						FullyQualifiedName: e.Surface + "::" + e.RiskArea,
						Kind:               "surface",
					}},
				}},
				PartialFingerprints: map[string]string{
					"primaryLocationLineHash": sha256Hex(ruleID, strings.ToLower(e.Surface), strings.ToLower(e.RiskArea)),
					"sentryVulnClassHash":     sha256Hex("coverage", strings.ToLower(e.RiskArea)),
				},
				Properties: props,
			})
		}
	}

	run := sarifRun{
		Tool: sarifTool{
			Driver: sarifDriver{
				Name:    toolName,
				Version: toolVersion,
				Rules:   rules,
			},
		},
		Results: results,
	}
	if base := strings.TrimSpace(opts.BaseURI); base != "" {
		run.OriginalURIBaseID = map[string]sarifArtifactLoc{
			"TARGETROOT": {URI: base},
		}
	}

	log := sarifLog{
		Schema:  sarifSchemaURL,
		Version: "2.1.0",
		Runs:    []sarifRun{run},
	}
	return json.MarshalIndent(log, "", "  ")
}
