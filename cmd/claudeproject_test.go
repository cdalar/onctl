package cmd

import (
	"context"
	"errors"
	"fmt"
	"github.com/cdalar/onctl/pkg/backlog"
	"github.com/cdalar/onctl/pkg/forge"
	"github.com/cdalar/onctl/pkg/project"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"testing"

	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeProject is GitHub as --project reads it: files of the project repository,
// each repository's head, and the files changed since a commit.
type fakeProject struct {
	files   map[string]string   // "owner/name:path" -> content
	heads   map[string]string   // owner/name -> sha
	changed map[string][]string // "owner/name:base...head" -> files
	token   string
	hidden  map[string]bool // repositories the token can't see: GitHub's 404, for the repository and its files alike
}

func (f *fakeProject) File(_ context.Context, repo, path string) ([]byte, error) {
	c, ok := f.files[repo+":"+path]
	if !ok {
		return nil, fmt.Errorf("%s: %w", path, fs.ErrNotExist)
	}
	return []byte(c), nil
}

func (f *fakeProject) Head(_ context.Context, repo string) (string, string, error) {
	if f.hidden[repo] {
		return "", "", &forge.APIError{Status: http.StatusNotFound}
	}
	sha, ok := f.heads[repo]
	if !ok {
		return "", "", errors.New("Not Found")
	}
	return "main", sha, nil
}

func (f *fakeProject) Changed(_ context.Context, repo, base, head string) ([]string, error) {
	files, ok := f.changed[repo+":"+base+"..."+head]
	if !ok {
		return nil, errors.New("Not Found")
	}
	return files, nil
}

const webProject = `version: 1
name: web
repos:
  - name: web
    url: https://github.com/acme/web
    modules:
      - {name: auth, paths: [src/auth/**]}
      - {name: ui, paths: [src/ui/**]}
`

// withProject is withTaskRun with GitHub's answers for --project faked.
func withProject(t *testing.T) (*taskStart, *fakeProject) {
	started := withTaskRun(t)
	withProjectsDir(t)
	f := &fakeProject{
		files: map[string]string{
			"acme/web-project:project.yaml":                     webProject,
			"acme/web-project:repos/web/modules/auth/AGENTS.md": "---\nverified: old\n---\n",
			"acme/web-project:repos/web/modules/ui/AGENTS.md":   "---\nverified: old\n---\n",
		},
		heads:   map[string]string{"acme/web": "head1", "acme/api": "head2"},
		changed: map[string][]string{"acme/web:old...head1": {"src/auth/login.ts"}},
	}
	saved := projectGitHub
	projectGitHub = func(token string) projectSource { f.token = token; return f }
	t.Cleanup(func() { projectGitHub, claudeProject, claudeBootstrap, claudeWholeProject = saved, "", false, false })
	return started, f
}

// The project repository is cloned beside the task's repository on the same branch,
// so its pull request is opened like the code's; the prompt names the
// notes on the box, flags only the module whose code moved, and gives
// the commit to record.
func TestTaskWithProject(t *testing.T) {
	started, f := withProject(t)
	claudeRepos, claudeTask, claudeProject = []string{"acme/web"}, "fix the login bug", "acme/web-project"
	captureStdout(t, func() { require.NoError(t, claudeCmd.RunE(claudeCmd, nil)) })
	require.Equal(t, 1, started.count)

	o, p := started.o, started.t.Prompt
	assert.Equal(t, []string{"acme/web", "acme/web-project"}, o.Repos)
	assert.Equal(t, "acme/web,acme/web-project", o.Spec.Labels[boxrun.LabelRepo])
	assert.Regexp(t, `^web-fix-login-bug-`, o.Box, "named for the task's repository, not the notes")
	assert.Equal(t, "github_pat_test", f.token, "the project repository is read with the run's token")

	assert.Contains(t, p, "/pr-web.md")
	assert.Contains(t, p, "/pr-web-project.md", "the notes get a pull request of their own")
	assert.Contains(t, p, "/root/workspace/web-project is a clone of acme/web-project")
	assert.Contains(t, p, "/root/workspace/web-project/repos/web/modules/auth/AGENTS.md")
	assert.Contains(t, p, "acme/web, module auth: 1 file(s) changed since old")
	assert.NotContains(t, p, "module ui: ", "notes whose code didn't move aren't flagged")
	assert.Contains(t, p, "For acme/web that commit is head1.")
	// The project repository has no repos/web/AGENTS.md: the agent isn't sent to read
	// a file that isn't there (an e2e run read one that wasn't).
	assert.Contains(t, p, "acme/web (/root/workspace/web): no repository notes yet")
}

// With repos/web/AGENTS.md in the project repository, the prompt names it to read.
func TestTaskWithProjectRepoNotes(t *testing.T) {
	started, f := withProject(t)
	f.files["acme/web-project:repos/web/AGENTS.md"] = "# web\n"
	claudeRepos, claudeTask, claudeProject = []string{"acme/web"}, "fix the login bug", "acme/web-project"
	captureStdout(t, func() { require.NoError(t, claudeCmd.RunE(claudeCmd, nil)) })
	assert.Contains(t, started.t.Prompt, "acme/web (/root/workspace/web): /root/workspace/web-project/repos/web/AGENTS.md\n")
}

// --project is refused before a box exists when it can't work: no
// project.yaml (the project repository isn't bootstrapped), a short name
// no project found has, a run with no new
// branch, or the project repository also being a target.
func TestProjectRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(f *fakeProject)
		want string
	}{
		"no project.yaml":     {func(f *fakeProject) { delete(f.files, "acme/web-project:project.yaml") }, "has no project.yaml"},
		"bad project.yaml":    {func(f *fakeProject) { f.files["acme/web-project:project.yaml"] = "version: 9\n" }, "version 9"},
		"unknown short name":  {func(*fakeProject) { claudeProject = "web" }, "no project called web"},
		"on a PR's branch":    {func(*fakeProject) { claudePR = 7 }, "leave it out with --pr"},
		"project is a repo":   {func(*fakeProject) { claudeProject = "acme/web" }, "is also a --repo"},
		"target head unknown": {func(f *fakeProject) { delete(f.heads, "acme/web") }, "the commit acme/web starts from"},
	} {
		t.Run(name, func(t *testing.T) {
			started, f := withProject(t)
			withProjects(t, nil, nil) // none found: a short name is looked up there
			claudeRepos, claudeTask, claudeProject = []string{"acme/web"}, "fix the login bug", "acme/web-project"
			c.set(f)
			var err error
			captureStdout(t, func() { err = claudeCmd.RunE(claudeCmd, nil) })
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.want)
			assert.Zero(t, started.count, "a refused run must not reach a box")
		})
	}
}

