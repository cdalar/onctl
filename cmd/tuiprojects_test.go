package cmd

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/forge"
	boxrun "github.com/cdalar/onctl/pkg/run"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Projects are :repos' groups: a project's row heads its repositories,
// the <name>-project repository being that heading, not a row; the
// repositories in no project come after. Only the active project's group
// is open at the start; → opens one, ← closes it (from a repository
// too, landing on the heading). / finds a repository inside a closed
// group and shows it under its heading. u on a heading makes the
// project active, and again none; a asks which box, offering the
// project's own; enter shows its details.
func TestTUIReposGroups(t *testing.T) {
	withCloudProvider(t, "hetzner")
	now := time.Now()
	withProjects(t, []ghRepo{
		{FullName: "acme/web", PushedAt: now},
		{FullName: "acme/api", PushedAt: now.Add(-time.Minute)},
		{FullName: "cdalar/onctl", PushedAt: now.Add(-2 * time.Minute)},
		{FullName: "acme/shop-project", Private: true, PushedAt: now.Add(-3 * time.Minute)},
		{FullName: "acme/draft-project", PushedAt: now.Add(-4 * time.Minute)},
	}, map[string]string{"acme/shop-project:project.yaml": shopYAML("shop")})

	m := listed(t, tuiFixture(), 140, 40)
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "repos")
	m, cmd := press(t, m, "enter")
	m = deliver(t, m, cmd)
	require.Equal(t, reposView, m.top().view)
	const head = "project:acme/shop-project"
	closed := head + " cdalar/onctl acme/draft-project"
	open := head + " acme/shop-project|acme/web acme/shop-project|acme/api cdalar/onctl acme/draft-project"
	assert.Equal(t, closed, keys(m.rows()), "closed: no project is active")
	assert.Contains(t, m.View(), "▸   shop (2 repos)")

	m, _ = press(t, m, "right")
	assert.Equal(t, open, keys(m.rows()))
	assert.Contains(t, m.View(), "▾   shop (2 repos)")
	m, _ = press(t, m, "j")
	m, _ = press(t, m, "left")
	assert.Equal(t, closed, keys(m.rows()))
	assert.Equal(t, head, m.currentRow().key, "← from a repository lands on its heading")

	m.filter.SetValue("api")
	assert.Equal(t, head+" acme/shop-project|acme/api", keys(m.rows()), "/ looks inside a closed group")
	m.filter.SetValue("shop")
	assert.Equal(t, head, keys(m.rows()), "the heading matches by its own name")
	m.filter.SetValue("")

	m, _ = press(t, m, "u")
	assert.Equal(t, "acme/shop-project", loadActiveProject())
	assert.Regexp(t, `Project:\s+shop`, m.View())
	assert.Contains(t, m.View(), "▾ ● shop")
	assert.Equal(t, open, keys(m.rows()), "the active project's group opens")

	// A new tui opens on the active project's group, the others closed.
	m2 := listed(t, tuiFixture(), 140, 40)
	_ = m2.openView(reposView)
	m2 = deliver(t, m2, m2.list("repos"))
	assert.Equal(t, open, keys(m2.rows()))

	m, _ = press(t, m, "a")
	require.NotNil(t, m.dialog)
	assert.Contains(t, m.View(), "claude-shop-project")
	m, _ = press(t, m, "esc")

	m, _ = press(t, m, "enter")
	assert.Equal(t, "shop", m.top().title)
	assert.Contains(t, m.View(), "acme/api")
	m, _ = press(t, m, "esc")

	// u on one of its repositories is u on the project: none active now.
	m, _ = press(t, m, "j")
	m, _ = press(t, m, "u")
	assert.Empty(t, loadActiveProject(), "u on the active project makes none active")
	assert.Contains(t, m.View(), "u on :repos")
}

// :projects is gone: Repos holds them.
func TestTUINoProjectsView(t *testing.T) {
	assert.Nil(t, findView("projects"))
}

// a on Azure DevOps leaves the network to Settings' Network row, as on
// GitHub: forcing --egress proxy on fc failed every session on a host
// without sandbox-proxy, with no way round it in the tui.
func TestClaudeArgsAzureDevOpsEgressFromSettings(t *testing.T) {
	withCloudProvider(t, "fc")
	assert.Equal(t, "agent --project "+adoProject+" --provider fc", strings.Join(claudeProjectArgs(adoProject, ""), " "))
	assert.Equal(t, "agent --repo "+adoWeb+" --box b --provider fc", strings.Join(claudeRepoArgs(adoWeb, "b"), " "))
}

