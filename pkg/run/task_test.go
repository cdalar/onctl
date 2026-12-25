package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The agent pushes and writes the pull request down; the runner opens
// it, so the agent needs no forge CLI.
func TestTaskPrompt(t *testing.T) {
	p := TaskPrompt("fix the bug", []string{"o/n"}, []string{"/root/n"}, "boxctl/fix-the-bug-ab12cd", "/g")
	for _, want := range []string{"fix the bug\n", "o/n", "git push -u origin boxctl/fix-the-bug-ab12cd", "/g/pr.md", "word for word", "Don't open the pull request yourself"} {
		assert.Contains(t, p, want)
	}
	assert.NotContains(t, p, "gh pr create")

	p = TaskPrompt("bump it", []string{"o/a", "p/b"}, []string{"/root/workspace/a", "/root/workspace/b"}, "boxctl/bump-ab12cd", "/g")
	for _, want := range []string{"bump it\n", "- o/a, in /root/workspace/a; its pull request goes in /g/pr-a.md", "- p/b, in /root/workspace/b; its pull request goes in /g/pr-b.md", "for each repository you changed", "word for word"} {
		assert.Contains(t, p, want)
	}
	assert.NotContains(t, p, "gh pr create")
}

// A follow-up works on the pull request's own branch: pushing over it or
// opening another would lose what's there.
func TestFollowUpPrompt(t *testing.T) {
	p := FollowUpPrompt("make CI pass", "o/r", 7, "fix/x")
	for _, want := range []string{"make CI pass\n", "o/r", "fix/x", "#7", "never force-push", "don't open a new pull request", "gh pr comment 7"} {
		assert.Contains(t, p, want)
	}
}

// gh is GitHub's: on Azure DevOps the agent is given the REST calls that
// read the pull request and its review, and comment on it.
func TestFollowUpPromptOnAzureDevOps(t *testing.T) {
	p := FollowUpPrompt("address the review", "https://ado.internal/c/proj/_git/web", 7, "fix/x")
	const pr = "https://ado.internal/c/proj/_apis/git/repositories/web/pullRequests/7"
	for _, want := range []string{"curl -s '" + pr + "?api", "curl -s '" + pr + "/threads?api", "-X POST", "don't open a new pull request"} {
		assert.Contains(t, p, want)
	}
	assert.NotContains(t, p, "gh pr")
}

// taskRunner sets up root as a box for g's runner: a claude and a gh
// that behave as given (gh records what it's asked to open: its
// arguments, then the body it was given), binDir first on PATH if set.
// It runs the runner and returns status.json and what was opened.
func taskRunner(t *testing.T, root, binDir string, g TaskRunner, claude, gh string) (status, created string) {
	t.Helper()
	home := filepath.Join(root, "home")
	write(t, filepath.Join(g.TaskDir, "prompt.txt"), "the goal\nline two")
	claudeBin := filepath.Join(home, ".local", "bin", "claude")
	write(t, claudeBin, "#!/bin/sh\n"+claude)
	rec := filepath.Join(root, "created")
	write(t, g.GH, "#!/bin/sh\n"+`if [ "$2" = create ]; then echo "$*" >>`+rec+`; for a; do [ -n "$body" ] && { cat "$a" >>`+rec+`; body=; }; [ "$a" = --body-file ] && body=1; done; fi
`+gh)
	for _, f := range []string{claudeBin, g.GH} {
		require.NoError(t, os.Chmod(f, 0o755))
	}
	path := "/usr/bin:/bin"
	if binDir != "" {
		path = binDir + ":" + path
	}
	c := exec.Command("sh", "-c", g.Script())
	c.Env = []string{"HOME=" + home, "PATH=" + path, "GIT_CONFIG_GLOBAL=" + os.DevNull}
	if out, err := c.CombinedOutput(); err != nil {
		t.Logf("runner: %v %s", err, out)
	}
	s, _ := os.ReadFile(filepath.Join(g.TaskDir, "status.json"))
	cr, _ := os.ReadFile(rec)
	return strings.TrimSpace(string(s)), string(cr)
}

// plainRunner is a runner in root/project, which isn't a git repository.
func plainRunner(t *testing.T, root string) TaskRunner {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "project"), 0o755))
	return TaskRunner{Dir: filepath.Join(root, "project"), Branch: "boxctl/x-ab12cd", TaskDir: filepath.Join(root, "goal"),
		EnvFile: filepath.Join(root, "env"), Args: []string{"--model", "opus"}, GH: filepath.Join(root, "gh")}
}

