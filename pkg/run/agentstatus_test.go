package run

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// statusBox is a home directory set up as a box's, by
// AgentStatusSetupScript run under sh. sh runs a script there, with stdin
// on its standard input when given (a hook's JSON).
func statusBox(t *testing.T) (home string, sh func(script string, stdin ...string)) {
	t.Helper()
	home = t.TempDir()
	sh = func(script string, stdin ...string) {
		t.Helper()
		cmd := exec.Command("sh", "-c", script)
		cmd.Stdin = strings.NewReader(strings.Join(stdin, ""))
		cmd.Env = append(os.Environ(), "HOME="+home)
		if out, err := cmd.CombinedOutput(); err != nil || len(out) > 0 {
			t.Fatalf("%s: %v: %s", script, err, out)
		}
	}
	sh(AgentStatusSetupScript())
	return home, sh
}

func readAgentStatus(t *testing.T, home string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, ".boxctl", "agent-status.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]string
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("%s: %v", data, err)
	}
	return v
}

// TestClaudeHooksSayWhatItDoes runs every hook command the box's Claude
// gets, as Claude would, with the hook's JSON on stdin: each leaves the
// status the Board groups it by and the activity its cards show, and
// prints nothing (a hook's output can go into Claude's context).
func TestClaudeHooksSayWhatItDoes(t *testing.T) {
	home, sh := statusBox(t)
	if got := readAgentStatus(t, home)["status"]; got != "idle" {
		t.Fatalf("a new session: %q, want idle (not what an earlier one said)", got)
	}
	var hooks map[string][]struct {
		Matcher string `json:"matcher"`
		Hooks   []struct{ Command string }
	}
	if err := json.Unmarshal(ClaudeStatusHooks(), &hooks); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ event, stdin, status, activity string }{
		{"SessionStart", `{"hook_event_name":"SessionStart"}`, "idle", ""},
		{"UserPromptSubmit", `{"prompt":"fix the test"}`, "working", "thinking"},
		{"PreToolUse", `{"tool_name":"Bash","tool_input":{"command":"go test"}}`, "working", "Bash"},
		{"PreToolUse", `{"tool_name": "mcp__github__create_pr", "tool_input": {}}`, "working", "mcp__github__create_pr"},
		{"PreToolUse", `{"tool_name":"AskUserQuestion","tool_input":{"questions":[]}}`, "blocked", ""},
		{"PostToolUse", `{"tool_name":"Bash","tool_response":"ok"}`, "working", "thinking"},
		{"Notification", `{"message":"Claude needs your permission to use Bash"}`, "blocked", ""},
		{"Stop", `{"stop_hook_active":false}`, "done", ""},
		{"SessionEnd", `{"reason":"exit"}`, "ended", ""},
	} {
		if len(hooks[c.event]) != 1 || len(hooks[c.event][0].Hooks) != 1 {
			t.Fatalf("%s: %+v: one hook an event, or two race over one tool", c.event, hooks[c.event])
		}
		sh(hooks[c.event][0].Hooks[0].Command, c.stdin)
		if got := readAgentStatus(t, home); got["status"] != c.status || got["activity"] != c.activity {
			t.Errorf("%s %s: %v, want %s %q", c.event, c.stdin, got, c.status, c.activity)
		}
	}
	// A Notification for any other reason -- Claude idle a minute after
	// its turn -- must not turn done into blocked.
	if m := hooks["Notification"][0].Matcher; strings.Contains(m, "idle") || m == "" {
		t.Errorf("Notification matcher %q", m)
	}
	if m := hooks["PreToolUse"][0].Matcher; m != "" {
		t.Errorf("PreToolUse matcher %q: every tool says what Claude is at", m)
	}
}

// TestAgentStatusScriptWritesJSON: whatever an error says, the file stays
// JSON the Board can read, and a status that didn't change isn't
// rewritten (a stream would send it again).
func TestAgentStatusScriptWritesJSON(t *testing.T) {
	home, sh := statusBox(t)
	sh(AgentStatusBin + ` done 'it said "no"
and \ left'`)
	if got := readAgentStatus(t, home); got["status"] != "done" || !strings.Contains(got["error"], "no") {
		t.Fatalf("got %v", got)
	}
	sh(AgentStatusBin + ` working`)
	p := filepath.Join(home, ".boxctl", "agent-status.json")
	before, _ := os.Stat(p)
	time.Sleep(10 * time.Millisecond)
	sh(AgentStatusBin + ` working`)
	if after, _ := os.Stat(p); !after.ModTime().Equal(before.ModTime()) {
		t.Error("the same status was written again")
	}
	// The same status at another activity is a change the cards show.
	sh(AgentStatusBin + ` working "" Edit`)
	if got := readAgentStatus(t, home)["activity"]; got != "Edit" {
		t.Errorf("activity %q, want Edit", got)
	}
	sh(AgentStatusBin + ` working`)
	if got := readAgentStatus(t, home)["activity"]; got != "" {
		t.Errorf("activity %q: a call without one clears it", got)
	}
	sh(AgentStatusBin + ` 'bl;ocked$(;'`)
	if got := readAgentStatus(t, home)["status"]; got != "blocked" {
		t.Errorf("status %q: only letters go in", got)
	}
}

