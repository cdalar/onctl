package harness

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/cdalar/onctl/pkg/run"
)

// Harnesses by name come from a public GitHub repository (DefaultRepo):
// each top-level directory is one. A run asks GitHub which commit the
// ref (main by default) is at, and downloads the repository's tarball
// only for a commit it hasn't seen, into <Cache>/<owner>/<repo>/<sha>.
// When GitHub can't be asked, the commit the ref was last at is used, if
// it's cached.

const (
	// DefaultRepo is the harness repository unless a Store names another.
	DefaultRepo = "cdalar/onctl-harnesses"
	defaultRef  = "main"
	// tarballMax caps a harness repository's download.
	tarballMax = 20 << 20
)

var (
	namePattern   = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)
	commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// Store is where harnesses are found by name.
type Store struct {
	// Dir holds your own harnesses, one directory each; Dir/default is
	// every run's unless another is named.
	Dir string
	// Cache holds the harness repositories' commits, once fetched.
	Cache string
	// Repo is the harness repository (owner/name); "" is DefaultRepo.
	Repo string
	// Token, unless nil, is asked for a GitHub token when GitHub's API
	// is: "" for none (it only raises the rate limit: the repository is
	// public).
	Token func(context.Context) string
	// API and Download are where GitHub is; "" for the real one.
	API, Download string
	// Note, unless nil, is told what was picked or fallen back to.
	Note func(format string, args ...any)
}

func (s *Store) note(format string, args ...any) {
	if s.Note != nil {
		s.Note(format, args...)
	}
}

func (s *Store) repo() string {
	if s.Repo == "" {
		return DefaultRepo
	}
	return s.Repo
}

func (s *Store) api() string {
	if s.API == "" {
		return "https://api.github.com"
	}
	return s.API
}

func (s *Store) download() string {
	if s.Download == "" {
		return "https://codeload.github.com"
	}
	return s.Download
}

// parseName splits name[@ref]; ok is false when arg isn't one (a path,
// say).
func parseName(arg string) (name, ref string, ok bool) {
	name, ref, hasRef := strings.Cut(arg, "@")
	if !namePattern.MatchString(name) || (hasRef && (ref == "" || strings.ContainsAny(ref, " \t\n:~^?*[\\"))) {
		return "", "", false
	}
	return name, ref, true
}

// errNotFound is Resolve's "nothing by that name".
var errNotFound = errors.New("no such directory, nor a harness by that name")

// Resolve is the directory arg names, and how to name it: the path
// itself; else name[@ref] -- without a ref, yours under Dir first --
// from the harness repository.
func (s *Store) Resolve(ctx context.Context, arg string) (dir, label string, err error) {
	if st, err := os.Stat(arg); err == nil {
		if !st.IsDir() {
			return "", "", fmt.Errorf("--harness %s: not a directory", arg)
		}
		return arg, arg, nil
	}
	return s.resolveName(ctx, arg)
}

// resolveName is Resolve without the path: arg is only ever a name. It
// is how the harness a run gets unasked is found, so that a directory
// that happens to be called the same where onctl is run can't take its
// place.
func (s *Store) resolveName(ctx context.Context, arg string) (dir, label string, err error) {
	name, ref, ok := parseName(arg)
	if !ok {
		return "", "", fmt.Errorf("--harness %s: %w in %s", arg, errNotFound, s.Dir)
	}
	if ref == "" {
		p := filepath.Join(s.Dir, name)
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			return p, p, nil
		}
	}
	co, err := s.fetchRepo(ctx, ref)
	if err != nil {
		return "", "", err
	}
	dir = filepath.Join(co.dir, name)
	if st, serr := os.Stat(dir); serr != nil || !st.IsDir() {
		return "", "", fmt.Errorf("--harness %s: %w in %s (nor is it in %s, which has %s)", name, errNotFound, s.Dir, co.short(), strings.Join(harnessesIn(co.dir), ", "))
	}
	if co.stale {
		s.note("warning: couldn't ask GitHub for %s@%s's latest commit: using %s, the one last fetched", co.repo, co.ref, co.short())
	}
	return dir, name + " (" + co.short() + ")", nil
}

// checkout is one commit of a harness repository, on disk.
type checkout struct {
	repo, ref, sha string
	dir            string // the repository's root at sha
	stale          bool   // GitHub couldn't be asked: the commit ref was last at
}

// short is how a checkout is named in output: repo@ref sha7.
func (c *checkout) short() string {
	sha := c.sha
	if len(sha) > 7 {
		sha = sha[:7]
	}
	return fmt.Sprintf("%s@%s %s", c.repo, c.ref, sha)
}

