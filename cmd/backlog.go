package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/cdalar/onctl/pkg/backlog"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/spf13/cobra"
)

// onctl backlog: tasks waiting to become pull requests, each worked on by
// an unattended run on a box of its own, a few at a time. pkg/backlog has
// the rules, the store and the loop; this is flags and printing, and how
// a run is launched here: in-process, on the boxes server
// (run.StartUnattended), whose run_status is how a pass sees it end.

var backlogCmd = &cobra.Command{
	Use:   "backlog",
	Short: "Tasks, each to end in one pull request",
	Long: `A backlog of tasks, each to end in one pull request. onctl keeps the
list -- add, list, merge a ready pull request, cancel -- and nothing in
it works the tasks: a session you start (onctl agent) does.

The backlog is in ~/.onctl/backlog.json until onctl backlog repos names
repositories: then it's their open issues labelled onctl, with an item's
state and priority as labels, so anything that reads those issues can
pick its tasks up. A project's is a file of its own on this machine,
unless onctl backlog kept says its issues.

  onctl backlog add --repo owner/name "bump Go and fix what breaks"
  onctl backlog                     # list it
  onctl backlog merge 3             # merge #3's pull request`,
	Args: cobra.NoArgs,
	RunE: runBacklogLs,
}

var backlogLsCmd = &cobra.Command{
	Use:     "ls",
	Aliases: []string{"list"},
	Short:   "List the backlog",
	Args:    cobra.NoArgs,
	RunE:    runBacklogLs,
}

var (
	backlogRepo     string
	backlogPriority int
	backlogModel    string
	backlogHarness  string
	backlogMethod   string
	backlogAll      bool
	backlogOutput   string
	backlogFrom     string
)

// backlogLocal is the backlog the commands work on: --project's, else the
// active project's, else this machine's own (projectbacklog.go); a
// variable so tests can stand in for the forge.
var backlogLocal = func() *backlog.Local { return backlogLocalFor(backlogProject) }

// backlogCtx is a context for one quick backlog call.
func backlogCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, time.Minute)
}

var backlogAddCmd = &cobra.Command{
	Use:   "add [--repo owner/name] <description...>",
	Short: "Add a task: its description (- reads it from stdin)",
	Args:  cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		goal := strings.TrimSpace(strings.Join(args, " "))
		if goal == "-" {
			data, err := readLimited(os.Stdin, 1<<20)
			if err != nil {
				return err
			}
			goal = strings.TrimSpace(data)
		}
		if goal == "" {
			return errors.New("an empty task description")
		}
		repo := backlogRepo
		if repo == "" {
			dir, err := projectDir()
			if err != nil {
				return err
			}
			if repo = boxrun.GitHubRepo(dir); repo == "" {
				return fmt.Errorf("--repo owner/name: %s has no GitHub origin", dir)
			}
		}
		repo, err := boxrun.ParseRepo(repo)
		if err != nil {
			return err
		}
		ctx, cancel := backlogCtx(cmd.Context())
		defer cancel()
		l := backlogLocal()
		it, err := l.Add(ctx, repo, goal, backlogModel, backlogHarness, backlogPriority)
		if err != nil {
			return err
		}
		fmt.Printf("Queued #%d on %s.\n", it.ID, it.Repo)
		return nil
	},
}

var backlogMergeCmd = &cobra.Command{
	Use:   "merge <id>",
	Short: "Merge an item's pull request, at the commit CI passed on",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id, err := backlogID(args[0])
		if err != nil {
			return err
		}
		ctx, cancel := backlogCtx(cmd.Context())
		defer cancel()
		it, err := backlogMergeItem(ctx, backlogLocal(), id, backlogMethod)
		if err != nil {
			return err
		}
		fmt.Printf("Merged %s#%d; #%d is done. The next pass deletes its box.\n", it.Repo, it.PR, id)
		return nil
	},
}

// backlogMergeItem merges item id's pull request by method, at the
// commit CI passed on, and records it done: onctl backlog merge, and m
// in the tui's :backlog.
func backlogMergeItem(ctx context.Context, l *backlog.Local, id int, method string) (*backlog.Item, error) {
	q, err := l.Load(ctx)
	if err != nil {
		return nil, err
	}
	it := q.Item(id)
	if it == nil {
		return nil, fmt.Errorf("no backlog item #%d", id)
	}
	code, err := backlogForge(ctx)
	if err != nil {
		return nil, err
	}
	if err := backlog.Merge(ctx, code, it, method); err != nil {
		return nil, err
	}
	if err := l.Merged(ctx, id); err != nil {
		return nil, fmt.Errorf("merged %s#%d, but couldn't record it: %w", it.Repo, it.PR, err)
	}
	return it, nil
}

// backlogForge is the pull requests' forge; a variable so tests can
// stand in for it.
var backlogForge = backlog.GitHub

