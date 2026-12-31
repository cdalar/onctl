package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// GitHubMode is how the agent on a box gets GitHub credentials.
//
//   - GitHubEnv: this machine's token (Options.GitHubToken) is in the
//     agent's environment on the box, as GH_TOKEN, and git there asks gh
//     for it. It is never written to the box's disk, and it works while
//     nobody is attached.
//   - GitHubForward: while you're attached, a server here answers the
//     box's requests for a token with `gh auth token`, over a Unix socket
//     the attach's ssh forwards to the box. The claude-agent image's git
//     credential helper and gh wrapper read it per call, so the token is
//     never stored on the box and stops working when you detach.
//   - GitHubStore: for work that has to go on while you're not attached.
//     A token from Options.GitHubToken -- ideally a fine-grained one for
//     just this repository -- is logged in to the box's gh, which also
//     becomes git's credential helper there, until the box is destroyed.
//   - GitHubOff: nothing.
type GitHubMode string

const (
	GitHubEnv     GitHubMode = "env"
	GitHubForward GitHubMode = "forward"
	GitHubStore   GitHubMode = "store"
	GitHubOff     GitHubMode = "off"
)

// ForwardHelpersCheck tells whether a box has the claude-agent image's
// GitHub forwarding helpers (git-credential-boxctl and the gh wrapper
// beside it).
const ForwardHelpersCheck = "test -x /usr/local/bin/git-credential-boxctl"

// Options is one run: a project here (or a GitHub repository cloned on
// the box), its box, and the agent started there.
type Options struct {
	// Dir is the project here. With Repo it's "", and the project is
	// RepoDir(Repo) on the box.
	Dir string
	// DirSet: Dir was named (--dir), rather than where the CLI runs.
	// Without it, --box naming a --repo box runs in that box's project.
	DirSet bool
	// Repos are owner/name, cloned on the box from GitHub instead of a
	// project from here: one at RepoDir, several side by side in
	// RepoWorkspace (RepoDirs), each on Branch.
	Repos []string
	// Box is the box's name; "" for BoxName of the project.
	Box string
	// Create makes the box when it isn't there; without it that's
	// ErrNoBox (fetch, push, ls).
	Create bool
	Spec   BoxSpec
	// Workspace is a workspace of the project, in a worktree beside it; ""
	// for the project's own checkout.
	Workspace string
	// Branch is what a clone of the project is checked out on, new --
	// unless BranchExists: then it's the repositories' own (a pull
	// request's), cloned as it is.
	Branch       string
	BranchExists bool
	// Agent is what runs; nil for Claude.
	Agent *Agent
	// Mux is the multiplexer for a box that has none yet. A box keeps the
	// one its sessions started in, unless MuxSet (the user named one):
	// then a run is refused while sessions run in the other.
	Mux    Multiplexer
	MuxSet bool
	// GitHub is the credentials mode; GitHubSet says it was asked for,
	// which makes the message when a VM can't forward more pointed.
	GitHub    GitHubMode
	GitHubSet bool
	// GitHubToken is the token for GitHubStore: the CLI asks for it, or
	// takes it from its environment. repo is owner/name, for what to say.
	GitHubToken func(box, repo string) (string, error)
	// AzureDevOps, unless nil, is the login kept on the box for the run's
	// Azure DevOps repositories.
	AzureDevOps *AzureDevOpsLogin
	// GitHubLog is where the token server logs what it gave out.
	GitHubLog string
	// Env is the agent's environment, a sourceable file (its credentials),
	// and APIKey an API key in it, to pre-approve.
	Env, APIKey string
	// Provide, unless nil, puts the agent's binary on the box from here,
	// before the box would install it itself: one that can't download it.
	Provide func(ctx context.Context, box *SSH) error
	// Configure, unless nil, puts the CLI's own agent configuration on
	// the box (boxctl's harness), on top of yours: it runs once
	// CopyClaudeConfig is done, so it wins where they overlap. Its error
	// ends Prepare -- an agent isn't started without the rules it was
	// meant to have.
	Configure func(ctx context.Context, box *SSH) error
	// NewSession, unless nil, runs when the agent is about to start in a
	// new session, not one already running there: the CLI's own steps for
	// it (a model chosen, and the box labelled with it). What it returns
	// goes before Args.
	NewSession func(ctx context.Context) ([]string, error)
	// ExtraLabels go on a boxes box made for the run, on top of the
	// run's own (Spec.Labels, or RunLabels): the model it chose.
	ExtraLabels map[string]string
	// Handoff is a session here to carry on with on the box: its
	// transcript is copied, and the agent resumes it.
	Handoff string
	// HandoffFrom is where Handoff's transcript is, as SaveConversations
	// left a box's: a conversation saved from a box that is gone. Empty
	// is this machine's own ~/.claude/projects.
	HandoffFrom string
	// Work is a directory of work saved from a box that is gone
	// (SaveWork): put back on a project cloned for this run, so the agent
	// finds the branch and the uncommitted changes it had there.
	Work string
	// Prompt is a new session's first message; Args are the agent's own.
	Prompt string
	Args   []string
	// Force copies a project directory that isn't a git repository.
	Force bool
	// Uploads shows a project copy's progress; nil for none.
	Uploads Uploads
	// Detach starts the agent without attaching.
	Detach bool
	// Ephemeral: the box is this run's, its work fetched and the box
	// deleted when it ends (End), or when Open fails.
	Ephemeral bool
	// Command is the agent's command as the user runs it ("onctl agent",
	// "onctl -p hetzner agent"), and Destroy the one that deletes a box
	// ("onctl destroy"), for the hints in what's said. AttachHint, when
	// set, is the command that comes back to this run, in place of
	// Command's --box form (--repo has its own).
	Command, Destroy, AttachHint string
	// AttachArgs are the flags the hint needs besides, to come back to
	// this run's agent and not to the default one.
	AttachArgs []string
	// LoginHint is said when a new session starts with no Env: how to log
	// the agent in.
	LoginHint string
	// Progress gets the lines the run says as it goes; nil for none.
	Progress io.Writer
	// Terminal is the attach's.
	Terminal Stdio
}

