package cmd

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	boxrun "github.com/cdalar/onctl/pkg/run"

	"github.com/cdalar/onctl/pkg/board"
	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/cdalar/onctl/pkg/controlplane"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgentsRegistry(t *testing.T) {
	p := filepath.Join(t.TempDir(), "agents.json")
	prev := boxrun.RegistryPath
	boxrun.RegistryPath = func() (string, error) { return p, nil }
	defer func() { boxrun.RegistryPath = prev }()

	// Off the boxes provider only these VMs are polled, so a box started
	// here must be remembered across runs of the view.
	assert.NoError(t, boxrun.AddToRegistry("a", "o/a"))
	assert.NoError(t, boxrun.AddToRegistry("b", "o/b"))
	assert.Equal(t, map[string]string{"a": "o/a", "b": "o/b"}, boxrun.ReadRegistry())
}

// --- the box side, run for real against a fake box -------------------------

// fakeRunBox makes "the box" a directory here, so the scripts the
// runs view sends run for real: ssh, herdr, gh, timeout and tmux on
// PATH are stand-ins, ssh runs the box's command with sh (its
// /root/.boxctl being <root>/boxctl), and a host named unreachable fails
// the way ssh does. herdr lists <root>/herdr.json; gh has a pull request
// once <root>/pr exists, and pr create makes it. Every stand-in logs its
// arguments to the returned log. agentConn connects to any box but one
// named gone, recording which.
func fakeRunBox(t *testing.T) (root string, log func() string, connected func() []string) {
	t.Helper()
	root = t.TempDir()
	bin := filepath.Join(root, "bin")
	logFile := filepath.Join(root, "log")
	scripts := map[string]string{
		"ssh": `for a; do last=$a; done
case " $* " in *" root@unreachable "*) echo "ssh: connect to host unreachable port 22: Connection refused" >&2; exit 255;; esac
exec sh -c "$(printf '%s' "$last" | sed -e "s#/root/.boxctl#$FAKE_ROOT/boxctl#g" -e "s#/proc/#$FAKE_ROOT/proc/#g")"`,
		"herdr": `echo "herdr $*" >>"$FAKE_LOG"
[ "$1 $2" != "workspace list" ] || cat "$FAKE_ROOT/herdr.json"`,
		"gh": `echo "gh $*" >>"$FAKE_LOG"
case "$1 $2" in
"pr view") [ -f "$FAKE_ROOT/pr" ] && cat "$FAKE_ROOT/pr" || exit 1;;
"pr create") echo https://github.com/acme/web/pull/1 >"$FAKE_ROOT/pr";;
esac`,
		"timeout": `shift; exec "$@"`,
		"tmux":    `echo "tmux $*" >>"$FAKE_LOG"`,
	}
	assert.NoError(t, os.MkdirAll(bin, 0o755))
	assert.NoError(t, os.MkdirAll(filepath.Join(root, "boxctl"), 0o755))
	for name, body := range scripts {
		assert.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755))
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	prevGH := boxrun.BoxGH
	t.Cleanup(func() { boxrun.BoxGH = prevGH })
	boxrun.BoxGH = filepath.Join(bin, "gh")
	t.Setenv("FAKE_ROOT", root)
	t.Setenv("FAKE_LOG", logFile)
	t.Setenv("HOME", root) // newVMSSH's control dir; and no global git config (signing)

	var mu sync.Mutex
	var names []string
	prev := agentConn
	t.Cleanup(func() { agentConn = prev })
	agentConn = func(_ context.Context, name string) *boxSSH {
		mu.Lock()
		names = append(names, name)
		mu.Unlock()
		if name == "gone" {
			return nil
		}
		b, err := newVMSSH(name, "root", name, 22, filepath.Join(root, "key"))
		assert.NoError(t, err)
		return b
	}
	log = func() string { data, _ := os.ReadFile(logFile); return string(data) }
	connected = func() []string {
		mu.Lock()
		defer mu.Unlock()
		sort.Strings(names)
		return append([]string(nil), names...)
	}
	return root, log, connected
}

