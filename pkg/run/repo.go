package run

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"strings"
)

// repoCloneRoot is where a repository is cloned on the box: /root/<name>.
const repoCloneRoot = "/root"

// RepoWorkspace is where several repositories are cloned side by side,
// /root/workspace/<name>, and the agent runs among them.
const RepoWorkspace = "/root/workspace"

var repoPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// ParseRepo checks owner/name, accepting a trailing .git, and returns it
// without.
func ParseRepo(s string) (string, error) {
	s = strings.TrimSuffix(strings.TrimSpace(s), ".git")
	if !repoPattern.MatchString(s) {
		return "", fmt.Errorf("--repo %q: use owner/name", s)
	}
	return s, nil
}

// RepoDir is where repo is cloned on the box.
func RepoDir(repo string) string {
	_, name, _ := strings.Cut(repo, "/")
	return path.Join(repoCloneRoot, name)
}

// RepoDirs is where repos are cloned on the box -- one at RepoDir,
// several side by side in RepoWorkspace -- and work where the agent runs:
// the one repository, or the workspace.
func RepoDirs(repos []string) (dirs []string, work string) {
	if len(repos) == 1 {
		return []string{RepoDir(repos[0])}, RepoDir(repos[0])
	}
	for _, r := range repos {
		_, name, _ := strings.Cut(r, "/")
		dirs = append(dirs, path.Join(RepoWorkspace, name))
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
