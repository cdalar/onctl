package cmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/cdalar/onctl/pkg/backlog"
	boxrun "github.com/cdalar/onctl/pkg/run"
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
