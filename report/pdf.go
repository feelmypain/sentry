package report

import (
	"bytes"
	"fmt"
	"strings"
	"time"

	"github.com/feelmypain/sentry/db"
)

const (
	pdfPageWidth   = 612.0
	pdfPageHeight  = 792.0
	pdfMarginLeft  = 48.0
	pdfMarginRight = 48.0
	pdfMarginTop   = 54.0
	pdfMarginBot   = 54.0
)

type pdfDoc struct {
	pages  []*bytes.Buffer
	cur    *bytes.Buffer
	y      float64
	title  string
}

func newPDFDoc(title string) *pdfDoc {
	d := &pdfDoc{title: title}
	d.newPage()
	return d
}

func (d *pdfDoc) newPage() {
	buf := &bytes.Buffer{}
	d.pages = append(d.pages, buf)
	d.cur = buf
	d.y = pdfPageHeight - pdfMarginTop
}

func (d *pdfDoc) ensureSpace(needed float64) {
	if d.y-needed < pdfMarginBot {
		d.newPage()
	}
}

// pdfCleanASCII converts UTF-8 text into printable WinAnsi/ASCII characters safe
// for standard built-in Type1 PDF fonts.
func pdfCleanASCII(s string) string {
	replacer := strings.NewReplacer(
		"\r\n", "\n",
		"\r", "\n",
		"\t", "    ",
		"\u2014", "--",
		"\u2013", "-",
		"\u2018", "'",
		"\u2019", "'",
		"\u201c", "\"",
		"\u201d", "\"",
		"\u2026", "...",
		"\u2022", "*",
		"\u00a0", " ",
	)
	s = replacer.Replace(s)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\n' {
			b.WriteByte('\n')
		} else if r >= 0x20 && r <= 0x7e {
			b.WriteByte(byte(r))
		} else if r >= 0xa0 && r <= 0xff {
			b.WriteByte(byte(r))
		} else {
			b.WriteByte('?')
		}
	}
	return b.String()
}

