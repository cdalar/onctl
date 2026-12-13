package run

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
)

// repoCloneRoot is where a repository is cloned on the box: /root/<name>.
const repoCloneRoot = "/root"

// RepoWorkspace is where several repositories are cloned side by side,
// /root/workspace/<name>, and the agent runs among them.
const RepoWorkspace = "/root/workspace"

var repoPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// ParseRepo checks a repository: owner/name on GitHub, accepting a
// trailing .git and returning it without, or an Azure DevOps repository's
// https://host/collection/project/_git/repo URL, returned without user
// name, query or trailing slash (see IsAzureDevOps).
func ParseRepo(s string) (string, error) {
	s = strings.TrimSpace(s)
	if strings.Contains(s, "/_git/") {
		return parseAzureDevOps(s)
	}
	s = strings.TrimSuffix(s, ".git")
	if !repoPattern.MatchString(s) {
		return "", fmt.Errorf("--repo %q: use owner/name, or an Azure DevOps repository's https://host/collection/project/_git/repo", s)
	}
	return s, nil
}

func parseAzureDevOps(s string) (string, error) {
	u, err := url.Parse(s)
	bad := fmt.Errorf("--repo %q: an Azure DevOps repository is https://host/collection/project/_git/repo", s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Opaque != "" {
		return "", bad
	}
	seg := strings.Split(strings.Trim(u.Path, "/"), "/")
	// collection (one segment or more), project, _git, repo
	if len(seg) < 4 || seg[len(seg)-2] != "_git" || slices.Contains(seg, "") {
		return "", bad
	}
	return (&url.URL{Scheme: "https", Host: u.Host, Path: "/" + strings.Join(seg, "/")}).String(), nil
}

// IsAzureDevOps reports whether repo, as ParseRepo returns it, is on Azure
// DevOps rather than GitHub.
func IsAzureDevOps(repo string) bool { return strings.HasPrefix(repo, "https://") }

// RepoName is repo's name: what its clone's directory is called.
func RepoName(repo string) string { return path.Base(repo) }

// RepoCloneURL is where the box clones repo from.
func RepoCloneURL(repo string) string {
	if IsAzureDevOps(repo) {
		return repo
	}
	return "https://github.com/" + repo + ".git"
}

// AzureDevOpsRule splits an Azure DevOps repository's URL into its host
// and the collection/project/repo path sandbox-proxy's azure_devops_repos
// names it by.
func AzureDevOpsRule(repo string) (host, repoPath string) {
	u, err := url.Parse(repo)
	if err != nil {
		return "", ""
	}
	return u.Hostname(), strings.Replace(strings.Trim(u.Path, "/"), "/_git/", "/", 1)
}

// AzureDevOpsAPI is the REST API URL of an Azure DevOps repository's URL:
// https://host/collection/project/_apis/git/repositories/repo.
func AzureDevOpsAPI(repo string) string {
	base, name, _ := strings.Cut(repo, "/_git/")
	return base + "/_apis/git/repositories/" + name
}

// RepoDir is where repo is cloned on the box.
func RepoDir(repo string) string {
	return path.Join(repoCloneRoot, RepoName(repo))
}

// RepoDirs is where repos are cloned on the box -- one at RepoDir,
// several side by side in RepoWorkspace -- and work where the agent runs:
// the one repository, or the workspace.
func RepoDirs(repos []string) (dirs []string, work string) {
	if len(repos) == 1 {
		return []string{RepoDir(repos[0])}, RepoDir(repos[0])
	}
	for _, r := range repos {
		dirs = append(dirs, path.Join(RepoWorkspace, RepoName(r)))
	}
	return dirs, RepoWorkspace
}

// CloneBranchScript clones url's existing branch -- a pull request's --
// to dir on the box, to work on as it is, with the other branches fetched
// as origin/* so they can be compared with.
func CloneBranchScript(url, dir, branch string) string {
	return `set -e
[ ! -e ` + ShellQuote(dir) + ` ] || { echo "` + dir + ` already exists on this box" >&2; exit 1; }
mkdir -p "$(dirname ` + ShellQuote(dir) + `)"
GIT_TERMINAL_PROMPT=0 git clone -q --single-branch --branch ` + ShellQuote(branch) + ` ` + ShellQuote(url) + ` ` + ShellQuote(dir) + `
git -C ` + ShellQuote(dir) + ` config remote.origin.fetch '+refs/heads/*:refs/remotes/origin/*'
GIT_TERMINAL_PROMPT=0 git -C ` + ShellQuote(dir) + ` fetch -q origin`
}

// RepoBranch is the branch Claude works on: <CLI.Branch>/<6 hex digits>, new
// each time a repository is cloned.
func RepoBranch() string {
	var b [3]byte
	if _, err := rand.Read(b[:]); err != nil {
		return CLI.Branch + "/work"
	}
	return CLI.Branch + "/" + hex.EncodeToString(b[:])
}
