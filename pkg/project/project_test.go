package project

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const sample = `version: 1
name: onctl
repos:
  - name: cli
    url: https://github.com/cdalar/onctl
    branch: main
    modules:
      - name: backlog
        paths: [pkg/backlog/**, cmd/backlog*.go]
      - name: run
        paths: [pkg/run/**]
  - name: dashboard
    url: https://github.com/example/dashboard
`

func writeFile(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, ProjectFile, sample)
	p, err := Load(dir)
	require.NoError(t, err)
	assert.Equal(t, "onctl", p.Name)
	require.NotNil(t, p.Repo("cli"))
	assert.Len(t, p.Repo("cli").Modules, 2)
	assert.Empty(t, p.Repo("dashboard").Modules, "a repo with no modules yet is fine: bootstrap starts there")
	assert.Nil(t, p.Repo("api"))
}

// project.yaml decides where notes are written and which files a task
// may touch, so anything that would quietly change either is refused
// rather than guessed at.
func TestParseRejects(t *testing.T) {
	for name, tc := range map[string]struct{ yaml, want string }{
		"misspelt field leaves paths unowned": {"version: 1\nname: p\nrepos:\n  - name: a\n    url: u\n    modlues: []\n", "modlues"},
		"newer schema":                        {"version: 2\nname: p\nrepos: [{name: a, url: u}]\n", "version 2"},
		"no repos":                            {"version: 1\nname: p\n", "no repos"},
		"repo twice":                          {"version: 1\nname: p\nrepos: [{name: a, url: u}, {name: a, url: v}]\n", "listed twice"},
		"repo name escapes repos/":            {"version: 1\nname: p\nrepos: [{name: ../x, url: u}]\n", "single folder name"},
		"module name escapes":                 {"version: 1\nname: p\nrepos: [{name: a, url: u, modules: [{name: .., paths: [x]}]}]\n", "single folder name"},
		"module without paths owns nothing":   {"version: 1\nname: p\nrepos: [{name: a, url: u, modules: [{name: m}]}]\n", "no paths"},
		"absolute path":                       {"version: 1\nname: p\nrepos: [{name: a, url: u, modules: [{name: m, paths: [/etc]}]}]\n", "relative"},
		"path leaves the repo":                {"version: 1\nname: p\nrepos: [{name: a, url: u, modules: [{name: m, paths: [../x]}]}]\n", "leaves"},
		"bad glob":                            {"version: 1\nname: p\nrepos: [{name: a, url: u, modules: [{name: m, paths: [\"a/[\"]}]}]\n", "syntax"},
		"repo without url":                    {"version: 1\nname: p\nrepos: [{name: a}]\n", "no url"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(tc.yaml))
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

// Owners is how a task is scoped ("write narrow") and how a module's
// notes are found for a file, so ** must span directories, a single *
// must not, and overlaps must be visible rather than resolved silently.
func TestOwners(t *testing.T) {
	r := &Repo{Name: "dashboard", Modules: []Module{
		{Name: "api", Paths: []string{"src/api/**"}},
		{Name: "root", Paths: []string{"*.go"}},
		{Name: "tests", Paths: []string{"**/*_test.go"}},
	}}
	names := func(file string) []string {
		var out []string
		for _, m := range r.Owners(file) {
			out = append(out, m.Name)
		}
		return out
	}
	assert.Equal(t, []string{"api"}, names("src/api/v1/handler.ts"), "** spans directories")
	assert.Equal(t, []string{"api"}, names("src/api"), "** matches no directories too")
	assert.Equal(t, []string{"root"}, names("main.go"))
	assert.Empty(t, names("cmd/main.go"), "* stays in one directory")
	assert.Equal(t, []string{"api", "tests"}, names("src/api/x_test.go"), "overlaps are reported, not resolved")
	assert.Empty(t, names("README.md"), "unowned files are visible as unowned")
	assert.Equal(t, []string{"root"}, names("./main.go"), "paths are cleaned")
}

func TestVerified(t *testing.T) {
	for name, tc := range map[string]struct{ notes, want string }{
		"front matter":         {"---\nverified: 73217ae\n---\n# backlog\n", "73217ae"},
		"windows line endings": {"---\r\nverified: abc\r\n---\r\nbody", "abc"},
		"front matter at EOF":  {"---\nverified: abc\n---", "abc"},
		"no front matter":      {"# backlog\nverified: abc\n", ""},
		"empty front matter":   {"---\n---\nbody", ""},
		"other keys only":      {"---\nowner: me\n---\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Verified([]byte(tc.notes))
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
	_, err := Verified([]byte("---\nverified: [\n---\n"))
	assert.Error(t, err, "broken front matter is an error, not 'never verified'")
}

// Notes are only trusted as far as the code they describe hasn't moved
// since they were checked: a change elsewhere in the repo must not make
// a module stale, a change under its paths must, and a module with no
// checked commit is never trusted. Stale notes flag, they don't block:
// a commit that can't be compared flags the module instead of failing.
func TestStale(t *testing.T) {
	dir := t.TempDir()
	p, err := Parse([]byte(`version: 1
name: p
repos:
  - name: cli
    url: u
    modules:
      - {name: fresh, paths: [pkg/fresh/**]}
      - {name: moved, paths: [pkg/moved/**]}
      - {name: unchecked, paths: [pkg/unchecked/**]}
      - {name: missing, paths: [pkg/missing/**]}
      - {name: gone, paths: [pkg/gone/**]}
      - {name: broken, paths: [pkg/broken/**]}
`))
	require.NoError(t, err)
	writeFile(t, dir, NotesPath("cli", "fresh"), "---\nverified: aaa\n---\n")
	writeFile(t, dir, NotesPath("cli", "moved"), "---\nverified: bbb\n---\n")
	writeFile(t, dir, NotesPath("cli", "unchecked"), "# notes without front matter\n")
	writeFile(t, dir, NotesPath("cli", "gone"), "---\nverified: force-pushed\n---\n")
	writeFile(t, dir, NotesPath("cli", "broken"), "---\nverified: [\n---\n")

	changed := map[string][]string{
		"aaa": {"pkg/moved/x.go", "README.md"}, // nothing under fresh's paths
		"bbb": {"pkg/moved/x.go", "pkg/moved/y/z.go", "pkg/fresh/a.go"},
	}
	got, err := p.Repo("cli").Stale(ReadDir(dir), func(sha string) ([]string, error) {
		if sha == "force-pushed" {
			return nil, errors.New("Not Found")
		}
		return changed[sha], nil
	})
	require.NoError(t, err)
	require.Len(t, got, 5)
	assert.Equal(t, Stale{"moved", "2 file(s) changed since bbb"}, got[0])
	assert.Equal(t, Stale{"unchecked", "never verified"}, got[1])
	assert.Equal(t, Stale{"missing", "no notes"}, got[2])
	assert.Equal(t, Stale{"gone", "couldn't compare with force-pushed: Not Found"}, got[3])
	assert.Equal(t, "broken", got[4].Module)
	assert.Contains(t, got[4].Reason, "front matter")

	// Not being able to read the overlay at all is a failure, not a
	// stale note: there is nothing to tell the agent.
	_, err = p.Repo("cli").Stale(func(string) ([]byte, error) { return nil, errors.New("rate limited") }, nil)
	assert.ErrorContains(t, err, "rate limited")
}

// A task names repositories as GitHub's owner/name; project.yaml as
// urls. However the url is written, the same repository must be found,
// or its notes would silently not be given to the agent.
func TestRepoFor(t *testing.T) {
	p := &Project{Repos: []Repo{
		{Name: "cli", URL: "https://github.com/cdalar/onctl.git"},
		{Name: "web", URL: "git@github.com:acme/Dashboard"},
		{Name: "gl", URL: "https://gitlab.com/acme/api"},
	}}
	assert.Equal(t, "cli", p.RepoFor("cdalar/onctl").Name)
	assert.Equal(t, "web", p.RepoFor("acme/dashboard").Name, "GitHub ignores case")
	assert.Nil(t, p.RepoFor("acme/api"), "another host's repository isn't GitHub's")
	assert.Nil(t, p.RepoFor("cdalar/onctl-docs"))
}

// A project on Azure DevOps lists its repositories by URL: found however
// the URL is spelt, as GitHub's are.
func TestRepoForAzureDevOps(t *testing.T) {
	p := &Project{Repos: []Repo{
		{Name: "web", URL: "https://ADO.internal/DefaultCollection/Web Shop/_git/web.git"},
		{Name: "api", URL: "https://github.com/acme/api"},
	}}
	if r := p.RepoFor("https://ado.internal/DefaultCollection/Web%20Shop/_git/web"); r == nil || r.Name != "web" {
		t.Errorf("RepoFor(ado url) = %v", r)
	}
	if r := p.RepoFor("acme/api"); r == nil || r.Name != "api" {
		t.Errorf("RepoFor(github) = %v", r)
	}
	if r := p.RepoFor("https://ado.internal/DefaultCollection/Web%20Shop/_git/other"); r != nil {
		t.Errorf("another repository matched: %v", r)
	}
	if got := RepoID("https://ado.internal/c/p/_git/r/"); got != "https://ado.internal/c/p/_git/r" {
		t.Errorf("RepoID = %q", got)
	}
}

// Stale checks the modules at the same time, but says them in project.yaml's
// order, so a prompt lists them the same way every run; and a read that
// fails stops the check, whichever module it was.
func TestStaleConcurrentKeepsOrder(t *testing.T) {
	r := &Repo{Name: "web"}
	for _, n := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"} {
		r.Modules = append(r.Modules, Module{Name: n, Paths: []string{n + "/**"}})
	}
	read := func(rel string) ([]byte, error) {
		// Later modules answer first.
		mod := path.Base(path.Dir(rel))
		time.Sleep(time.Duration('j'-mod[0]) * time.Millisecond)
		return []byte("---\nverified: abc\n---\n"), nil
	}
	changed := func(string) ([]string, error) {
		return []string{"a/x.go", "c/x.go", "j/x.go"}, nil
	}
	got, err := r.Stale(read, changed)
	require.NoError(t, err)
	var names []string
	for _, s := range got {
		names = append(names, s.Module)
	}
	assert.Equal(t, []string{"a", "c", "j"}, names)

	_, err = r.Stale(func(rel string) ([]byte, error) {
		if strings.Contains(rel, "/e/") {
			return nil, errors.New("forge down")
		}
		return read(rel)
	}, changed)
	assert.ErrorContains(t, err, "forge down")
}