// Session is one run's box, reached over ssh, with the project on it (or
// to go there).
type Session struct {
	o     Options
	boxes Boxes
	// Name is the box's, Dir the project's (on the box, too), Box ssh to it
	// and Mux the multiplexer its sessions run in.
	Name, Dir string
	Box       *SSH
	Mux       Multiplexer
	// NeedsCopy: the project isn't on the box yet.
	NeedsCopy bool
	// RepoDirs are where Repos are cloned on the box.
	RepoDirs []string
	// Created: Open made the box.
	Created bool
	// Workspace is the run's, once Prepare has made it.
	Workspace  Workspace
	ephemeral  bool
	transcript string
	// githubEnv is GitHubEnv's token, as the shell lines that export it.
	githubEnv string
}

func (o *Options) agent() *Agent {
	if o.Agent == nil {
		return Claude
	}
	return o.Agent
}

// Open finds the box -- resumed, or made when Create is set -- reaches it
// over ssh, and checks it holds this project and no other. A handoff's
// transcript is found first, so a missing one fails before any box is
// touched; so does an ephemeral run's box, deleted again when Open fails.
func Open(ctx context.Context, b Boxes, o Options) (*Session, error) {
	if o.Mux == nil {
		m, err := MuxNamed(o.agent().Mux)
		if err != nil {
			return nil, err
		}
		o.Mux = m
	}
	s := &Session{o: o, boxes: b, Dir: o.Dir, Name: o.Box, Mux: o.Mux, ephemeral: o.Ephemeral}
	if len(o.Repos) > 0 {
		s.RepoDirs, s.Dir = RepoDirs(o.Repos)
	}
	if s.Name == "" {
		s.Name = BoxName(s.Dir)
	}
	if o.Handoff != "" {
		from := o.HandoffFrom
		if from == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, err
			}
			from = filepath.Join(home, ".claude", "projects")
		}
		var err error
		if s.transcript, err = FindTranscript(from, o.Handoff); err != nil {
			return nil, err
		}
	}
	// An ephemeral run's box is new, so its project will be copied: one
	// that can't be is refused before a box is made for it.
	if o.Ephemeral && len(o.Repos) == 0 {
		if err := CheckCopy(s.Dir, o.Force); err != nil {
			return nil, err
		}
	}
	if err := s.open(ctx); err != nil {
		if o.Ephemeral {
			s.discardIfMade()
		}
		return nil, err
	}
	return s, nil
}

func (s *Session) open(ctx context.Context) error {
	spec := s.o.Spec
	if spec.Labels == nil {
		spec.Labels = s.labels()
	}
	if len(s.o.ExtraLabels) > 0 {
		spec.Labels = maps.Clone(spec.Labels)
		maps.Copy(spec.Labels, s.o.ExtraLabels)
	}
	box, created, err := s.boxes.Open(ctx, s.Name, spec, s.o.Create)
	if err != nil {
		return err
	}
	s.Created = created
	if err := box.Run(ctx, "true", nil); err != nil {
		box.Close()
		return fmt.Errorf("can't ssh into %s: %w", s.Name, err)
	}
	needsCopy, boxMux, err := CheckProject(ctx, box, s.Dir)
	var other *OtherProjectError
	if errors.As(err, &other) && s.o.Box != "" && !s.o.DirSet && BoxOnlyProject(other.Project) {
		// A --repo box: its clone exists only on the box, so there's no
		// directory here to run from. --box alone means that one.
		s.Dir, needsCopy, err = other.Project, false, nil
	}
	if err == nil {
		err = s.useBoxMux(ctx, box, boxMux)
	}
	if err == nil && needsCopy && s.o.Create && len(s.o.Repos) == 0 && !s.o.Ephemeral {
		err = CheckCopy(s.Dir, s.o.Force)
	}
	if err != nil {
		box.Close()
		return err
	}
	s.Box, s.NeedsCopy = box, needsCopy
	return nil
}