// boxProject puts a project on the fake box at <root>/web: on branch
// onctl/abc with one commit, its origin GitHub's acme/web for reading and
// a bare repository here for pushing.
func boxProject(t *testing.T, root string) (dir, bare string) {
	t.Helper()
	dir, bare = filepath.Join(root, "web"), filepath.Join(root, "origin.git")
	for _, args := range [][]string{
		{"init", "-q", "--bare", bare},
		{"init", "-q", "-b", "onctl/abc", dir},
		{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@x", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "work"},
		{"-C", dir, "remote", "add", "origin", "https://github.com/acme/web.git"},
		{"-C", dir, "remote", "set-url", "--push", "origin", bare},
	} {
		out, err := exec.Command("git", args...).CombinedOutput()
		assert.NoError(t, err, "git %v: %s", args, out)
	}
	assert.NoError(t, os.WriteFile(filepath.Join(root, "boxctl", "project"), []byte(dir), 0o600))
	assert.NoError(t, os.WriteFile(filepath.Join(root, "boxctl", "mux"), []byte("herdr"), 0o600))
	return dir, bare
}

const herdrBlocked = `{"result":{"workspaces":[{"label":"claude-x","agent_status":"working","workspace_id":"w2"},{"label":"claude","agent_status":"blocked","workspace_id":"w1"}]}}`

// The status script and its parser agree on a real box layout: what the
// row shows is the project's repo, branch, the main session's herdr
// status and its PR -- and a box with no project prints nothing, so it
// never shows up as a run.
func TestRunStatusScriptOnABox(t *testing.T) {
	root, _, _ := fakeRunBox(t)
	dir, _ := boxProject(t, root)
	assert.NoError(t, os.WriteFile(filepath.Join(root, "herdr.json"), []byte(herdrBlocked), 0o600))
	assert.NoError(t, os.WriteFile(filepath.Join(root, "pr"), []byte("https://github.com/acme/web/pull/1\n"), 0o600))
	b, err := newVMSSH("web", "root", "web", 22, "key")
	assert.NoError(t, err)

	out, err := b.Output(context.Background(), boxrun.StatusScript())
	assert.NoError(t, err)
	s, ok := boxrun.ParseStatus("web", string(out))
	assert.True(t, ok)
	assert.Equal(t, boxrun.Run{Box: "web", Repo: "acme/web", Dir: dir, Branch: "onctl/abc", Mux: "herdr",
		Status: "blocked", PR: "https://github.com/acme/web/pull/1", OthersBusy: true}, s)

	// Back on its first branch after work on another, as an agent is on
	// main once it merged: the branch it left is still named, after the
	// one it is on, so its pull request can be found.
	for _, args := range [][]string{{"checkout", "-q", "-b", "feat/x"}, {"checkout", "-q", "onctl/abc"}} {
		o, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		assert.NoError(t, err, "git %v: %s", args, o)
	}
	out, err = b.Output(context.Background(), boxrun.StatusScript())
	assert.NoError(t, err)
	s, _ = boxrun.ParseStatus("web", string(out))
	assert.Equal(t, []string{"onctl/abc", "feat/x"}, s.Branches)

	assert.NoError(t, os.Remove(filepath.Join(root, "boxctl", "project")))
	out, err = b.Output(context.Background(), boxrun.StatusScript())
	assert.NoError(t, err)
	_, ok = boxrun.ParseStatus("web", string(out))
	assert.False(t, ok)
}

// Off the boxes provider only the VMs started from the view are
// connected to -- connecting gives root ssh on a VM -- and only running
// ones; a paused one is listed as that; one that can't be reached is still listed, with why, instead of
// vanishing; the rows come sorted by box.
func TestPollRunsOnlyTouchesItsOwnVMs(t *testing.T) {
	root, _, connected := fakeRunBox(t)
	dir, _ := boxProject(t, root)
	assert.NoError(t, os.WriteFile(filepath.Join(root, "herdr.json"), []byte(herdrBlocked), 0o600))
	withCloudProvider(t, "boxes")
	saved := provider
	t.Cleanup(func() { provider = saved })
	provider = &tuiFakeProvider{
		vms: []cloud.Vm{
			{Name: "web", Status: "running"}, {Name: "db", Status: "running"}, {Name: "unreachable", Status: "running"},
		},
		paused: []cloud.Vm{{Name: "old", Status: "paused"}},
	}
	prevReg := boxrun.RegistryPath
	t.Cleanup(func() { boxrun.RegistryPath = prevReg })
	boxrun.RegistryPath = func() (string, error) { return filepath.Join(root, "agents.json"), nil }
	for box, repo := range map[string]string{"web": "acme/web", "unreachable": "acme/api", "old": "acme/old"} {
		assert.NoError(t, boxrun.AddToRegistry(box, repo))
	}

	runs, err := pollRuns()
	assert.NoError(t, err)
	assert.Equal(t, []string{"unreachable", "web"}, connected(), "db isn't ours, old is paused")
	if assert.Len(t, runs, 3) {
		assert.Equal(t, boxrun.Run{Box: "old", Repo: "acme/old", Status: boxrun.Paused}, runs[0], "there to continue")
		runs = runs[1:]
		assert.Equal(t, "unreachable", runs[0].Box)
		assert.Equal(t, "acme/api", runs[0].Repo, "the repo it was started for")
		assert.NotEmpty(t, runs[0].Err)
		assert.Equal(t, boxrun.Run{Box: "web", Repo: "acme/web", Dir: dir, Branch: "onctl/abc", Mux: "herdr", Status: "blocked", OthersBusy: true}, runs[1])
	}
}

// Attaching lands on the session's own herdr workspace (labelled claude,
// not another workspace's) and then runs the herdr client; on a tmux box it's
// the session named exactly claude (=), not one that starts with it.
func TestRunAttachScript(t *testing.T) {
	root, log, _ := fakeRunBox(t)
	assert.NoError(t, os.WriteFile(filepath.Join(root, "herdr.json"), []byte(herdrBlocked), 0o600))
	out, err := exec.Command("sh", "-c", boxrun.AttachScript(boxrun.Run{Mux: "herdr"})).CombinedOutput()
	assert.NoError(t, err, string(out))
	assert.Equal(t, "herdr workspace list\nherdr workspace focus w1\nherdr \n", log())

	assert.NoError(t, os.Remove(filepath.Join(root, "log")))
	out, err = exec.Command("sh", "-c", boxrun.AttachScript(boxrun.Run{Mux: "tmux"})).CombinedOutput()
	assert.NoError(t, err, string(out))
	assert.Equal(t, "tmux -u attach -t =claude\n", log())
}

// The Board's and the tui's attach must lend the box this terminal's
// GitHub token the way onctl agent's own attach does: an agent started
// from the Board is only ever attached to this way, and without the
// forward its git push and gh pr create fail on the box ("no GitHub
// credentials forwarded to this box"). Once ssh ends the token must be
// out of reach again.
func TestAttachCommandForwardsGitHub(t *testing.T) {
	root, _, _ := fakeRunBox(t)
	prev := boxrun.GHToken
	t.Cleanup(func() { boxrun.GHToken = prev })
	boxrun.GHToken = func(_ context.Context, host string) (string, error) { return "tok-" + host, nil }

	var progress strings.Builder
	c, done, err := attachCommand(context.Background(), boxrun.Run{Box: "web", Mux: "tmux"}, &progress)
	require.NoError(t, err)

	var local string
	for i, a := range c.Args {
		if a == "-R" && i+1 < len(c.Args) {
			box, here, ok := strings.Cut(c.Args[i+1], ":")
			require.True(t, ok, c.Args[i+1])
			assert.Equal(t, boxrun.GitHubSocket, box)
			local = here
		}
	}
	require.NotEmpty(t, local, "no -R forward in %q", c.Args)

	client := http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", local)
	}}}
	resp, err := client.Get("http://box/token?host=github.com&for=git")
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	assert.Equal(t, "tok-github.com", string(body))

	done()
	_, err = os.Stat(local)
	assert.True(t, os.IsNotExist(err), "the token server outlived the attach")
	assert.Contains(t, progress.String(), "web used your GitHub token 1 time(s)")
	logged, _ := os.ReadFile(filepath.Join(root, ".onctl", "claude", "github.log"))
	assert.Contains(t, string(logged), "web asked for a github.com token for git: given")
}

