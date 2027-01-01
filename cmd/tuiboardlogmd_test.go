package cmd

import (
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"github.com/stretchr/testify/assert"
)

// The agent writes markdown and its own screen draws it, so the log
// draws it too: "**done**" reads as done in bold, not as stars around a
// word; a heading is bold without its "#"; a fenced block's lines are
// shown without the fence; a list item that wraps keeps its lines under
// its words; a rule is a line; a quote is greyed. What the agent didn't
// mark up, and a mark without its pair, are left as written.
func TestMarkdownLines(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	text := "## What changed\n\nThe fix is in `cmd/x.go`, **done** and _tested_; see snake_case and 2*3*4.\n\n" +
		"- first item that is long enough to wrap onto a second line here\n- second **bold**\n  1. nested\n\n" +
		"```go\nfunc main() {}\n\n\treturn\n```\n\n---\n> a quote\n\nleft *open"
	lines := markdownLines(text, 40, k9s.text)
	var plainLines []string
	for _, l := range lines {
		plainLines = append(plainLines, ansiEscape.ReplaceAllString(l, ""))
	}
	assert.Equal(t, []string{
		"What changed",
		"",
		"The fix is in cmd/x.go, done and tested;",
		"see snake_case and 2*3*4.",
		"",
		"- first item that is long enough to wrap",
		"  onto a second line here",
		"- second bold",
		"  1. nested",
		"",
		"func main() {}",
		"",
		"    return",
		"",
		"────────────────────────────────────────",
		"│ a quote",
		"",
		"left *open",
	}, plainLines)
	bold, code, italic := k9s.text.Bold(true), k9s.text.Foreground(lipgloss.Color("222")), k9s.text.Italic(true)
	assert.Equal(t, bold.Render("What changed"), lines[0], "a heading is bold, without its #")
	for _, span := range []string{code.Render("cmd/x.go"), bold.Render("done"), italic.Render("tested"), k9s.text.Render(" and ")} {
		assert.Contains(t, lines[2], span, "code, bold and italic are drawn so, the rest as the agent's words")
	}
	assert.Equal(t, k9s.text.Render("- ")+k9s.text.Render("second ")+bold.Render("bold"), lines[7], "and so in a list item")
	assert.Equal(t, k9s.dim.Render("│ ")+k9s.dim.Render("a quote"), lines[15], "a quote is greyed")
}

// Among the log's lines, the agent's words are the ones drawn as
// markdown: what you said and a tool's result are shown as written.
func TestLogLinesMarkdown(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	lines := logLines([]said{
		{by: "you", text: "make it **bold**"},
		{by: "agent", text: "# Done\n\nIt is **bold** now."},
		{by: "Bash", text: "cat x.md"},
		{text: "# a heading in a file"},
	}, 50)
	var plainLines []string
	for _, l := range lines {
		plainLines = append(plainLines, ansiEscape.ReplaceAllString(l, ""))
	}
	assert.Equal(t, []string{
		"> make it **bold**",
		"",
		"⏺ Done",
		"",
		"  It is bold now.",
		"",
		"⏺ Bash(cat x.md)",
		"  ⎿  # a heading in a file",
	}, plainLines)
	assert.Equal(t, "⏺ "+k9s.text.Bold(true).Render("Done"), lines[2])
}
