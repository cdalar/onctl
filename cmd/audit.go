package cmd

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/cloud"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/spf13/viper"
)

// The audit log: one JSON line per event of onctl agent's runs, in a file
// on this machine (audit.file; none without it). run.start is written
// before the agent starts, and a run that can't be recorded doesn't start.
// What the agent did is on its box, so run.command and run.end follow when
// the run is seen finished (onctl agent status), or else before onctl
// destroys the box. They are the box's own account: the agent is root
// there. What sandbox-proxy logs isn't in the box's hands.

const (
	auditStart   = "run.start"
	auditCommand = "run.command"
	auditEnd     = "run.end"

	auditMaxCommands = 10000
	auditMaxText     = 4096     // runes of one command
	auditMaxLine     = 16 << 20 // bytes of one of the agent's JSON lines
)

// auditTimeout bounds reading a run from its box: destroying the box waits
// for it. A variable for tests.
var auditTimeout = 45 * time.Second

// auditRun is what every event of a run has.
type auditRun struct {
	RunID    string   `json:"run_id"`
	Provider string   `json:"provider"`
	Box      string   `json:"box"`
	Agent    string   `json:"agent"`
	Attended bool     `json:"attended"`
	Repos    []string `json:"repos,omitempty"`
	Branch   string   `json:"branch,omitempty"`
}

type auditEvent struct {
	Time     string `json:"time"` // when it was recorded
	Event    string `json:"event"`
	User     string `json:"user"`
	SudoUser string `json:"sudo_user,omitempty"` // who ran sudo, when User is root
	Host     string `json:"host"`
	auditRun

	// run.start
	Task   string `json:"task,omitempty"` // --task, or an attended run's --prompt
	Issue  int    `json:"issue,omitempty"`
	PR     int    `json:"pr,omitempty"`
	LLM    string `json:"llm,omitempty"`
	Egress string `json:"egress,omitempty"`

	// run.command
	Tool    string `json:"tool,omitempty"`
	Command string `json:"command,omitempty"`
	Failed  bool   `json:"failed,omitempty"`

	// run.end
	Status   string   `json:"status,omitempty"` // done, failed, or what it was when the box went
	PRURLs   []string `json:"pr_urls,omitempty"`
	Finished string   `json:"finished,omitempty"`
	Commands *int     `json:"commands,omitempty"` // how many run.command lines it has
	Error    string   `json:"error,omitempty"`
}

// auditFile is the audit log's path: ONCTL_AUDIT_FILE, else audit.file in
// onctl.yaml; "" for none.
func auditFile() string {
	f := strings.TrimSpace(os.Getenv("ONCTL_AUDIT_FILE"))
	if f == "" {
		f = strings.TrimSpace(viper.GetString("audit.file"))
	}
	if rest, ok := strings.CutPrefix(f, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			f = filepath.Join(home, rest)
		}
	}
	return f
}

// auditOpenDir holds one file per run that has no run.end yet. Beside the
// log and not in it: the log may have been rotated since.
func auditOpenDir() string { return auditFile() + ".open" }

func auditOpenFile(r auditRun) string {
	return filepath.Join(auditOpenDir(), url.PathEscape(r.Box)+"."+r.RunID+".json")
}

var auditMu sync.Mutex

// writeAudit appends the events, all of r, in one write.
func writeAudit(r auditRun, events ...auditEvent) error {
	file := auditFile()
	if file == "" {
		return nil
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	now := time.Now().UTC().Format(time.RFC3339)
	host, _ := os.Hostname()
	who := ""
	if u, err := user.Current(); err == nil {
		who = u.Username
	}
	for _, e := range events {
		e.Time, e.User, e.SudoUser, e.Host, e.auditRun = now, who, os.Getenv("SUDO_USER"), host, r
		if err := enc.Encode(e); err != nil {
			return fmt.Errorf("audit log: %w", err)
		}
	}
	auditMu.Lock()
	defer auditMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return fmt.Errorf("audit log: %w", err)
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("audit log: %w", err)
	}
	_, err = f.Write(b.Bytes())
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("audit log: %w", err)
	}
	return nil
}

