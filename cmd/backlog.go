package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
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
	Short: "Tasks for Claude to turn into pull requests, a few at a time",
	Long: `A backlog of tasks, each ending in one pull request. Each one becomes an
unattended Claude run on a box of its own, a few at a time (onctl backlog
limit), and its pull request is then watched until you merge it:

  - CI fails: the failed jobs are re-run once; if they fail again, a
    follow-up run fixes it on the pull request's branch.
  - It conflicts with its base: a follow-up run merges the base in.
  - It's behind its base: GitHub is asked to update the branch, and it's
    ready again only once CI passes on that.
  - You ask for changes (onctl backlog change): a follow-up run makes
    them on the pull request's branch.
  - Green and up to date: "ready to merge" -- onctl backlog merge.
    Nothing is merged without you.

Each kind of run gets 2 attempts (onctl backlog retry adds one); after
that the item needs you. A run's box is deleted once the next run starts
or the pull request is merged.

The passes run while onctl backlog dispatch does, on boxes (onctl login).
Nothing moves while it isn't running; runs already on boxes carry on.

The backlog is in ~/.onctl/backlog.json until onctl backlog repos names
repositories: then it's their open issues labelled onctl.

  onctl backlog add --repo owner/name "bump Go and fix what breaks"
  onctl backlog                     # list it
  onctl backlog merge 3             # merge #3's pull request
  onctl backlog dispatch            # run the passes here`,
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
	backlogRepo      string
	backlogPriority  int
	backlogModel     string
	backlogHarness   string
	backlogMethod    string
	backlogGlobal    int
	backlogPerRepo   int
	backlogAll       bool
	backlogOutput    string
	backlogClaudeKey bool
	backlogFrom      string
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
		if q, err := l.Load(ctx); err == nil && (q.Loop == "" || time.Since(q.LoopSeen) > backlog.LoopStale) {
			fmt.Fprintln(os.Stderr, "Nothing is running the backlog: run onctl backlog dispatch.")
		}
		return nil
	},
}

var backlogDispatchCmd = &cobra.Command{
	Use:   "dispatch",
	Short: "Run the backlog's passes here until interrupted",
	Long: `Runs a pass every 30s -- start runs, follow them, watch their pull
requests -- printing what each one does, until Ctrl-C. Only one process
runs the passes at a time. onctl tui runs them too, while it's open on
boxes, so you need this only without it open.

A run goes on without you, so it needs what it can't ask you for:
Claude's login (onctl claude login once, or --claude-api-key with
ANTHROPIC_API_KEY set) and a GitHub token kept on its box, to push and
open the pull request: ONCTL_GITHUB_TOKEN, else the one git pushes to
github.com with (its credential helper's: gh's, the macOS Keychain's,
libsecret's...), else asked for once and saved in
~/.onctl/backlog/github-token. What setting up a
run's box says goes to ~/.onctl/backlog/logs/<box>.log.`,
	Args: cobra.NoArgs,
	RunE: runBacklogDispatch,
}

