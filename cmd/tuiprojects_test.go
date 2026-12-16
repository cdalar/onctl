package cmd

import (
	"strings"
	"testing"
	"time"

	boxrun "github.com/cdalar/onctl/pkg/run"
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
	tuiFlashFor = time.Millisecond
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

// a on an Azure DevOps project starts its session with --egress proxy:
// without it the session is refused, its PAT never going to the box.
func TestClaudeProjectArgsAzureDevOps(t *testing.T) {
	args := claudeProjectArgs(adoProject, "")
	assert.Contains(t, strings.Join(args, " "), "agent --project "+adoProject+" --egress proxy")
	assert.NotContains(t, strings.Join(claudeProjectArgs("acme/shop-project", ""), " "), "--egress")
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