// auditRunStart records that a run starts on o's box. An attended one is
// open from here on, until auditBox ends it; an unattended one once it's
// going (openAudit), as a box that fails to set up is destroyed. id is the unattended run's, "" for an attended
// one: coming back to an attended run's box is the same run, started again.
func auditRunStart(o boxrun.Options, id string) (auditRun, error) {
	if auditFile() == "" {
		return auditRun{}, nil
	}
	r := auditRun{RunID: id, Provider: cloudProvider, Box: o.Box, Agent: claudeAgent.Name, Attended: id == "", Repos: o.Repos, Branch: o.Branch}
	if len(r.Repos) == 0 {
		if repo := boxrun.ProjectRepo(o.Dir); repo != "" {
			r.Repos = []string{repo}
		}
	}
	if r.Attended {
		for _, open := range openAudits(r.Box) {
			if open.Attended {
				r.RunID = open.RunID
			}
		}
		if r.RunID == "" {
			b := make([]byte, 6)
			if _, err := rand.Read(b); err != nil {
				return r, err
			}
			r.RunID = hex.EncodeToString(b)
		}
	}
	e := auditEvent{Event: auditStart, Task: claudeTask, Issue: claudeIssue, PR: claudePR, Egress: claudeEgress}
	if r.Attended {
		e.Task = claudePrompt
	}
	if claudeLLM != nil {
		e.LLM = claudeLLM.Base
	}
	if err := writeAudit(r, e); err != nil {
		return r, fmt.Errorf("the run isn't started, as it can't be recorded: %w", err)
	}
	if r.Attended {
		return r, openAudit(r)
	}
	return r, nil
}

// openAudit marks r as having no run.end yet.
func openAudit(r auditRun) error {
	if auditFile() == "" {
		return nil
	}
	raw, err := json.Marshal(r)
	if err == nil {
		err = os.MkdirAll(auditOpenDir(), 0o700)
	}
	if err == nil {
		err = os.WriteFile(auditOpenFile(r), raw, 0o600)
	}
	if err != nil {
		return fmt.Errorf("audit log: how %s's run goes won't be recorded: %w", r.Box, err)
	}
	return nil
}

// openAudits is the runs on box that have no run.end yet.
func openAudits(box string) []auditRun {
	if auditFile() == "" {
		return nil
	}
	entries, err := os.ReadDir(auditOpenDir())
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("[WARN] audit log: %v", err)
		}
		return nil
	}
	var runs []auditRun
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(auditOpenDir(), e.Name()))
		if err != nil {
			continue // ended meanwhile
		}
		var r auditRun
		if err := json.Unmarshal(raw, &r); err != nil {
			log.Printf("[WARN] audit log: %s: %v", e.Name(), err)
			continue
		}
		if r.Box == box && r.Provider == cloudProvider {
			runs = append(runs, r)
		}
	}
	return runs
}

// endAudit writes r's last events and closes it. One that can't be written
// stays open, to be tried again.
func endAudit(r auditRun, events ...auditEvent) {
	if auditFile() == "" {
		return
	}
	if err := writeAudit(r, events...); err != nil {
		log.Printf("[WARN] %s's run isn't recorded: %v", r.Box, err)
		return
	}
	if err := os.Remove(auditOpenFile(r)); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("[WARN] audit log: %v", err)
	}
}

// auditBox records how the open runs on box went, reading them from it:
// the finished ones, or with gone, the box being about to be destroyed, all.
// It never stops the caller; a run that can't be read ends saying why.
func auditBox(ctx context.Context, name string, gone bool) {
	runs := openAudits(name)
	if len(runs) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, auditTimeout)
	defer cancel()
	ssh, err := auditOpenBox(ctx, name)
	if err == nil {
		defer ssh.Close()
		ssh.Stderr = io.Discard
	}
	for _, r := range runs {
		if err != nil {
			if gone {
				endAudit(r, auditEvent{Event: auditEnd, Error: "what it did isn't recorded: " + err.Error()})
			}
			continue
		}
		if events, finished := readRun(ctx, ssh, r); finished || gone {
			endAudit(r, events...)
		}
	}
}

