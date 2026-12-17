package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode"
)

// logFormatter turns `claude -p --output-format stream-json` lines into
// readable text. It is an io.Writer fed the raw stream in any chunking;
// lines that aren't Claude's events (status.json, the blank line before
// the final status) pass through unchanged, and Claude's events this
// doesn't know (rate_limit_event, hooks, anything newer) are dropped.
//
// Tool calls that run together all come before any of their results, so
// a result is labelled with its call's tool (tools, by tool_use id). The
// final result line repeats Claude's last text; lastText drops that.
//
// OpenCode's events (opencode run --format json) have their own shape, told
// apart by sessionID: see formatOpenCode.
type logFormatter struct {
	w        io.Writer
	buf      []byte
	tools    map[string]string
	lastText string
	color    bool // ANSI styling, for a terminal
}

// paint wraps s in an ANSI style when colour is on.
func (f *logFormatter) paint(code, s string) string {
	if !f.color {
		return s
	}
	return "\033[" + code + "m" + s + "\033[0m"
}

func (f *logFormatter) Write(p []byte) (int, error) {
	f.buf = append(f.buf, p...)
	for {
		i := bytes.IndexByte(f.buf, '\n')
		if i < 0 {
			return len(p), nil
		}
		line := string(f.buf[:i])
		f.buf = f.buf[i+1:]
		if _, err := io.WriteString(f.w, f.formatLine(line)); err != nil {
			return len(p), err
		}
	}
}

// Flush writes a final line that had no newline.
func (f *logFormatter) Flush() error {
	if len(f.buf) == 0 {
		return nil
	}
	line := string(f.buf)
	f.buf = nil
	_, err := io.WriteString(f.w, f.formatLine(line))
	return err
}

type logEvent struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	SessionID string `json:"session_id"`
	Model     string `json:"model"`
	Message   struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	Result     string  `json:"result"`
	IsError    bool    `json:"is_error"`
	DurationMS int64   `json:"duration_ms"`
	NumTurns   int     `json:"num_turns"`
	CostUSD    float64 `json:"total_cost_usd"`
}

type logBlock struct {
	Type      string                 `json:"type"`
	Text      string                 `json:"text"`
	ID        string                 `json:"id"`
	Name      string                 `json:"name"`
	Input     map[string]interface{} `json:"input"`
	ToolUseID string                 `json:"tool_use_id"`
	Content   json.RawMessage        `json:"content"`
	IsError   bool                   `json:"is_error"`
}

// formatLine renders one line, newline included.
func (f *logFormatter) formatLine(line string) string {
	raw := plain(line) + "\n"
	if !strings.HasPrefix(strings.TrimSpace(line), "{") {
		return raw
	}
	var ev logEvent
	if json.Unmarshal([]byte(line), &ev) != nil || ev.Type == "" {
		return raw
	}
	var oc openCodeEvent
	if json.Unmarshal([]byte(line), &oc) == nil && oc.SessionID != "" {
		return f.formatOpenCode(oc)
	}
	switch ev.Type {
	case "system":
		if ev.Subtype == "init" {
			return f.paint("1;36", fmt.Sprintf("── session started (%s)", plain(ev.Model))) + "\n"
		}
		return ""
	case "assistant", "user":
		var blocks []logBlock
		if json.Unmarshal(ev.Message.Content, &blocks) != nil {
			return "" // a user turn that is plain text
		}
		var b strings.Builder
		for _, bl := range blocks {
			switch bl.Type {
			case "text":
				if t := strings.TrimSpace(plain(bl.Text)); t != "" {
					b.WriteString(t + "\n")
					f.lastText = t
				}
			case "tool_use":
				if f.tools == nil {
					f.tools = map[string]string{}
				}
				f.tools[bl.ID] = plain(bl.Name)
				fmt.Fprintf(&b, "%s %s %s\n", f.paint("36", "▶"), f.paint("1", f.tools[bl.ID]), f.paint("2", toolSummary(bl.Input)))
			case "tool_result":
				mark := "  " + f.paint("32", "✔") + " "
				if bl.IsError {
					mark = "  " + f.paint("31", "✘") + " "
				}
				if name := f.tools[bl.ToolUseID]; name != "" {
					mark += f.paint("1", name) + ": "
				}
				b.WriteString(mark + f.paint("2", truncateLine(resultText(bl.Content), 200)) + "\n")
			}
		}
		return b.String()
	case "result":
		mark, code := "✔", "1;32"
		if ev.IsError || (ev.Subtype != "" && ev.Subtype != "success") {
			mark, code = "✘", "1;31"
		}
		s := f.paint(code, fmt.Sprintf("── %s %s after %d turns, %ds, $%.2f", mark, plain(ev.Subtype), ev.NumTurns, ev.DurationMS/1000, ev.CostUSD)) + "\n"
		if t := strings.TrimSpace(plain(ev.Result)); t != "" && t != f.lastText {
			s += t + "\n"
		}
		return s
	}
	if ev.SessionID != "" {
		return "" // one of Claude's events, just not one worth showing
	}
	return raw
}

