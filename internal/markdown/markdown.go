// Package markdown optionally renders Markdown into plain text.
//
// WeChat itself renders a Markdown subset natively (bold, inline code, links,
// lists, quotes and code blocks), so raw text is the default. This renderer is
// an opt-in fallback for cases where headings, tables or other block syntax
// should be flattened into symbols and indentation instead of showing raw `#`
// or `|` markers.
package markdown

import (
	"regexp"
	"strings"
	"unicode"
)

var (
	reHeading    = regexp.MustCompile(`^(#{1,6})\s+(.*?)\s*#*\s*$`)
	reFenceOpen  = regexp.MustCompile("^\\s*```\\s*([A-Za-z0-9_+-]*)\\s*$")
	reFenceClose = regexp.MustCompile("^\\s*```\\s*$")
	reHR         = regexp.MustCompile(`^\s*(?:(?:-\s*){3,}|(?:\*\s*){3,}|(?:_\s*){3,})$`)
	reTask       = regexp.MustCompile(`^(\s*)[-*+]\s+\[([ xX])\]\s+(.*)$`)
	reBullet     = regexp.MustCompile(`^(\s*)[-*+]\s+(.*)$`)
	reOrdered    = regexp.MustCompile(`^(\s*)(\d+)[.)]\s+(.*)$`)
	reQuote      = regexp.MustCompile(`^\s*>\s?(.*)$`)
	reSepRow     = regexp.MustCompile(`^\s*\|?[\s:|-]*-{2,}[\s:|-]*\|?\s*$`)

	reImage       = regexp.MustCompile(`!\[([^\]]*)\]\(([^)\s]+)(?:\s+"[^"]*")?\)`)
	reLink        = regexp.MustCompile(`\[([^\]]+)\]\(([^)\s]+)(?:\s+"[^"]*")?\)`)
	reCode        = regexp.MustCompile("`([^`]+)`")
	reBoldStar    = regexp.MustCompile(`\*\*(.+?)\*\*`)
	reBoldUnder   = regexp.MustCompile(`__(.+?)__`)
	reStrike      = regexp.MustCompile(`~~(.+?)~~`)
	reItalicStar  = regexp.MustCompile(`(^|[\s(\[，。、：；！？])\*([^*_\s](?:[^*_]*?[^*_\s])?)\*($|[\s)\]，。、：；！？.!?,;:])`)
	reItalicUnder = regexp.MustCompile(`(^|[\s(\[，。、：；！？])_([^*_\s](?:[^*_]*?[^*_\s])?)_($|[\s)\]，。、：；！？.!?,;:])`)
	reEscape      = regexp.MustCompile(`\\([\\` + "`" + `*_{}\[\]()#+\-.!|>~])`)
	reMultiNL     = regexp.MustCompile(`\n{3,}`)
)

