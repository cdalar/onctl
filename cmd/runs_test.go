package cmd

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	boxrun "github.com/cdalar/onctl/pkg/run"

	"github.com/cdalar/onctl/pkg/board"
	"github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/cdalar/onctl/pkg/cloud"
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
exec sh -c "$(printf '%s' "$last" | sed "s#/root/.boxctl#$FAKE_ROOT/boxctl#g")"`,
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
	withCloudProvider(t, "hetzner")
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
	c, done, err := attachCommand(boxrun.Run{Box: "web", Mux: "tmux"}, &progress)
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

// fakeRunsBoxes serves the boxes list that onctl agent ls reads.
func fakeRunsBoxes(t *testing.T, vms []boxesapi.VM) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(vms)
	}))
	t.Cleanup(srv.Close)
	return srv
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
	seedBoard(t, &board.Task{ID: 14, Repo: "o/r", Task: "fix", State: board.Working, Box: "r-fix"})
	srv := fakeRunsBoxes(t, []boxesapi.VM{
		{Name: "r-fix", State: "running", CreatedAt: now.Add(-2 * time.Hour), Labels: map[string]string{boxrun.LabelRun: "code", boxrun.LabelRepo: "o/r"},
			RunStatus: json.RawMessage(`{"status":"done"}`)},
		{Name: "x-new", State: "running", CreatedAt: now.Add(-30 * time.Minute), Labels: map[string]string{boxrun.LabelRun: "code", boxrun.LabelRepo: "o/x"},
			RunStatus: json.RawMessage(`{"status":"working"}`)},
		{Name: "app", State: "paused", CreatedAt: now.Add(-10 * time.Minute), Labels: map[string]string{boxrun.LabelRun: boxrun.RunBox, boxrun.LabelRepo: "o/app"}},
		{Name: "web", State: "running", CreatedAt: now},
	})
	withProvider(t, &cloud.ProviderBoxes{Client: boxesapi.New(srv.URL, "t")})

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
	srv := fakeRunsBoxes(t, []boxesapi.VM{{Name: "r-fix", State: "running", CreatedAt: started,
		Labels:    map[string]string{boxrun.LabelRun: "code", boxrun.LabelRepo: "o/r"},
		RunStatus: json.RawMessage(`{"status":"failed","error":"no pr"}`)}})
	withProvider(t, &cloud.ProviderBoxes{Client: boxesapi.New(srv.URL, "t")})

	out, _, err := runAgentLs(t, "-o", "json")
	require.NoError(t, err)
	var raw []map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &raw))
	require.Len(t, raw, 1)
	assert.Equal(t, map[string]any{"repo": "o/r", "box": "r-fix", "state": "failed", "started": started.Format(time.RFC3339), "error": "no pr"}, raw[0])

	srv = fakeRunsBoxes(t, []boxesapi.VM{})
	withProvider(t, &cloud.ProviderBoxes{Client: boxesapi.New(srv.URL, "t")})
	out, stderr, err := runAgentLs(t, "-o", "json")
	require.NoError(t, err)
	assert.Equal(t, "[]", strings.TrimSpace(out))
	assert.Empty(t, stderr)

	_, _, err = runAgentLs(t, "-o", "yaml")
	require.Error(t, err, "an unknown format fails before anything is listed")
}

// onctl agent ls is on the service like onctl agent: with no provider
// named it uses boxes, even when another one was saved in the tui, while
// other commands follow the saved one.
func TestAgentLsDefaultsToBoxes(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(t.TempDir())
	t.Setenv("ONCTL_CLOUD", "")
	t.Setenv("ONCTL_BOXES_TOKEN", "t")
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".onctl"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".onctl", "onctl.yaml"), []byte("ac:\n"), 0o644))
	saveTUIProvider("ac")
	origFlag, origCloud := providerFlag, cloudProvider
	t.Cleanup(func() { providerFlag, cloudProvider = origFlag, origCloud })

	for _, tc := range []struct {
		cmd  *cobra.Command
		want string
	}{{claudeLsCmd, "boxes"}, {listCmd, "ac"}} {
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

// A run started on a command line has to show in :runs like one started
// there: off the boxes provider the registry is the only way it's found.
// On boxes the service lists it, and nothing is written.
func TestTaskIsRemembered(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	saved := startTask
	t.Cleanup(func() { startTask = saved })
	startTask = func(context.Context, boxrun.Options, boxrun.Task) error { return nil }
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	start := func(box string) {
		_ = captureStdout(t, func() {
			require.NoError(t, runTask(cmd, boxrun.Options{Box: box, Repos: []string{"acme/web", "acme/api"}}, boxrun.Task{}))
		})
	}

	withProvider(t, &cloud.ProviderBoxes{})
	start("hosted")
	assert.Empty(t, boxrun.ReadRegistry())

	withProvider(t, &tuiFakeProvider{})
	start("web-fix")
	assert.Equal(t, map[string]string{"web-fix": "acme/web,acme/api"}, boxrun.ReadRegistry())
}

// An unattended run shows as its own status has it: herdr sees a command,
// not an agent, and gh knows nothing of an Azure DevOps pull request. One
// that isn't on the run's repository isn't shown -- o would open it.
func TestPollRunsShowsATasksStatus(t *testing.T) {
	const repo = "https://ado.internal/c/p/_git/web"
	root, _, _ := fakeRunBox(t)
	boxProject(t, root)
	require.NoError(t, os.WriteFile(filepath.Join(root, "herdr.json"), []byte(herdrBlocked), 0o600))
	withCloudProvider(t, "fc")
	withProvider(t, &tuiFakeProvider{vms: []cloud.Vm{{Name: "web", Status: "running"}}})
	require.NoError(t, boxrun.AddToRegistry("web", repo))

	for pr, want := range map[string]string{repo + "/pullrequest/7": repo + "/pullrequest/7", "https://evil.example/pullrequest/7": ""} {
		write(t, filepath.Join(root, "boxctl", "goals", "latest", "status.json"), `{"status":"done","pr_url":"`+pr+`"}`)
		runs, err := pollRuns()
		require.NoError(t, err)
		require.Len(t, runs, 1)
		assert.Equal(t, "done", runs[0].Status)
		assert.Equal(t, want, runs[0].PR)
	}
}