// TestOpenCodePluginSaysWhatItDoes loads the OpenCode plugin the box gets
// under node, feeds it OpenCode events, and reads what the same script
// wrote: OpenCode's sessions are grouped on the Board as Claude's are.
func TestOpenCodePluginSaysWhatItDoes(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("no node")
	}
	home, _ := statusBox(t)
	plugin := filepath.Join(home, ".config", "opencode", "plugins", "onctl-status", "index.js")
	// Each case is one thing OpenCode does: an event on its stream, or a
	// tool hook's call (execute.before with the tool's name, execute.after).
	for _, c := range []struct{ kind, name, status, activity string }{
		{"event", "session.execution.started", "working", "thinking"},
		{"event", "permission.asked", "blocked", ""},
		{"event", "permission.replied", "working", "thinking"},
		{"event", "form.created", "blocked", ""},
		{"event", "session.idle", "done", ""},
		{"event", "session.execution.failed", "done", ""},
		{"event", "message.updated", "idle", ""}, // says nothing: the status stays
		{"before", "bash", "working", "bash"},
		{"after", "bash", "working", "thinking"},
	} {
		script := `
const { default: plugin } = await import(process.argv[1])
const [kind, name] = process.argv.slice(2)
const events = kind === "event" ? [{ type: name }] : []
const hooks = {}
const stop = await plugin.setup({
  event: { subscribe: async function* () { yield* events } },
  tool: { hook: async (on, fn) => { hooks[on] = fn; return { dispose() {} } } },
})
if (kind === "before") hooks["execute.before"]({ tool: name, input: {} })
if (kind === "after") hooks["execute.after"]({ tool: name, status: "completed", result: {} })
await new Promise((r) => setTimeout(r, 300))
stop()
`
		cmd := exec.Command("node", "--input-type=module", "-e", script, plugin, c.kind, c.name)
		cmd.Env = append(os.Environ(), "HOME="+home)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %s: %v: %s", c.kind, c.name, err, out)
		}
		if got := readAgentStatus(t, home); got["status"] != c.status || got["activity"] != c.activity {
			t.Errorf("%s %s: %v, want %s %q", c.kind, c.name, got, c.status, c.activity)
		}
		cmd = exec.Command("sh", "-c", AgentStatusBin+" idle")
		cmd.Env = append(os.Environ(), "HOME="+home)
		_ = cmd.Run()
	}
}

// TestParseStatusAgentSays: what the agent says of itself decides the
// Board's group, so a session in tmux, which herdr can't see into, needs
// you too; but not once its session is gone, and an unattended run's own
// status still has the last word.
func TestParseStatusAgentSays(t *testing.T) {
	const blocked = `{"status":"blocked","updated":"x"}`
	for _, c := range []struct{ name, out, want string }{
		{"tmux", "dir=/w\nmux=tmux\nagent=" + blocked, "blocked"},
		{"herdr", "dir=/w\nmux=herdr\nherdr=" + `{"result":{"workspaces":[{"label":"claude","agent_status":"working"}]}}` + "\nagent=" + blocked, "blocked"},
		{"herdr session gone", "dir=/w\nmux=herdr\nherdr=\nagent=" + blocked, "stopped"},
		{"agent ended", "dir=/w\nmux=tmux\nagent=" + `{"status":"ended"}`, "stopped"},
		{"not started", "dir=/w\nagent=" + blocked, "not started"},
		{"nothing said", "dir=/w\nmux=tmux\nagent=", "tmux"},
	} {
		got, ok := ParseStatus("b", c.out)
		if !ok || got.Status != c.want {
			t.Errorf("%s: %q, want %q", c.name, got.Status, c.want)
		}
	}
	if !strings.Contains(StatusScript(), "agent=$(cat "+AgentStatusFile) {
		t.Error("StatusScript doesn't read the agent's status")
	}
	// What the agent is at comes with its status, for the Board's cards.
	got, _ := ParseStatus("b", "dir=/w\nmux=tmux\nagent="+`{"status":"working","error":"","activity":"Edit","updated":"x"}`)
	if got.Activity != "Edit" || got.Status != "working" {
		t.Errorf("activity %q, status %q, want Edit, working", got.Activity, got.Status)
	}
}

