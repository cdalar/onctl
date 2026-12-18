package cmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/cdalar/onctl/pkg/backlog"
	"github.com/cdalar/onctl/pkg/forge"
	"github.com/cdalar/onctl/pkg/project"
	boxrun "github.com/cdalar/onctl/pkg/run"
)

// A project's backlog is in ~/.onctl/projects/<owner>/<repository>/ (for
// one on Azure DevOps, .../<host>/<collection>/<project>/<repository>/),
// apart from every other project's: #12 is one project's 12. Its tasks
// are kept there, in backlog.json, and nothing of them goes to the forge.
// See docs/plans/projects.md, "Backlogs apart", and
// docs/plans/local-board.md.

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
// machine's own (~/.onctl/backlog.json).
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
	return &backlog.Local{Path: filepath.Join(dir, "backlog.json"), Command: "onctl backlog --project " + repo, Project: repo,
		ReadProject: func(ctx context.Context) (*project.Project, error) {
			src, err := projectSourceFor(ctx, repo, "")
			if err != nil {
				return nil, err
			}
			return readProject(ctx, src, repo)
		}}
}
