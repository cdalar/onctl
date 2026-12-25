package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/cdalar/onctl/pkg/forge"
	"github.com/cdalar/onctl/pkg/harness"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// Harnesses: rules for the Claude on a box (pkg/harness). This is where
// they're kept on this machine, which repository the named ones come
// from, onctl agent --harness, and onctl harness ls.

// envHarnessRepo names the harness repository, ahead of onctl.yaml's
// claude.harnessRepo.
const envHarnessRepo = "ONCTL_HARNESS_REPO"

// claudeHarnessArg is --harness, as given.
var claudeHarnessArg string

// harnessAPI and harnessDownload are where GitHub is for the harness
// repository: "" for the real one. Variables so tests point them at a
// fake.
var harnessAPI, harnessDownload string

// harnessRepo is the repository harness names come from:
// ONCTL_HARNESS_REPO, claude.harnessRepo in onctl.yaml, else "" for the
// default.
func harnessRepo() string {
	if r := strings.TrimSpace(os.Getenv(envHarnessRepo)); r != "" {
		return r
	}
	return strings.TrimSpace(viper.GetString("claude.harnessRepo"))
}

// harnessStore is this machine's harnesses: yours in ~/.onctl/harness,
// the harness repository's fetched into ~/.onctl/harness-cache. note is
// told what a pick falls back to.
func harnessStore(note func(format string, args ...any)) (*harness.Store, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return &harness.Store{
		Dir:   filepath.Join(home, boxrun.CLI.Dir, "harness"),
		Cache: filepath.Join(home, boxrun.CLI.Dir, "harness-cache"),
		Repo:  harnessRepo(),
		// The repository is public: a token only raises GitHub's rate
		// limit, so having none is fine.
		Token: func(ctx context.Context) string {
			token, _ := forge.GitHubToken(ctx, "github.com")
			return token
		},
		API: harnessAPI, Download: harnessDownload,
		Note: note,
	}, nil
}

// useHarness picks the harness a run gets for arg (--harness's, or a
// backlog item's) and has o put it on the box once your own Claude
// configuration is there. What it picks without being asked is said on
// o.Progress. Everything is checked here, before any box is created.
func useHarness(ctx context.Context, arg string, unattended bool, o *boxrun.Options) (*harness.Harness, error) {
	progress, uploads := o.Progress, o.Uploads
	s, err := harnessStore(func(format string, args ...any) {
		if progress != nil {
			_, _ = fmt.Fprintf(progress, format+"\n", args...)
		}
	})
	if err != nil {
		return nil, err
	}
	h, err := s.Pick(ctx, arg, unattended)
	if err != nil || h == nil {
		return nil, err
	}
	o.Configure = func(ctx context.Context, box *boxSSH) error { return h.Apply(ctx, box, progress, uploads) }
	return h, nil
}

var harnessCmd = &cobra.Command{
	Use:     "harness",
	Aliases: []string{"harnesses"},
	Short:   "List the harnesses `onctl agent --harness` can use",
	Long: `A harness is a directory of rules for the Claude on a box (CLAUDE.md,
managed-settings.json, agents/, skills/, commands/). Every directory under
~/.onctl/harness is listed by name, then those of the harness repository
(` + harness.DefaultRepo + `, pr-only among them) that yours don't shadow.
Describe one with a harness.json beside its files:

  {"label": "Docs only", "description": "Edits under docs/, nothing else"}

Without it the description is the first line of the harness's CLAUDE.md.

Another harness repository: ` + envHarnessRepo + `=owner/name, or
claude.harnessRepo in onctl.yaml.`,
	Args: cobra.NoArgs,
	RunE: runHarnessLs,
}

var harnessLsCmd = &cobra.Command{
	Use:     "ls",
	Aliases: []string{"list"},
	Short:   "List the available harnesses",
	Args:    cobra.NoArgs,
	RunE:    runHarnessLs,
}

func runHarnessLs(cmd *cobra.Command, args []string) error {
	asJSON, err := wantJSON(cmd)
	if err != nil {
		return err
	}
	// No provider is set up for this command, so onctl.yaml isn't read
	// yet. It only names another harness repository here: having none is
	// fine, a --config that can't be read is not.
	if err := ReadConfig(); err != nil && flagConfigFile != "" {
		return err
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), time.Minute)
	defer cancel()
	s, err := harnessStore(nil)
	if err != nil {
		return err
	}
	hs, err := s.List(ctx)
	if err != nil {
		if len(hs) == 0 {
			return err
		}
		fmt.Fprintln(os.Stderr, "warning:", err)
	}
	if asJSON {
		return printJSON(hs)
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(w, "NAME\tSOURCE\tFILES\tDESCRIPTION"); err != nil {
		return err
	}
	for _, h := range hs {
		name := h.Name
		if h.Default {
			name += " (default)"
		}
		desc := orDash(h.Description)
		if h.Error != "" {
			desc = "(unusable: " + h.Error + ")"
		}
		if _, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", name, h.Source, orDash(strings.Join(h.Files, ",")), desc); err != nil {
			return err
		}
	}
	return w.Flush()
}

func init() {
	claudeCmd.Flags().StringVar(&claudeHarnessArg, "harness", "", "rules for the agent on the box: a directory (CLAUDE.md, managed-settings.json, agents/ skills/ commands/), or a name[@ref]: yours under ~/.onctl/harness, else that directory of the harness repository ("+harness.DefaultRepo+", or "+envHarnessRepo+"; e.g. pr-only: pull request, never merge); none for no harness (default: ~/.onctl/harness/default, else for --task/--issue pr-only)")
	addOutputFlag(harnessCmd)
	addOutputFlag(harnessLsCmd)
	harnessCmd.AddCommand(harnessLsCmd)
	rootCmd.AddCommand(harnessCmd)
}
