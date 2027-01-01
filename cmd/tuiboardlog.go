package cmd

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/cdalar/onctl/pkg/board"
	boxrun "github.com/cdalar/onctl/pkg/run"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// l on a task: its log, which is the conversation kept on this machine
// for its box (conversation.go) -- what you said, what the agent said,
// and the tools it used -- drawn as the agent's own screen draws it, so
// it can be read for any task, whether its box is there, at work, or
// gone. It is read from the copy here, not
// from the box: the Board copies at the end of each turn, and l has a
// running box copied again, so the page catches up as soon as that is
// done. A done task's box goes (tuiboarddone.go); its log stays.

// logLineMax is the most bytes of one of the agent's JSON lines read;
// a longer one is left out.
const logLineMax = 16 << 20

// logResultWidth is the most of a line of a tool's result the log shows.
const logResultWidth = 120

// logResultLines is the most lines of a tool's result the log shows: its
// first ones, and how many more there are, as the agent's screen shows
// a result folded.
const logResultLines = 3

// said is one thing said in a conversation, as the log shows it.
type said struct {
	at   time.Time
	by   string // "you", "agent", the tool's name, or "" for a tool's result
	text string
	err  bool // a tool's result: the tool failed
}

// tuiCopiedMsg is a running box's conversation copied here for its log
// (l): the page reads it again.
type tuiCopiedMsg struct{ box string }

// systemReminders are what the harness slips into what you say.
var systemReminders = regexp.MustCompile(`(?s)\s*<system-reminder>.*?</system-reminder>\s*`)

// conversationFile is the file of the conversation with ID id in dir, ""
// for none.
func conversationFile(dir, id string) string {
	if dir == "" || id == "" {
		return ""
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "*", id+".jsonl"))
	if len(matches) == 0 {
		return ""
	}
	return matches[0]
}

// readConversation reads what was said in the conversation in the file
// at path, in order.
func readConversation(path string) ([]said, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReaderSize(f, 64<<10)
	var out []said
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 && len(line) <= logLineMax {
			out = append(out, saidIn(line)...)
		}
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
	}
}

// saidIn is what one of Claude Code's JSON lines says, as the log shows
// it: nothing for a line that is the agent's bookkeeping, or the
// harness's and not yours.
func saidIn(line []byte) []said {
	if len(line) == 0 || line[0] != '{' {
		return nil
	}
	var ev struct {
		Type      string `json:"type"`
		IsMeta    bool   `json:"isMeta"`
		Timestamp string `json:"timestamp"`
		Message   struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &ev) != nil || (ev.Type != "user" && ev.Type != "assistant") || ev.IsMeta {
		return nil
	}
	at, _ := time.Parse(time.RFC3339Nano, ev.Timestamp)
	by := "agent"
	if ev.Type == "user" {
		by = "you"
	}
	var text string
	if json.Unmarshal(ev.Message.Content, &text) == nil {
		return spoken(at, by, text)
	}
	var blocks []struct {
		Type    string                 `json:"type"`
		Text    string                 `json:"text"`
		Name    string                 `json:"name"`
		Input   map[string]interface{} `json:"input"`
		Content json.RawMessage        `json:"content"`
		IsError bool                   `json:"is_error"`
	}
	if json.Unmarshal(ev.Message.Content, &blocks) != nil {
		return nil
	}
	var out []said
	for _, b := range blocks {
		switch b.Type {
		case "text":
			out = append(out, spoken(at, by, b.Text)...)
		case "tool_use":
			out = append(out, said{at: at, by: b.Name, text: toolInput(b.Input)})
		case "tool_result":
			out = append(out, said{at: at, text: resultText(b.Content), err: b.IsError})
		}
	}
	return out
}

// spoken is text said by by, "" and a slash command's record left out,
// and what the harness slipped into it taken out.
func spoken(at time.Time, by, text string) []said {
	text = strings.TrimSpace(systemReminders.ReplaceAllString(text, "\n"))
	if text == "" || strings.HasPrefix(text, "<command-") || strings.HasPrefix(text, "<local-command-") {
		return nil
	}
	return []said{{at: at, by: by, text: text}}
}

// resultText is a tool's result as the log shows it: its first
// logResultLines lines that say anything, each cut to logResultWidth,
// and how many more there are.
func resultText(content json.RawMessage) string {
	var text string
	if json.Unmarshal(content, &text) != nil {
		var blocks []struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(content, &blocks)
		for _, b := range blocks {
			text += b.Text + "\n"
		}
	}
	var kept []string
	more := 0
	for _, l := range strings.Split(text, "\n") {
		if l = truncateLine(l, logResultWidth); l == "" {
			continue
		}
		if len(kept) < logResultLines {
			kept = append(kept, l)
		} else {
			more++
		}
	}
	if more > 0 {
		kept = append(kept, fmt.Sprintf("… +%d lines", more))
	}
	if len(kept) == 0 {
		return "(nothing)"
	}
	return strings.Join(kept, "\n")
}

