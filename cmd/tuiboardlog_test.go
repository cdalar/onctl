package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/board"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sampleConversation is a Claude Code transcript, the lines the log
// shows and the ones it doesn't.
const sampleConversation = `{"type":"summary","summary":"earlier"}
{"type":"user","timestamp":"2026-12-30T17:30:14.974Z","message":{"role":"user","content":"fix the bug <system-reminder>\nthe harness's words\n</system-reminder>"}}
{"type":"user","isMeta":true,"timestamp":"2026-12-30T17:30:15.000Z","message":{"role":"user","content":"a note of the harness"}}
{"type":"user","timestamp":"2026-12-30T17:30:15.100Z","message":{"role":"user","content":"<command-name>/clear</command-name>"}}
{"type":"assistant","timestamp":"2026-12-30T17:30:17.512Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"hmm"},{"type":"text","text":"Looking at it.\n\nTwo paragraphs."},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"go test ./...","description":"Run tests"}}]}}
{"type":"user","timestamp":"2026-12-30T17:30:19.765Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":"FAIL\tpkg/x\nmore\nlines"}]}}
{"type":"assistant","timestamp":"2026-12-31T09:00:00.000Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"t2","name":"Read","input":{"file_path":"/x/y.go"}}]}}
{"type":"user","timestamp":"2026-12-31T09:00:01.000Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t2","content":[{"type":"text","text":"package x"}]}]}}
{"type":"ai-title","aiTitle":"The bug"}
not json
`

// The log is what was said: by you (the harness's words taken out of
// it), by the agent, and to each tool, with a tool's result's first
// lines and whether it failed. The agent's bookkeeping and the
// harness's notes aren't in it.
func TestReadConversation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	require.NoError(t, os.WriteFile(path, []byte(sampleConversation), 0o600))
	saids, err := readConversation(path)
	require.NoError(t, err)
	var got []string
	for _, s := range saids {
		mark := ""
		if s.err {
			mark = "!"
		}
		got = append(got, s.by+mark+"|"+s.text)
	}
	assert.Equal(t, []string{
		"you|fix the bug",
		"agent|Looking at it.\n\nTwo paragraphs.",
		"Bash|go test ./...",
		"!|FAIL pkg/x\nmore\nlines",
		"Read|/x/y.go",
		"|package x",
	}, got)
	assert.Equal(t, time.Date(2026, 12, 30, 17, 30, 14, 974000000, time.UTC), saids[0].at.UTC())
}

// A tool's result is shown folded, as the agent's screen folds it: its
// first lines that say anything and how many more there are, so a long
// listing doesn't bury what was said around it.
func TestResultText(t *testing.T) {
	assert.Equal(t, "a\nb\nc\n… +2 lines", resultText(json.RawMessage(`"a\n\nb\nc\nd\ne\n"`)))
	assert.Equal(t, "(nothing)", resultText(json.RawMessage(`""`)))
	assert.Equal(t, "package x", resultText(json.RawMessage(`[{"type":"text","text":"package x"}]`)))
}

