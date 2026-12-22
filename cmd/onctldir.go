package cmd

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/cdalar/onctl/internal/tools"
	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/cloud"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"gopkg.in/yaml.v3"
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
// reads any more (staleOnctlFiles, and each project's backlog markers),
// and moves imported.yaml's hosts to ~/.ssh/onctl_config, where onctl
// import has kept them since #1081, before removing it. It runs on every
// start: once clean, it is a few stats. Nothing it fails at stops the
// command; out hears of a host it moved.
func cleanOnctlDir(out io.Writer) {
	dir, err := onctlHome()
	if err != nil {
		return
	}
	if err := moveImportedHosts(dir, out); err != nil {
		log.Printf("[DEBUG] moving %s's hosts: %v", filepath.Join(dir, "imported.yaml"), err)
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

// moveImportedHosts imports each host of dir's imported.yaml, the
// inventory onctl import kept before #1081, unless ~/.ssh/onctl_config
// has one of its name already, and then removes the file. Until every
// host is moved the file stays, to be tried again next time.
func moveImportedHosts(dir string, out io.Writer) error {
	path := filepath.Join(dir, "imported.yaml")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var old struct {
		Hosts []struct {
			Name       string    `yaml:"name"`
			IP         string    `yaml:"ip"`
			Username   string    `yaml:"username"`
			SSHPort    int       `yaml:"sshPort"`
			PrivateKey string    `yaml:"privateKey"`
			ImportedAt time.Time `yaml:"importedAt"`
		} `yaml:"hosts"`
	}
	if err := yaml.Unmarshal(data, &old); err != nil {
		return err
	}
	inventory, err := tools.OnctlSSHConfigPath()
	if err != nil {
		return err
	}
	inv, err := cloud.ProviderStatic{InventoryPath: inventory}.LoadInventory()
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, h := range inv.Hosts {
		have[h.Name] = true
	}
	for _, h := range old.Hosts {
		if h.Name == "" || have[h.Name] {
			continue
		}
		if _, err := box.Import(cloud.StaticHost{Name: h.Name, IP: h.IP, Username: h.Username, SSHPort: h.SSHPort,
			PrivateKey: h.PrivateKey, ImportedAt: h.ImportedAt}); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "onctl: moved the imported host %s (%s) to %s, where onctl import keeps hosts now.\n", h.Name, h.IP, inventory)
	}
	return os.Remove(path)
}
