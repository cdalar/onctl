package cmd

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/cdalar/onctl/pkg/cloud"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// taskStart is what an unattended start was asked for, in place of a box.
type taskStart struct {
	o     boxrun.Options
	t     boxrun.Task
	count int
}

// withTaskRun sets up onctl agent for a --repo, --task, --issue or --pr
// run without a service or a box: the boxes provider with no boxes on
// it, a Claude token and a GitHub token in the environment, and the
// unattended start recorded instead of made. The claude flags are put
// back afterwards.
func withTaskRun(t *testing.T) *taskStart {
	t.Helper()
	withHarnessRepo(t) // a home directory of the test's own, and GitHub's harness repository
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "sk-ant-oat01-test-xxxxxxxxxxxx")
	t.Setenv("ONCTL_GITHUB_TOKEN", "github_pat_test")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/vms" {
			t.Errorf("the service was asked for %s %s: only the box names are read before a start", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte("[]"))
	}))
	t.Cleanup(srv.Close)
	withProvider(t, &cloud.ProviderBoxes{Client: boxesapi.New(srv.URL, "tok")})

	started := &taskStart{}
	savedStart, savedGoMod, savedMux, savedMuxSet := startTask, repoHasGoMod, mux, muxExplicit
	savedBox, savedImage, savedSize, savedGitHub, savedAuth := claudeBox, claudeImage, claudeSize, claudeGitHub, claudeAuth
	t.Cleanup(func() {
		startTask, repoHasGoMod, mux, muxExplicit = savedStart, savedGoMod, savedMux, savedMuxSet
		claudeBox, claudeImage, claudeSize, claudeGitHub, claudeAuth = savedBox, savedImage, savedSize, savedGitHub, savedAuth
		claudeRepos, claudeTask, claudeIssue, claudePR, claudePrompt = nil, "", 0, 0, ""
		claudeWorkspace, claudeOwnBox, claudeHandoff, claudeDir = "", false, "", ""
		claudeCmd.Flags().Lookup("github").Changed = false
	})
	startTask = func(_ context.Context, o boxrun.Options, task boxrun.Task) error {
		started.o, started.t = o, task
		started.count++
		return nil
	}
	repoHasGoMod = func(context.Context, string) bool { return false }
	claudeCmd.SetContext(context.Background())
	return started
}

// A word or two isn't a task: the run acts on it with nobody to ask.
func TestCheckTaskText(t *testing.T) {
	for _, short := range []string{"auth", "fix it", "  fix   it  "} {
		err := checkTaskText(short)
		if err == nil || !strings.Contains(err.Error(), "at least 3 words") {
			t.Errorf("checkTaskText(%q) = %v, want a refusal", short, err)
		}
	}
	for _, ok := range []string{"", "fix the login bug", "make CI pass"} {
		if err := checkTaskText(ok); err != nil {
			t.Errorf("checkTaskText(%q) = %v", ok, err)
		}
	}
}

// The issue's task tells Claude where to read the issue and to close it
// from the pull request; what --task adds comes after.
func TestIssueTask(t *testing.T) {
	g := issueTask("o/n", 42, "")
	for _, want := range []string{"issue #42 of o/n", "gh issue view 42 --repo o/n --comments", `"Closes #42"`} {
		if !strings.Contains(g, want) {
			t.Errorf("task lacks %q:\n%s", want, g)
		}
	}
	if g := issueTask("o/n", 42, " keep it small \n"); !strings.HasSuffix(g, "\n\nkeep it small") {
		t.Errorf("extra instructions not appended: %q", g)
	}
}

// The labels are how the service and the runs lists tell what a box is
// for without connecting to it; only an unattended run asks to be paused
// when done, since an attended one has someone at it.
func TestRunLabels(t *testing.T) {
	got := runLabels("code", []string{"cdalar/onctl-runners"}, "onctl/issue-29-0ca8", 29, 0)
	want := map[string]string{"boxctl.run": "code", "boxctl.agent": "claude", "boxctl.branch": "onctl/issue-29-0ca8", "boxctl.repo": "cdalar/onctl-runners", "boxctl.issue": "29", "boxctl.pause-when-done": "10m"}
	if !maps.Equal(got, want) {
		t.Errorf("unattended labels = %v, want %v", got, want)
	}
	got = runLabels("", []string{"o/a"}, "fix/x", 0, 7)
	want = map[string]string{"boxctl.run": "repo", "boxctl.agent": "claude", "boxctl.branch": "fix/x", "boxctl.repo": "o/a", "boxctl.pr": "7"}
	if !maps.Equal(got, want) {
		t.Errorf("attended pull request labels = %v, want %v", got, want)
	}
}