// runAgentLs runs `onctl agent ls` with args and returns what it printed
// on stdout and stderr.
func runAgentLs(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	claudeLsCmd.SetContext(t.Context())
	require.NoError(t, claudeLsCmd.Flags().Set("output", "table"))
	require.NoError(t, claudeLsCmd.Flags().Set("workspaces", "false"))
	require.NoError(t, claudeLsCmd.ParseFlags(args))
	stderr = captureStderr(t, func() {
		stdout = captureStdout(t, func() { err = claudeLsCmd.RunE(claudeLsCmd, nil) })
	})
	return stdout, stderr, err
}

// onctl agent ls is the Board's sessions on the command line: one row per
// box an agent session is on, the task it works on (as the Board pairs
// them, by the task's current run's box), working ones first so what is
// going is on top, then the newest. A box no session made is not one.
func TestAgentLsListsSessions(t *testing.T) {
	now := time.Now()
	seedBoard(t, &board.Task{ID: 14, Repo: "o/r", Task: "fix", State: board.Active, Box: "r-fix"})
	withRuns(t,
		boxrun.Run{Box: "r-fix", Repo: "o/r", Status: "done", Started: now.Add(-2 * time.Hour)},
		boxrun.Run{Box: "x-new", Repo: "o/x", Status: "working", Started: now.Add(-30 * time.Minute)},
		boxrun.Run{Box: "app", Repo: "o/app", Status: boxrun.Paused, Started: now.Add(-10 * time.Minute)})

	out, stderr, err := runAgentLs(t)
	require.NoError(t, err)
	assert.Empty(t, stderr)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	require.Len(t, lines, 4, out)
	assert.Equal(t, []string{"REPO", "BOX", "TASK", "STATE", "AGE"}, strings.Fields(lines[0]))
	assert.Equal(t, []string{"o/x", "x-new", "-", "working", "30m"}, strings.Fields(lines[1]))
	assert.Equal(t, []string{"o/app", "app", "-", "paused", "10m"}, strings.Fields(lines[2]), "nothing is going on there, so after the working ones")
	assert.Equal(t, []string{"o/r", "r-fix", "#14", "done"}, strings.Fields(lines[3])[:4], "the task on its box; done waits for you, so it comes last")
	assert.Regexp(t, `(120m|2h)$`, lines[3], "age is how long ago its box was made")
}

