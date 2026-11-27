package report

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// CVSS31Metrics holds the 8 base metric values of a CVSS v3.1 vector.
// Inputs are normalized case-insensitively to uppercase.
type CVSS31Metrics struct {
	AV string `json:"av"`
	AC string `json:"ac"`
	PR string `json:"pr"`
	UI string `json:"ui"`
	S  string `json:"s"`
	C  string `json:"c"`
	I  string `json:"i"`
	A  string `json:"a"`
}

// CVSS31Result is the computed CVSS v3.1 base score, canonical vector string,
// and qualitative severity band (info|low|medium|high|critical).
type CVSS31Result struct {
	Score    float64 `json:"score"`
	Vector   string  `json:"vector"`
	Severity string  `json:"severity"`
}

// cvssRoundup implements the official FIRST.org CVSS v3.1 Appendix A Roundup function.
func cvssRoundup(input float64) float64 {
	intInput := int(math.Round(input * 100000))
	if intInput%10000 == 0 {
		return float64(intInput) / 100000.0
	}
	return float64((intInput/10000)+1) / 10.0
}

// CVSSSeverityBand maps a CVSS v3.1 numeric score to Sentry's qualitative severity band.
func CVSSSeverityBand(score float64) string {
	switch {
	case score >= 9.0:
		return "critical"
	case score >= 7.0:
		return "high"
	case score >= 4.0:
		return "medium"
	case score >= 0.1:
		return "low"
	default:
		return "info"
	}
}

// CalculateCVSS31 computes the exact FIRST.org CVSS v3.1 Base Score, canonical
// vector string, and qualitative severity band for m.
func CalculateCVSS31(m CVSS31Metrics) (CVSS31Result, error) {
	av := strings.ToUpper(strings.TrimSpace(m.AV))
	ac := strings.ToUpper(strings.TrimSpace(m.AC))
	pr := strings.ToUpper(strings.TrimSpace(m.PR))
	ui := strings.ToUpper(strings.TrimSpace(m.UI))
	s := strings.ToUpper(strings.TrimSpace(m.S))
	c := strings.ToUpper(strings.TrimSpace(m.C))
	i := strings.ToUpper(strings.TrimSpace(m.I))
	a := strings.ToUpper(strings.TrimSpace(m.A))

	var avW float64
	switch av {
	case "N":
		avW = 0.85
	case "A":
		avW = 0.62
	case "L":
		avW = 0.55
	case "P":
		avW = 0.20
	default:
		return CVSS31Result{}, fmt.Errorf("invalid CVSS 3.1 AV %q (expected N, A, L, or P)", m.AV)
	}

	var acW float64
	switch ac {
	case "L":
		acW = 0.77
	case "H":
		acW = 0.44
	default:
		return CVSS31Result{}, fmt.Errorf("invalid CVSS 3.1 AC %q (expected L or H)", m.AC)
	}

	if s != "U" && s != "C" {
		return CVSS31Result{}, fmt.Errorf("invalid CVSS 3.1 S %q (expected U or C)", m.S)
	}

	var prW float64
	switch pr {
	case "N":
		prW = 0.85
	case "L":
		if s == "C" {
			prW = 0.68
		} else {
			prW = 0.62
		}
	case "H":
		if s == "C" {
			prW = 0.50
		} else {
			prW = 0.27
		}
	default:
		return CVSS31Result{}, fmt.Errorf("invalid CVSS 3.1 PR %q (expected N, L, or H)", m.PR)
	}

	var uiW float64
	switch ui {
	case "N":
		uiW = 0.85
	case "R":
		uiW = 0.62
	default:
		return CVSS31Result{}, fmt.Errorf("invalid CVSS 3.1 UI %q (expected N or R)", m.UI)
	}

	ciaWeight := func(name, val, raw string) (float64, error) {
		switch val {
		case "N":
			return 0.0, nil
		case "L":
			return 0.22, nil
		case "H":
			return 0.56, nil
		default:
			return 0, fmt.Errorf("invalid CVSS 3.1 %s %q (expected N, L, or H)", name, raw)
		}
	}
	cW, err := ciaWeight("C", c, m.C)
	if err != nil {
		return CVSS31Result{}, err
	}
	iW, err := ciaWeight("I", i, m.I)
	if err != nil {
		return CVSS31Result{}, err
	}
	aW, err := ciaWeight("A", a, m.A)
	if err != nil {
		return CVSS31Result{}, err
	}

	iss := 1.0 - ((1.0 - cW) * (1.0 - iW) * (1.0 - aW))
	var impact float64
	if s == "U" {
		impact = 6.42 * iss
	} else {
		impact = 7.52*(iss-0.029) - 3.25*math.Pow(iss-0.02, 15)
	}
	exploitability := 8.22 * avW * acW * prW * uiW

	var score float64
	if impact <= 0 {
		score = 0.0
	} else if s == "U" {
		score = cvssRoundup(math.Min(impact+exploitability, 10.0))
	} else {
		score = cvssRoundup(math.Min(1.08*(impact+exploitability), 10.0))
	}

	vector := fmt.Sprintf("CVSS:3.1/AV:%s/AC:%s/PR:%s/UI:%s/S:%s/C:%s/I:%s/A:%s", av, ac, pr, ui, s, c, i, a)
	return CVSS31Result{
		Score:    score,
		Vector:   vector,
		Severity: CVSSSeverityBand(score),
	}, nil
}

