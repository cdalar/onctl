package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/cdalar/onctl/pkg/board"
	tea "github.com/charmbracelet/bubbletea"
)

// a on a task's details page: what its box asked of the network, as
// sandbox-proxy recorded it. The proxy keeps one audit log for the whole
// host, with the box's name as `sandbox`; this page is that file's lines
// for the task's box, newest last. It is read-only and host-side: a host
// without the file (no proxy, or not root) gets a line saying so.

// proxyAuditFile is sandbox-proxy's audit_log (onctl host install's default).
var proxyAuditFile = "/var/log/sandbox-proxy/audit.jsonl"

// proxyAuditTail is the most bytes read from the end of the file: the
// log is the host's, and grows without end.
const proxyAuditTail = 16 << 20

// proxyAuditMax is the most requests the page shows: the newest.
const proxyAuditMax = 2000

// proxyRequest is one request of a box, as the proxy's audit log has it.
// The proxy's field names are read loosely: the first one present counts.
type proxyRequest struct {
	at       time.Time
	decision string // allow, deny...
	method   string
	target   string // host and path
	status   string
	reason   string
}

// readProxyAudit reads the requests of sandbox box from the end of the
// file at path: at most proxyAuditMax, oldest first. A missing file is
// an error the caller can show.
func readProxyAudit(path, box string) ([]proxyRequest, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := tailOf(f, proxyAuditTail)
	if err != nil {
		return nil, err
	}
	var out []proxyRequest
	for _, line := range bytes.Split(data, []byte("\n")) {
		if r, ok := proxyRequestIn(line, box); ok {
			out = append(out, r)
		}
	}
	if len(out) > proxyAuditMax {
		out = out[len(out)-proxyAuditMax:]
	}
	return out, nil
}

// tailOf is the last n bytes of f, from the start of a line.
func tailOf(f *os.File, n int64) ([]byte, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	skipped := info.Size() > n
	if skipped {
		if _, err := f.Seek(-n, io.SeekEnd); err != nil {
			return nil, err
		}
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	if i := bytes.IndexByte(data, '\n'); skipped && i >= 0 {
		data = data[i+1:] // the first line is cut
	}
	return data, nil
}

// proxyRequestIn is the request line says, when it is box's.
func proxyRequestIn(line []byte, box string) (proxyRequest, bool) {
	if box == "" || len(line) == 0 || line[0] != '{' {
		return proxyRequest{}, false
	}
	var m map[string]any
	if json.Unmarshal(line, &m) != nil || proxyField(m, "sandbox") != box {
		return proxyRequest{}, false
	}
	r := proxyRequest{
		decision: proxyField(m, "decision", "action", "verdict", "result"),
		method:   proxyField(m, "method"),
		status:   proxyField(m, "status", "status_code"),
		reason:   proxyField(m, "reason", "rule", "error"),
	}
	r.at, _ = time.Parse(time.RFC3339Nano, proxyField(m, "time", "ts", "timestamp"))
	r.target = proxyField(m, "url")
	if r.target == "" {
		r.target = proxyField(m, "host") + proxyField(m, "path")
	}
	return r, true
}

// proxyField is the first of keys m has as text or a number.
func proxyField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if v != "" {
				return v
			}
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		}
	}
	return ""
}

// taskAuditLines is the page for task id's box.
func taskAuditLines(id int, box string) []string {
	if box == "" {
		return []string{fmt.Sprintf("#%d hasn't been on a box yet: nothing was asked of the network.", id)}
	}
	reqs, err := readProxyAudit(proxyAuditFile, box)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{proxyAuditFile + " isn't there: this host keeps no sandbox-proxy log (--egress proxy)."}
		}
		return []string{"can't read " + proxyAuditFile + ": " + err.Error()}
	}
	if len(reqs) == 0 {
		return []string{"No request of " + box + " in " + proxyAuditFile + "."}
	}
	return auditPage(box, reqs)
}

// auditGroup is the same request made n times in the same second.
type auditGroup struct {
	proxyRequest
	n int
}

// groupRequests folds neighbours that are the same request in the same
// second into one, counted, so a burst of retries is one line.
func groupRequests(reqs []proxyRequest) []auditGroup {
	var out []auditGroup
	for _, r := range reqs {
		if n := len(out); n > 0 {
			g := &out[n-1]
			same := g.at.Unix() == r.at.Unix() && g.decision == r.decision && g.method == r.method &&
				g.target == r.target && g.status == r.status && g.reason == r.reason
			if same {
				g.n++
				continue
			}
		}
		out = append(out, auditGroup{r, 1})
	}
	return out
}

// isDenied is whether the proxy refused the request.
func (r proxyRequest) isDenied() bool {
	return strings.HasPrefix(strings.ToLower(r.decision), "deny")
}

// auditPage draws the requests: a header with the allowed and denied
// counts, then a line per group, denied ones in red, allowed in green.
func auditPage(box string, reqs []proxyRequest) []string {
	denied := 0
	for _, r := range reqs {
		if r.isDenied() {
			denied++
		}
	}
	red, green := k9s.state["failed"], k9s.state["running"]
	head := k9s.title.Render(box) + k9s.dim.Render(fmt.Sprintf("  %d requests  ", len(reqs))) +
		green.Render(fmt.Sprintf("✔ %d allowed", len(reqs)-denied))
	if denied > 0 {
		head += "  " + red.Bold(true).Render(fmt.Sprintf("✖ %d denied", denied))
	}
	lines := []string{head, ""}
	day := ""
	for _, g := range groupRequests(reqs) {
		if d := g.at.Local().Format("Mon 2 Jan 2006"); !g.at.IsZero() && d != day {
			if day != "" {
				lines = append(lines, "")
			}
			lines = append(lines, k9s.dim.Render("── "+d+" ──"))
			day = d
		}
		when := "--:--:--"
		if !g.at.IsZero() {
			when = g.at.Local().Format("15:04:05")
		}
		mark, style := green.Render("✔"), k9s.text
		if g.isDenied() {
			mark, style = red.Render("✖"), red
		}
		line := k9s.dim.Render(when) + " " + mark + " " + style.Render(fmt.Sprintf("%-6s%s", g.method, g.target))
		if g.status != "" {
			line += "  " + style.Render(g.status)
		}
		if g.n > 1 {
			line += "  " + k9s.count.Render(fmt.Sprintf("×%d", g.n))
		}
		if g.reason != "" {
			line += "  " + k9s.dim.Render("("+g.reason+")")
		}
		lines = append(lines, line)
	}
	return lines
}

// openTaskAudit is a on t's details page: the proxy's audit log for its
// box, opened at its end.
func (m tuiModel) openTaskAudit(t board.Task) (tea.Model, tea.Cmd) {
	id, box := t.ID, t.Box
	lines := taskAuditLines(id, box)
	m.push(page{kind: pageText, title: fmt.Sprintf("#%d audit", id), lines: lines, tail: true,
		refresh: func(*tuiModel) []string { return taskAuditLines(id, box) }})
	m.top().scroll = max(len(lines)-m.tableHeight(), 0)
	return m, nil
}
