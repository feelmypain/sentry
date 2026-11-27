package agent

import (
	"bufio"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/feelmypain/sentry/db"
)

// Deterministic ingestion of scanner output files (nmap -oX, nuclei -jsonl,
// httpx -json, ffuf -of json). Only typed fields are extracted and validated;
// free-text target-controlled fields (banners, products, page titles, template
// names, extracted values) are stored solely inside a Go-quoted fact detail and
// never appear in summaries, notable highlights, or asset values.

// scanNotableMax caps notable sample highlights returned per category.
const scanNotableMax = 20

// scanMaxItems caps total assets and facts produced from a single scan file.
const scanMaxItems = 50000

// scanMaxLineBytes caps one JSONL line read during scanner ingestion.
const scanMaxLineBytes = 64 << 10

var (
	scanTokenRe = regexp.MustCompile(`^[A-Za-z0-9_.>-]{1,128}$`)
	scanHostRe  = regexp.MustCompile(`^[a-z0-9_.-]{1,253}$`)
)

// scanIngest accumulates parsed scanner records into counters, asset inputs,
// observed exploration facts, and capped sample highlights.
type scanIngest struct {
	Events, Ports, Skipped, Oversized, OverCap int
	Truncated                                  bool
	hosts, urls                                map[string]bool
	Assets                                     []assetInputItem
	Facts                                      []factItem
	Notable                                    map[string][]string
}

func newScanIngest() *scanIngest {
	return &scanIngest{
		hosts:   map[string]bool{},
		urls:    map[string]bool{},
		Notable: map[string][]string{},
	}
}

func (s *scanIngest) note(kind, item string) {
	if len(s.Notable[kind]) < scanNotableMax {
		s.Notable[kind] = append(s.Notable[kind], item)
	}
}

func (s *scanIngest) full() bool {
	if len(s.Assets)+len(s.Facts) < scanMaxItems {
		return false
	}
	s.OverCap++
	s.Truncated = true
	return true
}

func (s *scanIngest) fact(summary string, detail any) {
	b, _ := json.Marshal(detail)
	s.Facts = append(s.Facts, factItem{
		Summary:    summary,
		Detail:     strconv.Quote(string(b)),
		Confidence: "observed",
		Source:     factSourceToolOutput,
	})
}

func scanToken(s string) string {
	if scanTokenRe.MatchString(s) {
		return s
	}
	return ""
}

// scanHost returns h normalized as a lower-case IP or hostname, or "" if invalid.
func scanHost(h string) string {
	h = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
	if ip := net.ParseIP(h); ip != nil {
		return ip.String()
	}
	if scanHostRe.MatchString(h) {
		return h
	}
	return ""
}

// scanURL validates raw as an http(s) URL with a valid host and re-serializes
// it with any userinfo (user:pass@) stripped.
func scanURL(raw string) (string, string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", ""
	}
	h := scanHost(u.Hostname())
	if h == "" {
		return "", ""
	}
	u.User = nil
	return u.String(), h
}

// stripUserinfo removes authority userinfo (user:pass@) from a URL or bare
// host[:port] without rejecting malformed paths/escapes. Non-authority strings
// and '@' in paths or queries are preserved untouched.
func stripUserinfo(raw string) string {
	start := 0
	if i := strings.Index(raw, "//"); i == 0 || (i > 0 && raw[i-1] == ':' && !strings.ContainsAny(raw[:i-1], "/?#@")) {
		start = i + 2
	} else if strings.ContainsAny(raw, "/?#") {
		return raw
	}
	auth := raw[start:]
	if j := strings.IndexAny(auth, "/?#"); j >= 0 {
		auth = auth[:j]
	}
	if at := strings.LastIndex(auth, "@"); at >= 0 {
		return raw[:start] + raw[start+at+1:]
	}
	return raw
}

// stripURLUserinfo strips userinfo credentials from a URL string before storage.
func stripURLUserinfo(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if u, err := url.Parse(s); err == nil && u.User != nil {
		u.User = nil
		return u.String()
	}
	return stripUserinfo(s)
}

