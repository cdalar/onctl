package cmd

import (
	"context"
	"errors"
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

// a on an Azure DevOps project starts its session with --egress proxy on
// fc, where the PAT can stay on the host. Elsewhere there is no proxy, so
// the session must not ask for one: it uses this terminal's login.
func TestClaudeProjectArgsAzureDevOps(t *testing.T) {
	saved := cloudProvider
	t.Cleanup(func() { cloudProvider = saved })
	cloudProvider = "fc"
	assert.Contains(t, strings.Join(claudeProjectArgs(adoProject, ""), " "), "agent --project "+adoProject+" --egress proxy")
	assert.NotContains(t, strings.Join(claudeProjectArgs("acme/shop-project", ""), " "), "--egress")
	cloudProvider = "hetzner"
	assert.NotContains(t, strings.Join(claudeProjectArgs(adoProject, ""), " "), "--egress")
}

// A project's row says what of it is on the Board, from its repos'
// sessions and tasks, so you see where you're needed without opening the
// Board; a project with nothing there says nothing.
func TestTUIProjectRowBoardTally(t *testing.T) {
	withCloudProvider(t, "hetzner")
	m := listed(t, tuiFixture(), 140, 40)
	m.runs = []boxrun.Run{
		{Box: "web-1", Repo: "acme/web", Status: "blocked"},
		{Box: "api-1", Repo: "ACME/api", Status: "working"},
		{Box: "other", Repo: "cdalar/onctl", Status: "blocked"},
	}
	shop := foundProject{Repo: "acme/shop-project", Repos: []string{"acme/web", "acme/api"}}
	assert.True(t, strings.HasSuffix(m.projectRow(shop).cells[0], " (2 repos; 1 need you, 1 working)"), m.projectRow(shop).cells[0])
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
	assert.Contains(t, strings.Join(m.top().lines, "\n"), "onctl agent --repo "+loose+" --egress proxy")
	m, _ = press(t, m, "esc")
	m, _ = press(t, m, "a")
	require.NotNil(t, m.dialog)
	assert.Contains(t, m.View(), "claude-invoice (not made yet")
	m, _ = press(t, m, "esc")

	picked := false
	m.pickRepo = func(m tuiModel, _ string) (tea.Model, tea.Cmd) { picked = true; return m, nil }
	m, _ = press(t, m, "enter")
	assert.False(t, picked, "no backlog on Azure DevOps to put a task on")
	assert.Contains(t, m.flash, "backlog tasks don't yet")
}

// The same on one repository: the PAT stays on an fc host, and --egress
// isn't asked for where there is no proxy.
func TestClaudeRepoArgsAzureDevOps(t *testing.T) {
	withCloudProvider(t, "fc")
	assert.Contains(t, strings.Join(claudeRepoArgs(adoWeb, "b"), " "), "agent --repo "+adoWeb+" --box b --egress proxy")
	assert.NotContains(t, strings.Join(claudeRepoArgs("acme/web", ""), " "), "--egress")
	withCloudProvider(t, "hetzner")
	assert.NotContains(t, strings.Join(claudeRepoArgs(adoWeb, ""), " "), "--egress")
}