// useBoxMux makes the box's multiplexer -- the one its sessions were
// started in, recorded on it by Multiplexer.Start -- the run's, unless
// MuxSet: then it's refused while any session runs in the other one.
// Not just this run's: starting would move the record, and later runs
// would look for the others in the wrong multiplexer -- ls shows them
// stopped, and attaching starts a second agent beside one. A box with no
// record (nothing started yet, or from before the record) takes Mux --
// except that, unless MuxSet, a tmux session of this workspace already
// running there (from before herdr was the default) is attached rather
// than started again in herdr beside it.
func (s *Session) useBoxMux(ctx context.Context, box *SSH, name string) error {
	if name == "" && !s.o.MuxSet && s.Mux.Name() != "tmux" {
		t := Tmux{}
		if box.Run(ctx, t.Running(NewWorkspace(s.Dir, s.o.Workspace)), nil) == nil {
			s.Mux = t
		}
		return nil
	}
	if name == "" || name == s.Mux.Name() {
		return nil
	}
	other, err := MuxNamed(name)
	if err != nil {
		return nil // a newer onctl's: nothing this one can do with it
	}
	if !s.o.MuxSet {
		s.Mux = other
		return nil
	}
	out, err := box.Output(ctx, other.List())
	if err != nil {
		return fmt.Errorf("listing %s sessions on %s: %w", name, box.Name, err)
	}
	if running := Sessions(other, string(out)); len(running) > 0 {
		return fmt.Errorf("%s is running in %s on %s (%s) -- use --mux %s, or quit them first", s.o.agent().Title, name, box.Name, strings.Join(running, ", "), name)
	}
	return nil
}

// Prepare gets the box ready for the agent: the agent and multiplexer
// installed, a stored GitHub token, the project copied or cloned there
// if it isn't yet, the workspace's worktree, and your agent
// configuration and git identity. What doesn't need the project runs
// while it's copied, over the same shared ssh connection -- except that
// a VM from a plain image has no git until the setup has run, so on one
// the setup comes first.
func (s *Session) Prepare(ctx context.Context) error {
	a := s.o.agent()
	if s.ephemeral {
		if len(s.o.Repos) > 0 {
			say(s.o.Progress, "Ephemeral: %s is deleted when %s exits, unless it has work that isn't pushed to GitHub (--keep keeps a box).", s.Name, a.Title)
		} else {
			say(s.o.Progress, "Ephemeral: %s is deleted when %s exits, after its work is fetched here as box/* (--keep keeps a box).", s.Name, a.Title)
		}
	}
	s.resolveGitHub(ctx)
	_, vm := s.boxes.(interface{ Provider() string })
	setup := func() error {
		if s.o.Provide != nil {
			if err := s.o.Provide(ctx, s.Box); err != nil {
				return fmt.Errorf("putting %s on %s: %w", a.Product, s.Name, err)
			}
		}
		if err := s.Box.Run(ctx, a.SetupScript(s.Mux), nil); err != nil {
			return fmt.Errorf("installing %s on %s: %w", a.Product, s.Name, err)
		}
		return nil
	}
	if vm {
		if err := setup(); err != nil {
			return err
		}
	}
	// Before the project: a clone of a private repository needs the token.
	if s.o.GitHub == GitHubStore {
		repo := strings.Join(s.o.Repos, ", ")
		if repo == "" {
			repo = GitHubRepo(s.Dir)
		}
		if err := s.storeGitHubToken(ctx, repo); err != nil {
			return err
		}
	}
	if s.o.AzureDevOps != nil {
		if err := StoreAzureDevOpsLogin(ctx, s.Box, *s.o.AzureDevOps); err != nil {
			return err
		}
		say(s.o.Progress, "Stored the Azure DevOps login on %s.", s.Name)
	}
	s.Workspace = NewWorkspace(s.Dir, s.o.Workspace)
	s.Workspace.Ephemeral = s.ephemeral

	var wg sync.WaitGroup
	var setupErr, configureErr error
	alongside := []func(){
		func() {
			// No bar of its own: the project's has the line.
			if err := CopyClaudeConfig(ctx, s.Box, s.o.Progress, nil); err != nil {
				say(s.o.Progress, "warning: couldn't copy your Claude configuration: %v", err)
			}
			if s.o.Configure != nil {
				configureErr = s.o.Configure(ctx, s.Box)
			}
		},
		func() {
			// With Repo, "": git reads your global identity from wherever
			// this runs.
			if err := CopyGitIdentity(ctx, s.Box, s.o.Dir, s.o.Progress); err != nil {
				say(s.o.Progress, "warning: couldn't set your git identity on %s: %v", s.Name, err)
			}
		},
		func() {
			if err := s.Box.Run(ctx, AgentStatusSetupScript()+StatusListenScript, nil); err != nil {
				say(s.o.Progress, "warning: couldn't set up the agent's status on %s, so the Board won't see it: %v", s.Name, err)
			}
		},
		func() {
			if err := s.Box.Run(ctx, StateScript(append([]string{s.Workspace.Dir}, s.repoTrust()...), LocalClaudeTheme(), s.o.APIKey), nil); err != nil {
				say(s.o.Progress, "warning: couldn't skip Claude's first-run setup on %s: %v", s.Name, err)
			}
		},
	}
	if !vm {
		alongside = append(alongside, func() { setupErr = setup() })
	}
	for _, f := range alongside {
		wg.Add(1)
		go func() { defer wg.Done(); f() }()
	}
	cloned := s.NeedsCopy
	err := s.putProject(ctx)
	if err == nil && cloned && s.o.Work != "" {
		// After the clone, so the work lands on it; a warning, not an
		// error, as with the conversation: the agent goes on without it.
		dirs := s.RepoDirs
		if len(dirs) == 0 {
			dirs = []string{s.Dir}
		}
		if werr := s.restoreWork(ctx, dirs); werr != nil {
			say(s.o.Progress, "warning: couldn't put the last box's work back on %s, so the agent starts from the clone: %v", s.Name, werr)
		}
	}
	if err == nil && s.Workspace.Name != "" {
		if werr := s.Box.Run(ctx, WorktreeScript(s.Dir, s.Workspace.Name), nil); werr != nil {
			err = fmt.Errorf("making the %s worktree on %s: %w", s.Workspace.Name, s.Name, werr)
		}
	}
	wg.Wait()
	if err != nil {
		return err
	}
	if configureErr != nil {
		return configureErr
	}
	return setupErr
}