// scanHostOf extracts a valid host from a URL, host:port, or bare host.
func scanHostOf(s string) string {
	if _, h := scanURL(s); h != "" {
		return h
	}
	cleaned := stripUserinfo(strings.TrimSpace(s))
	if h, _, err := net.SplitHostPort(cleaned); err == nil {
		return scanHost(h)
	}
	return scanHost(cleaned)
}

// normalizeScanFormat canonicalizes a user-supplied format string. Empty or
// "auto" returns ("", nil) to request format auto-detection.
func normalizeScanFormat(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto":
		return "", nil
	case "nmap-xml", "nmap":
		return "nmap-xml", nil
	case "nuclei-jsonl", "nuclei":
		return "nuclei-jsonl", nil
	case "httpx-jsonl", "httpx":
		return "httpx-jsonl", nil
	case "ffuf-json", "ffuf":
		return "ffuf-json", nil
	default:
		return "", errors.New("format must be auto, nmap-xml, nuclei-jsonl, httpx-jsonl, or ffuf-json")
	}
}

// detectScanFormat identifies the scanner format from the leading bytes of a file.
func detectScanFormat(head []byte) (string, error) {
	trimmed := bytes.TrimPrefix(head, []byte{0xEF, 0xBB, 0xBF})
	trimmed = bytes.TrimSpace(trimmed)
	if len(trimmed) == 0 {
		return "", errors.New("empty scanner output")
	}
	if trimmed[0] == '<' {
		if bytes.Contains(trimmed, []byte("<nmaprun")) {
			return "nmap-xml", nil
		}
		return "", errors.New("unrecognized XML scanner format")
	}
	if trimmed[0] == '{' {
		// Inspect non-empty lines for JSONL (nuclei / httpx) or single-line ffuf JSON.
		for _, line := range bytes.Split(trimmed, []byte{'\n'}) {
			line = bytes.TrimSpace(line)
			if len(line) == 0 {
				continue
			}
			var obj map[string]json.RawMessage
			if json.Unmarshal(line, &obj) == nil {
				if format := classifyScanJSONObject(obj); format != "" {
					return format, nil
				}
			}
			break
		}
		// Pretty-printed / multi-line JSON object (e.g. ffuf -of json).
		if isFfufJSONHead(trimmed) {
			return "ffuf-json", nil
		}
	}
	return "", errors.New("unable to detect scanner output format")
}

func classifyScanJSONObject(obj map[string]json.RawMessage) string {
	if raw, ok := obj["results"]; ok {
		if t := bytes.TrimSpace(raw); len(t) > 0 && t[0] == '[' {
			return "ffuf-json"
		}
	}
	if _, ok := obj["template-id"]; ok {
		return "nuclei-jsonl"
	}
	if _, ok := obj["matched-at"]; ok {
		return "nuclei-jsonl"
	}
	if _, ok := obj["url"]; ok {
		return "httpx-jsonl"
	}
	return ""
}

func isFfufJSONHead(head []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(head))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return false
	}
	hasCommandline := false
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return hasCommandline
		}
		key, ok := keyTok.(string)
		if !ok {
			return false
		}
		if key == "results" {
			nextTok, err := dec.Token()
			return err == nil && nextTok == json.Delim('[')
		}
		if key == "commandline" {
			hasCommandline = true
		}
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return hasCommandline
		}
	}
	return false
}

// ---- nmap -oX ----

