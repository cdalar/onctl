package cmd

import (
	"bytes"
	"context"
	"errors"
	"github.com/cdalar/onctl/pkg/backlog"
	"path/filepath"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/forge"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// withProjects fakes GitHub for finding projects: the repositories gh
// lists and the project.yaml files in them, with the caches in a
// directory of the test's own. It counts the listings.
func withProjects(t *testing.T, repos []ghRepo, files map[string]string) *int {
	t.Helper()
	dir := t.TempDir()
	origRepos, origList, origProjects, origFiles, origActive := repoCachePath, listGitHubRepos, projectCachePath, projectFiles, tuiProjectPath
	t.Cleanup(func() {
		repoCachePath, listGitHubRepos, projectCachePath, projectFiles, tuiProjectPath = origRepos, origList, origProjects, origFiles, origActive
	})
	repoCachePath = func() (string, error) { return filepath.Join(dir, "repos.json"), nil }
	projectCachePath = func() (string, error) { return filepath.Join(dir, "projects.json"), nil }
	tuiProjectPath = func() (string, error) { return filepath.Join(dir, "tui-project"), nil }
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

// useProject saves the active project, for the next tui and project use;
// nil makes none active.
func TestUseProject(t *testing.T) {
	withProjects(t, nil, nil)
	shop := &foundProject{Repo: "acme/shop-project", Name: "shop", Repos: []string{"acme/web"}}

	require.NoError(t, useProject(shop))
	assert.Equal(t, "acme/shop-project", loadActiveProject())
	require.NoError(t, useProject(nil))
	assert.Empty(t, loadActiveProject())
}

// project init creates <name>-project under the first repository's owner
// (or --owner) when it doesn't exist, waits for its first commit, and
// hands it to the bootstrap; a repository that is already a project, or
// a name no project can have, is refused before anything is created.
func TestInitProject(t *testing.T) {
	withProjects(t, nil, map[string]string{"acme/done-project:project.yaml": shopYAML("done")})
	f := &fakeProject{files: map[string]string{"acme/done-project:project.yaml": shopYAML("done")}, heads: map[string]string{"acme/done-project": "h0"}}
	projectFiles = func(context.Context) (projectSource, error) { return f, nil }
	var created []string
	orig := createProjectRepo
	createProjectRepo = func(_ context.Context, owner, name, _ string) error {
		created = append(created, owner+"/"+name)
		f.heads[owner+"/"+name] = "readme" // GitHub's README commit
		return nil
	}
	t.Cleanup(func() { createProjectRepo = orig })
	var out bytes.Buffer

	repo, err := initProject(t.Context(), "Shop", "", []string{"acme/shop", "acme/shop-web"}, &out)
	require.NoError(t, err)
	assert.Equal(t, "acme/shop-project", repo)
	assert.Equal(t, []string{"acme/shop-project"}, created)

	// It exists now, with no project.yaml: the bootstrap writes one.
	repo, err = initProject(t.Context(), "shop", "", []string{"acme/shop"}, &out)
	require.NoError(t, err)
	assert.Equal(t, "acme/shop-project", repo)
	assert.Len(t, created, 1, "not created twice")

	repo, err = initProject(t.Context(), "blog", "me", []string{"acme/blog"}, &out)
	require.NoError(t, err)
	assert.Equal(t, "me/blog-project", repo, "--owner")

	_, err = initProject(t.Context(), "done", "", []string{"acme/x"}, &out)
	assert.ErrorContains(t, err, "already has a project.yaml")
	for _, bad := range []string{"../x", "a b", "-x", ""} {
		_, err = initProject(t.Context(), bad, "", []string{"acme/x"}, &out)
		assert.Error(t, err, bad)
	}
	_, err = initProject(t.Context(), "x", "", nil, &out)
	assert.ErrorContains(t, err, "--repo")
	_, err = initProject(t.Context(), "other/x", "acme", []string{"acme/x"}, &out)
	assert.Error(t, err, "two owners")
	assert.Len(t, created, 2)
}

// Projects on Azure DevOps are found in the collections onctl.yaml or
// ONCTL_ADO_COLLECTIONS names, by the same rule as GitHub's: named
// <name>-project, confirmed by project.yaml. GitHub failing doesn't hide
// them; it is said, as is a collection that failed.
func TestAzureDevOpsProjects(t *testing.T) {
	withProjects(t, nil, nil)
	f, _ := withAzureProject(t)
	t.Setenv("ONCTL_ADO_PAT", "ado-pat-real")
	t.Setenv("ONCTL_ADO_COLLECTIONS", "https://ado.internal/DefaultCollection/, https://down.internal/C")
	listGitHubRepos = func(context.Context) ([]ghRepo, error) { return nil, errors.New("gh: not logged in") }
	saved := listAzureRepos
	t.Cleanup(func() { listAzureRepos = saved })
	listAzureRepos = func(_ context.Context, collection string) ([]forge.AzureRepo, error) {
		if collection != "https://ado.internal/DefaultCollection" {
			return nil, errors.New("connection refused")
		}
		return []forge.AzureRepo{
			{Project: "proj", Name: "web-project", WebURL: adoProject},
			{Project: "proj", Name: "api-project", WebURL: "https://ado.internal/DefaultCollection/proj/_git/api-project"},
			{Project: "proj", Name: "web", WebURL: adoWeb},
		}, nil
	}

	c, err := loadProjects(t.Context(), true)
	require.NoError(t, err)
	require.Len(t, c.Projects, 1)
	p := c.Projects[0]
	assert.Equal(t, adoProject, p.Repo)
	assert.Equal(t, "web", p.Name)
	assert.Equal(t, []string{adoWeb}, p.Repos, "its repositories by URL, as --repo takes them")
	assert.Equal(t, "DefaultCollection/proj", p.Owner())
	assert.Contains(t, c.Unconfirmed["https://ado.internal/DefaultCollection/proj/_git/api-project"], "no project.yaml")
	assert.Len(t, c.Failed, 2, "GitHub and the collection that failed")

	repo, err := lookupProject(t.Context(), "web")
	require.NoError(t, err)
	assert.Equal(t, adoProject, repo)
	_, err = lookupProject(t.Context(), "api")
	assert.ErrorContains(t, err, "isn't a project yet")

	// Using it makes it active; its tasks are kept in a file here, never
	// in work items.
	err = useProject(&p)
	require.NoError(t, err)
	assert.Equal(t, adoProject, loadActiveProject())
	s, err := backlogLocalFor(adoProject).Store(t.Context())
	require.NoError(t, err)
	assert.IsType(t, backlog.File(""), s)
	_, err = backlogLocalFor(adoProject).Tasks(t.Context())
	assert.ErrorContains(t, err, "not in work items")
	_ = f

	assert.Equal(t, []string{adoProject[:len(adoProject)-len("web-project")] + "api-project", adoWeb, adoProject}, c.AzureRepos, "every repository, in a project or not")

	// GitHub failing now doesn't lose the projects found there before.
	c.Projects = append(c.Projects, foundProject{Repo: "acme/shop-project", Name: "shop"})
	writeProjectCache(c)
	c, err = loadProjects(t.Context(), true)
	require.NoError(t, err)
	var found []string
	for _, p := range c.Projects {
		found = append(found, p.Repo)
	}
	assert.ElementsMatch(t, []string{"acme/shop-project", adoProject}, found)

	// Every place failing is an error, not an empty list.
	listAzureRepos = func(context.Context, string) ([]forge.AzureRepo, error) { return nil, errors.New("down") }
	_, err = loadProjects(t.Context(), true)
	assert.ErrorContains(t, err, "not logged in")
}