// pdfEscape escapes a string literal for PDF (...) syntax.
func pdfEscape(s string) string {
	s = pdfCleanASCII(s)
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\':
			b.WriteString(`\\`)
		case '(':
			b.WriteString(`\(`)
		case ')':
			b.WriteString(`\)`)
		case '\n':
			b.WriteByte(' ')
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// pdfWrap splits text into wrapped lines capped at maxChars per line while
// respecting explicit newlines.
func pdfWrap(text string, maxChars int) []string {
	if maxChars < 10 {
		maxChars = 10
	}
	clean := pdfCleanASCII(text)
	paras := strings.Split(clean, "\n")
	var out []string
	for _, para := range paras {
		if strings.TrimSpace(para) == "" {
			out = append(out, "")
			continue
		}
		words := strings.Fields(para)
		line := ""
		for _, w := range words {
			for len(w) > maxChars {
				if line != "" {
					out = append(out, line)
					line = ""
				}
				out = append(out, w[:maxChars])
				w = w[maxChars:]
			}
			if line == "" {
				line = w
			} else if len(line)+1+len(w) <= maxChars {
				line += " " + w
			} else {
				out = append(out, line)
				line = w
			}
		}
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func (d *pdfDoc) fillRect(x, y, w, h, r, g, b float64) {
	fmt.Fprintf(d.cur, "q %.3f %.3f %.3f rg %.2f %.2f %.2f %.2f re f Q\n", r, g, b, x, y, w, h)
}

func (d *pdfDoc) strokeLine(x1, y1, x2, y2, width, r, g, b float64) {
	fmt.Fprintf(d.cur, "q %.2f w %.3f %.3f %.3f RG %.2f %.2f m %.2f %.2f l S Q\n", width, r, g, b, x1, y1, x2, y2)
}

func (d *pdfDoc) drawText(font string, size, x, y float64, r, g, b float64, text string) {
	fmt.Fprintf(d.cur, "BT /%s %.1f Tf %.3f %.3f %.3f rg 1 0 0 1 %.2f %.2f Tm (%s) Tj ET\n",
		font, size, r, g, b, x, y, pdfEscape(text))
}

func (d *pdfDoc) writeParagraph(font string, size, leading float64, maxChars int, x float64, r, g, b float64, text string) {
	lines := pdfWrap(text, maxChars)
	for _, ln := range lines {
		d.ensureSpace(leading)
		if ln != "" {
			d.drawText(font, size, x, d.y, r, g, b, ln)
		}
		d.y -= leading
	}
}

func (d *pdfDoc) writeCodeBlock(text string, maxChars int) {
	lines := pdfWrap(text, maxChars)
	const (
		fontSize = 8.5
		leading  = 11.5
		padX     = 8.0
		padY     = 6.0
	)
	contentW := pdfPageWidth - pdfMarginLeft - pdfMarginRight
	idx := 0
	for idx < len(lines) {
		avail := d.y - pdfMarginBot - 2*padY
		maxLines := int(avail / leading)
		if maxLines < 2 {
			d.newPage()
			avail = d.y - pdfMarginBot - 2*padY
			maxLines = int(avail / leading)
		}
		end := idx + maxLines
		if end > len(lines) {
			end = len(lines)
		}
		chunk := lines[idx:end]
		boxH := float64(len(chunk))*leading + 2*padY
		d.fillRect(pdfMarginLeft, d.y-boxH, contentW, boxH, 0.95, 0.96, 0.97)
		d.y -= padY + fontSize
		for _, ln := range chunk {
			if ln != "" {
				d.drawText("F3", fontSize, pdfMarginLeft+padX, d.y, 0.15, 0.18, 0.22, ln)
			}
			d.y -= leading
		}
		d.y -= padY - (leading - fontSize) + 4
		idx = end
	}
}

func severityColorRGB(sev string) (float64, float64, float64) {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "critical":
		return 0.78, 0.11, 0.16
	case "high":
		return 0.85, 0.33, 0.08
	case "medium":
		return 0.78, 0.56, 0.05
	case "low":
		return 0.16, 0.45, 0.72
	default:
		return 0.42, 0.46, 0.52
	}
}

func (d *pdfDoc) finish() ([]byte, error) {
	totalPages := len(d.pages)
	for i, p := range d.pages {
		footer := fmt.Sprintf("%s  |  Page %d of %d", nz(d.title, "Vulnerability Report"), i+1, totalPages)
		fmt.Fprintf(p, "q 0.5 w 0.85 0.87 0.90 RG %.2f %.2f m %.2f %.2f l S Q\n",
			pdfMarginLeft, pdfMarginBot-14, pdfPageWidth-pdfMarginRight, pdfMarginBot-14)
		fmt.Fprintf(p, "BT /F1 8.5 Tf 0.45 0.49 0.55 rg 1 0 0 1 %.2f %.2f Tm (%s) Tj ET\n",
			pdfMarginLeft, pdfMarginBot-26, pdfEscape(footer))
	}

	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")

	// Fixed objects: 1=Catalog, 2=Pages, 3=Helvetica, 4=Helvetica-Bold, 5=Courier
	// Per page i (0..totalPages-1): pageObj = 6 + 2*i, contentObj = 7 + 2*i
	numObjs := 5 + 2*totalPages
	offsets := make([]int, numObjs+1)

	writeObj := func(id int, body string) {
		offsets[id] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", id, body)
	}

	writeObj(1, "<< /Type /Catalog /Pages 2 0 R >>")

	var kids strings.Builder
	for i := 0; i < totalPages; i++ {
		if i > 0 {
			kids.WriteByte(' ')
		}
		fmt.Fprintf(&kids, "%d 0 R", 6+2*i)
	}
	writeObj(2, fmt.Sprintf("<< /Type /Pages /Kids [ %s ] /Count %d >>", kids.String(), totalPages))
	writeObj(3, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	writeObj(4, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>")
	writeObj(5, "<< /Type /Font /Subtype /Type1 /BaseFont /Courier /Encoding /WinAnsiEncoding >>")

	for i, p := range d.pages {
		pageObj := 6 + 2*i
		contentObj := 7 + 2*i
		writeObj(pageObj, fmt.Sprintf(
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.0f %.0f] /Resources << /Font << /F1 3 0 R /F2 4 0 R /F3 5 0 R >> >> /Contents %d 0 R >>",
			pdfPageWidth, pdfPageHeight, contentObj,
		))
		stream := p.Bytes()
		offsets[contentObj] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n<< /Length %d >>\nstream\n", contentObj, len(stream))
		out.Write(stream)
		out.WriteString("\nendstream\nendobj\n")
	}

	xrefOffset := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n", numObjs+1)
	out.WriteString("0000000000 65535 f \n")
	for id := 1; id <= numObjs; id++ {
		fmt.Fprintf(&out, "%010d 00000 n \n", offsets[id])
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", numObjs+1, xrefOffset)
	return out.Bytes(), nil
}

// FindingsPDF renders a batch of findings into a standalone pure-Go PDF 1.4
// document with header banner, severity count summary table, and multi-page
// per-finding cards.
func FindingsPDF(fs []*db.DBFinding, title string) ([]byte, error) {
	reportTitle := nz(title, "Vulnerability Findings Report")
	items := append([]*db.DBFinding(nil), fs...)
	sortFindingsForExport(items)

	doc := newPDFDoc(reportTitle)
	contentW := pdfPageWidth - pdfMarginLeft - pdfMarginRight

	// Header banner
	bannerH := 64.0
	bannerBottom := doc.y - bannerH
	doc.fillRect(pdfMarginLeft, bannerBottom, contentW, bannerH, 0.09, 0.14, 0.24)
	doc.drawText("F2", 16, pdfMarginLeft+14, bannerBottom+38, 1, 1, 1, reportTitle)
	meta := fmt.Sprintf("Generated: %s   |   Total Findings: %d", time.Now().UTC().Format("2006-01-02 15:04 UTC"), len(items))
	doc.drawText("F1", 9.5, pdfMarginLeft+14, bannerBottom+16, 0.80, 0.85, 0.92, meta)
	doc.y = bannerBottom - 20

	// Severity summary table
	counts := map[string]int{}
	for _, f := range items {
		sev := strings.ToLower(strings.TrimSpace(nz(f.Severity, "info")))
		counts[sev]++
	}
	doc.drawText("F2", 12, pdfMarginLeft, doc.y, 0.10, 0.13, 0.18, "Severity Summary")
	doc.y -= 16

	sevs := []struct{ key, label string }{
		{"critical", "Critical"},
		{"high", "High"},
		{"medium", "Medium"},
		{"low", "Low"},
		{"info", "Info"},
	}
	colW := contentW / float64(len(sevs))
	boxH := 40.0
	boxY := doc.y - boxH
	for idx, s := range sevs {
		x := pdfMarginLeft + float64(idx)*colW
		doc.fillRect(x+2, boxY, colW-4, boxH, 0.96, 0.97, 0.98)
		r, g, b := severityColorRGB(s.key)
		doc.fillRect(x+2, boxY+boxH-4, colW-4, 4, r, g, b)
		doc.drawText("F2", 9, x+10, boxY+22, r, g, b, strings.ToUpper(s.label))
		doc.drawText("F2", 13, x+10, boxY+7, 0.10, 0.13, 0.18, fmt.Sprintf("%d", counts[s.key]))
	}
	doc.y = boxY - 22

	if len(items) == 0 {
		doc.writeParagraph("F1", 10.5, 15, 86, pdfMarginLeft, 0.35, 0.39, 0.45, "No findings recorded for this report.")
		return doc.finish()
	}

	doc.drawText("F2", 12, pdfMarginLeft, doc.y, 0.10, 0.13, 0.18, "Finding Details")
	doc.y -= 18

	for i, f := range items {
		if f == nil {
			continue
		}
		doc.ensureSpace(95)

		sev := strings.ToUpper(nz(f.Severity, "info"))
		r, g, b := severityColorRGB(f.Severity)

		// Card header strip
		headerH := 24.0
		doc.fillRect(pdfMarginLeft, doc.y-headerH+4, contentW, headerH, 0.94, 0.95, 0.97)
		doc.fillRect(pdfMarginLeft, doc.y-headerH+4, 4, headerH, r, g, b)
		cardTitle := fmt.Sprintf("%d. [%s] %s", i+1, sev, findingTitle(f))
		if len(cardTitle) > 84 {
			cardTitle = cardTitle[:81] + "..."
		}
		doc.drawText("F2", 10.5, pdfMarginLeft+12, doc.y-12, 0.08, 0.11, 0.16, cardTitle)
		doc.y -= headerH + 6

		// Metadata line
		var metaParts []string
		if f.VulnClass != "" {
			metaParts = append(metaParts, "Class: "+f.VulnClass)
		}
		metaParts = append(metaParts, "Status: "+nz(f.Status, "pending"))
		if f.CVSSScore > 0 || strings.TrimSpace(f.CVSSVector) != "" {
			if vec := strings.TrimSpace(f.CVSSVector); vec != "" {
				metaParts = append(metaParts, fmt.Sprintf("CVSS: %.1f (%s)", f.CVSSScore, vec))
			} else {
				metaParts = append(metaParts, fmt.Sprintf("CVSS: %.1f", f.CVSSScore))
			}
		}
		if cwe := strings.TrimSpace(f.CWE); cwe != "" {
			metaParts = append(metaParts, "CWE: "+cwe)
		}
		if cve := strings.TrimSpace(f.CVE); cve != "" {
			metaParts = append(metaParts, "CVE: "+cve)
		}
		if conf := strings.TrimSpace(f.Confidence); conf != "" {
			metaParts = append(metaParts, "Confidence: "+conf)
		}
		doc.writeParagraph("F1", 8.8, 12.5, 96, pdfMarginLeft+4, 0.32, 0.36, 0.42, strings.Join(metaParts, "  |  "))
		doc.y -= 2

		if sum := strings.TrimSpace(f.Summary); sum != "" {
			doc.ensureSpace(24)
			doc.drawText("F2", 9.5, pdfMarginLeft+4, doc.y, 0.12, 0.15, 0.20, "Summary")
			doc.y -= 13
			doc.writeParagraph("F1", 9.5, 13.5, 90, pdfMarginLeft+4, 0.16, 0.19, 0.24, sum)
			doc.y -= 4
		}

		if ev := strings.TrimSpace(f.Evidence); ev != "" {
			excerpt := ev
			if len(excerpt) > 1200 {
				excerpt = excerpt[:1200] + "\n... [evidence truncated]"
			}
			doc.ensureSpace(32)
			doc.drawText("F2", 9.5, pdfMarginLeft+4, doc.y, 0.12, 0.15, 0.20, "Evidence Excerpt")
			doc.y -= 13
			doc.writeCodeBlock(excerpt, 84)
			doc.y -= 4
		}

		if rem := strings.TrimSpace(f.Remediation); rem != "" {
			doc.ensureSpace(24)
			doc.drawText("F2", 9.5, pdfMarginLeft+4, doc.y, 0.12, 0.15, 0.20, "Remediation")
			doc.y -= 13
			doc.writeParagraph("F1", 9.5, 13.5, 90, pdfMarginLeft+4, 0.16, 0.19, 0.24, rem)
			doc.y -= 4
		}

		doc.strokeLine(pdfMarginLeft, doc.y, pdfPageWidth-pdfMarginRight, doc.y, 0.5, 0.86, 0.88, 0.91)
		doc.y -= 14
	}

	return doc.finish()
}