// Render converts a Markdown string to WeChat-friendly plain text.
func Render(src string) string {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	src = strings.ReplaceAll(src, "\r", "\n")
	lines := strings.Split(src, "\n")

	var out []string
	blank := func() {
		if len(out) > 0 && out[len(out)-1] != "" {
			out = append(out, "")
		}
	}
	inFence := false
	var fenceLang string
	var codeLines []string

	for i := 0; i < len(lines); i++ {
		line := lines[i]

		if inFence {
			if reFenceClose.MatchString(line) {
				blank()
				label := "代码"
				if fenceLang != "" {
					label = "代码（" + fenceLang + "）"
				}
				out = append(out, label)
				for _, cl := range codeLines {
					out = append(out, "  "+cl)
				}
				codeLines = nil
				inFence = false
				blank()
			} else {
				codeLines = append(codeLines, line)
			}
			continue
		}
		if m := reFenceOpen.FindStringSubmatch(line); m != nil {
			inFence = true
			fenceLang = m[1]
			continue
		}

		// Blank line preserves paragraph separation.
		if strings.TrimSpace(line) == "" {
			blank()
			continue
		}

		// Horizontal rule.
		if reHR.MatchString(line) {
			blank()
			out = append(out, "────────")
			blank()
			continue
		}

		// Heading: blank line around it, strip #, mark top levels.
		if m := reHeading.FindStringSubmatch(line); m != nil {
			blank()
			text := inline(m[2])
			if len(m[1]) <= 2 {
				text = "▍ " + text
			}
			out = append(out, text)
			blank()
			continue
		}

		// Blockquote.
		if reQuote.MatchString(line) {
			blank()
			for i < len(lines) {
				qm := reQuote.FindStringSubmatch(lines[i])
				if qm == nil {
					break
				}
				out = append(out, "▎ "+inline(qm[1]))
				i++
			}
			i--
			blank()
			continue
		}

		// GFM table: consecutive lines starting with "|".
		if strings.HasPrefix(strings.TrimSpace(line), "|") && i+1 < len(lines) && reSepRow.MatchString(lines[i+1]) {
			blank()
			rows := [][]string{cells(line)}
			i += 2 // skip separator row
			for i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), "|") {
				rows = append(rows, cells(lines[i]))
				i++
			}
			i--
			widths := make([]int, 0)
			for _, r := range rows {
				for c, cell := range r {
					if c >= len(widths) {
						widths = append(widths, 0)
					}
					if w := displayWidth(cell); w > widths[c] {
						widths[c] = w
					}
				}
			}
			for r, row := range rows {
				var parts []string
				for c := 0; c < len(widths); c++ {
					cell := ""
					if c < len(row) {
						cell = row[c]
					}
					parts = append(parts, padRight(cell, widths[c]-displayWidth(cell)))
				}
				out = append(out, strings.Join(parts, "  |  "))
				if r == 0 {
					total := 0
					for _, w := range widths {
						total += w + 4
					}
					if total > 4 {
						out = append(out, strings.Repeat("─", total-4))
					}
				}
			}
			blank()
			continue
		}

		// Task list item.
		if m := reTask.FindStringSubmatch(line); m != nil {
			box := "☐"
			if strings.EqualFold(m[2], "x") {
				box = "☑"
			}
			out = append(out, m[1]+box+" "+inline(m[3]))
			continue
		}

		// Unordered list item.
		if m := reBullet.FindStringSubmatch(line); m != nil {
			out = append(out, m[1]+"• "+inline(m[2]))
			continue
		}

		// Ordered list item.
		if m := reOrdered.FindStringSubmatch(line); m != nil {
			out = append(out, m[1]+m[2]+". "+inline(m[3]))
			continue
		}

		out = append(out, inline(line))
	}

	// Unclosed code fence: flush what we have.
	if inFence {
		blank()
		label := "代码"
		if fenceLang != "" {
			label = "代码（" + fenceLang + "）"
		}
		out = append(out, label)
		for _, cl := range codeLines {
			out = append(out, "  "+cl)
		}
	}

	text := strings.Join(out, "\n")
	text = reMultiNL.ReplaceAllString(text, "\n\n")
	return strings.TrimSpace(text)
}

func inline(s string) string {
	s = reEscape.ReplaceAllString(s, "$1")
	s = reImage.ReplaceAllStringFunc(s, func(m string) string {
		g := reImage.FindStringSubmatch(m)
		alt := strings.TrimSpace(g[1])
		if alt == "" {
			return "[图片] " + g[2]
		}
		return "[图片: " + alt + "] " + g[2]
	})
	s = reLink.ReplaceAllStringFunc(s, func(m string) string {
		g := reLink.FindStringSubmatch(m)
		if g[1] == g[2] {
			return g[1]
		}
		return g[1] + " (" + g[2] + ")"
	})
	s = reCode.ReplaceAllString(s, "$1")
	s = reBoldStar.ReplaceAllString(s, "$1")
	s = reBoldUnder.ReplaceAllString(s, "$1")
	s = reStrike.ReplaceAllString(s, "$1")
	// Strip emphasis markers only around non-CJK content; a literal "*" between
	// Chinese characters is common in prose and should stay untouched.
	for _, re := range []*regexp.Regexp{reItalicStar, reItalicUnder} {
		s = re.ReplaceAllStringFunc(s, func(m string) string {
			g := re.FindStringSubmatch(m)
			if hasCJK(g[2]) {
				return m
			}
			return g[1] + g[2] + g[3]
		})
	}
	return s
}

func cells(line string) []string {
	t := strings.TrimSpace(line)
	t = strings.TrimPrefix(t, "|")
	t = strings.TrimSuffix(t, "|")
	parts := strings.Split(t, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(inline(parts[i]))
	}
	return parts
}

func hasCJK(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func displayWidth(s string) int {
	w := 0
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
			unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			w += 2
		} else {
			w++
		}
	}
	return w
}

func padRight(s string, n int) string {
	if n <= 0 {
		return s
	}
	return s + strings.Repeat(" ", n)
}
