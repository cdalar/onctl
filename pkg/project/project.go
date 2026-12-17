// Package project reads a project's repository: knowledge for the
// agents that work on a project, kept outside the project's own
// repositories (which may be open source, or not yours to restructure).
// One such repository per project, private, also holds the project's
// task ledger as its issues.
//
//	project.yaml                         the project: its repositories and their modules
//	AGENTS.md                            project-wide notes
//	contracts/                           interfaces between repositories and modules
//	repos/<repo>/AGENTS.md               a repository's notes
//	repos/<repo>/modules/<module>/AGENTS.md  a module's notes
//
// A module's notes start with front matter naming the commit of its
// repository they were last checked against:
//
//	---
//	verified: 73217ae
//	---
//
// A module is stale when files under its paths changed since then
// (Repo.Stale). The package runs nothing itself: how files and changes
// are read is passed in.
// See docs/plans/2026-12-09-1200-feat-overlay-knowledge-plan.md, which
// calls it the overlay, and docs/plans/projects.md.
package project

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// ProjectFile is the manifest at the project repository's root.
const ProjectFile = "project.yaml"

// NotesFile is the notes file's name at every level.
const NotesFile = "AGENTS.md"

// Version is the project.yaml version this package reads.
const Version = 1

// Project is project.yaml.
type Project struct {
	Version int    `yaml:"version"`
	Name    string `yaml:"name"`
	Repos   []Repo `yaml:"repos"`
}

// Repo is one of the project's repositories.
type Repo struct {
	// Name is its folder under repos/ in the project repository.
	Name    string   `yaml:"name"`
	URL     string   `yaml:"url"`
	Branch  string   `yaml:"branch"`
	Modules []Module `yaml:"modules"`
}

// Module is a part of a repository an agent's task is scoped to.
type Module struct {
	Name string `yaml:"name"`
	// Paths are slash-separated globs relative to the repository's
	// root; ** matches any number of directories.
	Paths []string `yaml:"paths"`
}

// Load reads and checks dir/project.yaml.
func Load(dir string) (*Project, error) {
	data, err := os.ReadFile(filepath.Join(dir, ProjectFile))
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

// Parse reads and checks a project.yaml. Unknown fields are refused: a
// misspelt "modules" would otherwise leave every path unowned, silently.
func Parse(data []byte) (*Project, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var p Project
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("%s: %w", ProjectFile, err)
	}
	if err := p.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", ProjectFile, err)
	}
	return &p, nil
}

func (p *Project) check() error {
	if p.Version != Version {
		return fmt.Errorf("version %d, this onctl reads version %d", p.Version, Version)
	}
	if err := checkName("the project", p.Name); err != nil {
		return err
	}
	if len(p.Repos) == 0 {
		return errors.New("no repos")
	}
	repos := map[string]bool{}
	for _, r := range p.Repos {
		if err := checkName("a repo", r.Name); err != nil {
			return err
		}
		if repos[r.Name] {
			return fmt.Errorf("repo %q is listed twice", r.Name)
		}
		repos[r.Name] = true
		if strings.TrimSpace(r.URL) == "" {
			return fmt.Errorf("repo %q has no url", r.Name)
		}
		modules := map[string]bool{}
		for _, m := range r.Modules {
			if err := checkName("a module of repo "+r.Name, m.Name); err != nil {
				return err
			}
			if modules[m.Name] {
				return fmt.Errorf("module %q is listed twice in repo %q", m.Name, r.Name)
			}
			modules[m.Name] = true
			if len(m.Paths) == 0 {
				return fmt.Errorf("module %q of repo %q has no paths", m.Name, r.Name)
			}
			for _, g := range m.Paths {
				if err := checkGlob(g); err != nil {
					return fmt.Errorf("module %q of repo %q: %w", m.Name, r.Name, err)
				}
			}
		}
	}
	return nil
}

