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
	// claudeDefaultSize is a box's size when neither --size nor Settings
	// says; microVMDefaultSize a microVM's or sandbox's on fc, ch and ac,
	// whose sizes are vCPUs and memory: 2 vCPUs, 8 GiB.
	claudeDefaultSize  = "medium"
	microVMDefaultSize = "2vcpu-8192mb"
	// acClaudeImage is what a sandbox for Claude boots from on the ac
	// provider unless --image says otherwise: boxctl's claude-agent image
	// (images/claude-agent in cdalar/onctl-images), published to ghcr
	// for Apple containers, with sshd, tmux, git, gh, the GitHub
	// forwarding helpers and Claude Code baked in -- so a new sandbox
	// starts in seconds instead of installing them all. Only ac: the other
	// VM providers take their cloud's images, not OCI ones.
	acClaudeImage = "ghcr.io/cdalar/claude-agent:latest"
	// claudeGoImage and acClaudeGoImage are claude-agent plus Go and gcc
	// (images/claude-agent-go), for a project with a go.mod: Claude
	// builds and tests it without installing Go first.
	claudeGoImage   = "claude-agent-go"
	acClaudeGoImage = "ghcr.io/cdalar/claude-agent-go:latest"
	// claudeReadyTimeout bounds waiting for a new or resumed box to boot.
	claudeReadyTimeout = 3 * time.Minute
	// claudeDefaultIdleTTL is the idle TTL of a box created for Claude.
	// The reaper counts relayed traffic as use, and a detached Claude
	// working on its own makes none, so the server's 6h would pause it
	// mid-task.
	claudeDefaultIdleTTL = 24 * time.Hour
)

var (
	claudeBox      string
	claudeSize     string
	claudeImage    string
	claudePrompt   string
	claudeContinue bool
	claudeDetach   bool
	claudeGitHub   string
	claudeIdle     time.Duration
	claudeDir      string
	claudeHandoff  string
	// claudeConversation is --conversation: a directory of conversations
	// saved from a box (conversation.go), the newest of which the agent
	// resumes on this run's box; claudeWork is --work, a directory of work
	// saved from a box, put back on this run's clone.
	claudeConversation string
	claudeWork         string
	claudeWorkspace    string
	claudeOwnBox       bool
	claudeForce        bool
	claudeAuth         string
)

var claudeCmd = &cobra.Command{
	Use:     "agent [-- agent-args...]",
	Aliases: []string{"claude"},
	Short:   "Run a coding agent on a box, with this project on it",
	Long: `Runs a coding agent on a box instead of on this machine: Claude Code, or
OpenCode with --agent opencode. A run makes a box, puts the project on it,
starts the agent there, and brings the work back when the agent exits.

The project is a repository cloned onto a new branch (--repo, or this
directory's origin), or this directory copied. Attached, you work with the
agent in your terminal, and detaching (Ctrl-q) leaves it running. A task
for it to carry out without you goes on the Board: onctl board add, then
onctl board start.

  onctl agent                                    # a new box, deleted when the agent exits
  onctl agent --keep                             # the project's own box, kept
  onctl agent --repo owner/name                  # no local copy: the repository cloned on a box
  onctl agent --repo owner/name --pr 7           # on an open pull request's branch
  onctl agent --box <name> --continue            # carry on with a session
  onctl agent --project owner/shop-project       # all of a project's repositories
  onctl -p fc agent --egress proxy               # the box reaches only this host's proxy
  onctl agent --llm-base-url http://host:8080    # an LLM server of your own
  onctl agent -- --model opus                    # arguments for the agent itself

Log in once with onctl agent login, or on the box with /login. The agent
gets this machine's GitHub token in its environment (--github), so it
can push and open pull requests with nobody attached.

Everything else: https://onctl.sh/docs/agent`,
	RunE: runClaude,
}