// --task starts the run unattended on a box of its own -- nothing is
// attached -- and says where it is and how to follow it.
func TestTaskStartsUnattended(t *testing.T) {
	started := withTaskRun(t)
	claudeRepos, claudeTask = []string{"acme/web"}, "fix the login bug"
	var err error
	out := captureStdout(t, func() { err = claudeCmd.RunE(claudeCmd, []string{"--verbose"}) })
	require.NoError(t, err)
	require.Equal(t, 1, started.count)

	o, task := started.o, started.t
	assert.Equal(t, []string{"acme/web"}, o.Repos)
	assert.Regexp(t, `^web-fix-login-bug-[0-9a-f]{4}$`, o.Box, "a box of the run's own, named for the repository and the task")
	assert.Regexp(t, `^onctl/fix-login-bug-[0-9a-f]{4}$`, o.Branch)
	assert.False(t, o.BranchExists)
	assert.True(t, o.Create)
	assert.True(t, o.Detach)
	assert.False(t, o.Ephemeral, "the box stays for the run that goes on without the CLI")
	assert.Equal(t, "code", o.Spec.Labels[boxrun.LabelRun])
	assert.Equal(t, "10m", o.Spec.Labels[boxrun.LabelPauseWhenDone])

	// Nobody is attached to lend a token, so the run gets the one from
	// this machine's environment -- in its own, not on the box's disk.
	assert.Equal(t, boxrun.GitHubEnv, o.GitHub)
	token, err := o.GitHubToken(o.Box, "acme/web")
	require.NoError(t, err)
	assert.Equal(t, "github_pat_test", token)

	assert.True(t, strings.HasPrefix(task.Prompt, "fix the login bug\n"), task.Prompt)
	assert.Contains(t, task.Prompt, "clone of acme/web on the new branch "+o.Branch)
	assert.Contains(t, task.Prompt, boxrun.TaskDir(task.ID)+"/pr.md")
	assert.Contains(t, task.Env, "CLAUDE_CODE_OAUTH_TOKEN")
	assert.Equal(t, []string{"--verbose"}, task.Args, "arguments after -- reach claude")

	assert.Contains(t, out, "Box:    "+o.Box+"\n")
	assert.Contains(t, out, "Branch: "+o.Branch+"\n")
	assert.Contains(t, out, "Logs:   onctl agent logs "+o.Box+" [-f]\n")
	assert.Contains(t, out, "Status: onctl agent status "+o.Box+" [--wait]\n")
}

// Several repositories are one run: cloned side by side, the same
// branch in each, and a pull request file per repository.
func TestTaskOnSeveralRepos(t *testing.T) {
	started := withTaskRun(t)
	claudeRepos, claudeTask = []string{"acme/web", "acme/api"}, "rename the login endpoint"
	out := captureStdout(t, func() { require.NoError(t, claudeCmd.RunE(claudeCmd, nil)) })
	assert.Equal(t, []string{"acme/web", "acme/api"}, started.o.Repos)
	assert.True(t, strings.HasPrefix(started.o.Box, "workspace-"), started.o.Box)
	assert.Equal(t, "acme/web,acme/api", started.o.Spec.Labels[boxrun.LabelRepo])
	assert.Contains(t, started.t.Prompt, "/pr-web.md")
	assert.Contains(t, started.t.Prompt, "/pr-api.md")
	assert.Contains(t, out, "Repos:  acme/web, acme/api\n")
}

// Without --repo the task is for the repository of the directory it's
// run in.
func TestTaskUsesThisDirectorysRepo(t *testing.T) {
	started := withTaskRun(t)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "none"))
	dir := t.TempDir()
	run(t, dir, "git", "init", "-q")
	run(t, dir, "git", "remote", "add", "origin", "https://github.com/acme/web.git")
	t.Chdir(dir)
	claudeTask = "fix the login bug"
	captureStdout(t, func() { require.NoError(t, claudeCmd.RunE(claudeCmd, nil)) })
	assert.Equal(t, []string{"acme/web"}, started.o.Repos)
}

