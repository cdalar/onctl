package cmd

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	boxrun "github.com/cdalar/onctl/pkg/run"

	"github.com/cdalar/onctl/internal/providerboxes"
	"github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// Running Claude Code itself on a box, with the project there -- see
// boxctl-vms's docs/plans/claude-on-the-box.md. Unlike the Claude Code
// plugin, which keeps Claude here and sends only its Bash commands to a
// box, this moves Claude: its file tools and its shell are both on the
// box, so the project is copied there once and never synced.
//
// Everything after the box is up goes over real ssh to the box's sshd,
// tunneled by `onctl ssh-proxy` as ssh's ProxyCommand: copying the
// project needs a byte stream into the box, and attaching needs a pty
// plus a command, neither of which the boxes service's own terminal protocol
// carries.

const (
	claudeDefaultImage = "claude-agent"
	claudeDefaultSize  = "medium"
	// acClaudeImage is what a sandbox for Claude boots from on the ac
	// provider unless --image says otherwise: boxctl's claude-agent image
	// (images/claude-agent in boxctl-io/boxctl-images), published to ghcr
	// for Apple containers, with sshd, tmux, git, gh, the GitHub
	// forwarding helpers and Claude Code baked in -- so a new sandbox
	// starts in seconds instead of installing them all. Only ac: the other
	// VM providers take their cloud's images, not OCI ones.
	acClaudeImage = "ghcr.io/boxctl-io/claude-agent:latest"
	// claudeGoImage and acClaudeGoImage are claude-agent plus Go and gcc
	// (images/claude-agent-go), for a project with a go.mod: Claude
	// builds and tests it without installing Go first.
	claudeGoImage   = "claude-agent-go"
	acClaudeGoImage = "ghcr.io/boxctl-io/claude-agent-go:latest"
	// claudeReadyTimeout bounds waiting for a new or resumed box to boot.
	claudeReadyTimeout = 3 * time.Minute
	// claudeDefaultIdleTTL is the idle TTL of a box created for Claude.
	// The reaper counts relayed traffic as use, and a detached Claude
	// working on its own makes none, so the server's 6h would pause it
	// mid-task.
	claudeDefaultIdleTTL = 24 * time.Hour
)

var (
	claudeBox       string
	claudeSize      string
	claudeImage     string
	claudePrompt    string
	claudeContinue  bool
	claudeDetach    bool
	claudeGitHub    string
	claudeIdle      time.Duration
	claudeDir       string
	claudeHandoff   string
	claudeWorkspace string
	claudeOwnBox    bool
	claudeForce     bool
	claudeAuth      string
)

