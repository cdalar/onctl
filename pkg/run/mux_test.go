package run

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// fakeHerdr puts a herdr on PATH that logs its calls to the returned
// file and answers like herdr 0.9.5 does: `workspace list` fails until
// `server` has run, then lists the workspaces `workspace create` made,
// labeled and working; `workspace create` returns its root pane. A setsid
// goes with it, for a machine without one (macOS).
func fakeHerdr(t *testing.T) (log string) {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
d=` + dir + `
echo "$@" >>"$d/log"
case "$1 $2" in
"workspace list")
  [ -f "$d/up" ] || { echo '{"error":{"code":"server_not_running"}}' >&2; exit 1; }
  ws=""; n=0
  for l in $(cat "$d/labels" 2>/dev/null); do
    n=$((n+1)); ws="$ws${ws:+,}{\"active_tab_id\":\"w$n:t1\",\"agent_status\":\"working\",\"focused\":true,\"label\":\"$l\",\"number\":$n,\"pane_count\":1,\"tab_count\":1,\"workspace_id\":\"w$n\"}"
  done
  printf '{"id":"cli:workspace:list","result":{"type":"workspace_list","workspaces":[%s]}}\n' "$ws" ;;
"server ") touch "$d/up"; sleep "${FAKE_HERDR_SERVER_SECS:-0}" ;;
"workspace focus") [ "${3#w}" -le "$(wc -l <"$d/labels")" ] 2>/dev/null || { echo "no workspace $3" >&2; exit 1; } ;;
"workspace close") grep -v "^$(sed -n "${3#w}p" "$d/labels")$" "$d/labels" >"$d/labels.new"; mv "$d/labels.new" "$d/labels" ;;
"workspace create")
  [ -f "$d/slow" ] && sleep 0.5
  while [ $# -gt 0 ]; do [ "$1" = --label ] && l=$2; shift; done
  echo "$l" >>"$d/labels"; n=$(wc -l <"$d/labels" | tr -d ' ')
  printf '{"id":"cli:workspace:create","result":{"root_pane":{"agent_status":"unknown","cwd":"/x","focused":true,"pane_id":"w%s:p1","tab_id":"w%s:t1","workspace_id":"w%s"},"type":"workspace_created"}}\n' "$n" "$n" "$n" ;;
esac
`
	for name, body := range map[string]string{"herdr": script, "setsid": "#!/bin/sh\nexec \"$@\"\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return filepath.Join(dir, "log")
}

// boxPaths points the box-side paths at a temporary directory for one
// test.
func boxPaths(t *testing.T) (marker, runDir string) {
	t.Helper()
	dir := t.TempDir()
	marker, runDir = filepath.Join(dir, "boxctl", "mux"), filepath.Join(dir, "run")
	oldMarker, oldRunDir := MuxMarker, RunDir
	MuxMarker, RunDir = marker, runDir
	t.Cleanup(func() { MuxMarker, RunDir = oldMarker, oldRunDir })
	return marker, runDir
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestHerdrStart runs the herdr start script for real against a fake
// herdr: the first start brings the server up, makes the session's
// workspace in its directory and types the command into it; the second
// finds the workspace and only focuses it; both attach. The pane only
// runs the command: a box here outlives its runs, so the server is left
// to the box's other sessions when Claude exits.
func TestHerdrStart(t *testing.T) {
	log := fakeHerdr(t)
	marker, runDir := boxPaths(t)
	s := NewWorkspace("/w/my app", "")
	line := `exec claude 'fix "it"'`
	start := func(detached bool) string {
		out, err := exec.Command("sh", "-c", (Herdr{}).Start(s, line, detached)).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return readFile(t, log)
	}

	calls := start(false)
	if got := readFile(t, marker); got != "herdr" {
		t.Errorf("marker: %q", got)
	}
	if got := readFile(t, filepath.Join(runDir, "claude.cmd")); got != line+"\n" {
		t.Errorf("command file: %q", got)
	}
	for _, want := range []string{
		"server\n",
		"integration install claude\n",
		"workspace create --cwd /w/my app --label claude --focus\n",
		"pane run w1:p1 exec sh " + ShellQuote(runDir+"/claude.cmd") + "\n",
	} {
		if !strings.Contains(calls, want) {
			t.Errorf("first start: no %q in:\n%s", want, calls)
		}
	}
	if strings.Contains(calls, "server stop") {
		t.Errorf("the server must outlive the session:\n%s", calls)
	}
	if !strings.HasSuffix(calls, "\n\n") { // `exec herdr`: the client, no arguments
		t.Errorf("first start doesn't end attached:\n%s", calls)
	}

	calls = strings.TrimPrefix(start(false), calls)
	if strings.Contains(calls, "workspace create") || !strings.Contains(calls, "workspace focus w1\n") || !strings.HasSuffix(calls, "\n\n") {
		t.Errorf("second start should only focus and attach:\n%s", calls)
	}
}

// TestHerdrStartEphemeral: an ephemeral run deletes its box once Claude
// exits, so the attached client must return then -- the pane stops the
// server after Claude. Detached (a kept box) it doesn't.
func TestHerdrStartEphemeral(t *testing.T) {
	log := fakeHerdr(t)
	_, runDir := boxPaths(t)
	s := NewWorkspace("/w/app", "")
	s.Ephemeral = true
	out, err := exec.Command("sh", "-c", (Herdr{}).Start(s, "exec claude", false)).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	stopFile := runDir + "/claude.stop"
	pane := "sh " + ShellQuote(runDir+"/claude.cmd") + "; [ ! -e " + ShellQuote(stopFile) + " ] || herdr server stop"
	if calls := readFile(t, log); !strings.Contains(calls, "pane run w1:p1 "+pane+"\n") {
		t.Errorf("ephemeral pane:\n%s", calls)
	}
	// Claude exiting (here: claude not found) runs the rest of the pane.
	if out, err := exec.Command("sh", "-c", pane).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if !strings.HasSuffix(readFile(t, log), "server stop\n") {
		t.Error("ephemeral pane must stop the server after Claude, so the attached client returns and the box can go")
	}
	// A run that detaches keeps its box and removes the stop file
	// (herdrStopFile): the box's other sessions must outlive this one.
	if err := os.Remove(stopFile); err != nil {
		t.Fatal(err)
	}
	before := readFile(t, log)
	_ = exec.Command("sh", "-c", pane).Run()
	if strings.Contains(strings.TrimPrefix(readFile(t, log), before), "server stop") {
		t.Error("a kept box's pane stopped herdr's server, killing its other sessions")
	}
	log = fakeHerdr(t)
	_, runDir = boxPaths(t)
	if out, err := exec.Command("sh", "-c", (Herdr{}).Start(s, "exec claude", true)).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if calls := readFile(t, log); strings.Contains(calls, "server stop") || !strings.Contains(calls, "pane run w1:p1 exec sh "+ShellQuote(runDir+"/claude.cmd")+"\n") {
		t.Errorf("a detached start must leave the server running:\n%s", calls)
	}
	if _, err := os.Stat(runDir + "/claude.stop"); err == nil {
		t.Error("a detached start made a stop file")
	}
}

// TestHerdrStartConcurrent: two runs starting the same session at once
// must make one workspace between them -- two would be two Claudes in
// one directory, under a label focus can't take. (Needs flock, as boxes
// have; macOS doesn't.)
func TestHerdrStartConcurrent(t *testing.T) {
	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("no flock here")
	}
	log := fakeHerdr(t)
	boxPaths(t)
	if err := os.WriteFile(filepath.Join(filepath.Dir(log), "slow"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	script := (Herdr{}).Start(NewWorkspace("/w/app", ""), "exec claude", true)
	errs := make(chan error, 2)
	for range 2 {
		go func() {
			out, err := exec.Command("sh", "-c", script).CombinedOutput()
			if err != nil {
				err = fmt.Errorf("%v: %s", err, out)
			}
			errs <- err
		}()
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	if n := strings.Count(readFile(t, log), "workspace create"); n != 1 {
		t.Errorf("%d workspaces made for one session:\n%s", n, readFile(t, log))
	}
}

// TestHerdrStartDuplicateLabel: a box that has two workspaces under one
// label already (from before the lock) attaches to the first, rather
// than failing on every attach until one is closed by hand.
func TestHerdrStartDuplicateLabel(t *testing.T) {
	log := fakeHerdr(t)
	boxPaths(t)
	d := filepath.Dir(log)
	for name, body := range map[string]string{"up": "", "labels": "claude\nclaude\n"} {
		if err := os.WriteFile(filepath.Join(d, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, err := exec.Command("sh", "-c", (Herdr{}).Start(NewWorkspace("/w/app", ""), "exec claude", true)).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if calls := readFile(t, log); !strings.Contains(calls, "workspace focus w1\n") || strings.Contains(calls, "workspace create") {
		t.Errorf("should focus the first workspace:\n%s", calls)
	}
}

// TestHerdrStartDetached: a detached start makes a worktree's herdr workspace
// under its session's label and doesn't attach.
func TestHerdrStartDetached(t *testing.T) {
	log := fakeHerdr(t)
	_, runDir := boxPaths(t)
	s := NewWorkspace("/w/app", "auth")
	out, err := exec.Command("sh", "-c", (Herdr{}).Start(s, "exec claude", true)).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	calls := readFile(t, log)
	if !strings.Contains(calls, "--label claude-auth --focus\n") || !strings.Contains(calls, "pane run w1:p1 exec sh "+ShellQuote(runDir+"/claude-auth.cmd")+"\n") {
		t.Errorf("worktree session:\n%s", calls)
	}
	if strings.HasSuffix(calls, "\n\n") {
		t.Errorf("detached start attaches:\n%s", calls)
	}
}

func TestHerdrRunningAndList(t *testing.T) {
	s := NewWorkspace("/w/app", "")
	if got := (Herdr{}).Running(s); !strings.Contains(got, `'"label":"claude"'`) {
		t.Error(got)
	}
	list := `{"id":"cli:workspace:list","result":{"type":"workspace_list","workspaces":[` +
		`{"active_tab_id":"w1:t1","agent_status":"working","focused":true,"label":"claude","number":1,"pane_count":1,"tab_count":1,"workspace_id":"w1"},` +
		`{"active_tab_id":"w2:t1","agent_status":"blocked","focused":false,"label":"claude-auth","number":2,"pane_count":1,"tab_count":1,"workspace_id":"w2"}]}}`
	got := (Herdr{}).ParseList(list)
	if got["claude"] != "working" || got["claude-auth"] != "blocked" || len(got) != 2 {
		t.Errorf("parseList: %v", got)
	}
	if got := (Herdr{}).ParseList(""); len(got) != 0 {
		t.Errorf("no server: %v", got)
	}
}

func TestTmuxList(t *testing.T) {
	got := (Tmux{}).ParseList("claude 1700000000\nclaude-auth 1700000001\nbroken\n")
	if len(got) != 2 || !strings.HasSuffix(got["claude"], " ago") {
		t.Errorf("parseList: %v", got)
	}
	if got := (Tmux{}).Running(NewWorkspace("/w/app", "")); got != "tmux has-session -t =claude 2>/dev/null" {
		t.Error(got)
	}
}

func TestMuxNamed(t *testing.T) {
	for name, want := range map[string]string{"tmux": "tmux", "herdr": "herdr"} {
		m, err := MuxNamed(name)
		if err != nil || m.Name() != want {
			t.Errorf("%s: %v %v", name, m, err)
		}
	}
	if _, err := MuxNamed("screen"); err == nil {
		t.Error("screen accepted")
	}
}

// TestHerdrStartAfterServerRestart: a server started afresh restores
// the old layout, so the start closes what it restored and makes the
// session's workspace anew, rather than taking the restored shell for
// the session.
func TestHerdrStartAfterServerRestart(t *testing.T) {
	log := fakeHerdr(t)
	boxPaths(t)
	s := NewWorkspace("/w/app", "")
	start := func() string {
		out, err := exec.Command("sh", "-c", (Herdr{}).Start(s, "exec claude", true)).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return readFile(t, log)
	}
	first := start()
	if err := os.Remove(filepath.Join(filepath.Dir(log), "up")); err != nil { // the server died; its labels are its saved layout
		t.Fatal(err)
	}
	calls := strings.TrimPrefix(start(), first)
	if !strings.Contains(calls, "server\n") || !strings.Contains(calls, "workspace close w1\n") || !strings.Contains(calls, "workspace create --cwd /w/app --label claude --focus\n") {
		t.Errorf("after a restart:\n%s", calls)
	}
	if i, j := strings.Index(calls, "workspace close w1"), strings.Index(calls, "workspace create"); i > j {
		t.Errorf("the restored workspace must go before the session's is made:\n%s", calls)
	}
}

// TestSessionCommandQuoting runs the generated command line through a
// real shell, so a prompt with quotes or $ reaches claude intact.
func TestSessionCommandQuoting(t *testing.T) {
	s := NewWorkspace("/Users/me/my proj", "")
	s.Ephemeral = true // no shell after: just claude's argv
	prompt := `fix "it" -- don't touch $HOME`
	line := s.CommandLine(Claude, prompt, []string{"--model", "opus"})
	cmd := (Tmux{}).Start(s, line, false)
	if !strings.Contains(cmd, "; tmux -u new-session -A -s claude -c '/Users/me/my proj' ") {
		t.Fatalf("got %q", cmd)
	}
	if !strings.Contains((Tmux{}).Start(s, line, true), " -d -s claude ") {
		t.Fatal("detached mode doesn't use -d")
	}
	// Replay what tmux hands sh -c, with a claude that prints its words.
	bin := t.TempDir()
	write(t, filepath.Join(bin, "claude"), "#!/bin/sh\nprintf '[%s]' \"$@\"\n")
	if err := os.Chmod(filepath.Join(bin, "claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := exec.Command("sh", "-c", line)
	c.Env = append(os.Environ(), "HOME="+t.TempDir(), "PATH="+bin+":/usr/bin:/bin")
	out, err := c.Output()
	if err != nil {
		t.Fatal(err)
	}
	if want := `[--dangerously-skip-permissions][--model][opus][` + prompt + `]`; string(out) != want {
		t.Fatalf("claude would get %s, want %s", out, want)
	}
}

// ago rounds to the unit a reader scans for: under two days it stays in
// hours ("47h ago"), because "1d ago" hides whether a session is 25 or
// 47 hours old.
func TestAgo(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		since time.Duration
		want  string
	}{
		{30 * time.Second, "just now"},
		{5 * time.Minute, "5m ago"},
		{3 * time.Hour, "3h ago"},
		{47 * time.Hour, "47h ago"},
		{72 * time.Hour, "3d ago"},
	} {
		assert.Equal(t, tc.want, Ago(now.Add(-tc.since)), "since %s", tc.since)
	}
}

// Over ssh, a start returns when its output closes: the herdr server it
// leaves running must not hold that open (boxctl's goal launch hung until
// the box went away), so a detached start's pipe has to close long before
// the server ends.
func TestHerdrStartDoesntHoldItsOutputOpen(t *testing.T) {
	fakeHerdr(t)
	boxPaths(t)
	t.Setenv("FAKE_HERDR_SERVER_SECS", "5")
	s := NewWorkspace("/w/app", "auth")
	start := time.Now()
	out, err := exec.Command("sh", "-c", (Herdr{}).Start(s, "claude; exec bash", true)).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("the start's output stayed open %s, while the server ran", d.Round(time.Second))
	}
}
