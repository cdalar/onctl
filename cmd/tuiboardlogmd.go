package cmd

import (
	"regexp"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// The agent writes markdown, and its own screen draws it: bold, italic,
// code, headings, lists, fenced code, rules, quotes. The log (l,
// tuiboardlog.go) draws the agent's words the same way, so "**done**"
// reads as done, not as stars. It is the markdown the agent writes, not
// all of it: a table or a link is left as written.

// listMarker is a list item's lead: its indent, then "-", "*", "+" or a
// number with "." or ")", then a space.
var listMarker = regexp.MustCompile(`^(\s*)([-*+]|\d{1,3}[.)])\s+`)

// markdownLines is text, the agent's markdown, drawn as the agent's own
// screen draws it and wrapped to width, each line in base: a heading
// bold without its "#"; "**bold**", "*italic*" and "`code`" so; a list
// item's lines after the first indented under its words; a fenced
// block's lines as they are, without the fence; a rule as a line; a
// quote greyed. A blank line stays one.
func markdownLines(text string, width int, base lipgloss.Style) []string {
	width = max(width, 20)
	var out []string
	blank := func() {
		if n := len(out); n > 0 && out[n-1] != "" {
			out = append(out, "")
		}
	}
	fenced := false
	for _, line := range strings.Split(strings.TrimSpace(plain(text)), "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~"):
			fenced = !fenced
		case fenced:
			if line == "" {
				out = append(out, "")
			} else {
				out = append(out, wrapLines(base.Render(line), width)...)
			}
		case trimmed == "":
			blank()
		case isRule(trimmed):
			out = append(out, k9s.dim.Render(strings.Repeat("─", min(width, 40))))
		case strings.HasPrefix(trimmed, "#"):
			level := len(trimmed) - len(strings.TrimLeft(trimmed, "#"))
			if level <= 6 && strings.HasPrefix(trimmed[level:], " ") {
				out = append(out, wrapLines(inlineMarkdown(trimmed[level+1:], base.Bold(true)), width)...)
			} else {
				out = append(out, wrapLines(inlineMarkdown(line, base), width)...)
			}
		case strings.HasPrefix(trimmed, ">"):
			quoted := strings.TrimPrefix(strings.TrimPrefix(trimmed, ">"), " ")
			out = append(out, hanging(k9s.dim.Render("│ "), wrapLines(inlineMarkdown(quoted, k9s.dim), width-2))...)
		default:
			m := listMarker.FindStringSubmatch(line)
			if m == nil {
				out = append(out, wrapLines(inlineMarkdown(line, base), width)...)
				break
			}
			lead := m[1] + m[2] + " "
			out = append(out, hanging(base.Render(lead), wrapLines(inlineMarkdown(line[len(m[0]):], base), width-len(lead)))...)
		}
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

// isRule says whether line is a horizontal rule: three or more of "-",
// "*" or "_" and nothing else.
func isRule(line string) bool {
	line = strings.ReplaceAll(line, " ", "")
	if len(line) < 3 {
		return false
	}
	for _, c := range []string{"-", "*", "_"} {
		if strings.Trim(line, c) == "" {
			return true
		}
	}
	return false
}

// hanging is lines, the first after lead and the rest indented under
// it; a blank one stays blank.
func hanging(lead string, lines []string) []string {
	indent := strings.Repeat(" ", lipgloss.Width(lead))
	out := make([]string, 0, len(lines))
	for i, l := range lines {
		switch {
		case l == "":
			out = append(out, "")
		case i == 0:
			out = append(out, lead+l)
		default:
			out = append(out, indent+l)
		}
	}
	return out
}

// inlineMarkdown is one line of the agent's markdown with "`code`",
// "**bold**", "__bold__", "*italic*" and "_italic_" drawn so, the rest
// in base. A "_" inside a word, as in a file's name, is a letter, not
// a mark; a mark without its pair is left as written.
func inlineMarkdown(line string, base lipgloss.Style) string {
	code := base.Foreground(lipgloss.Color("222"))
	bold := base.Bold(true)
	italic := base.Italic(true)
	var out strings.Builder
	var run []rune
	flush := func() {
		if len(run) > 0 {
			out.WriteString(base.Render(string(run)))
			run = run[:0]
		}
	}
	r := []rune(line)
	for i := 0; i < len(r); i++ {
		var style lipgloss.Style
		mark := ""
		switch {
		case r[i] == '`':
			style, mark = code, "`"
		case strings.HasPrefix(string(r[i:min(i+2, len(r))]), "**"):
			style, mark = bold, "**"
		case strings.HasPrefix(string(r[i:min(i+2, len(r))]), "__") && wordStart(r, i):
			style, mark = bold, "__"
		case r[i] == '*':
			style, mark = italic, "*"
		case r[i] == '_' && wordStart(r, i):
			style, mark = italic, "_"
		default:
			run = append(run, r[i])
			continue
		}
		end := spanEnd(r, i+len([]rune(mark)), mark)
		if end < 0 {
			run = append(run, r[i])
			continue
		}
		flush()
		out.WriteString(style.Render(string(r[i+len([]rune(mark)) : end])))
		i = end + len([]rune(mark)) - 1
	}
	flush()
	return out.String()
}

// wordStart says whether r[i] begins a word: nothing or a non-letter is
// before it.
func wordStart(r []rune, i int) bool {
	return i == 0 || !isWordRune(r[i-1])
}

// isWordRune says whether c is a letter, a digit or an underscore.
func isWordRune(c rune) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c > 127 && !strings.ContainsRune(" \t.,;:!?()[]{}<>\"'", c)
}

// spanEnd is where the span of mark opened at from closes in r: the
// next mark that ends a word, with at least one rune, not a space,
// first; -1 when it doesn't close. Code closes at the next "`" alone.
func spanEnd(r []rune, from int, mark string) int {
	m := []rune(mark)
	if from >= len(r) || r[from] == ' ' {
		return -1
	}
	for i := from; i+len(m) <= len(r); i++ {
		if string(r[i:i+len(m)]) != mark || i == from {
			continue
		}
		if mark == "`" {
			return i
		}
		if r[i-1] != ' ' && (i+len(m) == len(r) || !isWordRune(r[i+len(m)])) {
			return i
		}
	}
	return -1
}