// auditOpenBox opens a running box. One that isn't is left as it is:
// opening it would resume it.
func auditOpenBox(ctx context.Context, name string) (*boxSSH, error) {
	vms, err := listClaudeVMs(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(vms, func(vm claudeVM) bool { return vm.name == name })
	if i < 0 {
		return nil, errors.New("the box isn't there")
	}
	if vms[i].state != "running" {
		return nil, fmt.Errorf("the box is %s", vms[i].state)
	}
	return claudeLogsOpenBox(ctx, name)
}

// readRun reads from its box what r did and how it went; finished is
// whether it's over, which an attended run never is while its box is there.
func readRun(ctx context.Context, ssh *boxSSH, r auditRun) (events []auditEvent, finished bool) {
	end := auditEvent{Event: auditEnd}
	// An attended OpenCode keeps its sessions in a database, not in lines.
	logs := `cat "$HOME"/.claude/projects/*/*.jsonl 2>/dev/null || true`
	if r.Attended && r.Agent != boxrun.Claude.Name {
		end.Error = "the commands of an attended " + r.Agent + " session aren't recorded"
		return []auditEvent{end}, false
	}
	if !r.Attended {
		dir := boxrun.TaskDir(r.RunID)
		logs = "cat " + shellQuote(dir+"/claude.log")
		raw, err := ssh.Output(ctx, "cat "+shellQuote(dir+"/status.json"))
		var st *boxrun.ReportedStatus
		if err == nil {
			st, err = boxrun.ParseReportedStatus(raw)
		}
		switch {
		case err != nil:
			end.Error = "reading the run's status: " + err.Error()
		case st != nil:
			finished = taskFinished(st)
			end.Status, end.Error = auditText(st.Status), auditText(st.Error)
			if finished {
				end.Finished = auditText(st.Updated)
			}
			for _, u := range append([]string{st.PRURL}, st.PRURLs...) {
				if len(end.PRURLs) < len(r.Repos)+1 && !slices.Contains(end.PRURLs, u) && boxrun.IsPRURL(u, strings.Join(r.Repos, ",")) {
					end.PRURLs = append(end.PRURLs, u)
				}
			}
		}
	}
	c := &commandReader{byID: map[string]int{}}
	if err := ssh.StreamTo(ctx, logs, c); err != nil {
		end.Error = strings.TrimPrefix(end.Error+"; reading its commands: "+err.Error(), "; ")
	}
	c.line() // a last one without a newline
	if c.dropped > 0 {
		end.Error = strings.TrimPrefix(fmt.Sprintf("%s; %d more commands or lines left out", end.Error, c.dropped), "; ")
	}
	n := len(c.events)
	end.Commands = &n
	return append(c.events, end), finished
}

// commandReader picks the agent's tool calls out of its JSON lines: the
// log of an unattended run, or Claude's transcripts. What it keeps is
// bounded, as the box decides what it's sent.
type commandReader struct {
	buf     []byte
	skip    bool // the rest of a line over auditMaxLine
	events  []auditEvent
	byID    map[string]int // Claude's tool call -> its event
	dropped int
}

func (c *commandReader) Write(p []byte) (int, error) {
	n := len(p)
	for {
		i := bytes.IndexByte(p, '\n')
		part := p
		if i >= 0 {
			part = p[:i]
		}
		if !c.skip && len(c.buf)+len(part) > auditMaxLine {
			c.skip, c.buf = true, nil
			c.dropped++
		}
		if !c.skip {
			c.buf = append(c.buf, part...)
		}
		if i < 0 {
			return n, nil
		}
		c.line()
		p = p[i+1:]
	}
}

func (c *commandReader) line() {
	line := c.buf
	c.buf, c.skip = c.buf[:0], false
	if len(line) == 0 || line[0] != '{' {
		return
	}
	var oc openCodeEvent
	if json.Unmarshal(line, &oc) == nil && oc.SessionID != "" && oc.Type == "tool_use" {
		st := oc.Part.State
		c.add("", oc.Part.Tool, toolInput(st.Input), st.Status == "error" || st.Metadata.Metadata.Exit != 0)
		return
	}
	var ev logEvent
	if json.Unmarshal(line, &ev) != nil || (ev.Type != "assistant" && ev.Type != "user") {
		return
	}
	var blocks []logBlock
	if json.Unmarshal(ev.Message.Content, &blocks) != nil {
		return
	}
	for _, b := range blocks {
		switch b.Type {
		case "tool_use":
			c.add(b.ID, b.Name, toolInput(b.Input), false)
		case "tool_result":
			if i, ok := c.byID[b.ToolUseID]; ok {
				c.events[i].Failed = b.IsError
			}
		}
	}
}

func (c *commandReader) add(id, tool, command string, failed bool) {
	if _, seen := c.byID[id]; seen {
		return // a resumed session's transcript repeats the first one's
	}
	if len(c.events) >= auditMaxCommands {
		c.dropped++
		return
	}
	if id != "" {
		c.byID[id] = len(c.events)
	}
	c.events = append(c.events, auditEvent{Event: auditCommand, Tool: auditText(tool), Command: auditText(command), Failed: failed})
}

// auditText is s, cut to auditMaxText.
func auditText(s string) string {
	if r := []rune(s); len(r) > auditMaxText {
		return string(r[:auditMaxText-1]) + "…"
	}
	return s
}

// newBoxClient is p's Client, whose Destroy records the runs on a box first.
func newBoxClient(p cloud.CloudProviderInterface) *box.Client {
	c := box.Wrap(cloudProvider, p)
	c.BeforeDestroy = beforeDestroy
	return c
}

// beforeDestroy is set in init: auditBox opens the box through a Client.
var beforeDestroy func(name string)

func init() {
	beforeDestroy = func(name string) { auditBox(context.Background(), name, true) }
}
