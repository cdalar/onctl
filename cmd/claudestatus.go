package cmd

import (
	"context"
	"fmt"
	"time"

	"github.com/cdalar/onctl/internal/ui"
	"github.com/cdalar/onctl/pkg/controlplane"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/spf13/cobra"
)

var claudeStatusWait bool

// openRunningBox opens the box whose run is read; tests replace it.
var openRunningBox = openBox

var claudeStatusCmd = &cobra.Command{
	Use:   "status <box>",
	Short: "Show what the agent on a box is doing, as onctl agent ls has it",
	Long: `Prints what the agent on the box is doing (working, blocked on a
question for you, done, ...), its repository, branch and pull request --
what onctl agent ls and the Board show for it.

--wait waits while the agent is working, or hasn't been asked anything
yet, then exits 0 if there is a pull request and 1 if there is none, so
a script can wait for a Board task:

  onctl board start 3 && onctl agent status --wait web-fix-login-a1b2`,
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: completeVMName,
	RunE: func(cmd *cobra.Command, args []string) error {
		return sessionStatus(cmd.Context(), args[0], claudeStatusWait)
	},
}

func init() {
	claudeStatusCmd.Flags().BoolVar(&claudeStatusWait, "wait", false, "wait until the agent has stopped working; exit 1 if there is no pull request then")
	claudeCmd.AddCommand(claudeStatusCmd)
}

// claudeStatusPoll is how often status --wait looks again when nothing
// tells it sooner: a Firecracker box says a change at once (statusChanged).
var claudeStatusPoll = 5 * time.Second

// stillWorking reports whether --wait goes on waiting for r: its agent is
// at work, or was asked nothing yet -- a session just started hasn't read
// its first message.
func stillWorking(r boxrun.Run) bool {
	return r.Err == "" && (r.Status == "working" || r.Status == "idle" || r.Status == boxrun.NotStarted)
}

// pollRun is the run on the box named name, nil for none, as pollRuns has
// it. Off the boxes service only that box is asked: another one that
// doesn't answer would hold the answer up for as long as it is waited for.
func pollRun(ctx context.Context, name string) (*boxrun.Run, error) {
	src := runsSource()
	if p, ok := src.(*controlplane.Polled); ok {
		ours := p.Ours
		p.Ours = func(box string) (string, bool) {
			if box != name {
				return "", false
			}
			return ours(box)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	runs, err := src.List(ctx)
	return findRun(runs, name), err
}

// sessionStatus prints the session on box name, as the runs list has it.
// Waiting, it looks again until the agent has stopped working, and a
// session that stopped without a pull request is an error.
func sessionStatus(ctx context.Context, name string, wait bool) error {
	var sp *ui.Spinner
	stop := func() {
		if sp != nil {
			sp.Stop()
			sp = nil
		}
	}
	defer stop()
	for {
		r, err := pollRun(ctx, name)
		if err != nil {
			return fmt.Errorf("listing the agents' boxes: %w", err)
		}
		if r == nil {
			return fmt.Errorf("no session on a box called %s (onctl agent ls lists them)", name)
		}
		if !wait || !stillWorking(*r) {
			stop()
			printSessionStatus(*r)
			switch {
			case !wait || r.PR != "":
				return nil
			case r.Err != "":
				return fmt.Errorf("%s: %s", name, r.Err)
			}
			return fmt.Errorf("%s's agent is %s, with no pull request", name, r.Status)
		}
		msg := fmt.Sprintf(" Waiting for %s's agent (%s)", name, r.Status)
		if sp == nil {
			sp = ui.New()
			sp.Suffix = msg
			sp.Start()
		} else {
			sp.SetSuffix(msg)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-statusChanged:
		case <-time.After(claudeStatusPoll):
		}
	}
}

// printSessionStatus is agent status's report on one session: "-" where
// there's nothing to show.
func printSessionStatus(r boxrun.Run) {
	or := func(s string) string {
		if s == "" {
			return "-"
		}
		return s
	}
	status := or(r.Status)
	if t, err := time.Parse(time.RFC3339, r.Said); err == nil {
		status += " (" + sinceText(t) + ")"
	}
	fmt.Printf("Box:     %s\nRepo:    %s\nStatus:  %s\nBranch:  %s\nPR:      %s\n", r.Box, or(r.Repo), status, or(r.Branch), or(r.PR))
	if r.Err != "" {
		fmt.Printf("Error:   %s\n", r.Err)
	}
}

// sinceText is how long ago t was, in the largest unit that fits.
func sinceText(t time.Time) string {
	d := time.Since(t).Round(time.Second)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}
