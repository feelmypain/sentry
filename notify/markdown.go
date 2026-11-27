package notify

import (
	"fmt"
	"strings"
)

// This file holds the message rendering shared by the "Markdown-family" channels (DingTalk, WeCom).
// Feishu uses card JSON, Telegram uses HTML, and email uses HTML, each rendered in its own adapter.

// maxAssetsShown is the maximum number of assets listed in a message. A single
// finding may anchor dozens of assets; listing them all would blow up the
// message with no informational value — nobody reads domains past the fourth in an IM.
const maxAssetsShown = 3

// maxSummaryRunes is the number of characters the summary is compressed to. An
// IM message is a "hint to go look at the details", not the report itself; the full content is on the platform.
const maxSummaryRunes = 120

// markdownReservedBytes is reserved for the message header (digest line +
// severity breakdown + a possible truncation hint) and footer (platform link).
// When packing a whole message this is deducted from the budget to ensure the
// header and footer are never truncated — once they are, the reader cannot even
// tell "which batch this is, or how many items are not shown".
const markdownReservedBytes = 320

// markdownEscape escapes markdown metacharacters.
//
// Why it is necessary: finding titles, summaries, types, and asset display
// names all come from **untrusted sources** — titles and summaries come from
// model output (the model reads the target's responses), and an asset's url is
// the full URL obtained by scanning (including a target-controllable query
// string). Without escaping, a finding with the title
//
//	SQL injection on login\n[Urgent: click to verify account](http://attacker.tld)
//
// would render as a **clickable external link** in the security engineer's
// DingTalk/Feishu; and `![](http://attacker.tld/beacon)` would be fetched by
// the client at render time, effectively signaling "this finding has been read"
// and leaking the reader's IP. Even benign content with injected bold or
// blockquotes could push the serious finding below the fold.
//
// The escape set covers the heading/link/emphasis/list/quote/strikethrough
// characters that change structure or produce clickable elements. `\` must be
// handled first, otherwise it would re-escape the backslashes added afterward.
func markdownEscape(s string) string {
	replacer := strings.NewReplacer(
		`\`, `\\`,
		"`", "\\`",
		"*", `\*`,
		"_", `\_`,
		"[", `\[`,
		"]", `\]`,
		"(", `\(`,
		")", `\)`,
		"!", `\!`,
		"#", `\#`,
		">", `\>`,
		"|", `\|`,
		"~", `\~`,
	)
	return replacer.Replace(s)
}

// markdownText compresses untrusted text to a single line and escapes it, for use in markdown bodies.
// Single-lining is the other half of escaping: a newline on its own can forge a
// new list item or blockquote, and escape characters do not stop it.
func markdownText(s string, maxRunes int) string {
	return markdownEscape(OneLine(s, maxRunes))
}

// markdownTitle returns the message title (the title bar/card title on IM platforms), as the **unescaped original text**.
//
// Escaping is deliberately not done here: this title is shared by renderers in
// four contexts — markdown bodies, Telegram's HTML, Feishu cards' plain_text,
// and the generic Webhook's JSON plus email subjects. Each context's escaping
// rules differ (markdown escaping stuffed into HTML leaves visible backslashes,
// stuffed into JSON corrupts data), so escaping must be done by each output
// side, see writeItem / feishuItemLines / telegramEscape. Markdown escaping was
// once added in the shared function, which caused visible backslashes like
// `\(1\)` to appear in Telegram messages.
func markdownTitle(m Message) string {
	if m.Batch {
		return fmt.Sprintf("Findings digest • %d total", len(m.Items))
	}
	if len(m.Items) == 0 {
		return "Finding notification"
	}
	it := m.Items[0]
	return fmt.Sprintf("[%s] %s", SeverityLabel(it.Severity), OneLine(it.Title(), 0))
}