// fetchRepo makes sure the commit the harness repository's ref is at is
// in the cache and returns it.
func (s *Store) fetchRepo(ctx context.Context, ref string) (*checkout, error) {
	repo, err := run.ParseRepo(s.repo())
	if err != nil {
		return nil, fmt.Errorf("harness repository %q: use owner/name", s.repo())
	}
	if ref == "" {
		ref = defaultRef
	}
	cache := filepath.Join(s.Cache, filepath.FromSlash(repo))
	refFile := filepath.Join(cache, "refs", url.PathEscape(ref))
	co := &checkout{repo: repo, ref: ref}
	sha, err := s.commit(ctx, repo, ref)
	if err != nil {
		last, rerr := os.ReadFile(refFile)
		if rerr == nil {
			co.sha = strings.TrimSpace(string(last))
			co.dir = filepath.Join(cache, co.sha)
			if st, serr := os.Stat(co.dir); serr == nil && st.IsDir() {
				co.stale = true
				return co, nil
			}
		}
		return nil, fmt.Errorf("harnesses from %s@%s: %w", repo, ref, err)
	}
	co.sha, co.dir = sha, filepath.Join(cache, sha)
	if st, err := os.Stat(co.dir); err != nil || !st.IsDir() {
		if err := s.downloadRepo(ctx, repo, sha, co.dir); err != nil {
			return nil, fmt.Errorf("harnesses from %s@%s: %w", repo, ref, err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(refFile), 0o755); err == nil {
		_ = os.WriteFile(refFile, []byte(sha+"\n"), 0o644)
	}
	return co, nil
}

// Fetch puts the harness repository, at main, in the cache: a machine that
// is given the cache finds its harnesses without GitHub.
func (s *Store) Fetch(ctx context.Context) error {
	_, err := s.fetchRepo(ctx, "")
	return err
}

// errNoRepo: GitHub has no such repository, ref or commit.
var errNoRepo = errors.New("no such repository or ref on GitHub")

// get is a GET to GitHub, with the Store's token when u is its API's.
func (s *Store) get(ctx context.Context, u, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if s.Token != nil && strings.HasPrefix(u, s.api()+"/") {
		if t := s.Token(ctx); t != "" {
			req.Header.Set("Authorization", "Bearer "+t)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusUnprocessableEntity {
			return nil, errNoRepo
		}
		return nil, fmt.Errorf("GitHub answered %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	return resp, nil
}

// commit is the commit ref is at in repo.
func (s *Store) commit(ctx context.Context, repo, ref string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := s.get(ctx, s.api()+"/repos/"+repo+"/commits/"+url.PathEscape(ref), "application/vnd.github.sha")
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 128))
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(string(b))
	if !commitPattern.MatchString(sha) {
		return "", fmt.Errorf("GitHub's answer for %s isn't a commit: %q", ref, sha)
	}
	return sha, nil
}

// capped is r, failing once more than max bytes were read from it.
type capped struct {
	r      io.Reader
	n, max int64
}

func (c *capped) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if c.n += int64(n); c.n > c.max {
		return 0, fmt.Errorf("the download is over %s", run.FormatBytes(c.max))
	}
	return n, err
}

// downloadRepo puts repo at sha in dst, by way of a temp directory
// beside it, so dst exists only once it's complete.
func (s *Store) downloadRepo(ctx context.Context, repo, sha, dst string) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	resp, err := s.get(ctx, s.download()+"/"+repo+"/tar.gz/"+sha, "")
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dst), ".download-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	gz, err := gzip.NewReader(&capped{r: resp.Body, max: tarballMax})
	if err != nil {
		return err
	}
	if err := ExtractTar(gz, tmp); err != nil {
		return err
	}
	// GitHub's tarball holds one directory, <owner>-<repo>-<sha7>.
	entries, err := os.ReadDir(tmp)
	if err != nil {
		return err
	}
	var root string
	for _, e := range entries {
		if e.IsDir() {
			if root != "" {
				return errors.New("the tarball has more than one top-level directory")
			}
			root = filepath.Join(tmp, e.Name())
		}
	}
	if root == "" {
		return errors.New("the tarball is empty")
	}
	if err := os.Rename(root, dst); err != nil {
		if st, serr := os.Stat(dst); serr == nil && st.IsDir() {
			return nil // another run got there first
		}
		return err
	}
	return nil
}