// openCodeEvent is a line of opencode run --format json: a finished tool
// call with its result, a piece of text, or an error. There is none at the
// end of the run.
type openCodeEvent struct {
	Type      string `json:"type"`
	SessionID string `json:"sessionID"`
	Part      struct {
		Text  string `json:"text"`
		Tool  string `json:"tool"`
		State struct {
			Status string                 `json:"status"`
			Input  map[string]interface{} `json:"input"`
			Output string                 `json:"output"`
			Error  json.RawMessage        `json:"error"`
			// Metadata has a shell command's exit status: one that failed is
			// "completed" all the same.
			Metadata struct {
				Metadata struct {
					Exit int `json:"exit"`
				} `json:"metadata"`
			} `json:"metadata"`
		} `json:"state"`
	} `json:"part"`
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

// formatOpenCode renders one of OpenCode's events like Claude's.
func (f *logFormatter) formatOpenCode(ev openCodeEvent) string {
	switch ev.Type {
	case "text":
		if t := strings.TrimSpace(plain(ev.Part.Text)); t != "" {
			return t + "\n"
		}
	case "tool_use":
		st := ev.Part.State
		mark, result := f.paint("32", "✔"), st.Output
		if st.Status == "error" {
			result = resultError(st.Error)
		}
		if st.Status == "error" || st.Metadata.Metadata.Exit != 0 {
			mark = f.paint("31", "✘")
		}
		name := f.paint("1", plain(ev.Part.Tool))
		return fmt.Sprintf("%s %s %s\n  %s %s: %s\n", f.paint("36", "▶"), name, f.paint("2", toolSummary(st.Input)),
			mark, name, f.paint("2", truncateLine(result, 200)))
	case "error":
		return f.paint("1;31", "── ✘ "+truncateLine(ev.Error.Type+": "+ev.Error.Message, 400)) + "\n"
	}
	return "" // a step's start or end, or something newer
}

// resultError is a failed tool call's error: a string, or an object with a
// message.
func resultError(c json.RawMessage) string {
	var s string
	if json.Unmarshal(c, &s) == nil {
		return s
	}
	var e struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(c, &e) == nil && e.Message != "" {
		return e.Message
	}
	return string(c)
}

// toolSummary is a tool call's input on one line: the argument people
// recognise (command, path, pattern) if there is one, else all of them.
func toolSummary(in map[string]interface{}) string {
	return truncateLine(toolInput(in), 200)
}

// toolInput is toolSummary's, whole.
func toolInput(in map[string]interface{}) string {
	for _, k := range []string{"command", "file_path", "path", "pattern", "url", "description"} {
		if v, ok := in[k].(string); ok {
			return v
		}
	}
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%v", k, in[k]))
	}
	return strings.Join(parts, " ")
}

// resultText is a tool result's text: a string, or a list of text blocks.
func resultText(c json.RawMessage) string {
	var s string
	if json.Unmarshal(c, &s) == nil {
		return s
	}
	var blocks []logBlock
	if json.Unmarshal(c, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, " ")
}

// truncateLine flattens s to one line of at most n runes.
func truncateLine(s string, n int) string {
	s = strings.Join(strings.Fields(plain(s)), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// plain is s without control characters, tabs and newlines aside. What
// a run read (an issue, a file, a command's output) comes back in its
// log, and json.Unmarshal turns \u001b into ESC: none of it may drive
// the terminal.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\t' && r != '\n' {
			return -1
		}
		return r
	}, s)
}