var claudeCmd = &cobra.Command{
	Use:     "agent [-- agent-args...]",
	Aliases: []string{"claude"},
	Short:   "Run a coding agent on a box, with this project on it",
	Long: `Runs a coding agent -- Claude Code, or OpenCode with --agent opencode --
on a box instead of on this machine, attached to your terminal. Each run creates a box of its own (<project>-<slug>-<id>, the
slug from --prompt) and puts the project there, at the same absolute
path: a git repository with an origin is cloned from it -- the default
branch, then a new branch onctl/<slug>-<id> for Claude to work on;
nothing local, uncommitted or unpushed, goes -- and anything else is
copied (.gitignore'd files left out), up to 1 GB; a directory that
isn't a git repository is only copied with --force. Then it installs Claude Code and
your Claude configuration, and starts Claude in it. When Claude exits,
the box's branches and uncommitted work are fetched here as box/* (as
onctl agent fetch does) and the box is deleted; detaching (Ctrl-q;
Ctrl-b d in tmux) with Claude still running keeps it, and the message
says how to come back.

--keep uses the project's own box (claude-<project>) instead, and keeps
it: the first time it's created and the project put there the same way
(a clone on branch onctl/<project>, or a copy); later runs come back to
it, don't copy again, and nothing is synced back -- Claude commits and
pushes from the box. --box, --detach and --workspace keep their box too.

The box is a hosted one (-p boxes, the default) or a VM of any other
provider: onctl -p hetzner agent creates claude-<project> on Hetzner
the way onctl create does (--size and --image are the provider's type
and image; unset, its onctl.yaml defaults), reaches it over ssh with your
key, installs tmux, git and Claude Code, and from there on it's the same.
onctl -p ac agent (Apple containers, on a Mac) boots the image a box
has, ghcr.io/boxctl-io/claude-agent, so nothing is installed. A VM is
paused and resumed with onctl pause/resume, not on its own -- except on
fc and ch, where the box of a session idle for 10 minutes is paused, agent and
all (idlePause in onctl.yaml's agent: section), and resumed when you come
back to it.

Without --image, a project with a go.mod at its top (with --repo, the
repository's on GitHub) gets claude-agent-go instead of claude-agent, on
a box or on ac: the same image plus Go and gcc.

Claude runs in herdr (herdr.dev), so it keeps going when you detach
(Ctrl-q) or the connection drops; onctl agent --box <name> comes back
to it. herdr is a terminal workspace manager made for coding agents: it
shows every run on the box in one window, each marked working, blocked or
idle. --mux tmux runs it in tmux instead (Ctrl-b d detaches);
ONCTL_MUX=tmux makes that the default, and a box keeps using whichever
its sessions were started in.

  onctl agent                           # a new box, deleted when Claude exits
  onctl agent --keep                    # create or reattach to claude-<project>
  onctl agent --prompt "fix the flaky auth test"
  onctl agent --detach --prompt "..."   # start it, don't attach
  onctl agent --box <name> --continue   # carry on with a session, its box paused or not
  onctl agent -- --model opus           # arguments for claude itself
  onctl agent --mux tmux                # in tmux instead of herdr
  onctl -p hetzner agent                # the same, on your own Hetzner VM
  onctl agent --repo owner/name         # no project here: a box with the repo cloned, on a new branch
  onctl agent --project owner/shop-project       # a project: all its repos and its notes for agents
  onctl agent --task "fix the flaky auth test"   # unattended, ending in a pull request
  onctl agent --repo owner/name --issue 12       # unattended: resolve the issue
  onctl agent --repo owner/name --pr 7 --task "make CI pass"   # on the pull request's branch

--repo owner/name needs no local copy: a box named claude-<name> gets the
repository's default branch cloned from GitHub onto a new onctl/... branch,
and Claude starts in it. The same --repo again comes back to that box. A
private repository is cloned with your gh token, lent for the clone (on a
VM that can't borrow it, --github store). Repeat --repo, or separate the
names with commas, and the repositories are cloned side by side on one
box (claude-workspace), each on the same new branch.

--project owner/name-project works on a project: a repository whose
project.yaml lists the project's code repositories, with notes for agents
beside it. They are all cloned side by side on the project's own box
(claude-<name>-project) -- or only the ones --repo names -- and Claude is
told which notes to read and which are out of date. Changes to the notes
come as a pull request of their own. With --task or --issue it runs
unattended.

--task "..." gives Claude a task to carry out with nobody attached: a new
box of the run's own, the repository (--repo, or this directory's origin
on GitHub) cloned onto a new branch, and Claude working until it pushes
the branch and a pull request is opened -- one per repository it changed.
The command returns once the run is going and prints the box and how to
follow it. --issue N is the same for a GitHub issue: Claude reads it and
its pull request closes it; --task adds instructions. --pr N works on an
open pull request's own branch instead of a new one and opens no new
pull request: with --task unattended (fix its CI, address a review),
without it attached. These runs keep a GitHub token on the box
(--github store: ONCTL_GITHUB_TOKEN, or one you're asked for), and an
unattended one needs the Claude token onctl agent login saves.

The first time, log Claude in on the box with /login: it prints a URL to
open here and a code to paste back. That login stays on the box.

GitHub: while you're attached, the box borrows your gh token for git
push and gh pr ... -- it asks this machine per use, over the ssh
connection, and keeps nothing (--github forward, the default; each use is
logged to ~/.onctl/claude/github.log). Detached, it has none. For work
that must reach GitHub while you're away, --github store keeps a token
you paste on the box -- make it a fine-grained one for this repository.
--github off gives it nothing. Your git user.name and user.email are set
on the box either way. Forwarding needs the box image's helpers, so on
a VM without them (any image but claude-agent) it's off; store works
there once gh is installed on it.

--egress proxy (onctl -p fc agent) makes a new microVM
that reaches only sandbox-proxy on this host (fc.egressProxy in
onctl.yaml): Claude's login and the GitHub token stay here, the VM gets
placeholders, and the proxy adds the real ones -- the GitHub token for the
project's (or --repo's) repositories only. It needs a saved Claude token
(onctl agent login) or --claude-auth api-key, and takes the GitHub token
as --github store does (ONCTL_GITHUB_TOKEN, or asked for). gh commands
that use GitHub's GraphQL API, such as gh pr create, are refused by the
proxy; gh api with REST paths works, and Claude is told to use it. With
--task, --issue or --pr the run opens its pull request over REST too.

--llm-base-url http://host:port uses an LLM server of your own (vLLM,
llama-server, ...) instead of Anthropic's API: no Claude login is needed
or read, and Claude Code's self-update and telemetry are off. The URL is
the server's as the box reaches it. --llm-model names the model when it
serves several, and ONCTL_LLM_API_KEY is its key if it wants one. With
--egress proxy the box reaches that port of the server and nothing else
beside its repositories, and the proxy adds the key (over https).

--agent opencode runs OpenCode (opencode.ai) instead of Claude Code, with
--llm-base-url, attached or with --task. It reads your CLAUDE.md and the
harness's as instructions, but doesn't enforce a harness's
managed-settings.json. --agent-bin puts an agent binary from this machine
on the box, for a host without internet access.

  onctl -p fc agent --egress proxy --agent opencode --llm-base-url http://172.16.0.1:8080 \
    --repo https://ado.internal/DefaultCollection/proj/_git/web --task "..."`,
	RunE: runClaude,
}

