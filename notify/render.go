package notify

import (
	"strings"
	"unicode/utf8"
)

const ellipsis = "…"

// TruncateBytes truncates s to at most max bytes, ensuring the result is valid UTF-8 and does not cut a character in half.
//
// Why it must cut on character boundaries: WeCom group robots' markdown has a
// hard cap of 4096 **bytes** (not characters), while a Chinese character is 3
// bytes. Slicing by raw bytes would split a character in two and produce invalid
// UTF-8 — the platform side then either rejects the whole message or displays
// garbled boxes. The approach here is to back up from the budget position to the
// nearest rune start byte (utf8.RuneStart identifies continuation bytes
// 0b10xxxxxx).
//
// max<=0 means no limit. An ellipsis is appended after truncation, unless max is too small to fit the ellipsis.
func TruncateBytes(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	budget := max - len(ellipsis)
	suffix := ellipsis
	if budget < 0 {
		// max is shorter than the ellipsis: drop the ellipsis and truncate plainly, to avoid a result that exceeds max.
		budget = max
		suffix = ""
	}
	cut := budget
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + suffix
}

// OneLine compresses multi-line text to a single line: it collapses all whitespace, then truncates by character count.
// Used for the title line of IM messages — summaries often contain newlines, and dropping them straight into a table/title would break the layout.
// max<=0 means no length limit.
func OneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	return TruncateRunes(s, max)
}

// TruncateRunes truncates s to at most max characters (not bytes), appending an ellipsis when it overflows.
// max<=0 means no limit.
//
// The difference from TruncateBytes is the platform's unit: WeCom limits by
// bytes, Telegram limits by character count. Using the wrong unit does not
// error; it just cuts the message far shorter than intended (1 Chinese
// character = 3 bytes, so a byte-based 4096 leaves only ~1365 characters), so
// both functions must be kept and chosen per channel.
func TruncateRunes(s string, max int) string {
	if max <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max <= 1 {
		return string(runes[:max])
	}
	return string(runes[:max-1]) + ellipsis
}

// TruncateHTML truncates an HTML fragment by character count, ensuring no half tag is produced.
//
// Truncating HTML by characters directly can cut out a broken tag like
// `<a href="htt`, which the platform parser either errors on and rejects the
// whole message, or swallows the following body as an attribute value. The
// approach here: truncate by characters first, then check whether the tail has
// an unclosed `<` and, if so, back up to before it.
//
// It does not balance tags (completing a `</b>` and such): Telegram's HTML
// parser auto-closes unclosed tags, while implementing balancing ourselves would
// have to handle quotes inside attributes, comments, and self-closing tags — a
// complexity-to-benefit ratio that does not pay off.
func TruncateHTML(s string, max int) string {
	if max <= 0 || len([]rune(s)) <= max {
		return s
	}
	cut := TruncateRunes(s, max)
	// If the tail is a fragment starting with `<` (no `>` after the last `<`), back up to before the `<`.
	if lt := strings.LastIndex(cut, "<"); lt >= 0 && !strings.Contains(cut[lt:], ">") {
		cut = cut[:lt]
	}
	// If the tail is a cut-off HTML entity (e.g. `&amp;` cut to `&amp`), back up
	// the same way. An entity fragment can cause the **whole message** to be
	// rejected by an entity-strict parser — a digest message exceeding the length
	// cap is common enough that it is not worth losing the entire notification.
	if amp := strings.LastIndex(cut, "&"); amp >= 0 && !strings.Contains(cut[amp:], ";") {
		cut = cut[:amp]
	}
	return cut
}

// packItemCount computes how many items fit **completely** within the budget, for digest messages packed whole.
//
// Why pack whole rather than render the full document and truncate: truncation
// makes the latter items vanish, while their delivery records are still marked
// as delivered — invisible in the message, invisible in the delivery history,
// and the findings are simply lost. Packed whole, the items that do not fit stay
// in the database as the next batch, and the kept the caller receives is the
// true number of items delivered in this message.
//
// Parameters: maxSize<=0 means no limit; reserve is the amount reserved for the
// message header/footer; size does the measuring (platforms differ: WeCom/
// DingTalk by bytes, Telegram by character count — using the wrong unit does not
// error, it just squeezes a Chinese message well below the cap); render renders
// item idx into its actual text — the length varies by content and cannot be
// estimated.
//
// Returns at least 1 (as long as there are items). An extremely long single item
// must still be sent, backstopped by the caller's final truncation, otherwise one
// oversized finding would jam the whole batch in place forever.
func packItemCount(items []Item, maxSize, reserve int, footer string, size func(string) int, render func(Item, int) string) int {
	if maxSize <= 0 {
		return len(items)
	}
	budget := maxSize - reserve - size(footer)
	if budget < 0 {
		budget = 0
	}
	used := 0
	for i, it := range items {
		used += size(render(it, i))
		if used > budget && i > 0 {
			return i
		}
	}
	return len(items)
}

// byteSize / runeSize are the two measuring units for packItemCount, named to
// avoid bare func(s string) int closures at call sites that make it hard to tell at a glance which unit is used.
func byteSize(s string) int { return len(s) }
func runeSize(s string) int { return utf8.RuneCountInString(s) }

// assetLine renders the asset list into a single line of display text, omitting the rest and noting the total when there are more than limit.
// A single finding may anchor dozens of assets, and listing them all would blow up the message.
func assetLine(assets []string, limit int) string {
	if len(assets) == 0 {
		return ""
	}
	if limit <= 0 || len(assets) <= limit {
		return strings.Join(assets, ", ")
	}
	return strings.Join(assets[:limit], ", ") + " … " + itoa(len(assets)) + " total"
}

// itoa is a short alias for strconv.Itoa, used only for assembling display text, to avoid importing strconv everywhere.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
