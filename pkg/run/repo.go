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

// RepoBranch is the branch Claude works on: <CLI.Branch>/<6 hex digits>, new
// each time a repository is cloned.
func RepoBranch() string {
	var b [3]byte
	if _, err := rand.Read(b[:]); err != nil {
		return CLI.Branch + "/work"
	}
	return CLI.Branch + "/" + hex.EncodeToString(b[:])
}
