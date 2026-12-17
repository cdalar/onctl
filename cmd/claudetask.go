package cmd

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/cdalar/onctl/pkg/backlog"
	boxrun "github.com/cdalar/onctl/pkg/run"

	"github.com/spf13/cobra"
)

// onctl agent --task "..." (or --issue N): an unattended run. A new box
// of the run's own, the repositories cloned onto a new branch, and
// `claude -p` started there detached under a runner script
// (boxrun.TaskRunner), which records how the run went and opens the pull
// request Claude wrote down. Nothing is attached: the command returns
// once the run is going, and says how to follow it.
//
// The run outlives the terminal and ends in a pull request, so the box
// keeps a GitHub token (--github store) and Claude is logged in with the
// saved token: nobody is there for /login.

var (
	claudeTask  string
	claudeIssue int
)

// taskMinWords is how many words --task needs at least: the run acts on
// it with nobody to ask, so a word or two isn't a task.
const taskMinWords = 3

// checkTaskText refuses a --task too short to be a task description.
func checkTaskText(task string) error {
	if task == "" {
		return nil
	}
	if n := len(strings.Fields(task)); n < taskMinWords {
		return fmt.Errorf("--task %q: describe the task for Claude in at least %d words (it runs unattended and ends in a pull request)", task, taskMinWords)
	}
	return nil
}

// issueTask is the task for resolving issue number of repo, plus any
// extra instructions. Claude reads the issue itself, with the token the
// box has.
func issueTask(repo string, number int, extra string) string {
	g := fmt.Sprintf("Resolve GitHub issue #%d of %s. Read it, and its comments, with gh issue view %d --repo %s --comments; implement what it asks for, and put \"Closes #%d\" in the pull request's body.", number, repo, number, repo, number)
	if extra = strings.TrimSpace(extra); extra != "" {
		g += "\n\n" + extra
	}
	return g
}

// reposToUse is the --repo values, or without any this directory's
// repository on GitHub or Azure DevOps.
func reposToUse() ([]string, error) {
	if len(claudeRepos) > 0 {
		return parseRepos(claudeRepos)
	}
	dir, err := projectDir()
	if err != nil {
		return nil, err
	}
	if repo := boxrun.ProjectRepo(dir); repo != "" {
		return []string{repo}, nil
	}
	return nil, fmt.Errorf("--task, --issue and --pr need a repository: pass --repo owner/name, or run it in a git repository whose origin is on GitHub or Azure DevOps (%s isn't)", dir)
}

// unattendedRunKind is the kind of the unattended run this command
// starts: change on --pr's branch, else code.
func unattendedRunKind() string {
	if claudePR != 0 {
		return string(backlog.Change)
	}
	return string(backlog.Code)
}

// runLabels are the labels of a --task, --issue or --pr run's box: the
// repositories and branch, the issue or pull request it's for, and its
// kind -- an unattended run's (unattendedRunKind), "" for an attended
// one. An unattended run's also asks the server to pause the box once
// the run has finished and nobody has used it for a while: nothing else
// would.
func runLabels(kind string, repos []string, branch string, issue, pr int) map[string]string {
	if kind == "" {
		kind = boxrun.RunRepo
	}
	labels := boxrun.RunLabels(kind, claudeAgent.Name, "", repos, branch)
	if kind != boxrun.RunRepo {
		labels[boxrun.LabelPauseWhenDone] = backlog.PauseWhenDone
	}
	if issue > 0 {
		labels[boxrun.LabelIssue] = strconv.Itoa(issue)
	}
	if pr > 0 {
		labels[boxrun.LabelPR] = strconv.Itoa(pr)
	}
	return labels
}

// startTask opens o's box, prepares it and starts t there, unattended.
// A variable for tests.
var startTask = func(ctx context.Context, o boxrun.Options, t boxrun.Task) error {
	boxes, err := openBoxes()
	if err != nil {
		return err
	}
	return boxrun.StartUnattended(ctx, boxes, o, t)
}

// runTask starts the unattended run t on o's box and says where it is
// and how to follow it.
func runTask(cmd *cobra.Command, o boxrun.Options, t boxrun.Task) error {
	// Ctrl-C while the box is set up deletes it, rather than leaving a
	// box with no run on it.
	// main exits on Ctrl-C unless told the command answers it.
	interruptHandled.Store(true)
	defer interruptHandled.Store(false)
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	run, err := auditRunStart(o, t.ID)
	if err != nil {
		return err
	}
	if err := startTask(ctx, o, t); err != nil {
		endAudit(run, auditEvent{Event: auditEnd, Status: "failed", Error: "it didn't start: " + err.Error()})
		return err
	}
	if err := openAudit(run); err != nil {
		fmt.Fprintln(os.Stderr, "warning:", err)
	}
	rememberRun(o.Box, o.Repos)
	fmt.Print(taskStarted(o))
	return nil
}

// taskStarted is what's printed once an unattended run is going: its
// box and branch, and the commands that follow it.
func taskStarted(o boxrun.Options) string {
	var b strings.Builder
	if len(o.Repos) > 1 {
		fmt.Fprintf(&b, "Repos:  %s\n", strings.Join(o.Repos, ", "))
	}
	fmt.Fprintf(&b, "Box:    %s\nBranch: %s\nLogs:   %s logs %s [-f]\nStatus: %s status %s [--wait]\n", o.Box, o.Branch, o.Command, o.Box, o.Command, o.Box)
	return b.String()
}

func init() {
	claudeCmd.Flags().StringVar(&claudeTask, "task", "", "a task for Claude to carry out unattended, ending in a pull request: its description, at least three words")
	claudeCmd.Flags().IntVar(&claudeIssue, "issue", 0, "number of a GitHub issue for Claude to resolve unattended, ending in a pull request that closes it (one repository)")
}
