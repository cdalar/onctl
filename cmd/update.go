package cmd

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/cdalar/onctl/internal/update"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var updateCmd = &cobra.Command{
	Use:   "update",
	Short: "Update onctl to the latest release",
	Long: `Replaces this onctl binary with the latest release from
github.com/cdalar/onctl/releases, when that is newer.

The download is verified against the release's checksums.txt, as the
installer (onctl.sh/get.sh) does. Prereleases, the edge build included,
are never installed: an edge build stays as it is until the release it
leads up to is published.

Once a day onctl also checks for a newer release and says so on stderr.
Set ONCTL_NO_UPDATE_NOTIFIER=1 to turn that off.

Without access to GitHub, set ONCTL_UPDATE_IMAGE to the image that carries
the releases, cdalar/onctl on Docker Hub, as your own registry mirrors it:

  export ONCTL_UPDATE_IMAGE=artifactory.example.com/docker-hub/cdalar/onctl

It needs neither docker nor podman, but uses the credentials their login
command stored.

Set GITHUB_TOKEN if GitHub's anonymous API rate limit gets in the way.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		exe, err := os.Executable()
		if err != nil {
			return fmt.Errorf("could not locate the running onctl: %w", err)
		}
		if exe, err = filepath.EvalSymlinks(exe); err != nil {
			return fmt.Errorf("could not locate the running onctl: %w", err)
		}
		return runUpdate(cmd.Context(), cmd.OutOrStdout(), &http.Client{Timeout: 5 * time.Minute}, Version, exe)
	},
}

// runUpdate replaces the binary at exe with the latest release when that
// is newer than version (a build's Version).
func runUpdate(ctx context.Context, out io.Writer, client *http.Client, version, exe string) error {
	current, ok := update.ReleaseVersion(version)
	if !ok {
		return fmt.Errorf("this build's version (%q) is not a release version, so there is nothing to compare releases with; install a release with: curl -fsSL https://onctl.sh/get.sh | bash", version)
	}
	latest, err := update.Latest(ctx, client)
	if err != nil {
		return fmt.Errorf("could not look up the latest release: %w", err)
	}
	if !update.Newer(latest, current) {
		_, _ = fmt.Fprintf(out, "onctl %s is up to date (latest release: %s)\n", current, latest)
		return nil
	}
	_, _ = fmt.Fprintf(out, "Updating onctl %s to %s\n", current, latest)
	if err := update.Install(ctx, client, latest, exe); err != nil {
		return fmt.Errorf("could not update %s: %w", exe, err)
	}
	_, _ = fmt.Fprintf(out, "Updated %s to %s\n", exe, latest)
	return nil
}

// startUpdateNotice checks for a newer release while the command runs,
// for a person at a terminal on a release build. The returned func prints
// the notice, if any, once the command is done.
func startUpdateNotice(args []string) func(io.Writer) {
	none := func(io.Writer) {}
	current, ok := update.ReleaseVersion(Version)
	if !ok || os.Getenv("ONCTL_NO_UPDATE_NOTIFIER") != "" || os.Getenv("CI") != "" ||
		!term.IsTerminal(int(os.Stderr.Fd())) {
		return none
	}
	if c, _, err := rootCmd.Find(args); err == nil {
		switch c.Name() {
		case "update", "version", "host-agent", "completion", "__complete", "__completeNoDesc":
			return none
		}
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return none
	}
	stateFile := filepath.Join(cache, "onctl", "update.json")
	result := make(chan string, 1)
	go func() {
		latest, _ := update.Check(context.Background(), &http.Client{Timeout: 3 * time.Second}, stateFile, current, time.Now())
		result <- latest
	}()
	return func(w io.Writer) {
		if latest := <-result; latest != "" {
			_, _ = fmt.Fprintf(w, "\nA new release of onctl is available: %s → %s\nRun 'onctl update' to install it.\n", current, latest)
		}
	}
}

func init() {
	rootCmd.AddCommand(updateCmd)
}