// resolveGitHub settles GitHubForward on a VM (Boxes with a Provider):
// it stays where the VM has
// the box image's helpers (the claude-agent image, on ac) and becomes off
// where it doesn't -- the helpers are what the forwarded socket is for.
// Boxes always have them.
func (s *Session) resolveGitHub(ctx context.Context) {
	if s.o.GitHub == GitHubEnv {
		s.resolveGitHubEnv()
		return
	}
	vms, ok := s.boxes.(interface{ Provider() string })
	if !ok || s.o.GitHub != GitHubForward || s.Box.Run(ctx, ForwardHelpersCheck, nil) == nil {
		return
	}
	id := vms.Provider()
	if s.o.GitHubSet {
		say(s.o.Progress, "--github forward needs the box image's helpers, which this %s VM doesn't have; %s gets no GitHub credentials (--github store keeps a token there).", id, s.o.agent().Title)
	} else {
		say(s.o.Progress, "%s on %s gets no GitHub credentials (--github store keeps a token there).", s.o.agent().Title, id)
	}
	s.o.GitHub = GitHubOff
}

// resolveGitHubEnv reads this machine's token for GitHubEnv; without one
// the mode becomes off, and the run goes on.
func (s *Session) resolveGitHubEnv() {
	if s.githubEnv != "" {
		return
	}
	token := ""
	if s.o.GitHubToken != nil {
		token, _ = s.o.GitHubToken(s.Name, strings.Join(s.o.Repos, ", "))
	}
	if token == "" {
		say(s.o.Progress, "No GitHub token on this machine (gh auth login, or ONCTL_GITHUB_TOKEN), so %s on %s gets no GitHub credentials.", s.o.agent().Title, s.Name)
		s.o.GitHub = GitHubOff
		return
	}
	s.githubEnv = GitHubEnvLines(token)
}

// GitHubEnvLines are the shell lines that give a process on the box the
// token: GH_TOKEN for gh, and for git a credential helper that asks gh,
// set in the environment so nothing is written to a config file. The
// empty first value drops the helpers the image configured.
func GitHubEnvLines(token string) string {
	const key = "credential.https://github.com.helper"
	return "export GH_TOKEN=" + ShellQuote(token) + "\n" +
		"export GIT_CONFIG_COUNT=2 GIT_CONFIG_KEY_0=" + key + " GIT_CONFIG_VALUE_0= GIT_CONFIG_KEY_1=" + key + " GIT_CONFIG_VALUE_1='!gh auth git-credential'\n"
}

// runWithGitHub runs script on the box with this run's GitHub
// credentials: GitHubEnv's token read from ssh's stdin -- never on a
// command line, where ps would show it -- or GitHubForward's socket.
func (s *Session) runWithGitHub(ctx context.Context, script string) error {
	if s.githubEnv != "" {
		return s.Box.Run(ctx, `eval "$(cat)"`+"\n"+script, strings.NewReader(s.githubEnv))
	}
	extra, done := s.forwardGitHub(ctx, GitHubSocket)
	defer done()
	return s.Box.RunWith(ctx, extra, script)
}

// storeGitHubToken logs the token GitHubToken gives in to gh on the box,
// for GitHubStore.
func (s *Session) storeGitHubToken(ctx context.Context, repo string) error {
	if s.o.GitHubToken == nil {
		return errors.New("--github store needs a token")
	}
	token, err := s.o.GitHubToken(s.Name, repo)
	if err != nil {
		return err
	}
	if err := StoreGitHubToken(ctx, s.Box, token); err != nil {
		return err
	}
	say(s.o.Progress, "Stored the GitHub token on %s.", s.Name)
	return nil
}

