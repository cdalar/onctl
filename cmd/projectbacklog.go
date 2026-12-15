package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cdalar/onctl/pkg/backlog"
	"github.com/cdalar/onctl/pkg/forge"
	"github.com/cdalar/onctl/pkg/project"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/spf13/cobra"
)

// A project's backlog is its project repository's issues, with the rest
// of its state -- who dispatches it, its limits, the index of its issues
// -- in ~/.onctl/projects/<owner>/<repository>/, apart from every other
// project's: #12 is one project's 12, two projects are dispatched at
// once, by a dispatcher each, and limits are per project. That
// directory is made when the project is first made active here (onctl
// project use, enter on :projects); the tui dispatches every project
// that has one, unless x on :projects stopped it. See
// docs/plans/projects.md, "Backlogs apart".

// backlogProjectFlag is onctl backlog --project, as given; backlogProject
// is the project the backlog commands work on, resolved before they run:
// that, else the active project, "" for this machine's own backlog.
var (
	backlogProjectFlag string
	backlogProject     string
)

// resolveBacklogProject sets backlogProject.
func resolveBacklogProject(ctx context.Context) error {
	if backlogProjectFlag == "" {
		backlogProject = loadActiveProject()
		return nil
	}
	repo, err := lookupProject(ctx, backlogProjectFlag)
	if err != nil {
		return err
	}
	backlogProject = repo
	return nil
}

// projectsDir is ~/.onctl/projects. A variable for tests.
var projectsDir = func() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, boxrun.CLI.Dir, "projects"), nil
}

// projectStateDir is project repository repo's directory here.
func projectStateDir(repo string) (string, error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" || strings.ContainsAny(name, `/\`) || owner == ".." || name == ".." {
		return "", errors.New(repo + " isn't a project repository (owner/name)")
	}
	dir, err := projectsDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, strings.ToLower(owner), strings.ToLower(name)), nil
}

// backlogLocalFor is project's backlog, "" this machine's own (the one
// before projects: backlog.json, or what backlog repos/ledger set).
var backlogLocalFor = func(project string) *backlog.Local {
	if project == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = "."
		}
		return &backlog.Local{Path: filepath.Join(home, boxrun.CLI.Dir, "backlog.json"), Command: "onctl"}
	}
	if boxrun.IsAzureDevOps(project) {
		// Its tasks would be work items: not built yet. Every use says so.
		return &backlog.Local{Path: filepath.Join(os.TempDir(), "onctl-no-backlog.json"), Command: "onctl", Project: project,
			Tasks: func(context.Context) (forge.Tasks, error) {
				return nil, errors.New("an Azure DevOps project has no backlog yet: its tasks would be work items, which onctl doesn't keep tasks in yet")
			}}
	}
	dir, err := projectStateDir(project)
	if err != nil {
		dir = filepath.Join(".", "invalid-project") // refused by its ledger's project.yaml read, not here
	}
	return &backlog.Local{Path: filepath.Join(dir, "backlog.json"), Command: "onctl backlog --project " + project, Project: project}
}

// madeActiveHere is the project repositories made active on this machine
// at some point: the ones with a directory under ~/.onctl/projects.
func madeActiveHere() []string {
	dir, err := projectsDir()
	if err != nil {
		return nil
	}
	owners, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var repos []string
	for _, o := range owners {
		if !o.IsDir() {
			continue
		}
		names, err := os.ReadDir(filepath.Join(dir, o.Name()))
		if err != nil {
			continue
		}
		for _, n := range names {
			if n.IsDir() {
				repos = append(repos, o.Name()+"/"+n.Name())
			}
		}
	}
	return repos
}

// markMadeActive records that repo was made active here, so it's
// dispatched from now on.
func markMadeActive(repo string) error {
	dir, err := projectStateDir(repo)
	if err != nil {
		return err
	}
	return os.MkdirAll(dir, 0o700)
}

// madeActive reports whether repo was made active here.
func madeActive(repo string) bool {
	dir, err := projectStateDir(repo)
	if err != nil {
		return false
	}
	_, err = os.Stat(dir)
	return err == nil
}

// dispatchStoppedFile, in a project's directory, is x on :projects: the
// tui doesn't dispatch the project until x again.
const dispatchStoppedFile = "dispatch-stopped"

// dispatchStopped reports whether x stopped repo's dispatch here.
func dispatchStopped(repo string) bool {
	dir, err := projectStateDir(repo)
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(dir, dispatchStoppedFile))
	return err == nil
}