// -o json carries what a script needs, and no sessions is [], not null
// and not the table's sentence.
func TestAgentLsJSON(t *testing.T) {
	started := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	useBoard(t)
	withRuns(t, boxrun.Run{Box: "r-fix", Repo: "o/r", Status: "failed", Err: "no pr", Started: started})

	out, _, err := runAgentLs(t, "-o", "json")
	require.NoError(t, err)
	var raw []map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &raw))
	require.Len(t, raw, 1)
	assert.Equal(t, map[string]any{"repo": "o/r", "box": "r-fix", "state": "failed", "started": started.Format(time.RFC3339), "error": "no pr"}, raw[0])

	withRuns(t)
	out, stderr, err := runAgentLs(t, "-o", "json")
	require.NoError(t, err)
	assert.Equal(t, "[]", strings.TrimSpace(out))
	assert.Empty(t, stderr)

	_, _, err = runAgentLs(t, "-o", "yaml")
	require.Error(t, err, "an unknown format fails before anything is listed")
}

// onctl agent ls follows the provider saved in the tui like every other
// command when none is named. It used to go to the boxes service instead,
// so it listed the sessions of a service the user hadn't picked.
func TestAgentLsFollowsTheSavedProvider(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(t.TempDir())
	t.Setenv("ONCTL_CLOUD", "")
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".onctl"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".onctl", "onctl.yaml"), []byte("ac:\n"), 0o644))
	saveTUIProvider("ac")
	origFlag, origCloud := providerFlag, cloudProvider
	t.Cleanup(func() { providerFlag, cloudProvider = origFlag, origCloud })

	for _, tc := range []struct {
		cmd  *cobra.Command
		want string
	}{{claudeLsCmd, "ac"}, {listCmd, "ac"}} {
		providerFlag = ""
		t.Setenv("ONCTL_CLOUD", "")
		withProvider(t, nil)
		require.NoError(t, rootCmd.PersistentPreRunE(tc.cmd, nil), tc.cmd.Name())
		assert.Equal(t, tc.want, cloudProvider, tc.cmd.Name())
	}
}