// The runner picks up the credentials and deletes them, runs claude
// with the task in a sandbox, and records the pull request it finds.
func TestTaskRunnerDone(t *testing.T) {
	root := t.TempDir()
	g := plainRunner(t, root)
	write(t, g.EnvFile, "export CLAUDE_CODE_OAUTH_TOKEN=secret\n")
	status, _ := taskRunner(t, root, "", g,
		`echo "token=$CLAUDE_CODE_OAUTH_TOKEN sandbox=$IS_SANDBOX cwd=$(basename "$PWD") args=$*"`,
		`echo https://github.com/o/n/pull/7`)
	assert.Contains(t, status, `"status":"done"`)
	assert.Contains(t, status, `"pr_url":"https://github.com/o/n/pull/7"`)
	assert.Contains(t, status, `"branch":"boxctl/x-ab12cd"`)
	log, _ := os.ReadFile(filepath.Join(g.TaskDir, "claude.log"))
	for _, want := range []string{"token=secret", "sandbox=1", "cwd=project", "-p the goal\nline two", "--dangerously-skip-permissions", "--model opus"} {
		assert.Contains(t, string(log), want)
	}
	assert.NoFileExists(t, g.EnvFile, "the credentials outlive the start")
}

// A run fails when claude does, and when it ends with no pull request.
func TestTaskRunnerFailed(t *testing.T) {
	root := t.TempDir()
	status, _ := taskRunner(t, root, "", plainRunner(t, root), `echo trouble; exit 3`, `echo https://github.com/o/n/pull/7`)
	assert.Contains(t, status, `"status":"failed"`)
	assert.Contains(t, status, "exited with status 3")

	root = t.TempDir()
	status, _ = taskRunner(t, root, "", plainRunner(t, root), `echo done`, `exit 0`)
	assert.Contains(t, status, `"status":"failed"`)
	assert.Contains(t, status, `"pr_url":""`)
	assert.Contains(t, status, "without a pull request")
}

// Ctrl-C on the run's screen ends the agent and the runner, which says so:
// a status left at running is waited for by everything that follows the
// run. It doesn't go on to open a pull request from half the work.
func TestTaskRunnerInterrupted(t *testing.T) {
	for _, sig := range []string{"INT", "HUP"} {
		t.Run(sig, func(t *testing.T) {
			root := t.TempDir()
			status, created := taskRunner(t, root, "", plainRunner(t, root), `kill -`+sig+` $PPID; exit 0`, `echo https://github.com/o/n/pull/7`)
			assert.Contains(t, status, `"status":"failed"`)
			assert.Contains(t, status, "interrupted")
			assert.Empty(t, created)
		})
	}
}

// The run's screen shows none of the agent's output, so it says what it
// is and how to leave without ending the run, in the multiplexer's keys.
func TestTaskRunnerScreenSaysHowToLeave(t *testing.T) {
	g := plainRunner(t, t.TempDir())
	g.DetachKeys = Herdr{}.DetachKeys()
	assert.Contains(t, g.Script(), "Leave with Ctrl-q: Ctrl-C ends the run.")
}