func init() {
	claudeCmd.PersistentFlags().StringVar(&claudeBox, "box", "", "box to use, kept after the run (default: claude-<project directory name> with --keep and for ls/fetch/push; otherwise a new box of the run's own)")
	claudeCmd.Flags().BoolVarP(&claudeKeep, "keep", "k", false, "use the project's own box, claude-<project>, and keep it -- instead of a new box deleted when Claude exits (--box, --detach and --workspace keep it too)")
	claudeCmd.PersistentFlags().StringVar(&claudeDir, "dir", "", "project directory (default: the git repository, or directory, you're in)")
	claudeCmd.Flags().BoolVar(&claudeContinue, "continue", false, "carry on with the last conversation on the box (--box, --keep or --repo names it): the box is resumed if it's paused, never made anew, and the agent started again if it isn't running")
	claudeCmd.Flags().StringVar(&claudeHandoff, "handoff", "", "continue this local Claude Code session (its ID) on the box")
	claudeCmd.PersistentFlags().StringVarP(&claudeWorkspace, "workspace", "w", "", "work in a workspace of its own, in parallel: a worktree (<dir>@<name>, branch <name>) and Claude on the box")
	claudeCmd.PersistentFlags().BoolVar(&claudeOwnBox, "own-box", false, "with --workspace: give the workspace a box of its own (claude-<project>-<name>) instead of a worktree")
	claudeCmd.Flags().StringVar(&claudeAuth, "claude-auth", claudeAuthAuto, "how Claude on the box logs in: auto (the token onctl agent login saved, else /login), token, login or api-key")
	_ = claudeCmd.RegisterFlagCompletionFunc("claude-auth", cobra.FixedCompletions([]string{claudeAuthAuto, claudeAuthToken, claudeAuthLogin, claudeAuthAPIKey}, cobra.ShellCompDirectiveNoFileComp))
	claudeCmd.Flags().StringVarP(&claudeSize, "size", "s", claudeDefaultSize, "size of a box created for this (another provider: its VM type; default its onctl.yaml setting)")
	_ = claudeCmd.RegisterFlagCompletionFunc("size", completeSizes)
	claudeCmd.Flags().StringVarP(&claudeImage, "image", "i", claudeDefaultImage, "image of a box created for this (another provider: its VM image; default its onctl.yaml setting)")
	// No -p shorthand: in onctl that is the global --provider.
	claudeCmd.Flags().StringVar(&claudePrompt, "prompt", "", "first message for a newly started Claude")
	claudeCmd.Flags().BoolVarP(&claudeDetach, "detach", "d", false, "start Claude on the box without attaching to it")
	claudeCmd.Flags().BoolVarP(&claudeForce, "force", "f", false, "copy a project directory even if it isn't a git repository")
	claudeCmd.Flags().StringVar(&claudeGitHub, "github", githubForward, "GitHub credentials for the box: forward (lent while attached), store (a token kept on the box) or off")
	_ = claudeCmd.RegisterFlagCompletionFunc("github", cobra.FixedCompletions([]string{githubForward, githubStore, githubOff}, cobra.ShellCompDirectiveNoFileComp))
	claudeCmd.Flags().DurationVar(&claudeIdle, "idle-ttl", claudeDefaultIdleTTL, "pause the box after this long unused, 10m to 720h (set on a new box, or on an existing one when given; boxes only)")
	claudeCmd.PersistentFlags().StringVar(&muxArg, "mux", defaultMux(), "what keeps Claude running on the box between attaches: herdr (herdr.dev, installed on the box the first time), or tmux. "+muxEnv+" sets the default; a box keeps the one its sessions started in")
	_ = claudeCmd.RegisterFlagCompletionFunc("mux", cobra.FixedCompletions([]string{"tmux", "herdr"}, cobra.ShellCompDirectiveNoFileComp))
	rootCmd.AddCommand(claudeCmd)
}