// backlogItemCmd is a command that does one thing to an item and says so.
func backlogItemCmd(use, short string, do func(l *backlog.Local, ctx context.Context, id int) error, done string) *cobra.Command {
	return &cobra.Command{
		Use: use, Short: short, Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := backlogID(args[0])
			if err != nil {
				return err
			}
			ctx, cancel := backlogCtx(cmd.Context())
			defer cancel()
			if err := do(backlogLocal(), ctx, id); err != nil {
				return err
			}
			fmt.Printf(done+"\n", id)
			return nil
		},
	}
}

var backlogCancelCmd = backlogItemCmd("cancel <id>", "Stop working on an item (its pull request and branch stay)",
	(*backlog.Local).Cancel, "Cancelled #%d; the next pass deletes its boxes.")

var backlogReposCmd = &cobra.Command{
	Use:   "repos [add|rm owner/name...]",
	Short: "Keep the backlog on these repositories' issues (none: in backlog.json)",
	Long: `With no repositories, the backlog is in ~/.onctl/backlog.json. Name
some and it's their open issues labelled onctl instead: an item's state
and priority are labels on its issue (onctl:queued, onctl:p2, ...) and
its runs are comments there, so it's the same on every machine, and an
issue anyone labels onctl is a task. Adding an item opens an issue.

Items already in backlog.json stay there: onctl backlog import moves the
open ones of these repositories to issues.

  onctl backlog repos add acme/api acme/web
  onctl backlog repos               # list them
  onctl backlog repos rm acme/web`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		l := backlogLocal()
		repos, err := l.Repos()
		if err != nil {
			return err
		}
		if len(args) > 0 {
			if args[0] != "add" && args[0] != "rm" {
				return fmt.Errorf("%q: add or rm", args[0])
			}
			if len(args) == 1 {
				return fmt.Errorf("%s which repositories?", args[0])
			}
			for _, a := range args[1:] {
				r, err := boxrun.ParseRepo(a)
				if err != nil {
					return err
				}
				if args[0] == "add" && !slices.Contains(repos, r) {
					repos = append(repos, r)
				}
				if args[0] == "rm" {
					repos = slices.DeleteFunc(repos, func(x string) bool { return x == r })
				}
			}
			if err := l.SetRepos(repos); err != nil {
				return err
			}
		}
		if len(repos) == 0 {
			fmt.Println("The backlog is in " + l.Path + ".")
			return nil
		}
		fmt.Println("The backlog is the open issues labelled onctl in:")
		for _, r := range repos {
			fmt.Println("  " + r)
		}
		return nil
	},
}

var backlogLedgerCmd = &cobra.Command{
	Use:   "ledger [owner/name|none]",
	Short: "Keep the backlog in a project's repository, as its ledger",
	Long: `Names the project repository whose issues are the backlog: the
private repository that also holds the project's notes for agents and
its project.yaml (onctl agent --project). An item's issue opens there,
whichever of the project's repositories the task is on, with a
repo:<name> label naming that repository as project.yaml does; label an
issue there onctl and repo:<name> by hand and it's a task too. Each code
run gets the project's notes cloned beside the code, and what it learns
comes back as a pull request of its own there, which only a person
merges: the backlog merges the code's pull request only.

A line "blocked-by: #12, #15" in an issue's body holds its first run
until those tasks' pull requests are merged. A blocker that never will
be (cancelled, closed undone, not a task, a cycle) makes it need you.

Nothing already in the backlog moves: items in backlog.json, or in other
repositories' issues, stay where they are.

  onctl backlog ledger acme/shop    # the project's repository
  onctl backlog ledger              # which one it is
  onctl backlog ledger none         # back to backlog.json`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		l := backlogLocal()
		if len(args) == 1 {
			repo := ""
			if args[0] != "none" {
				r, err := boxrun.ParseRepo(args[0])
				if err != nil {
					return err
				}
				repo = r
			}
			if err := l.SetLedger(repo); err != nil {
				return err
			}
		}
		ledger, err := l.Ledger()
		if err != nil {
			return err
		}
		if ledger == "" {
			fmt.Println("The backlog isn't a project's ledger.")
			return nil
		}
		fmt.Println("The backlog is the ledger in " + ledger + "'s issues.")
		return nil
	},
}

var backlogImportCmd = &cobra.Command{
	Use:   "import",
	Short: "Move backlog.json's open items of the backlog's repositories to issues",
	Long: `Opens an issue for each open item in ~/.onctl/backlog.json of a
repository onctl backlog repos names, with its runs as comments, so it
carries on there with the attempts it has used. In backlog.json each one
is then cancelled, with the issue it moved to.

With --from, copies another backlog file's open items into this backlog
instead, each under a new number and with its state, branch, pull request
and runs, so it carries on where it was. Items already here, by
repository and task, are skipped, and the other file is left as it is:
stop whatever runs its passes first, or its runs are followed twice.

  onctl backlog import --from other/backlog.json`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := backlogCtx(cmd.Context())
		defer cancel()
		l := backlogLocal()
		if backlogFrom != "" {
			added, err := l.ImportFrom(ctx, backlogFrom)
			if err != nil {
				return err
			}
			for _, it := range added {
				fmt.Printf("Imported #%d on %s.\n", it.ID, it.Repo)
			}
			if len(added) == 0 {
				fmt.Println("Nothing to import: " + backlogFrom + " has no open items that aren't in the backlog already.")
			}
			return nil
		}
		opened, err := l.Import(ctx)
		for _, o := range opened {
			fmt.Println("Opened " + o)
		}
		if err != nil {
			return err
		}
		if len(opened) == 0 {
			repos, _ := l.Repos()
			fmt.Println("Nothing to move: backlog.json has no open items of " + strings.Join(repos, ", ") + ".")
		}
		return nil
	},
}