// A repository project.yaml doesn't list still runs, with notes for the
// listed ones only: the project repository may not cover every repository yet.
func TestProjectWithUnlistedRepo(t *testing.T) {
	started, _ := withProject(t)
	claudeRepos, claudeTask, claudeProject = []string{"acme/web", "acme/api"}, "rename the login endpoint", "acme/web-project"
	captureStdout(t, func() { require.NoError(t, claudeCmd.RunE(claudeCmd, nil)) })
	p := started.t.Prompt
	assert.Contains(t, p, "acme/api has no entry in")
	assert.Contains(t, p, "For acme/web that commit is head1.")
	assert.NotContains(t, p, "head2")
}

// --bootstrap on a project repository with no project.yaml: the canned discovery
// task, with --task as guidance, the project repository cloned beside the code so
// its notes get a pull request, and each repository's starting commit
// given to record as verified.
func TestBootstrap(t *testing.T) {
	started, f := withProject(t)
	delete(f.files, "acme/web-project:project.yaml")
	f.heads["acme/web-project"] = "n1"
	claudeRepos, claudeProject, claudeBootstrap = []string{"acme/web"}, "acme/web-project", true
	claudeTask = "the docs folder is out of scope"
	captureStdout(t, func() { require.NoError(t, claudeCmd.RunE(claudeCmd, nil)) })
	require.Equal(t, 1, started.count)

	o, p := started.o, started.t.Prompt
	assert.Equal(t, []string{"acme/web", "acme/web-project"}, o.Repos)
	assert.Regexp(t, `^web-bootstrap-notes-`, o.Box)
	assert.True(t, strings.HasPrefix(p, project.BootstrapTask+"\n\nthe docs folder is out of scope"), p)
	assert.Contains(t, p, "/pr-web-project.md")
	assert.Contains(t, p, "It has no project.yaml yet")
	assert.Contains(t, p, "- acme/web, in /root/workspace/web, at commit head1")
}