func TestRepoBoxPrefixAzureDevOps(t *testing.T) {
	assert.Equal(t, "onctl", repoBoxPrefix("cdalar/onctl"))
	assert.Equal(t, "app", repoBoxPrefix("https://ado.corp/DefaultCollection/Proj/_git/app"))
}

// An Apple container's status comes over the socket `container` publishes
// of it, as a Firecracker box's over vsock: the Board must follow it there
// rather than ask over ssh, and the box must listen on the very path the
// provider publishes.
func TestACBoxesHaveAStatusStream(t *testing.T) {
	assert.Equal(t, cloud.ACStatusSocket, boxrun.StatusSocket, "the box listens where the provider publishes")
	assert.Contains(t, boxrun.StatusListenScript, "UNIX-LISTEN:"+cloud.ACStatusSocket+",unlink-early", "a stopped box's old socket file is in the way otherwise")

	withProvider(t, &cloud.ProviderAC{})
	assert.Same(t, boxStatusStreams, statusStreams())
	_, err := boxStatusStreams.Dial(t.Context(), "sb1")
	assert.ErrorContains(t, err, "no status socket", "asked of the ac provider, which has none configured here")

	withProvider(t, &cloud.ProviderCH{})
	assert.Nil(t, statusStreams(), "a Cloud Hypervisor VM is asked over ssh")
}