// putProject puts the project on the box if it isn't there: a clone of
// Repo from GitHub, a clone of the project's remote, or a copy of it.
func (s *Session) putProject(ctx context.Context) error {
	if !s.NeedsCopy {
		if len(s.o.Repos) > 0 {
			if err := s.checkRepos(ctx); err != nil {
				return err
			}
			say(s.o.Progress, "%s is already on %s; working with the box's copy (it isn't cloned again).", strings.Join(s.o.Repos, ", "), s.Name)
		} else if s.o.Workspace == "" {
			say(s.o.Progress, "%s is already on %s; working with the box's copy (it isn't copied again).", s.Dir, s.Name)
			if s.o.Handoff != "" {
				say(s.o.Progress, "Your local changes since then aren't on the box: commit them and run %s push, or hand off to a fresh box with --box.", s.o.Command)
			}
		}
		return nil
	}
	switch url := CloneURL(s.o.Dir); {
	case len(s.o.Repos) > 0:
		for i, repo := range s.o.Repos {
			if err := s.cloneRepo(ctx, repo, s.RepoDirs[i]); err != nil {
				return err
			}
		}
	case url != "":
		if err := s.clone(ctx, url); err != nil {
			return err
		}
	default:
		if err := CopyProject(ctx, s.Box, s.Dir, s.o.Progress, s.o.Uploads); err != nil {
			return err
		}
	}
	if err := MarkProject(ctx, s.Box, s.Dir); err != nil {
		return err
	}
	s.NeedsCopy = false
	if len(s.o.Repos) > 0 {
		say(s.o.Progress, "On branch %s. Come back to %s with: %s", s.o.Branch, s.o.agent().Title, s.attachHint())
	}
	return nil
}

// checkRepos is for a box that already holds several repositories: every
// such box holds RepoWorkspace, whichever they are, so that says nothing
// about these. One that isn't there yet (added to a project since) is
// cloned; a directory holding another repository is refused, rather than
// worked on as if it were this one.
func (s *Session) checkRepos(ctx context.Context) error {
	if len(s.o.Repos) < 2 {
		return nil
	}
	for i, repo := range s.o.Repos {
		dir := s.RepoDirs[i]
		out, err := s.Box.Output(ctx, repoRemotesScript(dir))
		if err != nil {
			return fmt.Errorf("checking %s on %s: %w", repo, s.Name, err)
		}
		switch remotes := strings.TrimSpace(string(out)); {
		case remotes == "missing":
			if err := s.cloneRepo(ctx, repo, dir); err != nil {
				return err
			}
			say(s.o.Progress, "%s is on branch %s.", repo, s.o.Branch)
		case !hasRemote(remotes, repo):
			return fmt.Errorf("%s on %s isn't a clone of %s -- pick another box with --box", dir, s.Name, repo)
		}
	}
	return nil
}

// repoRemotesScript prints dir's remote URLs, one a line, or "missing".
func repoRemotesScript(dir string) string {
	d := ShellQuote(dir)
	return "if [ ! -e " + d + " ]; then echo missing; else git -C " + d + " remote -v | awk '{print $2}'; fi"
}

// hasRemote reports whether one of the URLs, as repoRemotesScript prints
// them, is repo's: any remote, since a fork's clone has it as upstream.
func hasRemote(urls, repo string) bool {
	want := strings.TrimSuffix(RepoCloneURL(repo), ".git")
	for _, u := range strings.Fields(urls) {
		if strings.EqualFold(strings.TrimSuffix(u, ".git"), want) {
			return true
		}
	}
	return false
}

// cloneRepo clones repo (from GitHub, or its Azure DevOps URL) to dir on
// the box, on Branch, with this machine's GitHub token for the clone
// (GitHubEnv, GitHubForward).
func (s *Session) cloneRepo(ctx context.Context, repo, dir string) error {
	say(s.o.Progress, "Cloning %s on %s...", repo, s.Name)
	url := RepoCloneURL(repo)
	script := CloneScript(url, dir, s.o.Branch)
	if s.o.BranchExists {
		script = CloneBranchScript(url, dir, s.o.Branch)
	}
	if err := s.runWithGitHub(ctx, script); err != nil {
		if s.o.GitHub == GitHubOff && s.o.AzureDevOps == nil {
			return fmt.Errorf("cloning %s on %s: %w (a private repository needs --github store, a token kept on the box)", repo, s.Name, err)
		}
		return fmt.Errorf("cloning %s on %s: %w", repo, s.Name, err)
	}
	return nil
}

// clone clones the project from url on the box, on a new Branch, lending
// it this machine's GitHub token for the clone (GitHubEnv, GitHubForward).
func (s *Session) clone(ctx context.Context, url string) error {
	say(s.o.Progress, "Cloning %s on %s...", url, s.Name)
	if err := s.runWithGitHub(ctx, CloneScript(url, s.Dir, s.o.Branch)); err != nil {
		if s.o.GitHub == GitHubOff && s.o.AzureDevOps == nil {
			return fmt.Errorf("cloning %s on %s: %w (a private repository needs --github store, a token kept on the box)", url, s.Name, err)
		}
		return fmt.Errorf("cloning %s on %s: %w", url, s.Name, err)
	}
	say(s.o.Progress, "On branch %s.", s.o.Branch)
	return nil
}