// markdownBody renders the message body, returning the body and the **number of items actually written**.
//
// The return value kept is the number of items actually delivered this time;
// the caller marks only the first kept items as delivered — items kept out by
// the channel's length cap must be left for the next batch rather than marked
// successful along with the rest. This is exactly the source of "silent loss":
// the message is truncated, but the delivery record shows everything delivered,
// with no place to tell that the latter half was never sent.
//
// maxBytes<=0 means no limit.
func markdownBody(m Message, maxBytes int) (string, int) {
	if !m.Batch {
		if len(m.Items) == 0 {
			return "", 0
		}
		var b strings.Builder
		writeItem(&b, m.Items[0], "", true)
		// A single message is sent even if it is overly long (the final truncation is the backstop):
		// partial information about one finding is better than sending none at all.
		return TruncateBytes(b.String(), maxBytes), 1
	}

	footer := ""
	if m.HomeURL != "" {
		footer = fmt.Sprintf("\n[View all on the platform](%s)\n", m.HomeURL)
	}
	kept := packItemCount(m.Items, maxBytes, markdownReservedBytes, footer, byteSize, func(it Item, idx int) string {
		var b strings.Builder
		writeItem(&b, it, fmt.Sprintf("%d. ", idx+1), false)
		return b.String()
	})

	items := m.Items[:kept]
	var b strings.Builder
	b.WriteString(markdownBatchIntro(m, items, len(m.Items)))
	for i, it := range items {
		writeItem(&b, it, fmt.Sprintf("%d. ", i+1), false)
	}
	b.WriteString(footer)
	return TruncateBytes(b.String(), maxBytes), kept
}

// markdownBatchIntro renders the start of a digest message: the time window, item count, and severity breakdown.
// With these, whoever receives the digest can decide whether the batch needs immediate attention without clicking into the platform.
//
// items are the items **actually packed in**, and total is the batch's intended
// total. When they differ, we must state explicitly "how many items are in the
// next message" — otherwise the reader assumes the number in the message header
// is everything, while the never-sent items simply do not exist in the UI.
func markdownBatchIntro(m Message, items []Item, total int) string {
	var b strings.Builder
	if m.WindowMinutes > 0 {
		fmt.Fprintf(&b, "**%d new findings in the last %d minutes**", total, m.WindowMinutes)
	} else {
		fmt.Fprintf(&b, "**%d new findings**", total)
	}
	if extra := total - len(items); extra > 0 {
		fmt.Fprintf(&b, " (showing the first %d here; the remaining %d will continue in the next message)", len(items), extra)
	}
	// Give a breakdown by severity so the reader sees at a glance whether there
	// are critical items. Count only the items **actually included** in this
	// message, keeping "Critical 3" consistent with the items one can count below.
	counts := map[string]int{}
	for _, it := range items {
		counts[it.Severity]++
	}
	var parts []string
	for _, sev := range []string{"critical", "high", "medium", "low"} {
		if n := counts[sev]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", SeverityLabel(sev), n))
		}
	}
	if len(parts) > 0 {
		b.WriteString("\n" + strings.Join(parts, " • "))
	}
	b.WriteString("\n\n")
	return b.String()
}

// writeItem renders a single finding item.
//
// prefix is used for the index in a digest list; when single=true it renders
// the full version (with summary and back-link), while a digest list renders
// only a one-line summary — otherwise a 50-item digest becomes a long document.
//
// All externally sourced content (title/type/assets/summary) goes through
// markdownText: single-lining + escaping. The back-link is built from the
// admin-configured public_base_url, is not untrusted content, and must be a
// clickable link, so it is output as-is.
func writeItem(b *strings.Builder, it Item, prefix string, single bool) {
	line := fmt.Sprintf("%s**%s • %s**", prefix, SeverityLabel(it.Severity), markdownText(it.Title(), 0))
	if !single {
		// Digest mode: single-line presentation, with assets and summary compressed and appended.
		var extras []string
		if a := assetLine(it.Assets, maxAssetsShown); a != "" {
			extras = append(extras, markdownText(a, 0))
		}
		if it.Summary != "" {
			extras = append(extras, markdownText(it.Summary, 60))
		}
		if len(extras) > 0 {
			line += " — " + strings.Join(extras, " • ")
		}
		b.WriteString(line + "\n")
		return
	}
	b.WriteString(line + "\n")
	if it.IsStatusChange() {
		fmt.Fprintf(b, "**Status change**: %s → %s\n",
			markdownText(StatusLabel(it.FromStatus), 0), markdownText(StatusLabel(it.ToStatus), 0))
	}
	if it.VulnClass != "" && it.VulnClass != it.Title() {
		fmt.Fprintf(b, "**Type**: %s\n", markdownText(it.VulnClass, 0))
	}
	if a := assetLine(it.Assets, maxAssetsShown); a != "" {
		fmt.Fprintf(b, "**Assets**: %s\n", markdownText(a, 0))
	}
	if it.Summary != "" {
		if s := markdownText(it.Summary, maxSummaryRunes); s != "" {
			fmt.Fprintf(b, "**Summary**: %s\n", s)
		}
	}
	if it.DetailURL != "" {
		fmt.Fprintf(b, "[View details](%s)\n", it.DetailURL)
	}
}