func init() {
	for _, c := range []*cobra.Command{backlogCmd, backlogLsCmd} {
		c.Flags().BoolVarP(&backlogAll, "all", "a", false, "also list done and cancelled items")
		c.Flags().StringVarP(&backlogOutput, "output", "o", "tab", "output format (tab or json)")
	}
	backlogAddCmd.Flags().StringVarP(&backlogRepo, "repo", "R", "", "GitHub repository (owner/name; default: this directory's origin)")
	backlogAddCmd.Flags().IntVar(&backlogPriority, "priority", 0, "higher starts first")
	backlogAddCmd.Flags().StringVar(&backlogModel, "model", "", "model for its runs (claude --model)")
	backlogAddCmd.Flags().StringVar(&backlogHarness, "harness", "", "harness for its runs (claude --harness: a directory, a name[@ref], or none; default pr-only)")
	backlogImportCmd.Flags().StringVar(&backlogFrom, "from", "", "copy the open items of this backlog file into the backlog")
	backlogMergeCmd.Flags().StringVar(&backlogMethod, "method", "squash", "merge, squash or rebase")
	backlogCmd.PersistentFlags().StringVar(&backlogProjectFlag, "project", "", "a project's backlog (shop, owner/shop or owner/shop-project; default: the active project, onctl project use, else this machine's own)")
	backlogCmd.AddCommand(backlogLsCmd, backlogAddCmd, backlogMergeCmd, backlogCancelCmd,
		backlogReposCmd, backlogLedgerCmd, backlogImportCmd, backlogKeptCmd)
	rootCmd.AddCommand(backlogCmd)
}

func backlogID(s string) (int, error) {
	id, err := strconv.Atoi(strings.TrimPrefix(s, "#"))
	if err != nil || id < 1 {
		return 0, fmt.Errorf("%q: use an item's number, as onctl backlog lists it", s)
	}
	return id, nil
}

func runBacklogLs(cmd *cobra.Command, args []string) error {
	if backlogOutput != "tab" && backlogOutput != "json" {
		return fmt.Errorf("--output %q: tab or json", backlogOutput)
	}
	ctx, cancel := backlogCtx(cmd.Context())
	defer cancel()
	q, err := backlogLocal().Load(ctx)
	if err != nil {
		return err
	}
	var items []*backlog.Item
	for _, it := range q.Sorted() {
		if backlogAll || it.State != backlog.Done && it.State != backlog.Cancelled {
			items = append(items, it)
		}
	}
	if backlogOutput == "json" {
		if items == nil {
			items = []*backlog.Item{}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(items)
	}
	if backlogProject != "" {
		// Said, as the active project picks it without a flag.
		fmt.Fprintf(os.Stderr, "The backlog of the project in %s (--project for another; onctl project use --none for this machine's own).\n", backlogProject)
	}
	if len(items) == 0 {
		fmt.Fprintln(os.Stderr, `The backlog is empty: onctl backlog add --repo owner/name "a task description".`)
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "ID\tPRI\tREPO\tSTATE\tRUN\tPR\tNOTE\tTASK")
	for _, it := range items {
		_, _ = fmt.Fprintf(w, "%d\t%d\t%s\t%s\t%s\t%s\t%s\t%s\n", it.ID, it.Priority, it.Repo, it.State, backlogRunText(it), backlogPRText(it),
			cut(orDash(it.Note), 50), cut(firstLine(it.Goal), 50))
	}
	return w.Flush()
}

// backlogRunText is an item's RUN cell: its current run's kind and box,
// or how many it had.
func backlogRunText(it *backlog.Item) string {
	if r := it.Current(); r != nil {
		return string(r.Kind) + " " + r.Box
	}
	if len(it.Runs) == 0 {
		return "-"
	}
	return fmt.Sprintf("%d run(s)", len(it.Runs))
}

func backlogPRText(it *backlog.Item) string {
	switch {
	case it.PR == 0:
		return "-"
	case it.ReadySHA != "":
		return fmt.Sprintf("#%d ready", it.PR)
	}
	return fmt.Sprintf("#%d", it.PR)
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}

// cut shortens s to n runes, marking that it was.
func cut(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// readLimited reads r to its end, refusing more than max bytes.
func readLimited(r io.Reader, max int64) (string, error) {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) > max {
		return "", fmt.Errorf("a task description over %d bytes", max)
	}
	return string(data), nil
}
