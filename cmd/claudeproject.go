package cmd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/cdalar/onctl/pkg/forge"
	"github.com/cdalar/onctl/pkg/project"
	boxrun "github.com/cdalar/onctl/pkg/run"
)

// onctl agent --project owner/name-project: Claude works on a project --
// its project repository (pkg/project) and the code repositories its
// project.yaml lists, cloned side by side on the same new branch. Alone
// it's an attended session, on the project's own box; with --task or
// --issue an unattended run. Claude is told which notes to read, which
// are stale, and how to record what was learned. Which are stale is
// worked out here, before a box exists, from GitHub: the repositories
// aren't cloned anywhere yet. See docs/plans/projects.md.

// claudeProject is --project, as given.
var claudeProject string

// claudeWholeProject: the repositories are all of project.yaml's, not
// ones --repo named.
var claudeWholeProject bool

// projectSource is what --project reads from GitHub.
type projectSource interface {
	File(ctx context.Context, repo, path string) ([]byte, error)
	Head(ctx context.Context, repo string) (branch, sha string, err error)
	Changed(ctx context.Context, repo, base, head string) ([]string, error)
}

// projectGitHub is GitHub with token. A variable so tests stand in for it.
var projectGitHub = func(token string) projectSource { return forge.NewGitHub("github.com", token) }

// projectToken is the token a project is read with here, before there is
// a box: ONCTL_GITHUB_TOKEN, else gh's. It isn't put on the box.
func projectToken(ctx context.Context) (string, error) {
	if t := strings.TrimSpace(os.Getenv("ONCTL_GITHUB_TOKEN")); t != "" {
		return t, nil
	}
	t, err := forge.GitHubToken(ctx, "github.com")
	if err != nil {
		return "", fmt.Errorf("reading --project %s: %w (or set ONCTL_GITHUB_TOKEN)", claudeProject, err)
	}
	return t, nil
}

// projectAzure is a project's Azure DevOps collection with pat. A
// variable so tests stand in for it.
var projectAzure = func(collection, pat string) azureFiles { return forge.NewAzureDevOps(collection, pat) }

// azureFiles is what a project on Azure DevOps is read with.
type azureFiles interface {
	File(ctx context.Context, repo, path string) ([]byte, error)
	Head(ctx context.Context, repo string) (branch, sha string, err error)
	Changed(ctx context.Context, repo, base, head string) ([]string, error)
}

// azureProject reads repositories named by their URLs, as --repo and
// project.yaml name them, in one collection: a project is on one forge.
type azureProject struct {
	collection string
	files      azureFiles
}

func (a *azureProject) repo(u string) (string, error) {
	collection, repo, err := forge.AzureRepoURL(u)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(collection, a.collection) {
		return "", fmt.Errorf("%s is in another collection than the project's, %s", u, a.collection)
	}
	return repo, nil
}

func (a *azureProject) File(ctx context.Context, u, path string) ([]byte, error) {
	repo, err := a.repo(u)
	if err != nil {
		return nil, err
	}
	return a.files.File(ctx, repo, path)
}

func (a *azureProject) Head(ctx context.Context, u string) (string, string, error) {
	repo, err := a.repo(u)
	if err != nil {
		return "", "", err
	}
	return a.files.Head(ctx, repo)
}

func (a *azureProject) Changed(ctx context.Context, u, base, head string) ([]string, error) {
	repo, err := a.repo(u)
	if err != nil {
		return nil, err
	}
	return a.files.Changed(ctx, repo, base, head)
}

// projectSourceFor is what the project repository repo is read with,
// here: GitHub with ghToken ("" for gh's, or ONCTL_GITHUB_TOKEN), or, for
// one on Azure DevOps, its collection with this terminal's login
// (azureDevOpsPAT), asked from this host -- which has to trust the server's certificate.
func projectSourceFor(ctx context.Context, repo, ghToken string) (projectSource, error) {
	if !boxrun.IsAzureDevOps(repo) {
		if ghToken == "" {
			t, err := projectToken(ctx)
			if err != nil {
				return nil, err
			}
			ghToken = t
		}
		return projectGitHub(ghToken), nil
	}
	collection, _, err := forge.AzureRepoURL(repo)
	if err != nil {
		return nil, err
	}
	pat, err := azureDevOpsPAT("reading the project", repo)
	if err != nil {
		return nil, err
	}
	return &azureProject{collection: collection, files: projectAzure(collection, pat)}, nil
}