type nmapHost struct {
	Status struct {
		State string `xml:"state,attr"`
	} `xml:"status"`
	Addrs []struct {
		Addr string `xml:"addr,attr"`
		Type string `xml:"addrtype,attr"`
	} `xml:"address"`
	Names []struct {
		Name string `xml:"name,attr"`
		Type string `xml:"type,attr"`
	} `xml:"hostnames>hostname"`
	Ports []struct {
		Proto string `xml:"protocol,attr"`
		ID    string `xml:"portid,attr"`
		State struct {
			State string `xml:"state,attr"`
		} `xml:"state"`
		Svc struct {
			Name    string   `xml:"name,attr"`
			Product string   `xml:"product,attr"`
			Version string   `xml:"version,attr"`
			Tunnel  string   `xml:"tunnel,attr"`
			CPE     []string `xml:"cpe"`
		} `xml:"service"`
	} `xml:"ports>port"`
	OS []struct {
		Name     string `xml:"name,attr"`
		Accuracy string `xml:"accuracy,attr"`
	} `xml:"os>osmatch"`
}

// readNmapXML streams an nmap -oX document one <host> element at a time.
// Truncated files preserve complete hosts read before the cut and set Truncated.
func readNmapXML(r io.Reader, s *scanIngest) error {
	dec := xml.NewDecoder(r)
	root := false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			if !root {
				return errors.New("no nmaprun element")
			}
			return nil
		}
		if err == nil {
			se, ok := tok.(xml.StartElement)
			root = root || (ok && se.Name.Local == "nmaprun")
			if !ok || se.Name.Local != "host" {
				continue
			}
			var h nmapHost
			if err = dec.DecodeElement(&h, &se); err == nil {
				s.Events++
				s.addNmapHost(h)
				continue
			}
		}
		if s.Events == 0 {
			return err
		}
		s.Truncated = true
		return nil
	}
}

func nmapWebScheme(name, tunnel string) string {
	switch name {
	case "http", "http-alt", "http-proxy":
		if tunnel == "ssl" {
			return "https"
		}
		return "http"
	case "https", "https-alt":
		return "https"
	}
	return ""
}

func (s *scanIngest) addNmapHost(h nmapHost) {
	if h.Status.State != "up" || s.full() {
		return
	}
	ip := ""
	for _, a := range h.Addrs {
		if ip == "" && (a.Type == "ipv4" || a.Type == "ipv6") && net.ParseIP(a.Addr) != nil {
			ip = scanHost(a.Addr)
		}
	}
	if ip == "" {
		s.Skipped++
		return
	}
	s.hosts[ip] = true
	detail := map[string]any{"ip": ip, "hostnames": h.Names, "os": h.OS}
	var bound []string
	for _, n := range h.Names {
		// Only bind user-supplied target hostnames; third-party PTR names stay in fact detail.
		if hn := scanHost(n.Name); n.Type == "user" && hn != "" && net.ParseIP(hn) == nil {
			bound = append(bound, hn)
		}
	}
	var open []db.PortService
	var list []string
	var ports []map[string]any
	for _, p := range h.Ports {
		port, err := strconv.Atoi(p.ID)
		if err != nil || port <= 0 || port > 65535 || p.State.State != "open" ||
			(p.Proto != "tcp" && p.Proto != "udp" && p.Proto != "sctp") {
			continue
		}
		name := scanToken(p.Svc.Name)
		if name == "" {
			name = "unknown"
		}
		s.Ports++
		pp := fmt.Sprintf("%d/%s", port, p.Proto)
		list = append(list, pp)
		open = append(open, db.PortService{Port: port, Service: name})
		ports = append(ports, map[string]any{
			"port":    pp,
			"service": p.Svc.Name,
			"product": p.Svc.Product,
			"version": p.Svc.Version,
			"tunnel":  p.Svc.Tunnel,
			"cpe":     p.Svc.CPE,
		})
		s.note("ports", ip+" "+pp+" "+name)
		if scheme := nmapWebScheme(name, p.Svc.Tunnel); scheme != "" && p.Proto == "tcp" {
			u := scheme + "://" + net.JoinHostPort(ip, strconv.Itoa(port))
			s.urls[u] = true
			s.note("urls", u)
			s.Assets = append(s.Assets, assetInputItem{Type: "service", URL: u, IP: ip})
		} else {
			s.Assets = append(s.Assets, assetInputItem{Type: "service", IP: ip, Port: port, ServiceName: name})
		}
	}
	s.Assets = append(s.Assets, assetInputItem{Type: "ip", IP: ip, BoundDomains: bound, OpenPorts: open})
	s.note("hosts", fmt.Sprintf("%s (%d open ports)", ip, len(list)))
	shown := list
	if len(shown) > 50 {
		shown = shown[:50]
	}
	summary := fmt.Sprintf("nmap: host %s has %d open ports: %s", ip, len(list), strings.Join(shown, ", "))
	if len(list) > len(shown) {
		summary += fmt.Sprintf(" and %d more", len(list)-len(shown))
	}
	detail["ports"] = ports
	s.fact(summary, detail)
}