// The log is drawn as the agent's own screen draws a conversation, so
// it reads the same from the Board as from inside the agent: what you
// said after ">", greyed; what the agent said after "⏺", its paragraphs
// kept; a tool as "⏺ Name(input)" with its result folded under "⎿" and
// nothing between them; a blank line between turns; and the day, when
// it changes. The tool's dot says how it went -- green done, red failed,
// grey still running -- and a failed result is red, as there.
func TestLogLines(t *testing.T) {
	t.Setenv("TZ", "UTC")
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256) // a test has no terminal: no colours to look at otherwise
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	at := time.Date(2026, 12, 30, 17, 30, 0, 0, time.UTC)
	lines := logLines([]said{
		{at: at, by: "you", text: "one two three four five six seven eight nine ten eleven twelve"},
		{at: at.Add(time.Minute), by: "agent", text: "Looking.\n\nTwo paragraphs."},
		{at: at.Add(time.Minute), by: "Bash", text: "ls"},
		{at: at.Add(time.Minute), text: "a.go\nb.go"},
		{at: at.Add(time.Minute), by: "Bash", text: "go test ./..."},
		{at: at.Add(time.Minute), text: "FAIL", err: true},
		{at: at.Add(24 * time.Hour), by: "agent", text: "Done."},
		{at: at.Add(24 * time.Hour), by: "Read", text: "/x/y.go"},
	}, 50)
	var plainLines []string
	for _, l := range lines {
		plainLines = append(plainLines, ansiEscape.ReplaceAllString(l, ""))
	}
	assert.Equal(t, []string{
		"── Wed 30 Dec 2026 ──",
		"",
		"> one two three four five six seven eight nine ten",
		"  eleven twelve",
		"",
		"⏺ Looking.",
		"",
		"  Two paragraphs.",
		"",
		"⏺ Bash(ls)",
		"  ⎿  a.go",
		"     b.go",
		"",
		"⏺ Bash(go test ./...)",
		"  ⎿  FAIL",
		"",
		"── Thu 31 Dec 2026 ──",
		"",
		"⏺ Done.",
		"",
		"⏺ Read(/x/y.go)",
	}, plainLines)
	ok, failed, running := k9s.state["running"], k9s.state["failed"], k9s.dim
	assert.NotEqual(t, ok.GetForeground(), failed.GetForeground(), "done doesn't look like failed")
	assert.Equal(t, ok.Render("⏺")+" "+k9s.header.Render("Bash")+"(ls)", lines[9], "a tool whose result came back")
	assert.Equal(t, failed.Render("⏺")+" "+k9s.header.Render("Bash")+"(go test ./...)", lines[13], "a tool that failed")
	assert.Equal(t, failed.Render("  ⎿  ")+failed.Render("FAIL"), lines[14], "and its result, red")
	assert.Equal(t, running.Render("  ⎿  ")+running.Render("a.go"), lines[10], "a result that came back is grey")
	assert.Equal(t, running.Render("⏺")+" "+k9s.header.Render("Read")+"(/x/y.go)", lines[20], "a tool still at work")
	assert.Equal(t, k9s.dim.Render("> ")+k9s.dim.Render("one two three four five six seven eight nine ten"), lines[2], "what you said is greyed")
	assert.Equal(t, "⏺ "+k9s.text.Render("Looking."), lines[5], "the agent's words aren't")
}

// l on a task opens its log: the conversation kept here for its box,
// read from this machine, so a task whose box is gone has one too. It
// opens at the end, where the newest is. A task that was never on a box
// has nothing to show, and one whose box was never copied from says so.
func TestTUIBoardLog(t *testing.T) {
	useOnctlHome(t)
	dir := filepath.Join(conversationDir("r-gone"), "-root-r")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "0a1b2c3d-0000-4000-8000-000000000001.jsonl"), []byte(sampleConversation), 0o600))
	seedBoard(t,
		&board.Task{ID: 1, Repo: "o/r", Task: "fix the bug", State: board.Done, Box: "r-gone"},
		&board.Task{ID: 2, Repo: "o/r", Task: "not started", State: board.Todo},
		&board.Task{ID: 3, Repo: "o/r", Task: "never copied", State: board.Active, Box: "r-new"},
	)
	withRuns(t, boxrun.Run{Box: "r-new", Status: "working"})
	m := openBoard(t)
	require.Equal(t, "r-gone", m.boardTask("1").Box)

	next, _, ok := m.handleBoardKey("l")
	require.True(t, ok)
	m = next.(tuiModel)
	top := m.top()
	require.Equal(t, pageText, top.kind)
	assert.Equal(t, "#1 log", top.title)
	text := strings.Join(top.lines, "\n")
	assert.Contains(t, text, "copied from r-gone")
	assert.Contains(t, text, "> fix the bug")
	assert.Contains(t, text, "⏺ Bash(go test ./...)\n  ⎿  FAIL pkg/x\n     more\n     lines")
	assert.NotContains(t, text, "harness's words")
	assert.True(t, top.tail, "it follows what comes in")
	assert.Equal(t, max(len(top.lines)-m.tableHeight(), 0), top.scroll, "opened at the end")
	m.pop()

	m.move(1) // #2
	next, _, ok = m.handleBoardKey("l")
	require.True(t, ok)
	m = next.(tuiModel)
	assert.Equal(t, pageTable, m.top().kind, "nothing to open")
	assert.Contains(t, m.flash, "#2 hasn't been on a box yet")

	m.move(1) // #3
	next, cmd, ok := m.handleBoardKey("l")
	require.True(t, ok)
	m = next.(tuiModel)
	require.Equal(t, pageText, m.top().kind)
	assert.Contains(t, strings.Join(m.top().lines, "\n"), "Nothing of #3's conversation is kept on this machine yet.")
	require.NotNil(t, cmd, "its box is running: it is copied from")
	assert.IsType(t, tuiCopiedMsg{}, cmd(), "and the page is told when that is done")
}