// --bootstrap on a project that has a project.yaml adds --repo's
// repositories to it: the agent is told to add their entries, modules
// included, and leave the ones there alone -- not to write the manifest
// from scratch, which would lose what a person decided.
func TestBootstrapAddsToProject(t *testing.T) {
	started, f := withProject(t)
	f.files["acme/web-project:project.yaml"] = webProject
	f.heads["acme/web-project"] = "n1"
	claudeRepos, claudeProject, claudeBootstrap = []string{"acme/api"}, "acme/web-project", true
	captureStdout(t, func() { require.NoError(t, claudeCmd.RunE(claudeCmd, nil)) })
	require.Equal(t, 1, started.count)

	o, p := started.o, started.t.Prompt
	assert.Equal(t, []string{"acme/api", "acme/web-project"}, o.Repos)
	assert.Contains(t, p, "this run adds the ones below to it")
	assert.Contains(t, p, "- acme/api, in /root/workspace/api, at commit head2")
	assert.Contains(t, p, "Leave every other line of project.yaml as it is")
	assert.NotContains(t, p, "It has no project.yaml yet")
}

// --bootstrap is refused before a box exists when it can't work: the
// overlay's manifest lists --repo already or doesn't parse, has no commit for a pull request to
// start from, isn't named, or the run is on an issue or a PR.
func TestBootstrapRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(f *fakeProject)
		want string
	}{
		"already listed":   {func(f *fakeProject) { f.files["acme/web-project:project.yaml"] = webProject }, "lists acme/web already"},
		"bad project.yaml": {func(f *fakeProject) { f.files["acme/web-project:project.yaml"] = "version: 9\n" }, "version 9"},
		"empty project":    {func(f *fakeProject) { delete(f.heads, "acme/web-project") }, "needs a commit"},
		// A token that can't see the project repository gets 404 for its
		// project.yaml too: that isn't "no project.yaml, no commit".
		"token can't see it": {func(f *fakeProject) {
			f.files["acme/web-project:project.yaml"] = webProject
			f.hidden = map[string]bool{"acme/web-project": true}
		}, "can't see it: give that token access to acme/web-project"},
		"no --project": {func(*fakeProject) { claudeProject = "" }, "name it with --project"},
		"with --pr":    {func(*fakeProject) { claudePR = 7 }, "not with --issue or --pr"},
	} {
		t.Run(name, func(t *testing.T) {
			started, f := withProject(t)
			delete(f.files, "acme/web-project:project.yaml")
			f.heads["acme/web-project"] = "n1"
			claudeRepos, claudeProject, claudeBootstrap = []string{"acme/web"}, "acme/web-project", true
			c.set(f)
			var err error
			captureStdout(t, func() { err = claudeCmd.RunE(claudeCmd, nil) })
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.want)
			assert.Zero(t, started.count, "a refused run must not reach a box")
		})
	}
}

// --project alone is an attended session on the whole project: every
// repository project.yaml lists and the project's own, on the project's
// box -- not claude-workspace, which every project would share -- with
// the notes in the system prompt, as there's no task to add them to.
func TestProjectSession(t *testing.T) {
	started, f := withProject(t)
	f.files["acme/web-project:project.yaml"] = webProject + "  - {name: api, url: \"git@github.com:acme/api.git\"}\n"
	claudeProject = "acme/web-project"
	require.NoError(t, resolveProject(t.Context()))
	o, task, err := repoRun(claudeCmd, []string{"--model", "opus"})
	require.NoError(t, err)
	assert.Nil(t, task, "attended")
	assert.Zero(t, started.count)

	assert.Equal(t, []string{"acme/web", "acme/api", "acme/web-project"}, o.Repos)
	assert.Equal(t, "claude-web-project", o.Box)
	assert.True(t, o.DirSet, "a box holding something else is refused")
	assert.Equal(t, boxrun.GitHubForward, o.GitHub, "no token is kept on the box")
	assert.Equal(t, "onctl agent --project acme/web-project", o.AttachHint)
	require.Equal(t, []string{"--model", "opus", "--append-system-prompt"}, o.Args[:3])
	p := o.Args[3]
	assert.Contains(t, p, "/root/workspace/web-project is a clone of acme/web-project")
	assert.Contains(t, p, "acme/web, module auth: 1 file(s) changed since old")
	assert.Contains(t, p, "For acme/api that commit is head2.")
	assert.NotContains(t, p, "gh api", "its tasks are kept on this machine: an issue would never be read")

	// A project whose tasks are kept in its issues is told to file them there.
	require.NoError(t, backlogLocalFor("acme/web-project").SetKeptIn(backlog.InIssues))
	o, _, err = repoRun(claudeCmd, []string{"--model", "opus"})
	require.NoError(t, err)
	assert.Contains(t, o.Args[3], "gh api repos/acme/web-project/issues")
}