func runClaude(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	if err := resolveMux(cmd); err != nil {
		return err
	}
	if err := resolveAgent(cmd); err != nil {
		return err
	}
	switch claudeGitHub {
	case githubForward, githubStore, githubOff:
	default:
		return fmt.Errorf("--github must be %s, %s or %s", githubForward, githubStore, githubOff)
	}
	if err := checkContinue(); err != nil {
		return err
	}
	if !onBoxes() {
		// The box image's credential helper and gh wrapper do the
		// forwarding; whether the VM has them is settled once it's up
		// (resolveVMGitHub). The flag defaults are box image and size
		// names; a VM takes the provider's own defaults unless told
		// otherwise -- by --size or the size setting -- except the image
		// on ac, which runs a box's.
		if v, _ := findAgentSetting("size").value(agentFileSettings()); !cmd.Flags().Changed("size") && v == "" {
			claudeSize = ""
		}
		if !cmd.Flags().Changed("image") {
			claudeImage = vmClaudeImage()
		}
	}
	if err := projectPathFlag(); err != nil {
		return err
	}
	if claudeProject != "" {
		if err := resolveProject(cmd.Context()); err != nil {
			return err
		}
	}
	if !cmd.Flags().Changed("image") && projectHasGoMod(cmd.Context()) {
		claudeImage = goImage(claudeImage)
	}
	if len(claudeRepos) > 0 || claudeProject != "" || claudeBootstrap || claudeTask != "" || claudeIssue != 0 || claudePR != 0 {
		return runRepo(cmd, args)
	}
	if err := resolveWorkspace(); err != nil {
		return err
	}
	env, apiKey, err := claudeRunEnv()
	if err != nil {
		return err
	}
	dir, err := projectDir()
	if err != nil {
		return err
	}
	// Ctrl-C reaches the deferred End below: an ephemeral box made so far
	// is deleted rather than left behind.
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	o := claudeOptions(cmd, env, apiKey, args)
	o.Dir, o.DirSet, o.Ephemeral = dir, claudeDir != "", ephemeralRun()
	h, err := useHarness(ctx, claudeHarnessArg, false, &o)
	if err != nil {
		return err
	}
	if err := useRunModel(&o, h, false); err != nil {
		return err
	}
	if o.Ephemeral {
		n, err := ephemeralBoxName(ctx, dir)
		if err != nil {
			return err
		}
		claudeBox, claudeBranch = n.box(), n.branch()
		o.Box, o.Branch = claudeBox, claudeBranch
	}
	if o.Branch == "" {
		name := o.Box
		if name == "" {
			name = boxrun.BoxName(dir)
		}
		o.Branch = "onctl/" + strings.TrimPrefix(name, "claude-")
	}
	if origin := egressRepos(dir); len(azureDevOpsRepos(origin)) > 0 {
		// Only a login there is: a public project clones without one.
		if pat, _ := azureDevOpsLogin(origin...); pat != "" {
			if err := azureDevOpsOnBox(&o, origin, pat); err != nil {
				return err
			}
		}
	}
	if err := applyEgress(&o, egressRepos(dir), ""); err != nil {
		return err
	}
	s, err := openSession(ctx, o)
	if err != nil {
		return err
	}
	defer s.End()
	o.Box = s.Name
	if _, err := auditRunStart(o, ""); err != nil {
		return err
	}
	return prepareAndStart(ctx, s)
}