// logLines is the log's lines for what was said, wrapped to width, as
// the agent's own screen draws them: what you said after ">", greyed;
// what the agent said after "⏺"; each tool as "⏺ Name(input)", the dot
// green when the tool's result came back, red when it failed, grey
// while it is still running; and a result folded under "⎿". The day is
// said when it changes.
func logLines(saids []said, width int) []string {
	var lines []string
	var day string
	for i, s := range saids {
		if d := s.at.Local().Format("Mon 2 Jan 2006"); !s.at.IsZero() && d != day {
			if n := len(lines); n > 0 && lines[n-1] != "" {
				lines = append(lines, "")
			}
			lines = append(lines, k9s.dim.Render("── "+d+" ──"), "")
			day = d
		}
		switch s.by {
		case "": // a tool's result, under its tool
			style := k9s.dim
			if s.err {
				style = k9s.state["failed"]
			}
			lines = append(lines, logBlock(style.Render("  ⎿  "), s.text, width, style)...)
		case "you":
			lines = append(lines, logBlock(k9s.dim.Render("> "), s.text, width, k9s.dim)...)
		case "agent": // markdown, drawn as the agent's screen draws it (tuiboardlogmd.go)
			lines = append(lines, hanging("⏺ ", markdownLines(s.text, width-2, k9s.text))...)
		default: // a tool
			dot := k9s.dim
			if i+1 < len(saids) && saids[i+1].by == "" {
				dot = k9s.state["running"]
				if saids[i+1].err {
					dot = k9s.state["failed"]
				}
			}
			input := truncateLine(s.text, max(width-lipgloss.Width(s.by)-4, 10))
			lines = append(lines, dot.Render("⏺")+" "+k9s.header.Render(s.by)+"("+input+")")
		}
		if next := i + 1; next == len(saids) || saids[next].by != "" || s.by == "" {
			lines = append(lines, "") // a blank line after each, but a tool keeps its result with it
		}
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// logBlock is text under lead -- "> ", "⏺ ", "  ⎿  " -- wrapped to
// width, the lines after the first indented under it, each in style; a
// blank line in it stays one.
func logBlock(lead, text string, width int, style lipgloss.Style) []string {
	indent := strings.Repeat(" ", lipgloss.Width(lead))
	inner := max(width-len(indent), 20)
	var out []string
	for _, para := range strings.Split(strings.TrimSpace(plain(text)), "\n") {
		if strings.TrimSpace(para) == "" {
			if n := len(out); n > 0 && out[n-1] != "" {
				out = append(out, "")
			}
			continue
		}
		for _, l := range wrapLines(para, inner) {
			if len(out) == 0 {
				out = append(out, lead+style.Render(l))
			} else {
				out = append(out, indent+style.Render(l))
			}
		}
	}
	return out
}

// logCache is the conversation read last, so a refresh of the page
// doesn't read a file that hasn't changed.
var logCache struct {
	path  string
	size  int64
	mod   time.Time
	saids []said
}

// cachedConversation is readConversation through logCache.
func cachedConversation(path string) ([]said, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if logCache.path == path && logCache.size == st.Size() && logCache.mod.Equal(st.ModTime()) {
		return logCache.saids, nil
	}
	saids, err := readConversation(path)
	if err != nil {
		return saids, err
	}
	logCache.path, logCache.size, logCache.mod, logCache.saids = path, st.Size(), st.ModTime(), saids
	return saids, nil
}

// taskLogLines is the log page of task id, on box: where its
// conversation stands here, then what was said.
func (m *tuiModel) taskLogLines(id int, box string) []string {
	width := max(m.width-4, 40)
	dir := conversationDir(box)
	path := conversationFile(dir, boxrun.LatestConversation(dir))
	_, copying := savingConversations.Load(box)
	if path == "" {
		lines := []string{fmt.Sprintf("Nothing of #%d's conversation is kept on this machine yet.", id), ""}
		switch {
		case copying:
			lines = append(lines, "It is being copied from "+box+" now.")
		default:
			lines = append(lines, "The Board copies it from "+box+" each time its agent's turn ends, while the tui is open,",
				"and before onctl deletes the box; l on a running box copies it now. OpenCode's sessions aren't kept.")
		}
		return lines
	}
	st, _ := os.Stat(filepath.Dir(filepath.Dir(path)))
	where := "copied from " + box
	if st != nil {
		where += " " + ago(time.Since(st.ModTime()))
	}
	if copying {
		where += ", being copied again now"
	}
	lines := []string{k9s.dim.Render(where), ""}
	saids, err := cachedConversation(path)
	if err != nil {
		lines = append(lines, "reading it: "+err.Error(), "")
	}
	if len(saids) == 0 && err == nil {
		return append(lines, "Nothing is said in it yet.")
	}
	return append(lines, logLines(saids, width)...)
}

// ago is d as a word or two: "just now", "3m ago", "2h ago", "4d ago".
func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

// openTaskLog is l on t: its log page, opened at its end, where the
// newest is. A running box is copied from first, so the page catches
// up with it.
func (m tuiModel) openTaskLog(t board.Task) (tea.Model, tea.Cmd) {
	if t.Box == "" {
		return m, m.say("#%d hasn't been on a box yet: nothing is said in it", t.ID)
	}
	var cmd tea.Cmd
	if r := findRun(m.runs, t.Box); r != nil && !r.Down() && r.Err == "" {
		box := t.Box
		cmd = func() tea.Msg {
			saveConversationOf(box)
			return tuiCopiedMsg{box: box}
		}
	}
	id, box := t.ID, t.Box
	lines := m.taskLogLines(id, box)
	m.push(page{kind: pageText, title: fmt.Sprintf("#%d log", id), lines: lines, tail: true,
		refresh: func(m *tuiModel) []string { return m.taskLogLines(id, box) }})
	m.top().scroll = max(len(lines)-m.tableHeight(), 0)
	return m, cmd
}