// --repo narrows a project's session, and the way back says so: without
// it the next one would be the whole project's.
func TestProjectSessionOnSomeRepos(t *testing.T) {
	_, f := withProject(t)
	f.files["acme/web-project:project.yaml"] = webProject + "  - {name: api, url: \"https://github.com/acme/api\"}\n"
	claudeProject, claudeRepos, claudeBox = "acme/web-project", []string{"acme/api"}, "mine"
	require.NoError(t, resolveProject(t.Context()))
	o, _, err := repoRun(claudeCmd, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"acme/api", "acme/web-project"}, o.Repos)
	assert.Equal(t, "mine", o.Box)
	assert.Equal(t, "onctl agent --project acme/web-project --repo acme/api --box mine", o.AttachHint)
}

// An unattended run on a project works on its repositories too, not on
// the one of the directory it's started from.
func TestProjectTaskWithoutRepo(t *testing.T) {
	started, _ := withProject(t)
	claudeProject, claudeTask = "acme/web-project", "fix the login bug"
	captureStdout(t, func() { require.NoError(t, claudeCmd.RunE(claudeCmd, nil)) })
	assert.Equal(t, []string{"acme/web", "acme/web-project"}, started.o.Repos)
}

// --project was the directory flag, and the plugin's handoff still
// passes one: it stays a directory, never a project by that name.
func TestProjectPathIsADirectory(t *testing.T) {
	withProject(t)
	for _, v := range []string{"/src/app", ".", "../app", "~/app"} {
		claudeProject, claudeDir = v, ""
		require.NoError(t, projectPathFlag())
		assert.Equal(t, v, claudeDir)
		assert.Empty(t, claudeProject)
	}
	claudeProject, claudeDir = "/src/app", "/src/other"
	assert.ErrorContains(t, projectPathFlag(), "give one, with --dir")
	claudeProject, claudeDir = "acme/web-project", ""
	require.NoError(t, projectPathFlag())
	assert.Equal(t, "acme/web-project", claudeProject)
}

// Claude keeps only the last --append-system-prompt, so a second note --
// the egress proxy's after the project's -- joins the first.
func TestInstructKeepsEveryNote(t *testing.T) {
	var o boxrun.Options
	instruct(&o, "one")
	instruct(&o, "two")
	assert.Equal(t, []string{"--append-system-prompt", "one\n\ntwo"}, o.Args)
}

// A box name is cut short, but two projects never share a box for it.
func TestProjectBox(t *testing.T) {
	assert.Equal(t, "claude-shop-project", projectBox("acme/shop-project"))
	a, b := projectBox("acme/customer-portal-web-project"), projectBox("acme/customer-portal-webhooks-project")
	assert.NotEqual(t, a, b)
	assert.Regexp(t, `^claude-customer-portal-web?-?[0-9a-f]{4}$`, a)
	assert.Equal(t, a, projectBox("Acme/Customer-Portal-Web-Project"), "GitHub ignores case")
}

const (
	adoProject = "https://ado.internal/DefaultCollection/proj/_git/web-project"
	adoWeb     = "https://ado.internal/DefaultCollection/proj/_git/web"
	adoYAML    = `version: 1
name: web
repos:
  - name: web
    url: https://ado.internal/DefaultCollection/proj/_git/web
    modules:
      - {name: auth, paths: [src/auth/**]}
`
)