// projectPathFlag makes a directory given to --project --dir's, which it
// was called until onctl had projects: the Claude Code plugin's handoff
// still says it that way. No project's name starts like a path.
func projectPathFlag() error {
	v := claudeProject
	if !filepath.IsAbs(v) && !strings.HasPrefix(v, ".") && !strings.HasPrefix(v, "~") {
		return nil
	}
	if claudeDir != "" {
		return fmt.Errorf("--project %s is a directory, and so is --dir %s: give one, with --dir", v, claudeDir)
	}
	fmt.Fprintf(os.Stderr, "warning: --project is for a project now; a directory is --dir %s\n", v)
	claudeDir, claudeProject = v, ""
	return nil
}

// resolveProject checks --project, and without --repo makes its
// project.yaml's repositories the ones to work on.
func resolveProject(ctx context.Context) error {
	claudeWholeProject = false
	if !boxrun.IsAzureDevOps(claudeProject) {
		full, err := lookupProject(ctx, claudeProject)
		if err != nil {
			return fmt.Errorf("--project %s: %w", claudeProject, err)
		}
		claudeProject = full
	}
	repo, err := boxrun.ParseRepo(claudeProject)
	if err != nil {
		return fmt.Errorf("--project %s: use owner/name, or an Azure DevOps repository's URL", claudeProject)
	}
	claudeProject = repo
	if len(claudeRepos) > 0 || claudeBootstrap {
		return nil
	}
	src, err := projectSourceFor(ctx, repo, "")
	if err != nil {
		return err
	}
	p, err := readProject(ctx, src, repo)
	if err != nil {
		return err
	}
	for _, r := range p.Repos {
		name := project.RepoID(r.URL)
		if name == "" || boxrun.IsAzureDevOps(name) != boxrun.IsAzureDevOps(repo) {
			return fmt.Errorf("--project %s: %s is at %s, and a project is on one forge: its repositories are where its project repository is (GitHub, or one Azure DevOps collection)", repo, r.Name, r.URL)
		}
		claudeRepos = append(claudeRepos, name)
	}
	claudeWholeProject = true
	return nil
}

// readProject is repo's project.yaml.
func readProject(ctx context.Context, src projectSource, repo string) (*project.Project, error) {
	data, err := src.File(ctx, repo, project.ProjectFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("--project %s has no %s on its default branch, or can't be read with your token: write one first, or have a run write it with --bootstrap", repo, project.ProjectFile)
	}
	if err != nil {
		return nil, fmt.Errorf("--project %s: %w", repo, err)
	}
	p, err := project.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("--project %s: %w", repo, err)
	}
	return p, nil
}

// projectAttachHint is the command that comes back to a --project box.
func projectAttachHint(repos []string, box string) string {
	hint := "onctl agent --project " + claudeProject
	if !claudeWholeProject {
		hint += " --repo " + strings.Join(repos, ",")
	}
	if box != "" {
		hint += " --box " + box
	}
	if onBoxes() {
		return hint
	}
	return "onctl -p " + cloudProvider + " " + strings.TrimPrefix(hint, "onctl ")
}

// projectPrompt is what a task's prompt adds for the project repository
// cloned at dir: targets are the task's repositories, cloned at
// targetDirs.
func projectPrompt(ctx context.Context, src projectSource, repo, dir string, targets, targetDirs []string) (string, error) {
	sayCheckingNotes(repo)
	ts, err := projectTargets(ctx, src, repo, targets, targetDirs)
	if err != nil {
		return "", err
	}
	return project.Prompt(repo, dir, ts), nil
}

// sayCheckingNotes says what a run does before its box is made, which
// is a round trip to the forge per module: without it, a terminal the tui
// just handed over stays blank.
func sayCheckingNotes(repo string) {
	fmt.Fprintf(os.Stderr, "Checking %s's notes against the code...\n", repo)
}

