package cmd

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/cdalar/onctl/pkg/forge"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pickingRepo is the Board with n pressed: the repo pick, listed, its
// filter ready.
func pickingRepo(t *testing.T, m tuiModel) tuiModel {
	t.Helper()
	_ = m.openView(boardView)
	m, cmd := press(t, m, "n")
	require.Equal(t, reposView, m.top().view)
	return deliver(t, m, cmd)
}

// The repo pick is one flat list: a <name>-project repository is a
// repository like any other, with no group under it, and no project keys
// (u, +, → ←).
func TestTUIReposFlat(t *testing.T) {
	withCloudProvider(t, "hetzner")
	withProjects(t, []ghRepo{{FullName: "acme/shop-project"}, {FullName: "acme/web"}}, map[string]string{"acme/shop-project:project.yaml": shopYAML("shop")})

	m := listed(t, tuiFixture(), 160, 40)
	m.push(page{kind: pageTable, view: reposView})
	m = deliver(t, m, m.list("repos"))
	require.Equal(t, "acme/shop-project acme/web", keys(m.rows()))
	for _, k := range []string{"u", "+", "right", "left"} {
		m, _ = press(t, m, k)
		assert.Nil(t, m.dialog, k)
		assert.Equal(t, "acme/shop-project acme/web", keys(m.rows()), k)
	}
	assert.NotContains(t, m.View(), "Project:", "no active project on the header")
}

func TestTUINoProjectsView(t *testing.T) {
	assert.Nil(t, findView("projects"))
}

// A task on Azure DevOps leaves the network to Settings' Network row, as
// on GitHub: forcing --egress proxy on fc failed every session on a host
// without sandbox-proxy, with no way round it in the tui.
func TestSessionArgsAzureDevOpsEgressFromSettings(t *testing.T) {
	withCloudProvider(t, "fc")
	withAgentConfig(t)
	assert.NotContains(t, strings.Join(sessionArgs(adoWeb, "b", "fix the build", ""), " "), "--egress")
	assert.Contains(t, strings.Join(sessionArgs(adoWeb, "b", "fix the build", ""), " "), "/_apis/git/repositories/", "no gh for Azure DevOps: the agent opens the pull request over REST")
}

// An Azure DevOps repository needs no project to be worked on, nor a
// GitHub login: the repo pick lists the collections' repositories. Without gh
// that is no popup on every open -- an on-prem host has none. A task on
// the Board can be on one.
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

	m := pickingRepo(t, listed(t, tuiFixture(), 140, 40))
	assert.Nil(t, m.dialog, "no popup about GitHub")
	assert.Equal(t, loose+" "+adoWeb+" "+adoProject, keys(m.rows()), "the project repository is a row like any other")

	// A new tui shows them from the cache.
	m2 := listed(t, tuiFixture(), 140, 40)
	_ = m2.openView(reposView)
	_ = m2.listProjects(false)
	assert.Equal(t, keys(m.rows()), keys(m2.rows()))

	m, _ = press(t, m, "enter")
	require.True(t, m.tasking, "a task on the Board can be on Azure DevOps: enter starts it with --repo <url>")
	assert.Equal(t, loose, m.taskRepo)
	assert.Contains(t, m.View(), "New task on proj/invoice", "named as on the Board, not by its URL")
}

// Settings' Repos from picks one forge for the Board and its repo pick: an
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
	m = pickingRepo(t, m)
	m, _ = press(t, m, "esc") // out of the filter, for Settings' key
	assert.Equal(t, loose, keys(m.rows()))
	assert.Equal(t, "  proj/invoice", m.rows()[0].cells[0], "project/name, as GitHub's owner/name: the URL is the key, not the screen")
	assert.Zero(t, *asked, "GitHub isn't asked on Azure DevOps")

	// Settings: Repos from → GitHub, kept in onctl.yaml.
	m, _ = press(t, m, ",")
	m.top().selected = forgeSetting
	m, _ = press(t, m, "enter")
	m, cmd := press(t, m, "1")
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