// What can't work is refused before any box is made: the start is never
// reached.
func TestTaskRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(t *testing.T)
		want string
	}{
		"a task under three words": {func(*testing.T) { claudeTask = "fix it" }, "at least 3 words"},
		// Nobody is there to type /login on the box.
		"no saved Claude token": {func(*testing.T) { claudeAuth = claudeAuthLogin }, "onctl agent login"},
		// The test has no terminal to ask for one on.
		"no GitHub token": {func(t *testing.T) { t.Setenv("ONCTL_GITHUB_TOKEN", "") }, "ONCTL_GITHUB_TOKEN"},
		// A forwarded token is lent only while attached.
		"--github forward": {func(t *testing.T) { require.NoError(t, claudeCmd.Flags().Set("github", githubForward)) }, "--github forward"},
		"--github off":     {func(t *testing.T) { require.NoError(t, claudeCmd.Flags().Set("github", githubOff)) }, "--github off"},
		"--prompt":         {func(*testing.T) { claudePrompt = "hello there" }, "--prompt"},
		"--workspace":      {func(*testing.T) { claudeWorkspace = "auth" }, "can't be combined with --workspace"},
	} {
		t.Run(name, func(t *testing.T) {
			started := withTaskRun(t)
			claudeRepos, claudeTask = []string{"acme/web"}, "fix the login bug"
			c.set(t)
			err := claudeCmd.RunE(claudeCmd, nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.want)
			assert.Zero(t, started.count, "a refused run must not reach a box")
		})
	}
}

// --issue is a task Claude reads from the issue, so it's one
// repository's; its number names the box and is labelled on it.
func TestIssueRun(t *testing.T) {
	started := withTaskRun(t)
	claudeRepos, claudeIssue = []string{"acme/web", "acme/api"}, 12
	err := claudeCmd.RunE(claudeCmd, nil)
	require.ErrorContains(t, err, "--issue is an issue of one repository")
	assert.Zero(t, started.count)

	claudeRepos = []string{"acme/web"}
	captureStdout(t, func() { require.NoError(t, claudeCmd.RunE(claudeCmd, nil)) })
	require.Equal(t, 1, started.count)
	assert.Contains(t, started.t.Prompt, "Resolve GitHub issue #12 of acme/web")
	assert.Regexp(t, `^web-issue-12-[0-9a-f]{4}$`, started.o.Box)
	assert.Equal(t, "12", started.o.Spec.Labels[boxrun.LabelIssue])
	assert.Equal(t, "code", started.o.Spec.Labels[boxrun.LabelRun])
}

// --issue and --pr are a repository on a box like --repo is, so the
// flags about a project here are refused with them too.
func TestIssueAndPRConflicts(t *testing.T) {
	flags := map[string]func(){
		"--workspace": func() { claudeWorkspace = "auth" },
		"--own-box":   func() { claudeWorkspace, claudeOwnBox = "auth", true },
		"--handoff":   func() { claudeHandoff = "abc" },
		"--dir":       func() { claudeDir = "." },
	}
	for _, run := range []string{"--issue", "--pr"} {
		for flag, set := range flags {
			t.Run(run+" "+flag, func(t *testing.T) {
				started := withTaskRun(t)
				claudeRepos = []string{"acme/web"}
				if run == "--issue" {
					claudeIssue = 12
				} else {
					claudePR = 7
				}
				set()
				err := claudeCmd.RunE(claudeCmd, nil)
				require.Error(t, err)
				assert.Contains(t, err.Error(), "can't be combined with")
				assert.Contains(t, err.Error(), flag)
				assert.Zero(t, started.count)
			})
		}
	}
}

// The commands that follow a run name the provider it's on: without it
// they'd look for the box on the default one.
func TestTaskStarted(t *testing.T) {
	o := boxrun.Options{Box: "web-fix-a1b2", Branch: "onctl/fix-a1b2", Repos: []string{"acme/web"}, Command: "onctl -p hetzner agent"}
	withProvider(t, &cloud.ProviderHetzner{})
	assert.Equal(t, "Box:    web-fix-a1b2\nBranch: onctl/fix-a1b2\nLogs:   onctl -p hetzner agent logs web-fix-a1b2 [-f]\nStatus: onctl -p hetzner agent status web-fix-a1b2 [--wait]\n", taskStarted(o))
}