// projectTargets is targets as project.yaml and the notes in repo have
// them.
func projectTargets(ctx context.Context, src projectSource, repo string, targets, targetDirs []string) ([]project.Target, error) {
	p, err := readProject(ctx, src, repo)
	if err != nil {
		return nil, err
	}
	read := func(rel string) ([]byte, error) { return src.File(ctx, repo, rel) }
	var ts []project.Target
	for i, target := range targets {
		_, base, err := src.Head(ctx, target)
		if err != nil {
			return nil, fmt.Errorf("--project: the commit %s starts from: %w", target, err)
		}
		t := project.Target{Repo: target, Dir: targetDirs[i], Base: base, Project: p.RepoFor(target)}
		if t.Project == nil {
			fmt.Fprintf(os.Stderr, "warning: %s isn't in %s's %s: the task gets no notes for it\n", target, repo, project.ProjectFile)
		} else {
			_, err := read(path.Join("repos", t.Project.Name, project.NotesFile))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, fmt.Errorf("--project %s: %w", repo, err)
			}
			t.NoRepoNotes = err != nil
			changed := changedOnce(func(sha string) ([]string, error) { return src.Changed(ctx, target, sha, base) })
			if t.Stale, err = t.Project.Stale(read, changed); err != nil {
				return nil, fmt.Errorf("--project %s: %w", repo, err)
			}
		}
		ts = append(ts, t)
	}
	return ts, nil
}

// changedOnce is changed asked once per commit, however many modules'
// notes were verified at it (usually all of a repository's: a notes pull
// request verifies them together), and safe for Stale's concurrent calls.
func changedOnce(changed func(sha string) ([]string, error)) func(sha string) ([]string, error) {
	type answer struct {
		once  sync.Once
		files []string
		err   error
	}
	var mu sync.Mutex
	asked := map[string]*answer{}
	return func(sha string) ([]string, error) {
		mu.Lock()
		a, ok := asked[sha]
		if !ok {
			a = &answer{}
			asked[sha] = a
		}
		mu.Unlock()
		a.once.Do(func() { a.files, a.err = changed(sha) })
		return a.files, a.err
	}
}

// claudeBootstrap is --bootstrap: the project repository's first notes.
var claudeBootstrap bool

// projectBootstrapPrompt is projectPrompt for --bootstrap: on a project
// repository with no project.yaml yet, its first notes; on one with a
// project.yaml, targets added to it, none of which it may list already.
// Either way the repository needs a commit for the notes pull request to
// start from.
func projectBootstrapPrompt(ctx context.Context, src projectSource, repo, dir string, targets, targetDirs []string) (string, error) {
	// First whether the repository can be seen at all: a token that can't
	// gets 404 for project.yaml too, which would read as "none yet".
	if _, _, err := src.Head(ctx, repo); err != nil {
		var api *forge.APIError
		if errors.As(err, &api) && api.Status == http.StatusNotFound {
			return "", fmt.Errorf("--bootstrap: %s isn't there, or the GitHub token this run uses (ONCTL_GITHUB_TOKEN, which goes on the box) can't see it: give that token access to %s (Contents and Pull requests, read and write), since the run opens its notes pull request there", repo, repo)
		}
		return "", fmt.Errorf("--bootstrap: %s needs a commit for the notes pull request to start from (push one, a README will do): %w", repo, err)
	}
	data, err := src.File(ctx, repo, project.ProjectFile)
	var existing *project.Project
	switch {
	case err == nil:
		if existing, err = project.Parse(data); err != nil {
			return "", fmt.Errorf("--project %s: %w", repo, err)
		}
		for _, target := range targets {
			if existing.RepoFor(target) != nil {
				return "", fmt.Errorf("--bootstrap: %s's %s lists %s already: work on it with --project", repo, project.ProjectFile, target)
			}
		}
	case !errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("--project %s: %w", repo, err)
	}
	ts := make([]project.Target, len(targets))
	for i, target := range targets {
		_, base, err := src.Head(ctx, target)
		if err != nil {
			return "", fmt.Errorf("--project: the commit %s starts from: %w", target, err)
		}
		ts[i] = project.Target{Repo: target, Dir: targetDirs[i], Base: base}
	}
	if existing != nil {
		return project.AddReposPrompt(repo, dir, ts), nil
	}
	return project.BootstrapPrompt(repo, dir, ts), nil
}

func init() {
	claudeCmd.Flags().BoolVar(&claudeBootstrap, "bootstrap", false, "with --project and --repo: write the project repository's files for --repo's repositories (project.yaml entries with their modules, AGENTS.md files) from the code, in a pull request of its own: its first ones, or, when it has a project.yaml, repositories added to it; --task adds guidance")
	claudeCmd.Flags().StringVar(&claudeProject, "project", "", "work on a project: its project repository (owner/name-project: project.yaml and notes for agents) and the repositories project.yaml lists, or only --repo's, side by side on the project's own box; with --task or --issue unattended")
	claudeCmd.Flags().StringVar(&claudeProject, "overlay", "", "")
	_ = claudeCmd.Flags().MarkDeprecated("overlay", "use --project")
}