// checkName refuses a name that isn't a single path element: names are
// folders in the project repository, and one with a slash or .. would put notes
// somewhere else.
func checkName(what, name string) error {
	switch {
	case name == "":
		return fmt.Errorf("%s has no name", what)
	case name == "." || name == ".." || strings.ContainsAny(name, `/\`):
		return fmt.Errorf("%s is named %q: a name must be a single folder name", what, name)
	}
	return nil
}

func checkGlob(g string) error {
	if g == "" || strings.HasPrefix(g, "/") || strings.Contains(g, `\`) {
		return fmt.Errorf("path %q: want a slash-separated path relative to the repository's root", g)
	}
	for _, seg := range strings.Split(g, "/") {
		if seg == ".." {
			return fmt.Errorf("path %q leaves the repository", g)
		}
		if _, err := path.Match(seg, ""); err != nil {
			return fmt.Errorf("path %q: %w", g, err)
		}
	}
	return nil
}

// Repo returns the project's repository named name, nil if none.
func (p *Project) Repo(name string) *Repo {
	for i := range p.Repos {
		if p.Repos[i].Name == name {
			return &p.Repos[i]
		}
	}
	return nil
}

// Owners returns the modules whose paths match file, a slash-separated
// path relative to the repository's root. None means no module owns it;
// more than one means the modules overlap there, which the caller
// decides about.
func (r *Repo) Owners(file string) []*Module {
	var out []*Module
	for i := range r.Modules {
		if r.Modules[i].Owns(file) {
			out = append(out, &r.Modules[i])
		}
	}
	return out
}

// Owns says whether file is under one of the module's paths.
func (m *Module) Owns(file string) bool {
	segs := strings.Split(path.Clean(file), "/")
	for _, g := range m.Paths {
		if match(strings.Split(g, "/"), segs) {
			return true
		}
	}
	return false
}

// match matches path segments against glob segments, ** standing for
// any number of segments (none included).
func match(glob, segs []string) bool {
	for len(glob) > 0 {
		if glob[0] == "**" {
			for i := 0; i <= len(segs); i++ {
				if match(glob[1:], segs[i:]) {
					return true
				}
			}
			return false
		}
		if len(segs) == 0 {
			return false
		}
		if ok, _ := path.Match(glob[0], segs[0]); !ok {
			return false
		}
		glob, segs = glob[1:], segs[1:]
	}
	return len(segs) == 0
}

// NotesPath is where a module's notes are, relative to the project repository's root.
func NotesPath(repo, module string) string {
	return path.Join("repos", repo, "modules", module, NotesFile)
}

// Verified returns the commit in notes' front matter, "" without one.
func Verified(notes []byte) (string, error) {
	fm, ok := frontMatter(notes)
	if !ok {
		return "", nil
	}
	var v struct {
		Verified string `yaml:"verified"`
	}
	if err := yaml.Unmarshal(fm, &v); err != nil {
		return "", fmt.Errorf("front matter: %w", err)
	}
	return strings.TrimSpace(v.Verified), nil
}

// frontMatter is what is between a leading --- line and the next one.
func frontMatter(b []byte) ([]byte, bool) {
	b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	rest, ok := bytes.CutPrefix(b, []byte("---\n"))
	if !ok {
		return nil, false
	}
	if bytes.HasPrefix(rest, []byte("---\n")) || bytes.Equal(rest, []byte("---")) {
		return nil, true
	}
	fm, _, ok := bytes.Cut(rest, []byte("\n---\n"))
	if !ok {
		fm, ok = bytes.CutSuffix(rest, []byte("\n---"))
	}
	return fm, ok
}

// Stale is a module whose notes need checking against the code before
// they are trusted.
type Stale struct {
	Module string
	Reason string
}

// Stale lists the repository's modules whose notes can't be trusted as
// they are: there are none, their front matter can't be read or names no
// verified commit, or files under the module's paths changed since it.
// read(rel) is a file of the project repository, by its slash-separated path, with
// an error wrapping fs.ErrNotExist when there is none; its other errors
// stop the check. changedSince(sha) is the repository's files changed
// between sha and the commit the task starts from. When it fails (a
// commit force-pushed away, too many changes to list) the module is
// listed as stale, with why: the task goes on and the agent checks the
// notes, rather than the run being refused or the notes trusted.
//
// The modules are checked at the same time, each a round trip or two to
// the forge, so read and changedSince must be safe to call concurrently;
// the result is in the modules' order all the same.
func (r *Repo) Stale(read func(rel string) ([]byte, error), changedSince func(sha string) ([]string, error)) ([]Stale, error) {
	found := make([]*Stale, len(r.Modules))
	errs := make([]error, len(r.Modules))
	var wg sync.WaitGroup
	sem := make(chan struct{}, staleChecksAtOnce)
	for i := range r.Modules {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int) {
			defer func() { <-sem; wg.Done() }()
			found[i], errs[i] = r.Modules[i].stale(r.Name, read, changedSince)
		}(i)
	}
	wg.Wait()
	var out []Stale
	for i := range found {
		if errs[i] != nil {
			return nil, errs[i]
		}
		if found[i] != nil {
			out = append(out, *found[i])
		}
	}
	return out, nil
}

// staleChecksAtOnce is how many modules Stale checks at the same time.
const staleChecksAtOnce = 8

// stale is Stale for module m of the repository named repo: nil when its
// notes can be trusted.
func (m *Module) stale(repo string, read func(rel string) ([]byte, error), changedSince func(sha string) ([]string, error)) (*Stale, error) {
	notes, err := read(NotesPath(repo, m.Name))
	if errors.Is(err, fs.ErrNotExist) {
		return &Stale{m.Name, "no notes"}, nil
	}
	if err != nil {
		return nil, err
	}
	sha, err := Verified(notes)
	if err != nil {
		return &Stale{m.Name, err.Error()}, nil
	}
	if sha == "" {
		return &Stale{m.Name, "never verified"}, nil
	}
	files, err := changedSince(sha)
	if err != nil {
		return &Stale{m.Name, fmt.Sprintf("couldn't compare with %s: %v", sha, err)}, nil
	}
	n := 0
	for _, f := range files {
		if m.Owns(f) {
			n++
		}
	}
	if n > 0 {
		return &Stale{m.Name, fmt.Sprintf("%d file(s) changed since %s", n, sha)}, nil
	}
	return nil, nil
}

// ReadDir is Stale's read for one checked out at dir.
func ReadDir(dir string) func(rel string) ([]byte, error) {
	return func(rel string) ([]byte, error) { return os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel))) }
}

// RepoFor returns the project's repository whose url is GitHub's repo
// (owner/name), nil if project.yaml doesn't list it. Case is ignored, as
// GitHub ignores it; https and ssh urls, with or without .git, match.
func (p *Project) RepoFor(repo string) *Repo {
	id := repo
	if strings.Contains(repo, "://") {
		id = RepoID(repo)
	}
	for i := range p.Repos {
		if got := RepoID(p.Repos[i].URL); got != "" && strings.EqualFold(got, id) {
			return &p.Repos[i]
		}
	}
	return nil
}

// RepoID is how a repository is named on the command line: owner/name on
// GitHub, the https URL https://host/collection/project/_git/name on
// Azure DevOps (spaces spelt %20, no trailing / or .git); "" for anything
// else.
func RepoID(u string) string {
	if gh := GitHubRepo(u); gh != "" {
		return gh
	}
	parsed, err := url.Parse(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(u), "/"), ".git"))
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || !strings.Contains(parsed.Path, "/_git/") {
		return ""
	}
	return (&url.URL{Scheme: "https", Host: strings.ToLower(parsed.Host), Path: parsed.Path}).String()
}

// GitHubRepo is owner/name of a github.com url, "" for any other.
func GitHubRepo(u string) string {
	u = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(u), "/"), ".git")
	for _, prefix := range []string{"https://github.com/", "http://github.com/", "ssh://git@github.com/", "git@github.com:"} {
		if rest, ok := strings.CutPrefix(u, prefix); ok && strings.Count(rest, "/") == 1 {
			return rest
		}
	}
	return ""
}