// A project's row says how many repos it has; no repos is not every repo.
func TestTUIProjectRowRepos(t *testing.T) {
	withCloudProvider(t, "hetzner")
	m := listed(t, tuiFixture(), 140, 40)
	shop := foundProject{Repo: "acme/shop-project", Repos: []string{"acme/web", "acme/api"}}
	assert.True(t, strings.HasSuffix(m.projectRow(shop).cells[0], " (2 repos)"), m.projectRow(shop).cells[0])
	empty := foundProject{Repo: "acme/empty-project"}
	assert.True(t, strings.HasSuffix(m.projectRow(empty).cells[0], " (0 repos)"), "no repos is not every repo: %s", m.projectRow(empty).cells[0])
}

// + on a repository offers only the projects that don't list it yet (a
// project's repositories are listed once), and picking one starts the
// run that adds it -- modules and notes included, which a person can't
// be expected to write -- as `onctl agent --project P --bootstrap --repo
// R`. On a heading it says where + works.
func TestTUIAddRepoToProject(t *testing.T) {
	withCloudProvider(t, "hetzner")
	now := time.Now()
	withProjects(t, []ghRepo{
		{FullName: "acme/web", PushedAt: now},
		{FullName: "acme/api", PushedAt: now.Add(-time.Minute)},
		{FullName: "cdalar/onctl", PushedAt: now.Add(-2 * time.Minute)},
		{FullName: "acme/shop-project", Private: true, PushedAt: now.Add(-3 * time.Minute)},
		{FullName: "acme/blog-project", Private: true, PushedAt: now.Add(-4 * time.Minute)},
	}, map[string]string{
		"acme/shop-project:project.yaml": shopYAML("shop"),
		"acme/blog-project:project.yaml": "version: 1\nname: blog\nrepos:\n  - {name: web, url: https://github.com/acme/web}\n",
	})

	m := listed(t, tuiFixture(), 140, 40)
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "repos")
	m, cmd := press(t, m, "enter")
	m = deliver(t, m, cmd)
	require.Equal(t, "project:acme/shop-project project:acme/blog-project cdalar/onctl", keys(m.rows()))

	m, _ = press(t, m, "+")
	require.NotNil(t, m.dialog)
	assert.True(t, m.dialog.alert, "not on a heading: it says why")
	assert.Contains(t, m.View(), "press it on a repository's row")
	m = ack(t, m)

	// acme/api is in shop only: blog is the one offered.
	m, _ = press(t, m, "right")
	m, _ = press(t, m, "j")
	m, _ = press(t, m, "j")
	require.Equal(t, "acme/shop-project|acme/api", m.currentRow().key)
	m, _ = press(t, m, "+")
	require.NotNil(t, m.dialog)
	assert.Contains(t, m.View(), "1  blog (acme/blog-project)")
	assert.NotContains(t, m.View(), "shop (acme/shop-project)")
	assert.Contains(t, m.View(), "its modules")
	m, cmd = press(t, m, "1")
	assert.Nil(t, m.dialog)
	assert.NotNil(t, cmd, "the run starts")

	// In no project: both are offered.
	m, _ = press(t, m, "G")
	require.Equal(t, "cdalar/onctl", m.currentRow().key)
	m, _ = press(t, m, "+")
	require.NotNil(t, m.dialog)
	assert.Contains(t, m.View(), "1  shop (acme/shop-project)")
	assert.Contains(t, m.View(), "2  blog (acme/blog-project)")

	assert.Contains(t, strings.Join(addToProjectArgs("acme/blog-project", "acme/api"), " "),
		"agent --project acme/blog-project --bootstrap --repo acme/api")
}