// withAzureProject fakes the Azure DevOps collection a project is read
// from, by "project/repository:path" as Code names them.
func withAzureProject(t *testing.T) (*fakeProject, *string) {
	f := &fakeProject{
		files: map[string]string{
			"proj/web-project:project.yaml":                     adoYAML,
			"proj/web-project:repos/web/modules/auth/AGENTS.md": "---\nverified: old\n---\n",
		},
		heads:   map[string]string{"proj/web": "head1"},
		changed: map[string][]string{"proj/web:old...head1": {"src/auth/login.ts"}},
	}
	var asked string
	saved := projectAzure
	projectAzure = func(collection, pat string) azureFiles { asked = collection + " " + pat; return f }
	t.Cleanup(func() { projectAzure, claudeProject, claudeBootstrap, claudeWholeProject = saved, "", false, false })
	return f, &asked
}

// A project on Azure DevOps: its project.yaml is read from the collection
// with the PAT, from this host; its repositories, named by URL, are
// cloned beside it, and the prompt flags the notes whose code moved, as
// on GitHub -- but tells of no backlog in GitHub issues, which it hasn't.
func TestTaskWithAzureDevOpsProject(t *testing.T) {
	started := withTaskRun(t)
	withEgress(t, egressProxy, claudeAuthAuto)
	t.Setenv("ONCTL_GITHUB_TOKEN", "")
	t.Setenv("ONCTL_ADO_PAT", "ado-pat-real")
	_, asked := withAzureProject(t)
	claudeTask, claudeProject = "fix the login bug", adoProject

	captureStdout(t, func() { require.NoError(t, claudeCmd.RunE(claudeCmd, nil)) })
	require.Equal(t, 1, started.count)
	assert.Equal(t, "https://ado.internal/DefaultCollection ado-pat-real", *asked)
	assert.Equal(t, []string{adoWeb, adoProject}, started.o.Repos)
	assert.Equal(t, "ado-pat-real", started.o.Spec.EgressSecrets["azuredevops"])
	assert.NotContains(t, started.o.Spec.EgressSecrets, "github", "no GitHub token for an Azure DevOps project")
	p := started.t.Prompt
	assert.Contains(t, p, "module auth: 1 file(s) changed since old")
	assert.Contains(t, p, "For "+adoWeb+" that commit is head1.")
}

// A project is on one forge: an Azure DevOps project listing a GitHub
// repository, or one in another collection, is refused before a box.
func TestAzureDevOpsProjectRefusals(t *testing.T) {
	started := withTaskRun(t)
	withEgress(t, egressProxy, claudeAuthAuto)
	t.Setenv("ONCTL_ADO_PAT", "ado-pat-real")
	f, _ := withAzureProject(t)

	f.files["proj/web-project:project.yaml"] = strings.Replace(adoYAML, adoWeb, "https://github.com/acme/web", 1)
	claudeTask, claudeProject = "fix the login bug", adoProject
	err := claudeCmd.RunE(claudeCmd, nil)
	assert.ErrorContains(t, err, "a project is on one forge")

	src, err := projectSourceFor(t.Context(), adoProject, "")
	require.NoError(t, err)
	_, err = src.File(t.Context(), "https://other.host/Coll/proj/_git/web", "x")
	assert.ErrorContains(t, err, "another collection")

	t.Setenv("ONCTL_ADO_PAT", "")
	t.Setenv("AZURE_DEVOPS_EXT_PAT", "")
	claudeProject = adoProject
	err = claudeCmd.RunE(claudeCmd, nil)
	assert.ErrorContains(t, err, "ONCTL_ADO_PAT")
	assert.Zero(t, started.count, "nothing started")
}

// A notes pull request verifies a repository's modules at one commit, so
// their staleness check asks the forge once for it, not once per module:
// on a project of ten modules that was most of a session's silent start.
func TestChangedOnce(t *testing.T) {
	var mu sync.Mutex
	asked := map[string]int{}
	changed := changedOnce(func(sha string) ([]string, error) {
		mu.Lock()
		asked[sha]++
		mu.Unlock()
		return []string{sha + ".go"}, nil
	})
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			files, err := changed("abc")
			assert.NoError(t, err)
			assert.Equal(t, []string{"abc.go"}, files)
		}()
	}
	wg.Wait()
	_, _ = changed("def")
	assert.Equal(t, map[string]int{"abc": 1, "def": 1}, asked)
}