// ExtractTar unpacks the regular files and directories of a tar stream
// into root. An entry whose name would leave root is an error; links and
// anything else are left out.
func ExtractTar(r io.Reader, root string) error {
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeDir && h.Typeflag != tar.TypeReg {
			continue
		}
		rel := path.Clean(strings.TrimPrefix(h.Name, "./"))
		if rel == "." {
			continue
		}
		if path.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, "../") || strings.Contains(rel, `\`) {
			return fmt.Errorf("refusing tar entry %q: outside the destination", h.Name)
		}
		target := filepath.Join(root, filepath.FromSlash(rel))
		// The same refusal, read off the path that will be written.
		if !strings.HasPrefix(target, filepath.Clean(root)+string(os.PathSeparator)) {
			return fmt.Errorf("refusing tar entry %q: outside the destination", h.Name)
		}
		if h.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		_, cerr := io.Copy(f, tr)
		if err := f.Close(); cerr == nil {
			cerr = err
		}
		if cerr != nil {
			return cerr
		}
	}
}

// harnessesIn are the harness directories in root: every directory
// there not starting with a dot, sorted.
func harnessesIn(root string) []string {
	entries, _ := os.ReadDir(root)
	var out []string
	for _, e := range entries {
		// Follow symlinks: a harness may be linked in from a checkout.
		if st, err := os.Stat(filepath.Join(root, e.Name())); err == nil && st.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// The catalog: which harnesses a run can name, with a description each.
// Each harness declares itself in a small MetaFile (label, description)
// and the list is derived from what's on disk. A directory without one
// still lists, its description taken from the first line of its
// CLAUDE.md.

// Entry is one row of the catalog.
type Entry struct {
	Name        string   `json:"name"`
	Label       string   `json:"label,omitempty"`
	Description string   `json:"description"`
	Source      string   `json:"source"` // "yours", or the harness repository's owner/name
	Dir         string   `json:"dir,omitempty"`
	Files       []string `json:"files"`           // what it has: CLAUDE.md, managed-settings.json, agents, ...
	Model       string   `json:"model,omitempty"` // its model.json, as "model/effort"
	Default     bool     `json:"default"`         // your default, for every run
	Error       string   `json:"error,omitempty"` // why it can't be used
}

// describe builds the entry for the harness in dir.
func describe(name, source, dir string) Entry {
	e := Entry{Name: name, Source: source, Dir: dir, Files: []string{}}
	for _, f := range append(append([]string{}, managedFiles...), configEntries...) {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			e.Files = append(e.Files, f)
		}
	}
	var meta struct {
		Label       string `json:"label"`
		Description string `json:"description"`
	}
	if data, err := os.ReadFile(filepath.Join(dir, MetaFile)); err == nil {
		if err := json.Unmarshal(data, &meta); err != nil {
			e.Error = MetaFile + ": " + err.Error()
		}
	}
	e.Label, e.Description = meta.Label, meta.Description
	if e.Description == "" {
		e.Description = mdTitle(filepath.Join(dir, "CLAUDE.md"))
	}
	if data, err := os.ReadFile(filepath.Join(dir, ModelFile)); err == nil {
		var m struct{ Model, Effort string }
		if json.Unmarshal(data, &m) == nil {
			e.Model = strings.Trim(m.Model+"/"+m.Effort, "/")
		}
	}
	if _, err := Load(dir); err != nil && e.Error == "" {
		e.Error = strings.TrimPrefix(err.Error(), "harness "+dir+": ")
	}
	return e
}

// mdTitle is the first non-blank line of a markdown file, less its
// leading #s; "" when unreadable.
func mdTitle(file string) string {
	data, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(data), "\n") {
		if l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "#")); l != "" {
			return l
		}
	}
	return ""
}

// List is the catalog: yours under Dir by name, then the harness
// repository's (at main) that you haven't shadowed with a directory of
// your own, as Resolve reads a name. A repository that can't be reached
// only leaves its own out: err says why, and yours are still returned.
func (s *Store) List(ctx context.Context) ([]Entry, error) {
	if _, err := os.ReadDir(s.Dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var out []Entry
	have := map[string]bool{}
	for _, name := range harnessesIn(s.Dir) {
		e := describe(name, "yours", filepath.Join(s.Dir, name))
		e.Default = name == "default"
		have[name] = true
		out = append(out, e)
	}
	co, err := s.fetchRepo(ctx, "")
	if err != nil {
		return out, err
	}
	for _, name := range harnessesIn(co.dir) {
		if !have[name] {
			out = append(out, describe(name, co.repo, filepath.Join(co.dir, name)))
		}
	}
	return out, nil
}