// readJSONLines iterates non-blank lines bounded by scanMaxLineBytes, returning
// the count of oversized lines dropped without disturbing neighboring lines.
func readJSONLines(r io.Reader, fn func(line []byte)) (int, error) {
	oversized := 0
	br := bufio.NewReaderSize(r, scanMaxLineBytes)
	for {
		line, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			for errors.Is(err, bufio.ErrBufferFull) {
				_, err = br.ReadSlice('\n')
			}
			oversized++
			line = nil
		}
		if len(bytes.TrimSpace(line)) > 0 {
			fn(line)
		}
		if errors.Is(err, io.EOF) {
			return oversized, nil
		}
		if err != nil {
			return oversized, err
		}
	}
}

// ---- nuclei -jsonl ----

type nucleiResult struct {
	TemplateID string `json:"template-id"`
	Info       struct {
		Name     string `json:"name"`
		Severity string `json:"severity"`
	} `json:"info"`
	Host        string   `json:"host"`
	MatchedAt   string   `json:"matched-at"`
	MatcherName string   `json:"matcher-name"`
	Extracted   []string `json:"extracted-results"`
}

func (s *scanIngest) addNuclei(line []byte) {
	var r nucleiResult
	if s.full() {
		return
	}
	if json.Unmarshal(line, &r) != nil {
		s.Skipped++
		return
	}
	host := scanHostOf(r.Host)
	if host == "" {
		host = scanHostOf(r.MatchedAt)
	}
	tid := scanToken(r.TemplateID)
	if tid == "" || host == "" {
		s.Skipped++
		return
	}
	sev := strings.ToLower(r.Info.Severity)
	switch sev {
	case "info", "low", "medium", "high", "critical":
	default:
		sev = "unknown"
	}
	s.Events++
	s.hosts[host] = true
	if u, _ := scanURL(r.MatchedAt); u != "" {
		s.urls[u] = true
	}
	switch u, _ := scanURL(r.Host); {
	case u != "":
		s.Assets = append(s.Assets, assetInputItem{Type: "service", URL: u})
	case net.ParseIP(host) != nil:
		s.Assets = append(s.Assets, assetInputItem{Type: "ip", IP: host})
	default:
		s.Assets = append(s.Assets, assetInputItem{Type: "subdomain", Domain: host})
	}
	s.note("results", tid+" ("+sev+") on "+host)
	s.fact(
		fmt.Sprintf("nuclei: template %s (severity %s) matched on %s; unverified scanner result", tid, sev, host),
		map[string]any{
			"name":              r.Info.Name,
			"host":              stripUserinfo(r.Host),
			"matched_at":        stripUserinfo(r.MatchedAt),
			"matcher_name":      r.MatcherName,
			"extracted_results": r.Extracted,
		},
	)
}

// ---- httpx -json ----

type httpxResult struct {
	URL           string          `json:"url"`
	StatusCode    int             `json:"status_code"`
	Title         string          `json:"title"`
	Tech          []string        `json:"tech"`
	Webserver     string          `json:"webserver"`
	ContentLength int64           `json:"content_length"`
	Host          string          `json:"host"`
	IP            string          `json:"ip"`
	Port          json.RawMessage `json:"port"`
	TLS           json.RawMessage `json:"tls"`
}