func runBacklogDispatch(cmd *cobra.Command, args []string) error {
	if !onBoxes() {
		return fmt.Errorf("the backlog's runs go on boxes, not %s: run onctl backlog dispatch without -p", cloudProvider)
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
	defer stop()
	interruptHandled.Store(true)
	defer interruptHandled.Store(false)
	l := backlogLocal()
	launch, err := backlogLauncher(l)
	if err != nil {
		return err
	}
	host, _ := os.Hostname()
	d := &backlog.Dispatcher{Store: l, Path: l.Path, Boxes: newClient(), Launch: launch, Owner: fmt.Sprintf("%s:%d", host, os.Getpid())}
	defer d.Release()
	for {
		events, err := d.Pass(ctx)
		for _, e := range events {
			prefix := ""
			if e.Err {
				prefix = "warning: "
			}
			fmt.Fprintf(os.Stderr, "%s %s%s\n", time.Now().Format("15:04:05"), prefix, e.Text)
		}
		if errors.As(err, new(backlog.ErrLoopHeld)) {
			return err
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s warning: %v\n", time.Now().Format("15:04:05"), err)
		}
		select {
		case <-ctx.Done():
			if n := d.InFlight(); n > 0 {
				fmt.Fprintf(os.Stderr, "Stopping once %d run(s) being started are; runs already on boxes carry on.\n", n)
			} else {
				fmt.Fprintln(os.Stderr, "Stopping; runs already on boxes carry on.")
			}
			return nil
		case <-time.After(backlog.PassEvery):
		}
	}
}

// backlogLauncher is how dispatch starts a run: with the credentials
// found once, here, before any pass -- a run can't ask for them. The
// GitHub token asked for is saved, for the next dispatch and the tui's.
func backlogLauncher(l *backlog.Local) (func(ctx context.Context, a backlog.Action) error, error) {
	mode := claudeAuthToken
	if backlogClaudeKey {
		mode = claudeAuthAPIKey
	}
	env, apiKey, err := claudeEnv(mode)
	if err != nil {
		return nil, err
	}
	token, err := savedBacklogToken()
	if err != nil {
		return nil, err
	}
	if token == "" {
		if token, err = githubToken("each run's box", "the backlog's repositories"); err != nil {
			return nil, err
		}
		if where, err := saveBacklogToken(token); err != nil {
			fmt.Fprintf(os.Stderr, "warning: not saved, so the next dispatch asks again: %v\n", err)
		} else {
			fmt.Fprintf(os.Stderr, "Saved %s for the next dispatch, and the tui's.\n", where)
		}
	}
	return backlogLaunch(l, env, apiKey, token)
}

// backlogLaunch starts a run of l's with these credentials, what setting
// up its box says going to ~/.onctl/backlog/logs/<box>.log.
func backlogLaunch(l *backlog.Local, env, apiKey, token string) (func(ctx context.Context, a backlog.Action) error, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	logs := filepath.Join(home, boxrun.CLI.Dir, "backlog", "logs")
	return func(ctx context.Context, a backlog.Action) error {
		return launchBacklogRun(ctx, l, a, env, apiKey, token, filepath.Join(logs, a.Box+".log"))
	}, nil
}

// The backlog's GitHub token, the one its runs keep on their boxes, is
// saved once given, in a 0600 file. backlogTokenService is the Keychain
// service an older version kept it under, moved to the file when read.
const backlogTokenService = "onctl-backlog-github-token"

var backlogTokenPattern = regexp.MustCompile(`^[A-Za-z0-9_]{20,255}$`)

// backlogTokenPath is the token's file.
func backlogTokenPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, boxrun.CLI.Dir, "backlog", "github-token"), nil
}

// savedBacklogToken is ONCTL_GITHUB_TOKEN, else git's credential for
// github.com (gitGitHubToken), else the saved token, else "". A variable
// so tests needn't read the developer's.
var savedBacklogToken = func() (string, error) {
	if t := strings.TrimSpace(os.Getenv("ONCTL_GITHUB_TOKEN")); t != "" {
		return t, nil
	}
	if t := gitGitHubToken(); t != "" {
		return t, nil
	}
	p, err := backlogTokenPath()
	if err != nil {
		return "", err
	}
	return boxrun.LoadSecret(backlogTokenService, p)
}

// gitGitHubToken is the token git pushes to github.com with, as its
// credential helper has it -- osxkeychain, libsecret, the store file,
// gh's -- or "" for none. Never asked for: git doesn't prompt here.
// It's whatever git has, so it usually reaches every repository you can,
// and each run's box keeps it until it's destroyed.
func gitGitHubToken() string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, "git", "credential", "fill")
	c.Stdin = strings.NewReader("protocol=https\nhost=github.com\n\n")
	c.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never", "GIT_ASKPASS=", "SSH_ASKPASS=")
	out, err := c.Output()
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(l, "password="); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// saveBacklogToken keeps token for the next dispatch and says where.
var saveBacklogToken = func(token string) (string, error) {
	if !backlogTokenPattern.MatchString(token) {
		return "", errors.New("that isn't a GitHub token")
	}
	p, err := backlogTokenPath()
	if err != nil {
		return "", err
	}
	return boxrun.SaveSecret(p, token)
}

// launchBacklogRun starts a's run, one of l's, what it says going to logPath.
var launchBacklogRun = func(ctx context.Context, l *backlog.Local, a backlog.Action, env, apiKey, token, logPath string) error {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return err
	}
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()
	boxes, err := claudeBoxes()
	if err != nil {
		return err
	}
	if sb, ok := boxes.(*boxrun.ServiceBoxes); ok {
		sb.Progress, sb.Stderr = log, log
	}
	o, task, err := backlogRun(ctx, l, a, env, apiKey, token, log)
	if err == nil {
		err = boxrun.StartUnattended(ctx, boxes, o, task)
	}
	if err != nil {
		_, _ = fmt.Fprintf(log, "error: %v\n", err)
	}
	return err
}

