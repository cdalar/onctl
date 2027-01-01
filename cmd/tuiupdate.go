package cmd

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/cdalar/onctl/internal/update"
	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"
)

// The tui says when a newer onctl is out, and installs it. The check is
// the command line's daily one (startUpdateNotice), its answer on the
// header's Rev line instead of stderr; `:update` runs `onctl update` as
// the command line does, in the foreground, so its progress bar and what
// it installed show as usual. The tui is the old binary until it is
// started again, and says so.

type (
	// tuiUpdateCheckMsg is the start's check: latest is a release newer
	// than this build, "" when there is none (or the check couldn't tell).
	tuiUpdateCheckMsg struct{ latest string }
	// tuiUpdatedMsg is `onctl update` done. changed says the binary on
	// disk is another one now; installed is that one's release, when it
	// could be read. stderr is the child's, for why it failed.
	tuiUpdatedMsg struct {
		err       error
		stderr    string
		changed   bool
		installed string
	}
)

// checkUpdate is the start's check for a newer release: the command
// line's, from the same state file, so GitHub is asked once a day between
// them. Nothing in a web page: it can't install anything.
func (m tuiModel) checkUpdate() tea.Cmd {
	current, stateFile, ok := updateCheckWanted()
	if !ok || childInProcess != nil {
		return nil
	}
	return func() tea.Msg {
		latest, _ := update.Check(context.Background(), &http.Client{Timeout: 3 * time.Second}, stateFile, current, time.Now())
		return tuiUpdateCheckMsg{latest: latest}
	}
}

// gotUpdateCheck keeps a newer release for the header and says so once,
// unless the start already has something to say (a provider switch).
func (m tuiModel) gotUpdateCheck(msg tuiUpdateCheckMsg) (tea.Model, tea.Cmd) {
	if msg.latest == "" {
		return m, nil
	}
	m.newRelease = msg.latest
	if m.flash != "" {
		return m, nil
	}
	return m, m.say("onctl %s is out (this is %s): :update installs it", msg.latest, Version)
}

// updateNotice is what follows the header's Rev line: the release that
// is out, or the one :update installed, which runs once onctl is started
// again; "" when this build is the latest known.
func (m tuiModel) updateNotice() string {
	switch {
	case m.updatedTo != "":
		return "  " + k9s.logo.Render("→ "+m.updatedTo+" installed (restart onctl)")
	case m.newRelease != "":
		return "  " + k9s.logo.Render("→ "+m.newRelease+" (:update)")
	}
	return ""
}

// askUpdate is :update: a question first, since it leaves the screen,
// downloads a release and replaces the binary -- and tells what will
// follow, that the tui stays on the old one. A build without a release
// version has nothing to be compared with, as `onctl update` would say.
func (m tuiModel) askUpdate() (tea.Model, tea.Cmd) {
	if childInProcess != nil {
		return m, m.fail("a web page can't update onctl; install it with: curl -fsSL https://onctl.sh/get.sh | bash")
	}
	current, ok := update.ReleaseVersion(Version)
	if !ok {
		return m, m.fail("this build (%s) has no release version to compare releases with; install a release with: curl -fsSL https://onctl.sh/get.sh | bash", Version)
	}
	if m.updatedTo != "" {
		return m, m.fail("onctl %s is installed already: quit and start onctl again to run it", m.updatedTo)
	}
	what := fmt.Sprintf("Looks up the latest release and replaces this onctl (%s) with it when it is newer, as `onctl update` does.", current)
	if m.newRelease != "" {
		what = fmt.Sprintf("Replaces this onctl (%s) with %s, the latest release, as `onctl update` does.", current, m.newRelease)
	}
	m.ask("Update onctl?", []string{what, "This tui keeps running " + current + " until you quit and start onctl again."},
		func(m tuiModel) (tea.Model, tea.Cmd) { return m.runUpdate() })
	return m, nil
}

// runUpdate runs `onctl update` in the foreground, as runChild does for
// `onctl init`: the screen is left meanwhile, so its progress bar and the
// `onctl version` it ends with show. Whether it installed anything is
// read off the binary afterwards -- a new file under the same name --
// since its stdout is the terminal's.
func (m tuiModel) runUpdate() (tea.Model, tea.Cmd) {
	exe, err := os.Executable()
	if err != nil {
		return m, m.fail("finding onctl: %v", err)
	}
	before, _ := os.Stat(exe)
	c := exec.Command(exe, "update")
	var stderr bytes.Buffer
	c.Stderr = io.MultiWriter(os.Stderr, &stderr)
	c.Env = childEnv(os.Environ(), term.IsTerminal(int(os.Stderr.Fd())))
	return m, tea.ExecProcess(c, func(err error) tea.Msg {
		msg := tuiUpdatedMsg{err: err, stderr: stderr.String()}
		if err != nil {
			return msg
		}
		if after, statErr := os.Stat(exe); statErr == nil && (before == nil || !os.SameFile(before, after)) {
			msg.changed = true
			msg.installed = installedVersion(exe)
		}
		return msg
	})
}

// installedVersion is the release version of the onctl at exe, read off
// its `onctl version`; "" when it can't be.
func installedVersion(exe string) string {
	out, err := exec.Command(exe, "version").Output()
	if err != nil {
		return ""
	}
	first, _, _ := strings.Cut(string(out), "\n")
	release, _ := update.ReleaseVersion(strings.TrimSpace(strings.TrimPrefix(first, "Version:")))
	return release
}

// updated is `onctl update` done: why it failed, in a popup; that this
// one is up to date; or that another is installed, and how to get to
// it, in a popup and on the header's Rev line from then on.
func (m tuiModel) updated(msg tuiUpdatedMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		reason := strings.TrimPrefix(lastLine(msg.stderr), "Error: ")
		if reason == "" {
			reason = msg.err.Error()
		}
		return m, m.fail("onctl update: %s", reason)
	}
	m.newRelease = ""
	if !msg.changed {
		return m, m.say("onctl %s is up to date", Version)
	}
	m.updatedTo = msg.installed
	what := "onctl " + m.updatedTo
	if m.updatedTo == "" {
		m.updatedTo = "a new release"
		what = "A new onctl release"
	}
	m.dialog = &tuiDialog{title: "onctl updated", alert: true, body: wrapLines(
		fmt.Sprintf("%s is installed. This tui still runs %s: quit (:q) and start onctl again to use it.", what, Version), m.alertWidth())}
	return m, nil
}
