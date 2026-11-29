package run

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	// MainSession is the main checkout's session in the multiplexer; a
	// worktree's is claudeSession-<name>.
	MainSession = "claude"
	// GitHubSocket is where the image's GitHub helpers look for the
	// main session's forwarded socket.
	GitHubSocket = "/root/.boxctl/gh.sock"
)

// A workspace on a box: the project's main checkout, or a git worktree
// of its own beside it (`--workspace auth` -> <dir>@auth, on branch
// auth), so several Claudes can work on one project at once without
// touching each other's files. Each runs in a session of its own in the
// box's multiplexer (mux: tmux, or herdr) and gets its own GitHub
// socket, so attaching to one never takes the other's forwarding away.

var WorkspaceNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,29}$`)

type Workspace struct {
	Name     string // "" for the main checkout
	Dir      string // where Claude runs on the box
	Session  string // its session in the multiplexer: claude, claude-<name> for a worktree
	GHSocket string // where its GitHub forwarding lands on the box
	// ephemeral: the box is this run's, deleted when Claude exits -- so
	// the session must end with Claude (mux.Start), not outlive it.
	Ephemeral bool
}

func NewWorkspace(project, name string) Workspace {
	if name == "" {
		return Workspace{Dir: project, Session: MainSession, GHSocket: GitHubSocket}
	}
	return Workspace{
		Name:     name,
		Dir:      WorkspaceDir(project, name),
		Session:  MainSession + "-" + name,
		GHSocket: "/root/.boxctl/gh-" + name + ".sock",
	}
}

// WorkspaceDir is where a workspace's worktree lives on the box: beside
// the project, not inside it, so it never shows up as untracked files
// there.
func WorkspaceDir(project, name string) string { return project + "@" + name }

// EnvFile is where this session's secrets wait for Claude to start: in
// /run, a tmpfs -- memory, never the box's disk -- read and deleted by the
// session's command the moment it runs.
func (s Workspace) EnvFile() string { return RunDir + "/" + s.Session + ".env" }

// CommandLine is the shell command the multiplexer runs for this session
// (mux.start): pick up and delete the secrets, point the GitHub helpers
// at this session's socket, then the agent with the arguments and prompt
// -- leaving a shell when it exits unless the session is Ephemeral, whose
// end the run waits for.
func (s Workspace) CommandLine(a *Agent, prompt string, args []string) string {
	f := ShellQuote(s.EnvFile())
	words := []string{
		"if [ -f " + f + " ]; then . " + f + "; rm -f " + f + "; fi;",
		"export BOXCTL_GH_SOCKET=" + ShellQuote(s.GHSocket) + ";",
	}
	return strings.Join(append(words, a.commandLine(prompt, args, !s.Ephemeral)), " ")
}

// WorktreeScript makes the workspace's worktree if it isn't there: on
// branch <name>, new from what the box's main checkout has, or the
// existing branch of that name.
func WorktreeScript(project, name string) string {
	p, n := ShellQuote(WorkspaceDir(project, name)), ShellQuote(name)
	return `set -e
cd ` + ShellQuote(project) + `
[ -d .git ] || { echo "workspaces need a git repository" >&2; exit 1; }
if [ ! -d ` + p + ` ]; then
  if git show-ref --verify -q refs/heads/` + name + `; then git worktree add -q ` + p + ` ` + n + `
  else git worktree add -q -b ` + n + ` ` + p + `; fi
  echo "Made worktree ` + WorkspaceDir(project, name) + ` on branch ` + name + `" >&2
fi`
}

// StageEnv puts env where s's command picks it up, sending it over
// ssh's stdin -- never on a command line, where ps would show it.
func StageEnv(ctx context.Context, box *SSH, s Workspace, env string) error {
	if env == "" {
		return nil
	}
	return box.Run(ctx, "umask 077 && mkdir -p "+ShellQuote(RunDir)+" && cat >"+ShellQuote(s.EnvFile()), strings.NewReader(env))
}

// StateScript marks what a person would otherwise click through on
// the box's first run: onboarding (with your theme from here), trusting
// the session's directory -- your own project -- and, for an API key,
// approving it. Merged into the box's ~/.claude.json, so Claude's own
// state there is kept.
func StateScript(dirs []string, theme, apiKey string) string {
	filter := `.hasCompletedOnboarding = true`
	if theme != "" {
		filter += ` | .theme = $theme`
	}
	for i := range dirs {
		filter += fmt.Sprintf(` | .projects[$d%d].hasTrustDialogAccepted = true`, i)
	}
	if apiKey != "" {
		filter += ` | .customApiKeyResponses.approved = (((.customApiKeyResponses.approved // []) + [$key]) | unique)`
	}
	args := []string{"--arg theme " + ShellQuote(theme), "--arg key " + ShellQuote(apiKeySuffix(apiKey))}
	for i, d := range dirs {
		args = append(args, fmt.Sprintf("--arg d%d %s", i, ShellQuote(d)))
	}
	return `command -v jq >/dev/null || { echo "no jq on the box" >&2; exit 1; }
f="$HOME/.claude.json"; [ -s "$f" ] || echo '{}' >"$f"
jq ` + strings.Join(args, " ") + ` ` + ShellQuote(filter) + ` "$f" >"$f.tmp" && mv "$f.tmp" "$f"`
}

// apiKeySuffix is how Claude Code remembers an approved API key: its last
// 20 characters, not the key.
func apiKeySuffix(key string) string {
	if len(key) > 20 {
		return key[len(key)-20:]
	}
	return key
}

// LocalClaudeTheme is the theme picked here, from ~/.claude.json, or "".
func LocalClaudeTheme() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	if err != nil {
		return ""
	}
	var cfg struct {
		Theme string `json:"theme"`
	}
	if json.Unmarshal(data, &cfg) != nil {
		return ""
	}
	return cfg.Theme
}