func init() {
	claudeCmd.PersistentFlags().StringVar(&claudeBox, "box", "", "box to use, kept after the run (default: claude-<project directory name> with --keep and for ls/fetch/push; otherwise a new box of the run's own)")
	claudeCmd.Flags().BoolVarP(&claudeKeep, "keep", "k", false, "use the project's own box, claude-<project>, and keep it -- instead of a new box deleted when the agent exits (--box, --detach and --workspace keep it too)")
	claudeCmd.PersistentFlags().StringVar(&claudeDir, "dir", "", "project directory (default: the git repository, or directory, you're in)")
	claudeCmd.Flags().BoolVar(&claudeContinue, "continue", false, "carry on with the last conversation on the box (--box, --keep or --repo names it): the box is resumed if it's paused, never made anew, and the agent started again if it isn't running")
	claudeCmd.Flags().StringVar(&claudeHandoff, "handoff", "", "continue this local Claude Code session (its ID) on the box")
	claudeCmd.Flags().StringVar(&claudeConversation, "conversation", "", "continue the conversation saved in this directory from a box that is gone (the Board does, from ~/.onctl/conversations/<box>)")
	claudeCmd.Flags().StringVar(&claudeWork, "work", "", "put the work saved in this directory from a box that is gone back on the clone: its branch, unpushed commits and uncommitted changes (the Board does, from ~/.onctl/work/<box>)")
	claudeCmd.PersistentFlags().StringVarP(&claudeWorkspace, "workspace", "w", "", "work in a workspace of its own, in parallel: a worktree (<dir>@<name>, branch <name>) and the agent on the box")
	claudeCmd.PersistentFlags().BoolVar(&claudeOwnBox, "own-box", false, "with --workspace: give the workspace a box of its own (claude-<project>-<name>) instead of a worktree")
	claudeCmd.Flags().StringVar(&claudeAuth, "claude-auth", claudeAuthAuto, "how Claude on the box logs in: auto (the token onctl agent login saved, else /login), token, login or api-key")
	_ = claudeCmd.RegisterFlagCompletionFunc("claude-auth", cobra.FixedCompletions([]string{claudeAuthAuto, claudeAuthToken, claudeAuthLogin, claudeAuthAPIKey}, cobra.ShellCompDirectiveNoFileComp))
	claudeCmd.Flags().StringVarP(&claudeSize, "size", "s", "", "size of a box created for this: a box's small, medium or large; <vcpus>vcpu-<MiB>mb on fc, ch and ac; a cloud's VM type (default the one Settings names, agent.<provider>Size in onctl.yaml, else "+claudeDefaultSize+", "+microVMDefaultSize+" on fc, ch and ac, or the cloud's own)")
	_ = claudeCmd.RegisterFlagCompletionFunc("size", completeSizes)
	claudeCmd.Flags().StringVarP(&claudeImage, "image", "i", claudeDefaultImage, "image of a box created for this (another provider: its VM image; default the one Settings names, agent.<provider>Image in onctl.yaml, else the provider's own)")
	// No -p shorthand: in onctl that is the global --provider.
	claudeCmd.Flags().StringVar(&claudePrompt, "prompt", "", "first message for a newly started agent")
	// The Board's way to hand a task's text over: a session started here
	// gets no first message (docs/plans/one-kind-of-session.md).
	_ = claudeCmd.Flags().MarkHidden("prompt")
	claudeCmd.Flags().BoolVarP(&claudeDetach, "detach", "d", false, "start the agent on the box without attaching to it")
	claudeCmd.Flags().BoolVarP(&claudeForce, "force", "f", false, "copy a project directory even if it isn't a git repository")
	claudeCmd.Flags().StringVar(&claudeGitHub, "github", githubEnv, "GitHub credentials for the box: env (this machine's token, in the agent's environment), forward (lent while attached), store (kept on the box's disk) or off")
	_ = claudeCmd.RegisterFlagCompletionFunc("github", cobra.FixedCompletions([]string{githubEnv, githubForward, githubStore, githubOff}, cobra.ShellCompDirectiveNoFileComp))
	claudeCmd.Flags().DurationVar(&claudeIdle, "idle-ttl", claudeDefaultIdleTTL, "pause the box after this long unused, 10m to 720h (set on a new box, or on an existing one when given; boxes only)")
	claudeCmd.PersistentFlags().StringVar(&muxArg, "mux", defaultMux(), "what keeps the agent running on the box between attaches: herdr (herdr.dev, installed on the box the first time), or tmux. "+muxEnv+" sets the default; a box keeps the one its sessions started in")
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
	case githubEnv, githubForward, githubStore, githubOff:
	default:
		return fmt.Errorf("--github must be %s, %s, %s or %s", githubEnv, githubForward, githubStore, githubOff)
	}
	if err := checkConversation(); err != nil {
		return err
	}
	if err := checkWork(); err != nil {
		return err
	}
	if err := checkContinue(); err != nil {
		return err
	}
	// The size: --size's, else Settings' for the provider, else the
	// default (boxSize); the image the same way, below (boxImage). On a
	// VM the box image's credential helper and gh wrapper do the
	// forwarding; whether the VM has them is settled once it's up
	// (resolveVMGitHub).
	claudeSize = boxSize(claudeSize, cmd.Flags().Changed("size"))
	if err := projectPathFlag(); err != nil {
		return err
	}
	if claudeProject != "" {
		if err := resolveProject(cmd.Context()); err != nil {
			return err
		}
	}
	claudeImage = boxImage(claudeImage, cmd.Flags().Changed("image"), func() bool { return projectHasGoMod(cmd.Context()) })
	if len(claudeRepos) > 0 || claudeProject != "" || claudeBootstrap || claudePR != 0 {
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
	h, err := useHarness(ctx, claudeHarnessArg, &o)
	if err != nil {
		return err
	}
	if err := useRunModel(&o, h); err != nil {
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
	if _, err := auditRunStart(o); err != nil {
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
	for flag, set := range map[string]bool{"--prompt": claudePrompt != "", "--handoff": claudeHandoff != "", "--pr": claudePR != 0, "--bootstrap": claudeBootstrap} {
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
	if claudeConversation != "" {
		o.Handoff, o.HandoffFrom = boxrun.LatestConversation(claudeConversation), claudeConversation
	}
	o.Work = claudeWork
	if o.GitHub == boxrun.GitHubEnv {
		o.GitHubToken = hostGitHubToken // never asks: a run without one goes on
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