// An Azure DevOps repository needs no project to be worked on, nor a
// GitHub login: :repos lists the collections' repositories after
// GitHub's, one of a project under its heading only. Without gh that is
// no popup on every open -- an on-prem host has none. A backlog task
// can't be put on one yet, also when it is picked for one.
func TestTUIReposAzureDevOps(t *testing.T) {
	withCloudProvider(t, "fc")
	withProjects(t, nil, nil)
	withAzureProject(t)
	t.Setenv("ONCTL_ADO_PAT", "ado-pat-real")
	t.Setenv("ONCTL_ADO_COLLECTIONS", "https://ado.internal/DefaultCollection")
	listGitHubRepos = func(context.Context) ([]ghRepo, error) { return nil, errors.New("gh: not logged in") }
	saved := listAzureRepos
	t.Cleanup(func() { listAzureRepos = saved })
	const loose = "https://ado.internal/DefaultCollection/proj/_git/invoice"
	listAzureRepos = func(context.Context, string) ([]forge.AzureRepo, error) {
		return []forge.AzureRepo{{WebURL: adoWeb}, {WebURL: loose}, {WebURL: adoProject}}, nil
	}

	m := listed(t, tuiFixture(), 140, 40)
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "repos")
	m, cmd := press(t, m, "enter")
	m = deliver(t, m, cmd)
	assert.Nil(t, m.dialog, "no popup about GitHub")
	assert.Equal(t, "project:"+adoProject+" "+loose, keys(m.rows()))

	// A new tui shows them from the cache.
	m2 := listed(t, tuiFixture(), 140, 40)
	_ = m2.openView(reposView)
	_ = m2.listProjects(false)
	assert.Equal(t, keys(m.rows()), keys(m2.rows()))

	m, _ = press(t, m, "j")
	m, _ = press(t, m, "enter")
	assert.Contains(t, strings.Join(m.top().lines, "\n"), "onctl agent --repo "+loose+" --provider fc`")
	m, _ = press(t, m, "esc")
	m, _ = press(t, m, "a")
	require.NotNil(t, m.dialog)
	assert.Contains(t, m.View(), "claude-invoice (not made yet")
	m, _ = press(t, m, "esc")

	picked := false
	m.pickRepo = func(m tuiModel, _ string) (tea.Model, tea.Cmd) { picked = true; return m, nil }
	m, _ = press(t, m, "enter")
	assert.True(t, picked, "a task on the Board can be on Azure DevOps: enter starts it with --repo <url>")
}

// Settings' Repos from picks one forge for Repos and the Board: an
// on-prem host works on its Azure DevOps server and has GitHub repos
// that aren't the customer's, and a GitHub user's list shouldn't carry a
// collection's. On Azure DevOps GitHub isn't asked at all -- it has no
// GitHub to answer. Set, it is kept in onctl.yaml; unset, collections
// mean Azure DevOps.
func TestTUIReposFrom(t *testing.T) {
	withCloudProvider(t, "fc")
	path := withAgentConfig(t)
	asked := withProjects(t, []ghRepo{{FullName: "acme/web"}}, nil)
	withAzureProject(t)
	t.Setenv("ONCTL_ADO_PAT", "ado-pat-real")
	t.Setenv("ONCTL_ADO_COLLECTIONS", "https://ado.internal/DefaultCollection")
	const loose = "https://ado.internal/DefaultCollection/proj/_git/invoice"
	saved := listAzureRepos
	t.Cleanup(func() { listAzureRepos = saved })
	listAzureRepos = func(context.Context, string) ([]forge.AzureRepo, error) {
		return []forge.AzureRepo{{WebURL: loose}}, nil
	}

	m := listed(t, tuiFixture(), 140, 40)
	require.Equal(t, forgeAzure, m.forge, "collections set, nothing chosen: Azure DevOps")
	m.runs = []boxrun.Run{{Box: "gh-1", Repo: "acme/web"}, {Box: "ado-1", Repo: loose}}
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "repos")
	m, cmd := press(t, m, "enter")
	m = deliver(t, m, cmd)
	assert.Equal(t, loose, keys(m.rows()))
	assert.Equal(t, "  proj/invoice", m.rows()[0].cells[0], "project/name, as GitHub's owner/name: the URL is the key, not the screen")
	assert.Zero(t, *asked, "GitHub isn't asked on Azure DevOps")

	// Settings: Repos from → GitHub, kept in onctl.yaml.
	m, _ = press(t, m, ",")
	m.top().selected = forgeSetting
	m, _ = press(t, m, "enter")
	m, cmd = press(t, m, "1")
	m = deliver(t, m, cmd)
	assert.Equal(t, forgeGitHub, m.forge)
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(b), "repos:\n  from: github")
	m, _ = press(t, m, "esc")
	assert.Equal(t, "acme/web", keys(m.rows()))
	// Azure DevOps wasn't asked, but what it had stays for switching back.
	require.NotNil(t, readProjectCache())
	assert.Equal(t, []string{loose}, readProjectCache().AzureRepos)

	// A new tui reads it back, collections or not.
	assert.Equal(t, forgeGitHub, listed(t, tuiFixture(), 140, 40).forge)
}