// prepareAndStart readies s's box and starts its agent; with --continue,
// one that is still running there is attached to at once.
func prepareAndStart(ctx context.Context, s *boxrun.Session) error {
	if !claudeContinue || !s.Reattach(ctx) {
		if err := s.Prepare(ctx); err != nil {
			return err
		}
	}
	return s.Start(ctx)
}

// checkContinue refuses --continue without a box to continue on, and with
// the flags that start something new.
func checkContinue() error {
	if !claudeContinue {
		return nil
	}
	if claudeBox == "" && !claudeKeep && len(claudeRepos) == 0 && claudeProject == "" {
		return errors.New("--continue needs the session's box: --box <name> (onctl agent ls lists them)")
	}
	for flag, set := range map[string]bool{"--prompt": claudePrompt != "", "--handoff": claudeHandoff != "", "--task": claudeTask != "",
		"--issue": claudeIssue != 0, "--pr": claudePR != 0, "--bootstrap": claudeBootstrap} {
		if set {
			return fmt.Errorf("--continue carries on with what is on the box, so it can't be combined with %s", flag)
		}
	}
	return nil
}

// claudeOptions is the run the flags describe, less its project and box
// (runClaude's and runRepo's own).
func claudeOptions(cmd *cobra.Command, env, apiKey string, args []string) boxrun.Options {
	o := boxrun.Options{
		Box: claudeBox, Create: true,
		Spec:      boxrun.BoxSpec{Image: claudeImage, Size: claudeSize, IdleTTL: claudeIdle, SetIdleTTL: cmd.Flags().Changed("idle-ttl")},
		Workspace: claudeWorkspace,
		Mux:       mux, MuxSet: muxExplicit,
		GitHub: boxrun.GitHubMode(claudeGitHub), GitHubSet: cmd.Flags().Changed("github"),
		GitHubToken: githubToken,
		Env:         env, APIKey: apiKey,
		Handoff: claudeHandoff, Prompt: claudePrompt, Args: args, Detach: claudeDetach,
		Force: claudeForce, Uploads: boxrun.TerminalUploads(os.Stderr),
		Command: providerHint("onctl agent"), Destroy: providerHint("onctl destroy"),
		AttachArgs: attachArgs(cmd),
		Progress:   os.Stderr, Terminal: terminal,
	}
	o.GitHubLog = githubLogPath()
	if claudeAuth == claudeAuthAuto {
		o.LoginHint = "Log Claude in on the box with /login -- or run onctl agent login once, and every box's Claude is logged in."
	}
	useAgent(&o)
	if claudeContinue {
		o.Create, o.Spec.Restart = false, true
		if o.Agent.Continue != "" {
			o.Args = append([]string{o.Agent.Continue}, o.Args...)
		}
	}
	return o
}

// openSession opens o's box (see boxrun.Open), with the hint that starts
// one when it isn't there, and makes its multiplexer the command's.
func openSession(ctx context.Context, o boxrun.Options) (*boxrun.Session, error) {
	if o.Spec.SetIdleTTL && !onBoxes() {
		fmt.Fprintf(os.Stderr, "warning: --idle-ttl is for boxes; %s VMs aren't paused on their own\n", cloudProvider)
	}
	boxes, err := openBoxes()
	if err != nil {
		return nil, err
	}
	var s *boxrun.Session
	// A new session on a box that was already there: the box's labels
	// still name the last session's model.
	if newSession := o.NewSession; newSession != nil && onBoxes() {
		o.NewSession = func(ctx context.Context) ([]string, error) {
			if !s.Created {
				relabelModel(ctx, s.Name, o.ExtraLabels)
			}
			return newSession(ctx)
		}
	}
	s, err = boxrun.Open(ctx, boxes, o)
	if err != nil {
		return nil, noBoxHint(err, o.Box, o.Dir)
	}
	mux = s.Mux
	repos := o.Repos
	if len(repos) == 0 {
		if r := boxrun.ProjectRepo(o.Dir); r != "" {
			repos = []string{r}
		}
	}
	// On a box named with --box, repos may be this directory's, not its own:
	// what it was started for stands.
	if _, known := boxrun.ReadRegistry()[s.Name]; s.Created || len(o.Repos) > 0 || !known {
		rememberRun(s.Name, repos)
	}
	if s.Created && !onBoxes() {
		if err := boxrun.RememberMade(s.Name, cloudProvider); err != nil {
			fmt.Fprintf(os.Stderr, "warning: %s won't be paused when it's idle: %v\n", s.Name, err)
		}
	}
	startIdleWatch()
	return s, nil
}