// ParseCVSS31Vector parses a canonical CVSS:3.1/... base vector string into
// validated, uppercase CVSS31Metrics.
func ParseCVSS31Vector(vec string) (CVSS31Metrics, error) {
	raw := strings.TrimSpace(vec)
	if raw == "" {
		return CVSS31Metrics{}, fmt.Errorf("empty CVSS 3.1 vector")
	}
	parts := strings.Split(raw, "/")
	if len(parts) < 9 || !strings.EqualFold(parts[0], "CVSS:3.1") {
		return CVSS31Metrics{}, fmt.Errorf("invalid CVSS 3.1 vector %q (expected CVSS:3.1/AV:.../AC:.../PR:.../UI:.../S:.../C:.../I:.../A:...)", vec)
	}
	seen := make(map[string]bool, 8)
	var m CVSS31Metrics
	for _, seg := range parts[1:] {
		k, v, ok := strings.Cut(seg, ":")
		if !ok {
			return CVSS31Metrics{}, fmt.Errorf("malformed CVSS 3.1 metric %q", seg)
		}
		key := strings.ToUpper(strings.TrimSpace(k))
		val := strings.ToUpper(strings.TrimSpace(v))
		if seen[key] {
			return CVSS31Metrics{}, fmt.Errorf("duplicate CVSS 3.1 metric %q", key)
		}
		seen[key] = true
		switch key {
		case "AV":
			m.AV = val
		case "AC":
			m.AC = val
		case "PR":
			m.PR = val
		case "UI":
			m.UI = val
		case "S":
			m.S = val
		case "C":
			m.C = val
		case "I":
			m.I = val
		case "A":
			m.A = val
		default:
			return CVSS31Metrics{}, fmt.Errorf("unknown CVSS 3.1 base metric %q", key)
		}
	}
	if len(seen) != 8 {
		return CVSS31Metrics{}, fmt.Errorf("incomplete CVSS 3.1 base vector %q", vec)
	}
	if _, err := CalculateCVSS31(m); err != nil {
		return CVSS31Metrics{}, err
	}
	return m, nil
}

var (
	cwePattern = regexp.MustCompile(`(?i)^(?:CWE-)?0*([1-9]\d*)$`)
	cvePattern = regexp.MustCompile(`(?i)^CVE-(\d{4})-(\d{4,})$`)
)

// NormalizeCWE validates and canonicalizes a CWE identifier (e.g. "79", "CWE-79",
// "cwe-079" -> "CWE-79"). An empty string returns ("", nil).
func NormalizeCWE(s string) (string, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return "", nil
	}
	match := cwePattern.FindStringSubmatch(trimmed)
	if match == nil {
		return "", fmt.Errorf("invalid CWE %q (expected CWE-<number> or numeric ID)", s)
	}
	n, err := strconv.Atoi(match[1])
	if err != nil || n <= 0 {
		return "", fmt.Errorf("invalid CWE %q", s)
	}
	return fmt.Sprintf("CWE-%d", n), nil
}

// NormalizeCVE validates and canonicalizes a CVE identifier (CVE-YYYY-NNNN+).
// An empty string returns ("", nil).
func NormalizeCVE(s string) (string, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return "", nil
	}
	match := cvePattern.FindStringSubmatch(trimmed)
	if match == nil {
		return "", fmt.Errorf("invalid CVE %q (expected CVE-YYYY-NNNN+)", s)
	}
	return fmt.Sprintf("CVE-%s-%s", match[1], match[2]), nil
}