// An Azure DevOps repository is named as GitHub's are, project/name --
// a project's spaces as typed, not %20.
func TestRepoLabel(t *testing.T) {
	assert.Equal(t, "acme/web", repoLabel("acme/web"))
	assert.Equal(t, "egress-trial/egress-trial", repoLabel("https://172.20.0.2/DefaultCollection/egress-trial/_git/egress-trial"))
	assert.Equal(t, "Web Shop/shop", repoLabel("https://dev.azure.com/org/Web%20Shop/_git/shop"))
}

// Making a project active (u on its row in :repos), and u again none. The
// Board doesn't follow it: it is one file on this machine.
func TestTUIProjectActive(t *testing.T) {
	withCloudProvider(t, "boxes")
	withProjects(t, []ghRepo{{FullName: "acme/shop-project"}}, map[string]string{"acme/shop-project:project.yaml": shopYAML("shop")})

	m := listed(t, tuiFixture(), 160, 40)
	m.push(page{kind: pageTable, view: reposView})
	m = deliver(t, m, m.list("repos"))
	require.Equal(t, "project:acme/shop-project", keys(m.rows()))

	m, _ = press(t, m, "u")
	assert.Equal(t, "acme/shop-project", m.activeProject)

	m, _ = press(t, m, "u")
	assert.Empty(t, m.activeProject)
}

// A project's details say which notes can't be trusted: a module whose code
// moved since its notes were checked, and a repository with no notes of
// its own -- what a session on the project is told.
func TestProjectNotesLines(t *testing.T) {
	_, f := withProject(t)
	p := foundProject{Repo: "acme/web-project", Name: "web", Repos: []string{"acme/web"}}
	lines, err := projectNotesLines(t.Context(), f, p)
	require.NoError(t, err)
	text := strings.Join(lines, "\n")
	assert.Contains(t, text, "acme/web, module auth: 1 file(s) changed since old")
	assert.NotContains(t, text, "module ui", "notes whose code didn't move are fine")
	assert.Contains(t, text, "acme/web: no repos/web/AGENTS.md")

	f.files["acme/web-project:repos/web/AGENTS.md"] = "# web\n"
	f.changed["acme/web:old...head1"] = nil
	lines, err = projectNotesLines(t.Context(), f, p)
	require.NoError(t, err)
	assert.Equal(t, []string{"Notes: all up to date with their code."}, lines)
}

// n on a project's row in :repos asks which repository when the project
// has several, then for the task, which goes on the Board. r, the run it
// once also offered, is no key here.
func TestTUIProjectTasks(t *testing.T) {
	path := useBoard(t)
	withRuns(t)
	withProjects(t, []ghRepo{{FullName: "acme/shop-project"}}, map[string]string{"acme/shop-project:project.yaml": shopYAML("shop")})

	m := listed(t, tuiFixture(), 160, 40)
	m.push(page{kind: pageTable, view: reposView})
	m = deliver(t, m, m.list("repos"))
	require.Equal(t, "project:acme/shop-project", keys(m.rows()))

	m, _ = press(t, m, "r")
	assert.Nil(t, m.dialog)
	assert.False(t, m.tasking)

	m, _ = press(t, m, "n")
	require.NotNil(t, m.dialog)
	assert.Contains(t, m.View(), "acme/api")
	m, _ = press(t, m, "2")
	require.True(t, m.tasking)
	assert.Equal(t, taskForBoard, m.taskFor)
	assert.Equal(t, "acme/api", m.taskRepo)

	m = typeIn(t, m, "fix the login bug")
	m, cmd := press(t, m, "enter")
	m = deliver(t, m, cmd)
	assert.Equal(t, boardView, m.top().view)
	tasks := loadTasks(t, path)
	require.Len(t, tasks, 1)
	assert.Equal(t, "acme/api", tasks[0].Repo)
}