// attachHint is the command that comes back to this run.
func (s *Session) attachHint() string {
	hint := s.o.AttachHint
	if hint == "" {
		hint = s.o.Command + " --box " + s.Name
		if s.Workspace.Name != "" {
			hint += " --workspace " + s.Workspace.Name
		}
	}
	return strings.Join(append([]string{hint}, s.o.AttachArgs...), " ")
}

// repoTrust is the clones the agent is trusted in beside its own
// directory: each of several repositories, which it may cd into.
func (s *Session) repoTrust() []string {
	if len(s.RepoDirs) < 2 {
		return nil
	}
	return s.RepoDirs
}

// labels are what a box made for this run is labelled with
// (RunLabels): an ephemeral run's box, the project's own, or one with
// repositories cloned from GitHub.
func (s *Session) labels() map[string]string {
	kind, project, repos := RunBox, s.Dir, s.o.Repos
	switch {
	case len(repos) > 0:
		kind, project = RunRepo, ""
	case s.ephemeral:
		kind = RunSession
	}
	branch := s.o.Branch
	if len(repos) == 0 {
		if r := GitHubRepo(s.Dir); r != "" {
			repos = []string{r}
		}
		// The branch is made only when the project is cloned; a copy
		// stays on whatever it's on.
		if CloneURL(s.Dir) == "" {
			branch = ""
		}
	}
	return RunLabels(kind, s.o.agent().Name, project, repos, branch)
}

// Running reports whether the workspace's agent is running on the box.
func (s *Session) Running(ctx context.Context) bool {
	return s.Box.Run(ctx, s.Mux.Running(s.Workspace), nil) == nil
}

// Reattach reports whether the workspace's agent is running on the box
// already, and if so readies the session for Start to attach to it: there
// is nothing to Prepare, and doing it would reset what the agent said it
// is doing.
func (s *Session) Reattach(ctx context.Context) bool {
	ws := s.Workspace
	s.Workspace = NewWorkspace(s.Dir, s.o.Workspace)
	if s.NeedsCopy || !s.Running(ctx) {
		s.Workspace = ws
		return false
	}
	s.resolveGitHub(ctx)
	return true
}

// Start starts the agent in the workspace -- or comes back to the one
// running there -- and attaches to it, returning when you detach or it
// exits; with Detach it returns once it's started. A handoff resumes its
// session there, in a new one. An ephemeral run detached from with the
// agent still running keeps its box.
func (s *Session) Start(ctx context.Context) error {
	a, ws := s.o.agent(), s.Workspace
	args := s.o.Args
	running := s.Running(ctx)
	if s.o.Handoff != "" {
		if running {
			return fmt.Errorf("a %s session is already running there -- attach with %s and quit it, then hand off again", a.Title, s.attachHint())
		}
		if err := CopyTranscript(ctx, s.Box, ws.Dir, s.transcript, s.o.Handoff, s.o.Progress); err != nil {
			return err
		}
		args = append([]string{"--resume", s.o.Handoff}, args...)
	}
	err := s.start(ctx, running, args)
	if err == nil && s.ephemeral && !s.o.Detach {
		// Detaching (Ctrl-q, in herdr and in tmux) returns here
		// with the agent still running -- maybe mid-task -- so the box
		// isn't this run's to end: kept, work and all.
		sctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if s.Running(sctx) {
			s.ephemeral = false
			if _, ok := s.Mux.(Herdr); ok {
				// Its pane would still stop herdr's server when the agent
				// exits, and the box's other sessions with it.
				if err := s.Box.Run(sctx, "rm -f "+ShellQuote(HerdrStopFile(ws)), nil); err != nil {
					say(s.o.Progress, "warning: couldn't keep herdr's server past this session on %s: %v", s.Name, err)
				}
			}
			say(s.o.Progress, "%s is still running on %s, so it's kept -- attach with: %s", a.Title, s.Name, s.attachHint())
		}
	}
	return err
}