// backlogRun is a's run as pkg/run starts it: backlog.StartOptions on top
// of this CLI's part -- the box's image and size, the credentials, and
// the item's harness: pr-only unless it names another, or none, and its
// model. What's said goes to log.
func backlogRun(ctx context.Context, l *backlog.Local, a backlog.Action, env, apiKey, token string, log io.Writer) (boxrun.Options, boxrun.Task, error) {
	image := claudeDefaultImage
	if repoHasGoMod(ctx, a.Repo) {
		image = claudeGoImage
	}
	base := boxrun.Options{
		Spec:        boxrun.BoxSpec{Image: image, Size: claudeDefaultSize, IdleTTL: claudeDefaultIdleTTL},
		GitHubToken: func(string, string) (string, error) { return token, nil },
		Env:         env, APIKey: apiKey,
		Command: "onctl claude", Destroy: "onctl destroy",
		Progress: log,
	}
	h, err := useHarness(ctx, a.Harness, true, &base)
	if err != nil {
		return base, boxrun.Task{}, err
	}
	// The item's model is the run's --model: in base.Args with what else
	// claude gets, so StartOptions doesn't add it again.
	if err := useModel(&base, h, boxrun.ModelSource{ModelFrom: "the backlog item", Model: a.Model}, true); err != nil {
		return base, boxrun.Task{}, err
	}
	a.Model = ""
	// A project's ledger is also its notes: a code run gets them.
	ledger, err := l.Ledger()
	if err != nil {
		return base, boxrun.Task{}, err
	}
	o, task := backlog.StartOptions(a, base, ledger)
	if len(o.Repos) > 1 {
		dirs, _ := boxrun.RepoDirs(o.Repos)
		more, err := projectPrompt(ctx, projectGitHub(token), o.Repos[1], dirs[1], o.Repos[:1], dirs[:1])
		if err != nil {
			return base, boxrun.Task{}, err
		}
		task.Prompt += more
	}
	return o, task, nil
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

var backlogRetryCmd = backlogItemCmd("retry <id>", "Give an item that needs you one more run of each kind",
	(*backlog.Local).Retry, "#%d is active again.")

var backlogChangeCmd = &cobra.Command{
	Use:   "change <id> <what to change|->",
	Short: "Ask for changes to an item's pull request (- reads them from stdin)",
	Long: `Asks for changes to an item's pull request: a follow-up run makes them
on its branch, pushes, and comments on the pull request, once no other
run of the item is going. Asking again before that run starts adds to
what it's told. An item that needs you becomes active again.`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		id, err := backlogID(args[0])
		if err != nil {
			return err
		}
		text := args[1]
		if text == "-" {
			if text, err = readLimited(os.Stdin, 1<<20); err != nil {
				return err
			}
		}
		ctx, cancel := backlogCtx(cmd.Context())
		defer cancel()
		if err := backlogLocal().RequestChange(ctx, id, text); err != nil {
			return err
		}
		fmt.Printf("Asked for changes on #%d; the next pass starts a run for them.\n", id)
		return nil
	},
}

var backlogLimitCmd = &cobra.Command{
	Use:   "limit",
	Short: "Show or set how many runs go at once",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		var global, perRepo *int
		if cmd.Flags().Changed("global") {
			global = &backlogGlobal
		}
		if cmd.Flags().Changed("per-repo") {
			perRepo = &backlogPerRepo
		}
		ctx, cancel := backlogCtx(cmd.Context())
		defer cancel()
		l, err := backlogLocal().SetLimits(ctx, global, perRepo)
		if err != nil {
			return err
		}
		fmt.Printf("At most %d runs at once, %d per repository.\n", l.Global, l.PerRepo)
		return nil
	},
}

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
its project.yaml (onctl claude --project). An item's issue opens there,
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
	backlogDispatchCmd.Flags().BoolVar(&backlogClaudeKey, "claude-api-key", false, "log Claude in on run boxes with ANTHROPIC_API_KEY instead of the token onctl claude login saved")
	backlogImportCmd.Flags().StringVar(&backlogFrom, "from", "", "copy the open items of this backlog file into the backlog")
	backlogMergeCmd.Flags().StringVar(&backlogMethod, "method", "squash", "merge, squash or rebase")
	backlogLimitCmd.Flags().IntVar(&backlogGlobal, "global", 0, "runs at once in all")
	backlogLimitCmd.Flags().IntVar(&backlogPerRepo, "per-repo", 0, "runs at once on one repository")
	backlogCmd.PersistentFlags().StringVar(&backlogProjectFlag, "project", "", "a project's backlog (shop, owner/shop or owner/shop-project; default: the active project, onctl project use, else this machine's own)")
	backlogCmd.AddCommand(backlogLsCmd, backlogAddCmd, backlogDispatchCmd, backlogMergeCmd, backlogCancelCmd,
		backlogChangeCmd, backlogRetryCmd, backlogLimitCmd, backlogReposCmd, backlogLedgerCmd, backlogImportCmd)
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