var cweStrideMap = map[string][]string{
	// Spoofing: authentication, session, JWT, credential weaknesses
	"CWE-287": {"spoofing"},
	"CWE-288": {"spoofing", "elevation-of-privilege"},
	"CWE-290": {"spoofing"},
	"CWE-294": {"spoofing"},
	"CWE-295": {"spoofing", "information-disclosure"},
	"CWE-306": {"spoofing", "elevation-of-privilege"},
	"CWE-307": {"spoofing"},
	"CWE-345": {"spoofing", "tampering"},
	"CWE-347": {"spoofing", "tampering"},
	"CWE-384": {"spoofing"},
	"CWE-521": {"spoofing"},
	"CWE-522": {"spoofing", "information-disclosure"},
	"CWE-613": {"spoofing"},
	"CWE-640": {"spoofing"},
	"CWE-798": {"spoofing", "information-disclosure"},

	// Tampering: injection, XSS, CSRF, mass assignment, deserialization, traversal, upload
	"CWE-20":   {"tampering"},
	"CWE-22":   {"tampering", "information-disclosure"},
	"CWE-74":   {"tampering"},
	"CWE-77":   {"tampering", "elevation-of-privilege"},
	"CWE-78":   {"tampering", "elevation-of-privilege"},
	"CWE-79":   {"tampering", "spoofing"},
	"CWE-89":   {"tampering", "information-disclosure"},
	"CWE-90":   {"tampering", "information-disclosure"},
	"CWE-91":   {"tampering"},
	"CWE-94":   {"tampering", "elevation-of-privilege"},
	"CWE-95":   {"tampering", "elevation-of-privilege"},
	"CWE-98":   {"tampering", "elevation-of-privilege"},
	"CWE-113":  {"tampering"},
	"CWE-352":  {"tampering"},
	"CWE-434":  {"tampering", "elevation-of-privilege"},
	"CWE-502":  {"tampering", "elevation-of-privilege"},
	"CWE-601":  {"tampering", "spoofing"},
	"CWE-643":  {"tampering", "information-disclosure"},
	"CWE-915":  {"tampering", "elevation-of-privilege"},
	"CWE-917":  {"tampering", "elevation-of-privilege"},
	"CWE-943":  {"tampering", "information-disclosure"},
	"CWE-1321": {"tampering", "elevation-of-privilege"},
	"CWE-1336": {"tampering", "elevation-of-privilege"},

	// Repudiation: logging, audit trail, log injection
	"CWE-117": {"repudiation", "tampering"},
	"CWE-223": {"repudiation"},
	"CWE-532": {"repudiation", "information-disclosure"},
	"CWE-778": {"repudiation"},

	// Information disclosure: IDOR, sensitive data exposure, SSRF, XXE
	"CWE-200": {"information-disclosure"},
	"CWE-209": {"information-disclosure"},
	"CWE-215": {"information-disclosure"},
	"CWE-284": {"information-disclosure", "elevation-of-privilege"},
	"CWE-311": {"information-disclosure"},
	"CWE-312": {"information-disclosure"},
	"CWE-319": {"information-disclosure"},
	"CWE-327": {"information-disclosure"},
	"CWE-359": {"information-disclosure"},
	"CWE-497": {"information-disclosure"},
	"CWE-538": {"information-disclosure"},
	"CWE-548": {"information-disclosure"},
	"CWE-611": {"information-disclosure", "denial-of-service"},
	"CWE-639": {"information-disclosure", "elevation-of-privilege"},
	"CWE-918": {"information-disclosure", "tampering"},

	// Denial of service: ReDoS, resource exhaustion, algorithmic complexity
	"CWE-400":  {"denial-of-service"},
	"CWE-404":  {"denial-of-service"},
	"CWE-407":  {"denial-of-service"},
	"CWE-409":  {"denial-of-service"},
	"CWE-674":  {"denial-of-service"},
	"CWE-770":  {"denial-of-service"},
	"CWE-776":  {"denial-of-service"},
	"CWE-835":  {"denial-of-service"},
	"CWE-1333": {"denial-of-service"},

	// Elevation of privilege: BFLA, missing/broken authz, privilege management
	"CWE-250": {"elevation-of-privilege"},
	"CWE-266": {"elevation-of-privilege"},
	"CWE-269": {"elevation-of-privilege"},
	"CWE-285": {"elevation-of-privilege"},
	"CWE-732": {"elevation-of-privilege"},
	"CWE-862": {"elevation-of-privilege"},
	"CWE-863": {"elevation-of-privilege"},
}

// CWEToSTRIDE maps common CWE identifiers to STRIDE threat categories.
// Returns a fresh slice (empty when unmapped or invalid).
func CWEToSTRIDE(cwe string) []string {
	norm, err := NormalizeCWE(cwe)
	if err != nil || norm == "" {
		return nil
	}
	cats := cweStrideMap[norm]
	if len(cats) == 0 {
		return nil
	}
	out := make([]string, len(cats))
	copy(out, cats)
	return out
}
