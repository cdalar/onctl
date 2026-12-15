package cmd

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// withProjects fakes GitHub for finding projects: the repositories gh
// lists and the project.yaml files in them, with the caches in a
// directory of the test's own. It counts the listings.
func withProjects(t *testing.T, repos []ghRepo, files map[string]string) *int {
	t.Helper()
	dir := t.TempDir()
	origRepos, origList, origProjects, origFiles, origActive, origRepo := repoCachePath, listGitHubRepos, projectCachePath, projectFiles, tuiProjectPath, tuiRepoPath
	t.Cleanup(func() {
		repoCachePath, listGitHubRepos, projectCachePath, projectFiles, tuiProjectPath, tuiRepoPath = origRepos, origList, origProjects, origFiles, origActive, origRepo
	})
	repoCachePath = func() (string, error) { return filepath.Join(dir, "repos.json"), nil }
	projectCachePath = func() (string, error) { return filepath.Join(dir, "projects.json"), nil }
	tuiProjectPath = func() (string, error) { return filepath.Join(dir, "tui-project"), nil }
	tuiRepoPath = func() (string, error) { return filepath.Join(dir, "tui-repo"), nil }
	listed := 0
	listGitHubRepos = func(context.Context) ([]ghRepo, error) {
		listed++
		return repos, nil
	}
	f := &fakeProject{files: files}
	projectFiles = func(context.Context) (projectSource, error) { return f, nil }
	return &listed
}

func shopYAML(name string) string {
	return "version: 1\nname: " + name + "\nrepos:\n  - {name: web, url: https://github.com/acme/web}\n  - {name: api, url: git@github.com:acme/api.git, modules: [{name: auth, paths: [auth/**]}]}\n"
}

// The name nominates and project.yaml confirms: a repository named
// <name>-project without a readable project.yaml naming <name> isn't a
// project, but is kept with why, so a project not bootstrapped yet
// doesn't just go missing. Other repositories, and archived ones,
// aren't looked at.
func TestFindProjects(t *testing.T) {
	now := time.Now()
	repos := []ghRepo{
		{FullName: "acme/web", PushedAt: now},
		{FullName: "acme/shop-project", Private: true, PushedAt: now.Add(-time.Hour)},
		{FullName: "acme/school-project", PushedAt: now},
		{FullName: "acme/odd-project", PushedAt: now},
		{FullName: "acme/gone-project", Archived: true, PushedAt: now},
		{FullName: "acme/project", PushedAt: now},
	}
	f := &fakeProject{files: map[string]string{
		"acme/shop-project:project.yaml": shopYAML("shop"),
		"acme/odd-project:project.yaml":  shopYAML("even"),
		"acme/gone-project:project.yaml": shopYAML("gone"),
		"acme/web:project.yaml":          shopYAML("web"),
	}}
	c := findProjects(t.Context(), repos, f)

	require.Len(t, c.Projects, 1)
	p := c.Projects[0]
	assert.Equal(t, "acme/shop-project", p.Repo)
	assert.Equal(t, "shop", p.Name)
	assert.Equal(t, []string{"acme/web", "acme/api"}, p.Repos)
	assert.Equal(t, 1, p.Modules)
	assert.True(t, p.Has("acme/api") && p.Has("acme/shop-project") && !p.Has("acme/school"))

	assert.Len(t, c.Unconfirmed, 2)
	assert.Contains(t, c.Unconfirmed["acme/school-project"], "no project.yaml")
	assert.Contains(t, c.Unconfirmed["acme/odd-project"], "names the project even")
}

// A short name is looked up among the projects found; two owners with
// the same project need owner/name; a repository in full needs no list.
// A project made since the last list is found by listing again.
func TestLookupProject(t *testing.T) {
	repos := []ghRepo{{FullName: "acme/shop-project"}, {FullName: "other/shop-project"}, {FullName: "acme/blog-project"}}
	files := map[string]string{
		"acme/shop-project:project.yaml":  shopYAML("shop"),
		"other/shop-project:project.yaml": shopYAML("shop"),
		"acme/blog-project:project.yaml":  shopYAML("blog"),
	}
	listed := withProjects(t, repos, files)
	ctx := t.Context()

	got, err := lookupProject(ctx, "acme/anything-project")
	require.NoError(t, err)
	assert.Equal(t, "acme/anything-project", got)
	assert.Zero(t, *listed, "a repository in full is taken as it is")

	got, err = lookupProject(ctx, "blog")
	require.NoError(t, err)
	assert.Equal(t, "acme/blog-project", got)

	_, err = lookupProject(ctx, "shop")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "acme/shop-project, other/shop-project")

	got, err = lookupProject(ctx, "other/shop")
	require.NoError(t, err)
	assert.Equal(t, "other/shop-project", got)
	assert.Equal(t, 1, *listed, "the cache serves the later lookups")

	// Made after the list was cached: listed again, then found.
	files["acme/new-project:project.yaml"] = shopYAML("new")
	repos = append(repos, ghRepo{FullName: "acme/new-project"})
	listGitHubRepos = func(context.Context) ([]ghRepo, error) { *listed++; return repos, nil }
	got, err = lookupProject(ctx, "new")
	require.NoError(t, err)
	assert.Equal(t, "acme/new-project", got)
	assert.Equal(t, 2, *listed)

	_, err = lookupProject(ctx, "nothing")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no project called nothing")

	// Named like one, but not bootstrapped yet: said so, not "no project".
	repos = append(repos, ghRepo{FullName: "acme/draft-project"})
	_, err = lookupProject(ctx, "draft")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "acme/draft-project isn't a project yet: no project.yaml yet")

	listGitHubRepos = func(context.Context) ([]ghRepo, error) { return nil, errors.New("gh isn't installed") }
	_, err = lookupProject(ctx, "acme/nothing")
	require.NoError(t, err, "owner/name not found is taken as it is, as an overlay named otherwise was")
}

// Changing project leaves the active repo only when it is one of the new
// project's: :backlog and n on :runs would otherwise work on a repository
// of another project.
func TestUseProject(t *testing.T) {
	withProjects(t, nil, nil)
	shop := &foundProject{Repo: "acme/shop-project", Name: "shop", Repos: []string{"acme/web"}}

	require.NoError(t, saveTUIRepo("acme/web"))
	cleared, err := useProject(shop)
	require.NoError(t, err)
	assert.False(t, cleared)
	assert.Equal(t, "acme/web", loadTUIRepo())
	assert.Equal(t, "acme/shop-project", loadActiveProject())

	require.NoError(t, saveTUIRepo("cdalar/onctl"))
	cleared, err = useProject(shop)
	require.NoError(t, err)
	assert.True(t, cleared)
	assert.Empty(t, loadTUIRepo())

	_, err = useProject(nil)
	require.NoError(t, err)
	assert.Empty(t, loadActiveProject())
}
