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

// A project's backlog is in ~/.onctl/projects/<owner>/<repository>/ (for
// one on Azure DevOps, .../<host>/<collection>/<project>/<repository>/),
// apart from every other project's: #12 is one project's 12. Its tasks
// are kept there, in backlog.json, and nothing of them goes to the forge
// -- or, for a project on GitHub that says so (onctl backlog kept), in
// its project repository's issues, with only their index here. See
// docs/plans/projects.md, "Backlogs apart", and docs/plans/local-board.md.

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
	parts := strings.Split(repo, "/")
	if boxrun.IsAzureDevOps(repo) {
		collection, name, err := forge.AzureRepoURL(repo)
		if err != nil {
			return "", err
		}
		parts = append(strings.Split(strings.TrimPrefix(collection, "https://"), "/"), strings.Split(name, "/")...)
	} else if len(parts) != 2 {
		return "", errors.New(repo + " isn't a project repository (owner/name)")
	}
	for _, p := range parts {
		if p == "" || p == "." || p == ".." || strings.ContainsAny(p, `\:`) {
			return "", errors.New(repo + " isn't a project repository (owner/name, or an Azure DevOps repository's URL)")
		}
	}
	dir, err := projectsDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(append([]string{dir}, strings.Split(strings.ToLower(strings.Join(parts, "/")), "/")...)...), nil
}

// backlogLocalFor is the backlog of the project in repo, "" this
// machine's own (the one before projects: backlog.json, or what backlog
// repos/ledger set).
var backlogLocalFor = func(repo string) *backlog.Local {
	if repo == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = "."
		}
		return &backlog.Local{Path: filepath.Join(home, boxrun.CLI.Dir, "backlog.json"), Command: "onctl"}
	}
	dir, err := projectStateDir(repo)
	if err != nil {
		// Refused when a task is added (its project.yaml read), not here;
		// until then, nothing lands in the working directory.
		dir = filepath.Join(os.TempDir(), "onctl-invalid-project")
	}
	l := &backlog.Local{Path: filepath.Join(dir, "backlog.json"), Command: "onctl backlog --project " + repo, Project: repo,
		ReadProject: func(ctx context.Context) (*project.Project, error) {
			src, err := projectSourceFor(ctx, repo, "")
			if err != nil {
				return nil, err
			}
			return readProject(ctx, src, repo)
		}}
	if boxrun.IsAzureDevOps(repo) {
		l.Tasks = func(context.Context) (forge.Tasks, error) {
			return nil, errors.New("an Azure DevOps project keeps its tasks in a file here, not in work items: onctl backlog kept file")
		}
	}
	return l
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
		return fmt.Errorf("%s runs this backlog's passes: stop it and run migrate again", q.Loop)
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
	if err := useProject(f); err != nil {
		return err
	}
	pl := backlogLocalFor(target)
	if err := backlog.Update(pl.Path, func(nq *backlog.Backlog) error {
		nq.Limits = q.Limits
		return nil
	}); err != nil {
		return fmt.Errorf("keeping the limits: %w", err)
	}
	if err := pl.SetKeptIn(backlog.InIssues); err != nil { // where they are: onctl backlog kept file moves them
		return err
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

var backlogKeptCmd = &cobra.Command{
	Use:   "kept [file|issues]",
	Short: "Say where a project's tasks are kept: a file here, or its GitHub issues",
	Long: `A project's tasks are kept in a file on this machine,
~/.onctl/projects/<owner>/<repository>/backlog.json: the Board reads and
writes nothing of them on GitHub or Azure DevOps, so it works with no
access to them beyond the pull requests', and air-gapped. A project on
GitHub can keep them in its project repository's issues instead, labelled
onctl, for others to read and file; one whose tasks this machine listed
from its issues before keeps them there until told.

  onctl backlog kept           # where the active project's are
  onctl backlog kept file      # copy the open ones out of its issues, keep them here
  onctl backlog kept issues    # keep them in its issues (GitHub only)

file copies each open task in under its number, with its runs, and only
reads the issues: they stay open on GitHub, for you to close or keep.
issues is refused while the file holds open tasks, as they would no
longer be listed.`,
	Args:      cobra.MaximumNArgs(1),
	ValidArgs: []string{backlog.InFile, backlog.InIssues},
	RunE: func(cmd *cobra.Command, args []string) error {
		if backlogProject == "" {
			return errors.New("this machine's own backlog: onctl backlog repos and onctl backlog ledger say where it is; kept is a project's (--project, or onctl project use)")
		}
		ctx, cancel := backlogCtx(cmd.Context())
		defer cancel()
		l := backlogLocalFor(backlogProject)
		if len(args) == 1 {
			if err := setKept(ctx, l, args[0]); err != nil {
				return err
			}
		}
		where, err := l.KeptIn()
		if err != nil {
			return err
		}
		if where == backlog.InIssues {
			fmt.Printf("The project's tasks are kept in %s's issues.\n", backlogProject)
		} else {
			fmt.Printf("The project's tasks are kept in %s, on this machine: nothing of them is on the forge.\n", l.Path)
		}
		return nil
	},
}

// setKept keeps l's tasks where from now on: moved into the file, or
// back in the issues while the file holds none.
func setKept(ctx context.Context, l *backlog.Local, where string) error {
	switch where {
	case backlog.InFile:
		moved, err := l.MoveToFile(ctx)
		if err != nil {
			return err
		}
		if len(moved) > 0 {
			fmt.Printf("Copied %d open task(s) here. Their issues stay open on GitHub, unchanged: close them there if you want.\n", len(moved))
		}
		return l.SetKeptIn(backlog.InFile)
	case backlog.InIssues:
		if boxrun.IsAzureDevOps(l.Project) {
			return errors.New("an Azure DevOps project keeps its tasks in a file here: onctl keeps none in work items")
		}
		q, err := backlog.Load(l.Path)
		if err != nil {
			return err
		}
		if where, _ := l.KeptIn(); where == backlog.InFile {
			for _, it := range q.Items {
				if it.State != backlog.Done && it.State != backlog.Cancelled {
					return fmt.Errorf("#%d is an open task in %s: in the issues it would no longer be listed; finish or cancel the file's tasks first", it.ID, l.Path)
				}
			}
		}
		return l.SetKeptIn(backlog.InIssues)
	}
	return fmt.Errorf("%q: kept file, or kept issues", where)
}
