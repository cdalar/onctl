package cmd

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
installer (onctl.sh/get.sh) does. After an update it prints the new
binary's 'onctl version', which lists the latest commits in that build. Prereleases, the edge build included,
are never installed: an edge build stays as it is until the release it
leads up to is published.

With --edge, it installs the edge build instead: unsigned, built from the
tip of main on every push, as get-edge.sh installs it. It does so whenever
that build's commit is not this binary's, whatever the version numbers say.
With ONCTL_UPDATE_IMAGE set, it comes from the image's :edge tag.

A mirror may keep serving a cached :edge. Every edge build is also pushed
as :edge-<commit>, which never changes, so --edge=<commit> installs that
build from the mirror (with ONCTL_UPDATE_IMAGE set):

  onctl update --edge=a09b30c

Once a day onctl also checks for a newer release and says so on stderr;
the tui says so in its header, and its :update command runs this. Set
ONCTL_NO_UPDATE_NOTIFIER=1 to turn the check off.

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
		client := &http.Client{Timeout: 5 * time.Minute}
		if updateEdge != "" {
			return runUpdateEdge(cmd.Context(), cmd.OutOrStdout(), client, Version, exe, updateEdge)
		}
		return runUpdate(cmd.Context(), cmd.OutOrStdout(), client, Version, exe)
	},
}

// updateEdge is --edge: "latest" when given bare, else a commit.
var updateEdge string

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
	printInstalledVersion(ctx, out, exe)
	return nil
}

// runUpdateEdge replaces the binary at exe with the edge build of want, a
// commit or "latest", unless version (a build's Version) already is it.
func runUpdateEdge(ctx context.Context, out io.Writer, client *http.Client, version, exe, want string) error {
	if want != "latest" {
		return runUpdateEdgeCommit(ctx, out, client, version, exe, want)
	}
	edge, err := update.EdgeCommit(ctx, client)
	if err != nil {
		return fmt.Errorf("could not look up the edge build: %w", err)
	}
	// An image pushed before it carried its commit can't be compared with
	// this build, so it is installed: --edge asks for it.
	short := "an unknown commit"
	if edge != "" {
		short = edge[:7]
		if commit, ok := update.Commit(version); ok && strings.HasPrefix(edge, commit) {
			_, _ = fmt.Fprintf(out, "onctl %s is the latest edge build (main @ %s)\n", version, short)
			return nil
		}
	}
	_, _ = fmt.Fprintf(out, "Updating onctl %s to the edge build of main @ %s\n", version, short)
	if err := update.Install(ctx, client, update.EdgeTag, exe); err != nil {
		return fmt.Errorf("could not update %s: %w", exe, err)
	}
	_, _ = fmt.Fprintf(out, "Updated %s to the edge build of main @ %s\n", exe, short)
	printInstalledVersion(ctx, out, exe)
	return nil
}

// runUpdateEdgeCommit installs the edge build of commit from the image's
// :edge-<commit> tag. GitHub keeps only the latest edge build, so a commit
// can come from the image only.
func runUpdateEdgeCommit(ctx context.Context, out io.Writer, client *http.Client, version, exe, commit string) error {
	tag, err := update.EdgeCommitTag(commit)
	if err != nil {
		return err
	}
	if os.Getenv(update.ImageEnv) == "" {
		return fmt.Errorf("--edge=<commit> installs from an image; set %s (GitHub keeps only the latest edge build: use --edge alone)", update.ImageEnv)
	}
	short := commit[:7]
	if current, ok := update.Commit(version); ok && current == short {
		_, _ = fmt.Fprintf(out, "onctl %s is already the edge build of main @ %s\n", version, short)
		return nil
	}
	_, _ = fmt.Fprintf(out, "Updating onctl %s to the edge build of main @ %s\n", version, short)
	if err := update.Install(ctx, client, tag, exe); err != nil {
		return fmt.Errorf("could not update %s: %w", exe, err)
	}
	_, _ = fmt.Fprintf(out, "Updated %s to the edge build of main @ %s\n", exe, short)
	printInstalledVersion(ctx, out, exe)
	return nil
}

// printInstalledVersion prints `onctl version` of the binary just installed
// at exe, so an update ends with what it brought: the new version and its
// latest commits. This process is still the old binary, so it runs the new
// one. The update is done either way; a binary that won't run is only noted.
func printInstalledVersion(ctx context.Context, out io.Writer, exe string) {
	version, err := exec.CommandContext(ctx, exe, "version").Output()
	if err != nil {
		_, _ = fmt.Fprintf(out, "Could not run '%s version' to show what is new: %v\n", exe, err)
		return
	}
	_, _ = fmt.Fprintf(out, "\n%s", version)
}

// updateCheckWanted says whether this onctl checks for a newer release at
// all -- a release build, not in CI, not told off with
// ONCTL_NO_UPDATE_NOTIFIER -- and, when it does, its release version and
// the file the daily check keeps its answer in, which the command line's
// notice and the tui's share.
func updateCheckWanted() (current, stateFile string, ok bool) {
	current, ok = update.ReleaseVersion(Version)
	if !ok || os.Getenv("ONCTL_NO_UPDATE_NOTIFIER") != "" || os.Getenv("CI") != "" {
		return "", "", false
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", "", false
	}
	return current, filepath.Join(cache, "onctl", "update.json"), true
}

// startUpdateNotice checks for a newer release while the command runs,
// for a person at a terminal on a release build. The returned func prints
// the notice, if any, once the command is done.
func startUpdateNotice(args []string) func(io.Writer) {
	none := func(io.Writer) {}
	current, stateFile, ok := updateCheckWanted()
	if !ok || !term.IsTerminal(int(os.Stderr.Fd())) {
		return none
	}
	if c, _, err := rootCmd.Find(args); err == nil {
		switch c.Name() {
		case "update", "version", "host-agent", "completion", "__complete", "__completeNoDesc":
			return none
		}
	}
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
	updateCmd.Flags().StringVar(&updateEdge, "edge", "", "install the edge build of the latest commit on main, not the latest release; --edge=<commit> for that commit's build (from ONCTL_UPDATE_IMAGE)")
	updateCmd.Flags().Lookup("edge").NoOptDefVal = "latest"
	rootCmd.AddCommand(updateCmd)
}