// The Board stops asking a box over ssh once the box tells it: the stream
// has to say the status when it is opened (the Board may have just
// started) and again as soon as the agent's changes, not at the next
// poll.
func TestStatusWatchSaysAChangeAtOnce(t *testing.T) {
	home, sh := statusBox(t)
	// StatusScript reads /root's files, which only a box has: stand in for
	// it with the part that changes here.
	all := filepath.Join(home, ".boxctl", "bin", "onctl-status-all")
	if err := os.WriteFile(all, []byte(`echo "dir=/root/web"; echo "agent=$(cat "$HOME/.boxctl/agent-status.json")"`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	watch := exec.Command("sh", filepath.Join(home, ".boxctl", "bin", "onctl-status-watch"))
	watch.Env = append(os.Environ(), "HOME="+home)
	out, err := watch.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := watch.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = watch.Process.Kill(); _ = watch.Wait() })

	frames := make(chan string)
	go func() {
		var frame []string
		lines := bufio.NewScanner(out)
		for lines.Scan() {
			if lines.Text() == StatusFrameEnd {
				frames <- strings.Join(frame, "\n")
				frame = nil
				continue
			}
			frame = append(frame, lines.Text())
		}
	}()
	next := func() string {
		t.Helper()
		select {
		case raw := <-frames:
			return raw
		case <-time.After(5 * time.Second): // well before the 15 seconds it repeats itself after
			t.Fatal("the stream said nothing")
			return ""
		}
	}
	if r, ok := ParseStatus("b", next()); !ok || r.Dir != "/root/web" || r.Said == "" {
		t.Fatalf("on opening: %+v", r)
	}
	sh(`"$HOME/.boxctl/bin/onctl-status" blocked`)
	if raw := next(); !strings.Contains(raw, `"status":"blocked"`) {
		t.Fatalf("after the agent was blocked: %q", raw)
	}
}

// The agent's word that its task is finished is a thing apart from its
// turn ending: onctl-task-done says it, the status script reports it, and
// it holds across the agent's later tool calls and its turn's end -- until
// you ask for something more, or a new session starts on the box.
func TestTaskDoneIsSaidUntilYouAskForMore(t *testing.T) {
	home, sh := statusBox(t)
	if err := os.WriteFile(filepath.Join(home, ".boxctl", "project"), []byte(home), 0o600); err != nil {
		t.Fatal(err)
	}
	said := func() bool {
		t.Helper()
		cmd := exec.Command("sh", "-c", strings.ReplaceAll(StatusScript(), ProjectMarker, "$HOME/.boxctl/project"))
		cmd.Env = append(os.Environ(), "HOME="+home)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		r, ok := ParseStatus("b", string(out))
		if !ok {
			t.Fatalf("no project in %s", out)
		}
		return r.TaskDone
	}
	if said() {
		t.Fatal("a new box says its task is done")
	}
	cmd := exec.Command("sh", "-c", TaskDoneBin)
	cmd.Env = append(os.Environ(), "HOME="+home)
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "Noted") {
		t.Fatalf("onctl-task-done: %v: %q: the agent has to see that it worked", err, out)
	}
	sh(AgentStatusBin + ` working "" thinking`) // PostToolUse, after the command
	sh(AgentStatusBin + ` done`)                // Stop
	if !said() {
		t.Fatal("the agent said so, and its turn ending took it back")
	}
	sh(AgentStatusBin + ` prompt`) // UserPromptSubmit: you asked for more
	if said() {
		t.Fatal("still done after your next prompt")
	}
	if v := readAgentStatus(t, home); v["status"] != "working" || v["activity"] != "thinking" {
		t.Fatalf("a prompt is the agent at work, thinking: %v", v)
	}
	cmd = exec.Command("sh", "-c", TaskDoneBin)
	cmd.Env = append(os.Environ(), "HOME="+home)
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	sh(AgentStatusSetupScript()) // a new session on a kept box
	if said() {
		t.Fatal("a new session starts with the last one's done")
	}
}
