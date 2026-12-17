package forge

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The collection's repositories, but disabled ones: the list projects
// are found in. Each URL is on the address the collection was reached at:
// a server's own idea of it (webUrl) can be http, or a name not known
// here, and --repo takes neither.
func TestAzureRepos(t *testing.T) {
	a, _ := fakeAzure(t, map[string]func(int) (int, string){
		"GET /DefaultCollection/_apis/git/repositories": ok(`{"value":[
			{"name":"shop-project","webUrl":"http://WIN-ADO/DefaultCollection/Web%20Shop/_git/shop-project","defaultBranch":"refs/heads/main","project":{"name":"Web Shop"}},
			{"name":"old","isDisabled":true,"project":{"name":"Web Shop"}}]}`),
	})
	repos, err := a.Repos(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []AzureRepo{{Project: "Web Shop", Name: "shop-project", WebURL: a.Collection + "/Web%20Shop/_git/shop-project", DefaultBranch: "refs/heads/main"}}, repos)
}

// A file on the default branch, its content; none is fs.ErrNotExist, as
// GitHub's File: what tells a project not bootstrapped yet.
func TestAzureFile(t *testing.T) {
	a, seen := fakeAzure(t, map[string]func(int) (int, string){
		azRepoPath + "/items": func(n int) (int, string) {
			if n == 0 {
				return 200, `{"path":"/project.yaml","content":"version: 1\n"}`
			}
			return 404, `{"message":"TF401174: The item '/x' could not be found"}`
		},
	})
	got, err := a.File(t.Context(), "Web Shop/api", "project.yaml")
	require.NoError(t, err)
	assert.Equal(t, "version: 1\n", string(got))
	assert.Contains(t, (*seen)[0].URI, "path=%2Fproject.yaml")
	assert.Equal(t, "Basic OnBhdA==", (*seen)[0].Auth, "the PAT, as basic auth")
	_, err = a.File(t.Context(), "Web Shop/api", "x")
	assert.True(t, errors.Is(err, fs.ErrNotExist), err)
}

// Head: the default branch and its commit, which notes are verified at.
func TestAzureHead(t *testing.T) {
	a, _ := fakeAzure(t, map[string]func(int) (int, string){
		azRepoPath:           ok(`{"defaultBranch":"refs/heads/main"}`),
		azRepoPath + "/refs": ok(`{"value":[{"name":"refs/heads/main","objectId":"c0ffee"},{"name":"refs/heads/main-old","objectId":"bad"}]}`),
	})
	branch, sha, err := a.Head(t.Context(), "Web Shop/api")
	require.NoError(t, err)
	assert.Equal(t, "main", branch)
	assert.Equal(t, "c0ffee", sha)
}

// Changed lists files by their path from the root, both names of a
// rename, no folders, across pages: what decides which notes are stale.
func TestAzureChanged(t *testing.T) {
	var page []string
	for i := 0; i < azureDiffPage; i++ {
		page = append(page, fmt.Sprintf(`{"item":{"path":"/src/f%d.go"}}`, i))
	}
	a, seen := fakeAzure(t, map[string]func(int) (int, string){
		azRepoPath + "/diffs/commits": func(n int) (int, string) {
			if n == 0 {
				return 200, `{"changes":[` + strings.Join(page, ",") + `]}`
			}
			return 200, `{"changes":[{"item":{"path":"/src","isFolder":true}},{"item":{"path":"/auth/new.go"},"originalPath":"/auth/old.go"}]}`
		},
	})
	files, err := a.Changed(t.Context(), "Web Shop/api", "abc", "def")
	require.NoError(t, err)
	assert.Len(t, files, azureDiffPage+2)
	assert.Equal(t, "src/f0.go", files[0])
	assert.Equal(t, []string{"auth/new.go", "auth/old.go"}, files[azureDiffPage:])
	assert.Contains(t, (*seen)[1].URI, "$skip=1000")
	assert.Contains(t, (*seen)[0].URI, "baseVersion=abc")
}

func TestAzureRepoURL(t *testing.T) {
	c, r, err := AzureRepoURL("https://ado.internal/DefaultCollection/Web%20Shop/_git/api")
	require.NoError(t, err)
	assert.Equal(t, "https://ado.internal/DefaultCollection", c)
	assert.Equal(t, "Web Shop/api", r)
	c, r, err = AzureRepoURL("https://dev.azure.com/acme/shop/_git/web/")
	require.NoError(t, err)
	assert.Equal(t, "https://dev.azure.com/acme", c)
	assert.Equal(t, "shop/web", r)
	for _, bad := range []string{"http://ado/c/p/_git/r", "https://ado/p/_git/r", "https://ado/c/p/r", "https://ado/c/p/_git/r/x"} {
		_, _, err := AzureRepoURL(bad)
		assert.Error(t, err, bad)
	}
}

// azRepoPath is the repository Web Shop/api's API path, as the fake routes it.
const azRepoPath = "GET /DefaultCollection/Web Shop/_apis/git/repositories/api"