func (s *Session) start(ctx context.Context, running bool, args []string) error {
	a, ws := s.o.agent(), s.Workspace
	if running {
		if s.o.Prompt != "" || len(args) > 0 {
			say(s.o.Progress, "%s is already running there; attaching to it (--prompt and %s arguments only apply to a new session).", a.Title, a.Bin)
		}
	} else {
		if s.o.NewSession != nil {
			more, err := s.o.NewSession(ctx)
			if err != nil {
				return err
			}
			args = append(more, args...)
		}
		if s.o.Env == "" && s.o.LoginHint != "" {
			say(s.o.Progress, "%s", s.o.LoginHint)
		}
		if err := StageEnv(ctx, s.Box, ws, s.o.Env+s.githubEnv); err != nil {
			return fmt.Errorf("passing %s its credentials: %w", a.Title, err)
		}
	}
	line := ws.CommandLine(a, s.o.Prompt, args)
	if s.o.Detach {
		if !running {
			if err := s.Box.Run(ctx, s.Mux.Start(ws, line, true), nil); err != nil {
				return fmt.Errorf("starting %s on %s: %w", a.Title, s.Name, err)
			}
		}
		say(s.o.Progress, "%s is running on %s; attach with: %s", a.Title, s.Name, s.attachHint())
		return nil
	}
	extra, done := s.forwardGitHub(ctx, ws.GHSocket)
	defer done()
	command := s.Mux.Start(ws, line, false)
	err := s.Box.Attach(ctx, command, extra, s.o.Terminal)
	for errors.Is(err, ErrConnectionLost) {
		// The connection dropped under the attach (on a train, through a
		// tunnel); the agent runs in a multiplexer, so it never noticed.
		// Attach again once the box answers, while the session runs.
		running, werr := s.awaitBox(ctx)
		if werr != nil {
			// Given up on (Ctrl-C): the session is still running there,
			// so an ephemeral box isn't this run's to end.
			s.ephemeral = false
			return fmt.Errorf("lost the connection to %s, where %s is still running -- attach again with: %s", s.Name, a.Title, s.attachHint())
		}
		if !running {
			say(s.o.Progress, "%s ended on %s while the connection was down.", a.Title, s.Name)
			return nil
		}
		say(s.o.Progress, "Reconnected to %s.", s.Name)
		if extra != nil {
			// The dropped connection's forward left its socket behind.
			_ = s.Box.Run(ctx, "rm -f "+ShellQuote(ws.GHSocket), nil)
		}
		err = s.Box.Attach(ctx, command, extra, s.o.Terminal)
	}
	return err
}

// reconnectProbeTimeout bounds one check whether the box is reachable
// again, so a connection that hangs rather than fails is retried;
// ReconnectMaxDelay caps the wait between checks. Variables for tests.
var (
	reconnectProbeTimeout = 20 * time.Second
	reconnectMaxDelay     = 15 * time.Second
	reconnectFirstDelay   = time.Second
)

// awaitBox waits until the box can be reached again and reports whether
// the workspace's agent is still running there. It stops waiting only
// when ctx is cancelled.
func (s *Session) awaitBox(ctx context.Context) (bool, error) {
	// The shared connection rode the same network: start a new one.
	s.Box.Close()
	say(s.o.Progress, "Lost the connection to %s -- reconnecting (Ctrl-C to stop)...", s.Name)
	delay := reconnectFirstDelay
	for {
		probe, cancel := context.WithTimeout(ctx, reconnectProbeTimeout)
		running, err := s.Box.Reachable(probe, s.Mux.Running(s.Workspace))
		cancel()
		if err == nil {
			return running, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(delay):
		}
		delay = min(2*delay, reconnectMaxDelay)
	}
}

// forwardGitHub lends this machine's GitHub token to the box for one ssh
// connection -- an attach, or the clone before it -- as the ssh arguments
// that carry the socket there; done takes the socket away again and says
// what was used. Unless GitHubForward (and a token server to serve it),
// extra is nil and done does nothing.
func (s *Session) forwardGitHub(ctx context.Context, socket string) (extra []string, done func()) {
	if s.o.GitHub != GitHubForward {
		return nil, func() {}
	}
	return ForwardGitHub(ctx, s.Box, s.Name, socket, s.o.GitHubLog, s.o.Progress)
}

// ForwardGitHub is forwardGitHub for any ssh connection to the box name
// reached by b: also the Board's and the tui's attach, which don't go
// through a Session. logPath is where the token server logs what it
// gave out ("" for nowhere), progress where done says it (nil for
// nowhere).
func ForwardGitHub(ctx context.Context, b *SSH, name, socket, logPath string, progress io.Writer) (extra []string, done func()) {
	srv, err := StartTokenServer(name, logPath)
	if err != nil {
		say(progress, "warning: not forwarding GitHub credentials: %v", err)
		return nil, func() {}
	}
	// A socket a dropped connection left behind would stop sshd binding
	// the new one on an image without StreamLocalBindUnlink.
	_ = b.Run(ctx, "rm -f "+ShellQuote(socket), nil)
	return []string{"-R", socket + ":" + srv.Socket}, func() {
		// Without the socket the box's helpers say "attach to forward",
		// rather than failing to reach a stale one.
		_ = b.Run(context.Background(), "rm -f "+ShellQuote(socket), nil)
		if given, refused := srv.Close(); given+refused > 0 && progress != nil {
			_, _ = fmt.Fprintf(progress, "%s used your GitHub token %d time(s)", name, given)
			if refused > 0 {
				_, _ = fmt.Fprintf(progress, ", %d refused", refused)
			}
			if logPath != "" {
				_, _ = fmt.Fprintf(progress, " (%s)", logPath)
			}
			_, _ = fmt.Fprintln(progress, ".")
		}
	}
}

// End closes the ssh to the box and, for an ephemeral run, fetches its
// work here and deletes it. It runs on a context of its own: the run's
// may have been cancelled by Ctrl-C.
func (s *Session) End() {
	discard := false
	if s.ephemeral {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		if len(s.o.Repos) > 0 {
			discard = s.repoWorkPushed(ctx)
		} else {
			discard = s.saveWork(ctx)
		}
		cancel()
	}
	s.Box.Close()
	if discard {
		s.discard()
	}
}