func parseFlexiblePort(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var n int
	if json.Unmarshal(raw, &n) == nil && n > 0 && n <= 65535 {
		return n
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if v, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && v > 0 && v <= 65535 {
			return v
		}
	}
	return 0
}

func (s *scanIngest) addHttpx(line []byte) {
	var r httpxResult
	if s.full() {
		return
	}
	if json.Unmarshal(line, &r) != nil {
		s.Skipped++
		return
	}
	u, host := scanURL(r.URL)
	if u == "" {
		s.Skipped++
		return
	}
	s.Events++
	s.hosts[host] = true
	s.urls[u] = true
	item := assetInputItem{
		Type:         "service",
		URL:          u,
		PageTitle:    r.Title,
		Technologies: r.Tech,
	}
	for _, c := range []string{r.IP, r.Host} {
		if ip := net.ParseIP(strings.TrimSpace(c)); ip != nil {
			item.IP = ip.String()
			break
		}
	}
	if r.StatusCode > 0 {
		item.StatusCode = &r.StatusCode
	}
	if r.ContentLength > 0 {
		item.ContentLength = &r.ContentLength
	}
	port := parseFlexiblePort(r.Port)
	if port > 0 {
		item.Port = port
		s.Ports++
	}
	s.Assets = append(s.Assets, item)
	s.note("urls", fmt.Sprintf("%s %d", u, r.StatusCode))
	detail := map[string]any{
		"title":          r.Title,
		"tech":           r.Tech,
		"webserver":      r.Webserver,
		"content_length": r.ContentLength,
		"host":           stripUserinfo(r.Host),
		"ip":             r.IP,
		"tls":            r.TLS,
	}
	if port > 0 {
		detail["port"] = port
	}
	s.fact(fmt.Sprintf("httpx: %s responded with status %d", u, r.StatusCode), detail)
}

// ---- ffuf -of json ----

type ffufResult struct {
	Input    json.RawMessage `json:"input"`
	Status   int             `json:"status"`
	Length   int64           `json:"length"`
	Words    int             `json:"words"`
	Lines    int             `json:"lines"`
	URL      string          `json:"url"`
	Redirect string          `json:"redirectlocation"`
}

// readFfufJSON streams the top-level ffuf JSON object and decodes results[]
// element by element. Truncated files preserve earlier entries and set Truncated.
func readFfufJSON(r io.Reader, s *scanIngest) error {
	dec := json.NewDecoder(r)
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return errors.New("not a JSON object")
	}
	err := func() error {
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			if key != "results" {
				var skip json.RawMessage
				if err := dec.Decode(&skip); err != nil {
					return err
				}
				continue
			}
			if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
				return errors.New("results is not an array")
			}
			for dec.More() {
				var raw json.RawMessage
				if err := dec.Decode(&raw); err != nil {
					return err
				}
				s.addFfuf(raw)
			}
			if _, err := dec.Token(); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		return err
	}()
	if err != nil {
		s.Truncated = true
	}
	return nil
}

func (s *scanIngest) addFfuf(raw json.RawMessage) {
	var r ffufResult
	if s.full() {
		return
	}
	if json.Unmarshal(raw, &r) != nil {
		s.Skipped++
		return
	}
	u, host := scanURL(r.URL)
	if u == "" {
		s.Skipped++
		return
	}
	s.Events++
	s.hosts[host] = true
	s.urls[u] = true
	item := assetInputItem{Type: "service", URL: u}
	if r.Status > 0 {
		item.StatusCode = &r.Status
	}
	if r.Length > 0 {
		item.ContentLength = &r.Length
	}
	s.Assets = append(s.Assets, item)
	s.note("urls", fmt.Sprintf("%s %d", u, r.Status))
	s.fact(
		fmt.Sprintf("ffuf: %s returned status %d, %d bytes, %d words, %d lines", u, r.Status, r.Length, r.Words, r.Lines),
		map[string]any{
			"input":            r.Input,
			"redirectlocation": stripUserinfo(r.Redirect),
		},
	)
}