// A follow-up's pull request was there before it, so finding it isn't
// success: an agent that only says it made the change has failed.
func TestTaskRunnerFollowUpHasToPush(t *testing.T) {
	const branch = "fix/x"
	const gh = `echo https://github.com/o/n/pull/7`
	runner := func(root string) TaskRunner {
		return TaskRunner{Dir: pushedClone(t, root, "n", branch, true), Branch: branch, TaskDir: filepath.Join(root, "goal"),
			EnvFile: filepath.Join(root, "none"), GH: filepath.Join(root, "gh"), FollowUp: true}
	}
	commit := `echo b >b.txt; git add .; git -c user.name=t -c user.email=t@t commit -qm more; `
	for _, c := range []struct{ name, claude, want string }{
		{"only talks", `echo "I updated the file"`, "without pushing anything"},
		{"commits, doesn't push", commit, "without pushing anything"},
		{"pushes", commit + "git push -q origin " + branch, `"status":"done"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			status, _ := taskRunner(t, root, "", runner(root), c.claude, gh)
			assert.Contains(t, status, c.want)
			assert.Contains(t, status, `"pr_url":"https://github.com/o/n/pull/7"`, "which pull request it was is still said")
		})
	}
}

// pushedClone is a clone at root/ws/name of a new origin, on branch,
// which is on origin too if pushed.
func pushedClone(t *testing.T, root, name, branch string, pushed bool) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	origin, dir := filepath.Join(root, name+".git"), filepath.Join(root, "ws", name)
	runIn(t, root, "git", "init", "-q", "--bare", origin)
	runIn(t, root, "git", "clone", "-q", origin, dir)
	runIn(t, dir, "git", "checkout", "-q", "-b", branch)
	write(t, filepath.Join(dir, "a.txt"), "a")
	runIn(t, dir, "git", "add", ".")
	runIn(t, dir, "git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "the change")
	if pushed {
		runIn(t, dir, "git", "push", "-q", "-u", "origin", branch)
	}
	return dir
}

// The runner opens the pull request the agent wrote down, once the agent
// has pushed its branch: title from the first line, body from the rest.
// A branch that wasn't pushed, a run that failed, or a pull request
// that's there already (a follow-up's) opens nothing.
func TestTaskRunnerOpensThePR(t *testing.T) {
	const branch = "boxctl/x-ab12cd"
	const listNone = `[ "$2" = list ] && exit 0; echo https://github.com/o/n/pull/9`
	writePR := `printf 'Fix the bug\n\n## Task\nthe goal\n\n## Summary\nfixed\n' >"$GOAL/pr.md"`
	runner := func(root string, pushed bool) TaskRunner {
		return TaskRunner{Dir: pushedClone(t, root, "n", branch, pushed), Branch: branch, TaskDir: filepath.Join(root, "goal"), EnvFile: filepath.Join(root, "none"), GH: filepath.Join(root, "gh")}
	}

	root := t.TempDir()
	g := runner(root, true)
	status, created := taskRunner(t, root, "", g, "GOAL="+g.TaskDir+"; "+writePR, listNone)
	assert.Contains(t, status, `"status":"done"`)
	assert.Contains(t, status, `"pr_url":"https://github.com/o/n/pull/9"`)
	assert.Equal(t, "pr create --head "+branch+" --title Fix the bug --body-file "+g.TaskDir+"/pr.md.body\n## Task\nthe goal\n\n## Summary\nfixed\n", created)

	// No file: the pull request comes from the commits.
	root = t.TempDir()
	_, created = taskRunner(t, root, "", runner(root, true), "true", listNone)
	assert.Equal(t, "pr create --head "+branch+" --fill\n", created)

	for name, tc := range map[string]struct {
		pushed     bool
		claude, gh string
	}{
		"not pushed":   {false, writePR, listNone},
		"claude fails": {true, writePR + "; exit 3", listNone},
		"one's there":  {true, writePR, `echo https://github.com/o/n/pull/4`},
	} {
		root := t.TempDir()
		g := runner(root, tc.pushed)
		_, created := taskRunner(t, root, "", g, "GOAL="+g.TaskDir+"; "+tc.claude, tc.gh)
		assert.Empty(t, created, name)
	}
}

// With several repositories each one's pull request is opened from its
// own file, one the agent didn't push gets none, and every one found is
// reported.
func TestTaskRunnerSeveralRepos(t *testing.T) {
	const branch = "boxctl/x-ab12cd"
	root := t.TempDir()
	a, b := pushedClone(t, root, "a", branch, true), pushedClone(t, root, "b", branch, false)
	c := pushedClone(t, root, "c", branch, true)
	g := TaskRunner{Dir: filepath.Join(root, "ws"), RepoDirs: []string{a, b, c}, Branch: branch, TaskDir: filepath.Join(root, "goal"), EnvFile: filepath.Join(root, "none"), GH: filepath.Join(root, "gh")}
	claude := `printf 'In a\n\nbody a\n' >` + g.TaskDir + `/pr-a.md; printf 'In b\n\nbody b\n' >` + g.TaskDir + `/pr-b.md`
	// c has one already (a follow-up's): it's found, not opened.
	gh := `case "$2-$PWD" in list-*/c) echo https://github.com/o/c/pull/3;; list-*) exit 0;; *) echo https://github.com/o/$(basename "$PWD")/pull/1;; esac`
	status, created := taskRunner(t, root, "", g, claude, gh)
	assert.Contains(t, status, `"status":"done"`)
	assert.Contains(t, status, `"pr_url":"https://github.com/o/a/pull/1"`)
	assert.Contains(t, status, `"pr_urls":["https://github.com/o/a/pull/1","https://github.com/o/c/pull/3"]`)
	assert.Contains(t, created, "--title In a")
	assert.Contains(t, created, "body a")
	assert.NotContains(t, created, "In b")
}

// The runner reports each status to the control plane through the
// image's boxctl-status, handing it status.json -- not a copy, so the
// sender can re-read it (the newest status wins a race) -- and waits for
// the reports, so a run that ends doesn't lose its last one.
func TestTaskRunnerReports(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	rec := filepath.Join(root, "reports")
	// setsid too: boxes have it, macOS doesn't.
	write(t, filepath.Join(bin, "setsid"), "#!/bin/sh\nexec \"$@\"\n")
	// A slow sender: the runner must still wait for it.
	write(t, filepath.Join(bin, "boxctl-status"), "#!/bin/sh\nsleep 0.3\necho \"$1 $(cat \"$1\")\" >>"+rec+"\n")
	for _, f := range []string{"setsid", "boxctl-status"} {
		require.NoError(t, os.Chmod(filepath.Join(bin, f), 0o755))
	}
	g := plainRunner(t, root)
	status, _ := taskRunner(t, root, bin, g, `echo ok`, `echo https://github.com/o/n/pull/7`)
	require.Contains(t, status, `"status":"done"`)
	b, _ := os.ReadFile(rec)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	require.Len(t, lines, 2, "running, then done")
	for _, l := range lines {
		assert.True(t, strings.HasPrefix(l, filepath.Join(g.TaskDir, "status.json")+" {"), "report %q: want status.json's path, then its content", l)
	}
	assert.Contains(t, lines[1], `"status":"done"`)
}

// StartTask stages the credentials, writes the prompt and the runner in
// the run's own directory, and starts the runner detached in the box's
// multiplexer -- in the project, on its branch.
func TestStartTask(t *testing.T) {
	cmds := sshLogging(t)
	s := &Session{o: Options{Branch: "boxctl/fix-ab12cd"}, Name: "b", Dir: "/root/api", RepoDirs: []string{"/root/api"}, Box: NewSSH("b", "root@b"), Mux: Tmux{}}
	require.NoError(t, s.StartTask(context.Background(), Task{ID: "ab12cd", Prompt: "fix it", Env: "export X=1\n", Args: []string{"--model", "opus"}}))
	got := cmds()
	require.Len(t, got, 4)
	assert.Contains(t, got[0], "claude-goal-ab12cd.env", "the credentials go where the runner picks them up")
	assert.Contains(t, got[1], "cat >"+ShellQuote(TaskDir("ab12cd")+"/prompt.txt"))
	assert.Contains(t, got[2], "cat >"+ShellQuote(TaskDir("ab12cd")+"/run.sh"))
	assert.Contains(t, got[2], "ln -sfn "+ShellQuote(TaskDir("ab12cd"))+" "+TasksDir+"/latest")
	w := NewWorkspace("/root/api", "")
	w.Session = "claude-goal-ab12cd"
	assert.Equal(t, strings.Join(strings.Fields(Tmux{}.Start(w, "sh "+ShellQuote(TaskDir("ab12cd")+"/run.sh"), true)), " "),
		strings.Join(strings.Fields(got[3]), " "))
}

// taskBoxes is a Boxes whose Open makes the box named (or finds it, if
// there) unless it's told to fail, and records what's deleted.
type taskBoxes struct {
	there   bool  // the box was there before
	openErr error // Open's, after making the box
	made    []string
	deleted []string
}

func (b *taskBoxes) Open(_ context.Context, name string, _ BoxSpec, create bool) (*SSH, bool, error) {
	if !b.there {
		b.made = append(b.made, name)
	}
	if b.openErr != nil {
		return nil, false, b.openErr
	}
	return NewSSH(name, "root@"+name), !b.there, nil
}

func (b *taskBoxes) Destroy(_ context.Context, name string) error {
	b.deleted = append(b.deleted, name)
	return nil
}

func (b *taskBoxes) List(context.Context) ([]BoxInfo, error) {
	var out []BoxInfo
	for _, n := range b.made {
		out = append(out, BoxInfo{Name: n, State: "running"})
	}
	return out, nil
}

// An unattended run's box holds nothing until its runner starts, and a
// box with no run never reports a status: one StartUnattended made is
// deleted if anything fails before that. A box that was there before
// isn't its to delete.
func TestStartUnattended(t *testing.T) {
	cmds := sshLogging(t)
	// A new box holds no project yet: the clone goes there.
	ssh, err := exec.LookPath("ssh")
	require.NoError(t, err)
	b, err := os.ReadFile(ssh)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(ssh, []byte(strings.Replace(string(b), "cat >/dev/null\n", "cat >/dev/null\ncase \"$last\" in *s=copy*) echo copy;; esac\n", 1)), 0o755))
	o := Options{Box: "q1-code-1", Repos: []string{"o/r"}, Create: true, GitHub: GitHubOff, Branch: "onctl/ab12", Mux: Tmux{}}
	task := Task{ID: "q1-code-1", Prompt: "fix it"}
	broken := o
	broken.Configure = func(context.Context, *SSH) error { return errors.New("no harness") }

	boxes := &taskBoxes{}
	require.NoError(t, StartUnattended(t.Context(), boxes, o, task))
	assert.Empty(t, boxes.deleted)
	assert.True(t, slices.ContainsFunc(cmds(), func(l string) bool { return strings.Contains(l, TaskDir("q1-code-1")+"/run.sh") }), "the runner starts")

	boxes = &taskBoxes{}
	assert.ErrorContains(t, StartUnattended(t.Context(), boxes, broken, task), "no harness")
	assert.Equal(t, []string{"q1-code-1"}, boxes.deleted, "a box it made, set up wrong")

	boxes = &taskBoxes{openErr: errors.New("can't ssh into q1-code-1")}
	assert.Error(t, StartUnattended(t.Context(), boxes, o, task))
	assert.Equal(t, []string{"q1-code-1"}, boxes.deleted, "a box it made and couldn't reach")

	boxes = &taskBoxes{there: true}
	assert.Error(t, StartUnattended(t.Context(), boxes, broken, task))
	assert.Empty(t, boxes.deleted, "a box that was there before")

	o.Box = ""
	assert.Error(t, StartUnattended(t.Context(), &taskBoxes{}, o, task), "a box of its own, named")
}

// Behind an egress proxy gh pr fails (sandbox-proxy refuses GraphQL), so
// a REST runner finds and opens the pull request with gh api instead:
// the repository from origin's URL, onto its default branch, with the
// title and body the agent wrote down -- and opens none when there's one.
func TestTaskRunnerOpensThePROverREST(t *testing.T) {
	const branch = "boxctl/x-ab12cd"
	writePR := `printf 'Fix the bug\n\n## Summary\nfixed\n' >"$GOAL/pr.md"`
	// gh api: no pull request on the branch (or one, if there), main is
	// the default branch, and an opened one is recorded with its body.
	gh := func(existing string) string {
		return `rec=$(dirname "$0")/created
case "$2" in
  "repos/o/n/pulls?state=all&head=o:` + branch + `") echo "` + existing + `";;
  repos/o/n) echo main;;
  repos/o/n/pulls) echo "$*" >>"$rec"; for a; do case "$a" in body=@*) cat "${a#body=@}" >>"$rec";; esac; done
    echo https://github.com/o/n/pull/9;;
  *) exit 1;;
esac`
	}
	runner := func(root string) TaskRunner {
		dir := pushedClone(t, root, "n", branch, true)
		// origin is GitHub's, as on a box, and git reaches it here.
		runIn(t, dir, "git", "remote", "set-url", "origin", "https://github.com/o/n.git")
		runIn(t, dir, "git", "config", "url."+filepath.Join(root, "n.git")+".insteadOf", "https://github.com/o/n.git")
		return TaskRunner{Dir: dir, Branch: branch, TaskDir: filepath.Join(root, "goal"), EnvFile: filepath.Join(root, "none"), GH: filepath.Join(root, "gh"), REST: true}
	}

	root := t.TempDir()
	g := runner(root)
	status, created := taskRunner(t, root, "", g, "GOAL="+g.TaskDir+"; "+writePR, gh(""))
	assert.Contains(t, status, `"status":"done"`)
	assert.Contains(t, status, `"pr_url":"https://github.com/o/n/pull/9"`)
	assert.Equal(t, "api repos/o/n/pulls -f head="+branch+" -f base=main -f title=Fix the bug -F body=@"+g.TaskDir+"/pr.md.body --jq .html_url\n## Summary\nfixed\n", created)

	// No file: the title comes from the last commit.
	root = t.TempDir()
	_, created = taskRunner(t, root, "", runner(root), "true", gh(""))
	assert.Contains(t, created, "-f title=the change ")

	// A follow-up's pull request is there already: found, not opened.
	root = t.TempDir()
	g = runner(root)
	status, created = taskRunner(t, root, "", g, "GOAL="+g.TaskDir+"; "+writePR, gh("https://github.com/o/n/pull/4"))
	assert.Empty(t, created)
	assert.Contains(t, status, `"pr_url":"https://github.com/o/n/pull/4"`)
}

// With an Azure DevOps origin, the REST runner finds and opens the pull
// request with curl against Azure DevOps' API (the proxy adds the PAT on a
// box): the default branch as the target, the file's title and body.
func TestTaskRunnerOpensAzureDevOpsPR(t *testing.T) {
	jq, err := exec.LookPath("jq")
	if err != nil {
		t.Skip("jq not installed")
	}
	const branch = "boxctl/x-ab12cd"
	writePR := `printf 'Fix the bug\n\n## Summary\nfixed\n' >"$GOAL/pr.md"`
	var mu sync.Mutex
	var created []string
	existing := 0
	const api = "/Coll/proj/_apis/git/repositories/n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == "GET" && r.URL.Path == api+"/pullrequests":
			assert.Equal(t, "refs/heads/"+branch, r.URL.Query().Get("searchCriteria.sourceRefName"))
			if existing > 0 {
				_, _ = fmt.Fprintf(w, `{"value":[{"pullRequestId":%d}]}`, existing)
				return
			}
			_, _ = io.WriteString(w, `{"value":[]}`)
		case r.Method == "GET" && r.URL.Path == api:
			_, _ = io.WriteString(w, `{"name":"n","defaultBranch":"refs/heads/main"}`)
		case r.Method == "POST" && r.URL.Path == api+"/pullrequests":
			b, _ := io.ReadAll(r.Body)
			created = append(created, string(b))
			_, _ = io.WriteString(w, `{"pullRequestId":7}`)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	origin := srv.URL + "/Coll/proj/_git/n"
	run := func() (string, []string) {
		root := t.TempDir()
		dir := pushedClone(t, root, "n", branch, true)
		runIn(t, dir, "git", "remote", "set-url", "origin", origin)
		runIn(t, dir, "git", "config", "url."+filepath.Join(root, "n.git")+".insteadOf", origin)
		bin := filepath.Join(root, "bin")
		require.NoError(t, os.MkdirAll(bin, 0o755))
		require.NoError(t, os.Symlink(jq, filepath.Join(bin, "jq")))
		g := TaskRunner{Dir: dir, Branch: branch, TaskDir: filepath.Join(root, "goal"), EnvFile: filepath.Join(root, "none"), GH: filepath.Join(root, "gh"), REST: true}
		status, _ := taskRunner(t, root, bin, g, "GOAL="+g.TaskDir+"; "+writePR, "exit 1")
		mu.Lock()
		defer mu.Unlock()
		got := created
		created = nil
		return status, got
	}

	status, posted := run()
	assert.Contains(t, status, `"status":"done"`)
	assert.Contains(t, status, `"pr_url":"`+origin+`/pullrequest/7"`)
	require.Len(t, posted, 1)
	var pr map[string]string
	require.NoError(t, json.Unmarshal([]byte(posted[0]), &pr))
	assert.Equal(t, map[string]string{"sourceRefName": "refs/heads/" + branch, "targetRefName": "refs/heads/main",
		"title": "Fix the bug", "description": "## Summary\nfixed\n"}, pr)

	// One there already (a follow-up's): found, not opened.
	mu.Lock()
	existing = 4
	mu.Unlock()
	status, posted = run()
	assert.Empty(t, posted)
	assert.Contains(t, status, `"pr_url":"`+origin+`/pullrequest/4"`)
}

// An unattended run pushes and opens its pull request with nobody
// attached, so --github env's token has to reach the runner with the
// agent's other credentials -- over stdin, into the file it deletes.
func TestStartTaskStagesTheGitHubEnvToken(t *testing.T) {
	bin, stdin := t.TempDir(), filepath.Join(t.TempDir(), "stdin")
	require.NoError(t, os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\ncat >>"+stdin+"\n"), 0o755))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	s := &Session{o: Options{GitHub: GitHubEnv, GitHubToken: func(string, string) (string, error) { return "gho_secret", nil }},
		Name: "b", Dir: "/root/api", Box: NewSSH("b", "root@b"), Mux: Tmux{}}
	s.resolveGitHub(t.Context())
	require.NoError(t, s.StartTask(t.Context(), Task{ID: "ab12cd", Prompt: "fix it", Env: "export X=1\n"}))
	in, err := os.ReadFile(stdin)
	require.NoError(t, err)
	assert.Contains(t, string(in), "export X=1\nexport GH_TOKEN='gho_secret'\n")
}
