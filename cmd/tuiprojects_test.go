package cmd

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// :projects lists the projects found; enter makes one active, which the
// header shows and :repos follows -- its repositories only, 0 for all --
// and enter on it again makes none active. a asks which box, offering
// the project's own.
func TestTUIProjects(t *testing.T) {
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
	m = typeIn(t, m, "projects")
	m, cmd := press(t, m, "enter")
	require.Equal(t, projectsView, m.top().view)
	for _, msg := range runCmd(cmd) {
		if lm, ok := msg.(tuiListMsg); ok && lm.resource == "projects" {
			require.NoError(t, lm.err)
			next, _ := m.Update(lm)
			m = next.(tuiModel)
		}
	}
	assert.Equal(t, "acme/shop-project", keys(m.rows()))
	assert.Contains(t, m.View(), "Projects[1]")

	m, _ = press(t, m, "enter")
	assert.Equal(t, "acme/shop-project", loadActiveProject())
	assert.Regexp(t, `Project:\s+shop`, m.View())
	assert.Contains(t, m.View(), "● shop")

	m, _ = press(t, m, ":")
	m = typeIn(t, m, "repos")
	m, _ = press(t, m, "enter")
	assert.Equal(t, "acme/web acme/api acme/shop-project", keys(m.rows()), "the project's repositories, from the cached list")
	m, _ = press(t, m, "0")
	assert.Equal(t, "acme/web acme/api cdalar/onctl acme/shop-project acme/draft-project", keys(m.rows()))
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "projects")
	m, _ = press(t, m, "enter")
	require.Equal(t, projectsView, m.top().view)

	m, _ = press(t, m, "a")
	require.NotNil(t, m.dialog)
	assert.True(t, strings.Contains(m.View(), "claude-shop-project"), m.View())
	m, _ = press(t, m, "esc")

	m, _ = press(t, m, "enter")
	assert.Empty(t, loadActiveProject(), "enter on the active project makes none active")
	assert.Contains(t, m.View(), "enter on :projects")
}

// a on an Azure DevOps project starts its session with --egress proxy:
// without it the session is refused, its PAT never going to the box.
func TestClaudeProjectArgsAzureDevOps(t *testing.T) {
	args := claudeProjectArgs(adoProject, "")
	assert.Contains(t, strings.Join(args, " "), "claude --project "+adoProject+" --egress proxy")
	assert.NotContains(t, strings.Join(claudeProjectArgs("acme/shop-project", ""), " "), "--egress")
}