// setDispatchStopped stops (or, false, resumes) repo's dispatch here.
func setDispatchStopped(repo string, stopped bool) error {
	dir, err := projectStateDir(repo)
	if err != nil {
		return err
	}
	p := filepath.Join(dir, dispatchStoppedFile)
	if !stopped {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(p, nil, 0o600)
}

// projectMigrateYes is project migrate --yes: rename without asking.
var projectMigrateYes bool

// renameProjectRepo renames repo to name on GitHub. A variable for tests.
var renameProjectRepo = func(ctx context.Context, repo, name string) error {
	token, err := projectToken(ctx)
	if err != nil {
		return err
	}
	return forge.NewGitHub("github.com", token).RenameRepo(ctx, repo, name)
}

var projectMigrateCmd = &cobra.Command{
	Use:   "migrate",
	Short: "Make the ledger this machine's backlog was set to a project of its own",
	Long: `Before projects, this machine's backlog could be kept in a project
repository's issues: onctl backlog ledger owner/name. migrate moves that
to a project's own backlog: the repository is renamed to <name>-project
on GitHub, <name> from its project.yaml (GitHub redirects the old name),
it becomes the active project here, and this machine's own backlog is a
file again. The tasks stay where they are, as the repository's issues;
they are numbered afresh as the project's backlog lists them, and keep
the limits set here.

Asks before renaming (--yes doesn't). Refused while a process runs the
backlog's passes, or a task has a run on a box: move it once they end.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := context.WithTimeout(cmd.Context(), 2*time.Minute)
		defer cancel()
		return migrateLedger(ctx, os.Stdout, func() bool { return projectMigrateYes || yesNo() })
	},
}

// migrateLedger is onctl project migrate; ok asks before renaming.
func migrateLedger(ctx context.Context, out io.Writer, ok func() bool) error {
	l := backlogLocalFor("")
	ledger, err := l.Ledger()
	if err != nil {
		return err
	}
	if ledger == "" {
		_, _ = fmt.Fprintln(out, "This machine's backlog isn't kept in a project repository (onctl backlog ledger): there is nothing to move.")
		return nil
	}
	if q, err := backlog.Load(l.Path); err == nil && q.Loop != "" && time.Since(q.LoopSeen) < backlog.LoopStale {
		return fmt.Errorf("%s runs this backlog's passes: stop it (onctl backlog dispatch, or the tui) and run migrate again", q.Loop)
	}
	q, err := l.Load(ctx)
	if err != nil {
		return err
	}
	for _, it := range q.Items {
		if it.State != backlog.Done && it.State != backlog.Cancelled && it.Current() != nil {
			return fmt.Errorf("#%d has a run on a box: move the backlog once its runs end", it.ID)
		}
	}
	src, err := projectFiles(ctx)
	if err != nil {
		return err
	}
	p, err := readProject(ctx, src, ledger)
	if err != nil {
		return err
	}
	owner, name, _ := strings.Cut(ledger, "/")
	target := ledger
	if want := strings.ToLower(p.Name) + projectSuffix; !strings.EqualFold(name, want) {
		target = owner + "/" + want
		_, _ = fmt.Fprintf(out, "This renames %s to %s on GitHub, so it is found as the project %s (GitHub redirects the old name).\n", ledger, target, p.Name)
		if !ok() {
			return errors.New("not moved: nothing changed")
		}
		if err := renameProjectRepo(ctx, ledger, want); err != nil {
			return fmt.Errorf("renaming %s: %w", ledger, err)
		}
		_, _ = fmt.Fprintf(out, "Renamed %s to %s.\n", ledger, target)
	}
	f := &foundProject{Repo: target, Name: p.Name}
	for _, r := range p.Repos {
		f.Repos = append(f.Repos, project.GitHubRepo(r.URL))
	}
	if _, err := useProject(f); err != nil {
		return err
	}
	pl := backlogLocalFor(target)
	if err := backlog.Update(pl.Path, func(nq *backlog.Backlog) error {
		nq.Limits = q.Limits
		return nil
	}); err != nil {
		return fmt.Errorf("keeping the limits: %w", err)
	}
	if err := l.SetLedger(""); err != nil {
		return err
	}
	if c, err := projectCachePath(); err == nil {
		_ = os.Remove(c) // listed again, with the new name
	}
	_, _ = fmt.Fprintf(out, "%s is the active project, and its backlog is %s's issues: onctl backlog lists it. This machine's own backlog is backlog.json again.\n", p.Name, target)
	return nil
}