// The two ends of an Apple container's status stream have to meet: the
// box's listener (StatusListenScript's socat on run.StatusSocket, running
// onctl-status-watch) and the Board's dialer (ProviderAC.DialStatus,
// through Streams), with `container` relaying the box's socket to the
// Mac's between them. Both ends run here, on this machine, with a symlink
// standing in for the relay; what only a Mac can check is listed in
// docs/plans/agent-status-push.md. A second session on the box must not
// start a second listener, and the socket file a stopped box leaves
// behind must not keep the next session's listener off the path.
func TestACBoxStatusStreamEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("socat"); err != nil {
		t.Skip("needs socat, as a box has")
	}
	dir, err := os.MkdirTemp("/tmp", "acs") // short: Unix socket paths
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	home := filepath.Join(dir, "home")
	guest := filepath.Join(dir, "run") // the box's /run/onctl, which acBootstrap makes
	mac := filepath.Join(dir, "ac")    // ~/.onctl/ac on the Mac
	for _, d := range []string{home, guest, mac} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	guestSock := filepath.Join(guest, "status.sock")
	// The script listens where the box has /run/onctl; here that is guest.
	listen := strings.ReplaceAll(boxrun.StatusListenScript, filepath.Dir(boxrun.StatusSocket), guest)
	require.NotEqual(t, boxrun.StatusListenScript, listen)
	listeners := func() int {
		out, _ := exec.Command("pgrep", "-fc", "^socat UNIX-LISTEN:"+guestSock).Output()
		n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
		return n
	}
	t.Cleanup(func() { _ = exec.Command("pkill", "-f", "^socat UNIX-LISTEN:"+guestSock).Run() })
	sh := func(script string) {
		t.Helper()
		cmd := exec.Command("sh", "-c", script)
		cmd.Env = append(os.Environ(), "HOME="+home)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
	}
	sh(boxrun.AgentStatusSetupScript())
	// StatusScript reads /root's files, which only a box has: stand in for
	// it with the part that changes here.
	require.NoError(t, os.WriteFile(filepath.Join(home, ".boxctl", "bin", "onctl-status-all"),
		[]byte(`echo "dir=/root/web"; echo "mux=tmux"; echo "agent=$(cat "$HOME/.boxctl/agent-status.json")"`+"\n"), 0o644))
	sh(listen)
	require.Eventually(t, func() bool { fi, err := os.Stat(guestSock); return err == nil && fi.Mode()&os.ModeSocket != 0 }, 5*time.Second, 20*time.Millisecond, "the box listens on its socket")

	// What `container --publish-socket` does: the box's socket, at the
	// Mac's path.
	require.NoError(t, os.Symlink(guestSock, filepath.Join(mac, "sb1.sock")))
	withProvider(t, &cloud.ProviderAC{Config: cloud.ACConfig{SocketDir: mac}})
	changed := make(chan struct{}, 8)
	streams := &controlplane.Streams{Dial: boxStatusStreams.Dial, Changed: func() { changed <- struct{}{} }}
	said := func() {
		t.Helper()
		select {
		case <-changed:
		case <-time.After(10 * time.Second):
			t.Fatal("the box said nothing")
		}
	}
	status := func() string {
		t.Helper()
		raw, ok := streams.Latest("sb1")
		require.True(t, ok, "nothing heard")
		r, ok := boxrun.ParseStatus("sb1", raw)
		require.True(t, ok, "not a status: %q", raw)
		return r.Status
	}
	_, ok := streams.Latest("sb1")
	assert.False(t, ok, "nothing heard yet: the stream is being opened")
	said()
	assert.Equal(t, "idle", status(), "what a fresh session's box says at once")

	sh(`"$HOME/.boxctl/bin/onctl-status" blocked`)
	said()
	assert.Equal(t, "blocked", status(), "the agent's change, without a tick")

	// A second session set up on the box: no second listener. (The open
	// stream has a socat of its own, forked from the listener's.)
	n := listeners()
	sh(listen)
	assert.Equal(t, n, listeners())

	// The box stopped and started again (container stop/start, a reboot):
	// its listener is gone, its socket file isn't, and the Board's stream
	// ended. The next session's listener takes the path over.
	require.NoError(t, exec.Command("pkill", "-f", "^socat UNIX-LISTEN:"+guestSock).Run())
	require.Eventually(t, func() bool { return listeners() == 0 }, 5*time.Second, 20*time.Millisecond)
	require.Eventually(t, func() bool { _, ok := streams.Latest("sb1"); return !ok }, 5*time.Second, 20*time.Millisecond, "the stream ended with the box")
	_ = os.Remove(guestSock)
	dead, err := net.Listen("unix", guestSock)
	require.NoError(t, err)
	dead.(*net.UnixListener).SetUnlinkOnClose(false)
	require.NoError(t, dead.Close())
	sh(listen)
	require.Eventually(t, func() bool { _, ok := streams.Latest("sb1"); return ok }, 10*time.Second, 50*time.Millisecond, "the box is heard again")
	assert.Equal(t, "blocked", status(), "what it said last, from its file")
}