// saveWork fetches the box's branches and uncommitted work as box/*, if
// the project is a git repository that made it onto the box. It reports
// whether the box can go: not when there was work to fetch and fetching
// it failed.
func (s *Session) saveWork(ctx context.Context) bool {
	if s.NeedsCopy || exec.CommandContext(ctx, "git", "-C", s.Dir, "rev-parse", "--git-dir").Run() != nil {
		return true
	}
	say(s.o.Progress, "Fetching %s's work...", s.Name)
	err := EnsureRemote(ctx, s.Box, s.Dir)
	if err == nil {
		err = Fetch(ctx, s.Box, s.Dir, s.o.Progress)
	}
	if err != nil {
		say(s.o.Progress, "Couldn't fetch %s's work (%v), so it's kept: get it with %s fetch --box %s, then %s %s.",
			s.Name, err, s.o.Command, s.Name, s.o.Destroy, s.Name)
		return false
	}
	return true
}

// repoWorkPushed reports whether an ephemeral Repo run's box can go: the
// agent has quit, and nothing in the clone is only on the box -- no
// uncommitted or stashed changes, no commit that isn't on a
// remote-tracking branch. Whether a pull request was opened doesn't
// matter; one can be opened from a pushed branch any time. There's no
// checkout here to fetch into, so otherwise the box is kept.
func (s *Session) repoWorkPushed(ctx context.Context) bool {
	if s.Running(ctx) {
		say(s.o.Progress, "%s is still running on %s, so it's kept -- attach with: %s", s.o.agent().Title, s.Name, s.attachHint())
		return false
	}
	out, err := s.Box.Output(ctx, UnpushedScript(s.RepoDirs))
	if err != nil {
		say(s.o.Progress, "Couldn't check %s for work that isn't on GitHub (%v), so it's kept: %s %s when you're done with it.", s.Name, err, s.o.Destroy, s.Name)
		return false
	}
	if left := strings.TrimSpace(string(out)); left != "" {
		say(s.o.Progress, "%s has work that isn't on GitHub, so it's kept:\n  %s\nPush it from %s, or %s %s to drop it.",
			s.Name, strings.ReplaceAll(left, "\n", "\n  "), s.attachHint(), s.o.Destroy, s.Name)
		return false
	}
	return true
}

// UnpushedScript prints a line for each thing in dirs that is only on
// the box. It reads remote-tracking refs as the last push or fetch left
// them, without asking GitHub: once you've detached there may be no
// credentials to ask with, and a push updates them anyway. A dir that
// was never cloned (setup failed first) is skipped.
func UnpushedScript(dirs []string) string {
	quoted := make([]string, len(dirs))
	for i, d := range dirs {
		quoted[i] = ShellQuote(d)
	}
	return `for d in ` + strings.Join(quoted, " ") + `; do
  [ -d "$d/.git" ] || continue
` + unpushedIn + `
done`
}

// unpushedIn is UnpushedScript's lines for the clone in $d.
const unpushedIn = `  ( cd "$d" || exit
    [ -z "$(git status --porcelain)" ] || echo "$d: uncommitted changes"
    [ -z "$(git stash list)" ] || echo "$d: stashed changes"
    git for-each-ref --format='%(refname:short)' refs/heads | while read -r b; do
      n=$(git rev-list --count "refs/heads/$b" --not --remotes=origin)
      [ "$n" = 0 ] || echo "$d: $n commit(s) on $b not pushed"
    done )`

// unpushedCountScript prints how many things in the project at $d -- a
// clone, or a directory of clones -- are only on the box, as
// UnpushedScript counts them. A project with no clone, or one git can't
// read, counts as one: what it holds is nowhere else.
const unpushedCountScript = `( p=$d; found=
for d in "$p" "$p"/*/; do
  [ -d "$d/.git" ] || continue
  found=1
  git -C "$d" rev-parse HEAD >/dev/null 2>&1 || { echo "$d: unreadable"; continue; }
` + unpushedIn + `
done
[ -n "$found" ] || echo "$p: not a clone" ) 2>/dev/null | wc -l | tr -d ' '`

// unpushedLine is StatusScript's line of it. The space after $( matters:
// "$((" starts arithmetic.
const unpushedLine = `echo "unpushed=$( ` + unpushedCountScript + ` )"`

// discard deletes this run's box.
func (s *Session) discard() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	say(s.o.Progress, "Deleting %s...", s.Name)
	if err := s.boxes.Destroy(ctx, s.Name); err != nil {
		say(s.o.Progress, "Couldn't delete %s: %v -- delete it with %s %s", s.Name, err, s.o.Destroy, s.Name)
		return
	}
	say(s.o.Progress, "Deleted %s.", s.Name)
}

// discardIfMade deletes the box if it exists: for a run that failed
// before it knew whether making the box got that far.
func (s *Session) discardIfMade() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	list, err := s.boxes.List(ctx)
	if err != nil {
		return
	}
	for _, b := range list {
		if b.Name == s.Name {
			s.discard()
			return
		}
	}
}