// rememberRun puts a VM a run was started on in the registry: no server
// lists it, so that's how the Board and onctl agent ls find it.
func rememberRun(box string, repos []string) {
	if onBoxes() {
		return
	}
	if err := boxrun.AddToRegistry(box, strings.Join(repos, ",")); err != nil {
		fmt.Fprintf(os.Stderr, "warning: onctl's tui won't list %s's run: %v\n", box, err)
	}
}

// resolveMux makes --mux's multiplexer the running command's.
func resolveMux(cmd *cobra.Command) error {
	m, err := muxNamed(muxArg)
	if err != nil {
		return err
	}
	mux, muxExplicit = m, cmd.Flags().Changed("mux")
	return nil
}

// resolveWorkspace checks --workspace and --own-box, and turns --own-box
// into the workspace's own box: claude-<project>-<name>, where it's the
// main checkout.
func resolveWorkspace() error {
	if claudeWorkspace != "" && !boxrun.WorkspaceNamePattern.MatchString(claudeWorkspace) {
		return fmt.Errorf("--workspace %q: use lowercase letters, digits and dashes, at most 30", claudeWorkspace)
	}
	if !claudeOwnBox {
		return nil
	}
	if claudeWorkspace == "" {
		return fmt.Errorf("--own-box needs --workspace")
	}
	if claudeBox == "" {
		dir, err := projectDir()
		if err != nil {
			return err
		}
		claudeBox = boxrun.BoxName(dir) + "-" + claudeWorkspace
	}
	claudeWorkspace = ""
	return nil
}

// openClaudeBox opens the project's box (--box, or claude-<dir>) for
// fetch, push and ls: running and reachable with onctl's key, and
// holding this project and no other. It isn't created.
func openClaudeBox(ctx context.Context) (*boxrun.Session, error) {
	dir, err := projectDir()
	if err != nil {
		return nil, err
	}
	return openSession(ctx, boxrun.Options{Dir: dir, DirSet: claudeDir != "", Box: claudeBox, Mux: mux, MuxSet: muxExplicit, Progress: os.Stderr})
}

// projectDir is the git repository's top level, or the directory itself
// outside one, for --dir or else the current directory -- the
// project goes to the same absolute path on the box.
func projectDir() (string, error) {
	start := claudeDir
	if start == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		start = wd
	}
	start, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	if st, err := os.Stat(start); err != nil || !st.IsDir() {
		return "", fmt.Errorf("%s isn't a directory", start)
	}
	if out, err := exec.Command("git", "-C", start, "rev-parse", "--show-toplevel").Output(); err == nil {
		if dir := strings.TrimSpace(string(out)); dir != "" {
			return dir, nil
		}
	}
	return start, nil
}

// boxSSH is run.SSH, its output to this process's stderr.
type boxSSH = boxrun.SSH

// newVMSSH is ssh to a VM at its own address, as user, with the key
// onctl created it with.
func newVMSSH(name, user, host string, port int, key string) (*boxSSH, error) {
	b, err := boxrun.NewVMSSH(name, user, host, port, key)
	if err != nil {
		return nil, err
	}
	b.Stderr = os.Stderr
	return b, nil
}

// terminal is this process's stdio, for an attach.
var terminal = boxrun.Stdio{In: os.Stdin, Out: os.Stdout, Err: os.Stderr}

var shellQuote = boxrun.ShellQuote

// newClient is the boxes API client: onctl agent runs on boxes, whatever
// provider is otherwise selected (see claudeCmd's PersistentPreRunE).
func newClient() *boxesapi.Client {
	if p, ok := provider.(*cloud.ProviderBoxes); ok {
		return p.Client
	}
	creds, err := providerboxes.LoadCredentials(viper.GetString("boxes.apiURL"))
	if err != nil {
		log.Fatalln(err)
	}
	return boxesapi.New(creds.APIURL, creds.Token)
}
