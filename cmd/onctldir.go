package cmd

import (
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

// staleOnctlFiles are files in ~/.onctl that an older onctl wrote and
// none reads any more:
//   - backlog.json.repos, .ledger, .kept and .index: where the backlog
//     was, when it could be GitHub issues (gone in #1651);
//   - backlog/logs: the logs of runs the backlog once started itself;
//   - tui-repo: the tui's active repository, before projects;
//   - claude/projects, claude/sessions: folders nothing writes to.
//
// A folder is removed only when empty, but backlog/logs, which holds
// nothing else.
var staleOnctlFiles = []string{
	"backlog.json.repos", "backlog.json.ledger", "backlog.json.kept", "backlog.json.index",
	"backlog/logs", "backlog",
	"tui-repo",
	"claude/projects", "claude/sessions",
}

// onctlHome is ~/.onctl; a variable for tests.
var onctlHome = func() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, boxrun.CLI.Dir), nil
}

// cleanOnctlDir removes what an older onctl left in ~/.onctl that none
// reads any more (staleOnctlFiles, and each project's backlog markers).
// It runs on every start: once clean, it is a few stats. Nothing it fails
// at stops the command.
func cleanOnctlDir(out io.Writer) {
	dir, err := onctlHome()
	if err != nil {
		return
	}
	for _, name := range staleOnctlFiles {
		removeStale(filepath.Join(dir, name), name == "backlog/logs")
	}
	// Each project's backlog.json.index and .kept, at any depth: an
	// Azure DevOps project's is deeper than a GitHub one's.
	_ = filepath.WalkDir(filepath.Join(dir, "projects"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && (d.Name() == "backlog.json.index" || d.Name() == "backlog.json.kept") {
			removeStale(path, false)
		}
		return nil
	})
}

// removeStale deletes path: a folder only when empty, unless all says its
// contents go too.
func removeStale(path string, all bool) {
	if _, err := os.Lstat(path); err != nil {
		return
	}
	var err error
	if all {
		err = os.RemoveAll(path)
	} else {
		err = os.Remove(path)
	}
	if err == nil {
		log.Printf("[DEBUG] removed %s: an older onctl's, read by none now", path)
	}
}
