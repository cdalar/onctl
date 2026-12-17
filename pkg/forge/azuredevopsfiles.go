package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
)

// What a project on Azure DevOps is read with (docs/plans/projects.md):
// the collection's repositories, a file of one, its default branch's
// commit, and the files changed between two commits -- as GitHub's File,
// Head and Changed. A repo is "project/repository", as for Code.

// AzureRepo is a repository of a collection.
type AzureRepo struct {
	Project       string // its Azure DevOps project
	Name          string
	WebURL        string // https://host/collection/project/_git/name: what --repo takes
	DefaultBranch string // refs/heads/main; "" for a repository with no commit
}

// Repos is every repository of the collection the token can read.
func (a *AzureDevOps) Repos(ctx context.Context) ([]AzureRepo, error) {
	raw, err := a.do(ctx, http.MethodGet, fmt.Sprintf("%s/_apis/git/repositories?api-version=%s", a.Collection, azureAPI), nil)
	if err != nil {
		return nil, err
	}
	var list struct {
		Value []struct {
			Name          string `json:"name"`
			DefaultBranch string `json:"defaultBranch"`
			IsDisabled    bool   `json:"isDisabled"`
			Project       struct {
				Name string `json:"name"`
			} `json:"project"`
		} `json:"value"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("reading Azure DevOps' repositories: %w", err)
	}
	var repos []AzureRepo
	for _, r := range list.Value {
		if r.IsDisabled {
			continue
		}
		// Not the answer's webUrl: that has the server's configured public
		// URL, often http or a name not known here. The collection's works.
		web := a.Collection + "/" + url.PathEscape(r.Project.Name) + "/_git/" + url.PathEscape(r.Name)
		repos = append(repos, AzureRepo{Project: r.Project.Name, Name: r.Name, WebURL: web, DefaultBranch: r.DefaultBranch})
	}
	return repos, nil
}

// File is path's content in repo on its default branch: an error
// wrapping fs.ErrNotExist when there is no such file.
func (a *AzureDevOps) File(ctx context.Context, repo, path string) ([]byte, error) {
	u, err := a.repoURL(repo)
	if err != nil {
		return nil, err
	}
	raw, err := a.do(ctx, http.MethodGet, fmt.Sprintf("%s/items?path=%s&includeContent=true&$format=json&api-version=%s", u, url.QueryEscape("/"+strings.TrimPrefix(path, "/")), azureAPI), nil)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		return nil, fmt.Errorf("%s in %s: %w", path, repo, fs.ErrNotExist)
	}
	if err != nil {
		return nil, err
	}
	var item struct {
		Content  string `json:"content"`
		IsFolder bool   `json:"isFolder"`
	}
	if err := json.Unmarshal(raw, &item); err != nil {
		return nil, fmt.Errorf("reading %s in %s: %w", path, repo, err)
	}
	if item.IsFolder {
		return nil, fmt.Errorf("%s in %s is a folder: %w", path, repo, fs.ErrNotExist)
	}
	return []byte(item.Content), nil
}

// Head is repo's default branch and the commit it is at.
func (a *AzureDevOps) Head(ctx context.Context, repo string) (branch, sha string, err error) {
	u, err := a.repoURL(repo)
	if err != nil {
		return "", "", err
	}
	raw, err := a.do(ctx, http.MethodGet, fmt.Sprintf("%s?api-version=%s", u, azureAPI), nil)
	if err != nil {
		return "", "", err
	}
	var r struct {
		DefaultBranch string `json:"defaultBranch"`
	}
	if err := json.Unmarshal(raw, &r); err != nil || r.DefaultBranch == "" {
		return "", "", fmt.Errorf("%s: no default branch (no commit yet?)", repo)
	}
	sha, err = a.refSHA(ctx, u, r.DefaultBranch)
	if err != nil {
		return "", "", fmt.Errorf("%s: %w", repo, err)
	}
	return strings.TrimPrefix(r.DefaultBranch, "refs/heads/"), sha, nil
}

// azureDiffPage is how many changes a page of a diff lists.
const azureDiffPage = 1000

// Changed is the files changed in repo from base to head, by their path
// from the repository's root (no leading /), as GitHub's Changed. A file
// renamed is listed by both its names.
func (a *AzureDevOps) Changed(ctx context.Context, repo, base, head string) ([]string, error) {
	u, err := a.repoURL(repo)
	if err != nil {
		return nil, err
	}
	var files []string
	for skip := 0; ; skip += azureDiffPage {
		raw, err := a.do(ctx, http.MethodGet, fmt.Sprintf("%s/diffs/commits?baseVersion=%s&baseVersionType=commit&targetVersion=%s&targetVersionType=commit&$top=%d&$skip=%d&api-version=%s",
			u, url.QueryEscape(base), url.QueryEscape(head), azureDiffPage, skip, azureAPI), nil)
		if err != nil {
			return nil, err
		}
		var d struct {
			Changes []struct {
				Item struct {
					Path     string `json:"path"`
					IsFolder bool   `json:"isFolder"`
				} `json:"item"`
				OriginalPath string `json:"originalPath"`
			} `json:"changes"`
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			return nil, fmt.Errorf("comparing %s...%s in %s: %w", base, head, repo, err)
		}
		for _, c := range d.Changes {
			if c.Item.IsFolder {
				continue
			}
			files = append(files, strings.TrimPrefix(c.Item.Path, "/"))
			if c.OriginalPath != "" {
				files = append(files, strings.TrimPrefix(c.OriginalPath, "/"))
			}
		}
		if len(d.Changes) < azureDiffPage {
			return files, nil
		}
	}
}

// AzureRepoURL splits a repository's URL, https://host/collection/project/_git/name
// (dev.azure.com/org/project/_git/name too), into its collection's URL and
// the repo Code and these take, project/name.
func AzureRepoURL(repoURL string) (collection, repo string, err error) {
	u, err := url.Parse(strings.TrimSuffix(strings.TrimSpace(repoURL), "/"))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", "", fmt.Errorf("%q isn't an Azure DevOps repository's URL (https://host/collection/project/_git/name)", repoURL)
	}
	base, name, ok := strings.Cut(u.Path, "/_git/")
	i := strings.LastIndex(base, "/")
	if !ok || name == "" || strings.Contains(name, "/") || i <= 0 {
		return "", "", fmt.Errorf("%q isn't an Azure DevOps repository's URL (https://host/collection/project/_git/name)", repoURL)
	}
	c := url.URL{Scheme: u.Scheme, Host: u.Host, Path: base[:i]}
	return c.String(), base[i+1:] + "/" + name, nil
}
