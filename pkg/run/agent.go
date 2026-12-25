package run

import "strings"

// Agent is a coding agent run on a box -- Claude Code or OpenCode -- or
// rather the little that is its own: what it's called, and how it's installed
// and started. The box, the project, the multiplexer, workspaces, GitHub
// and the wip refs don't depend on it.
type Agent struct {
	Name    string // the CLI's subcommand, and the box-name prefix
	Title   string // what messages call it
	Product string // what it's installed as
	Bin     string // its command on the box
	BinDir  string // where its installer puts that, under $HOME
	Install string // its installer, run on the box at first use
	// PromptFlag is the flag a new session's first message goes after; ""
	// when it's a plain argument.
	PromptFlag string
	// Warm is its command that has to finish before it's started with a
	// first message; "" when it needs none.
	Warm string
	// Mux is the multiplexer its sessions run in when the CLI isn't told
	// otherwise.
	Mux string
	// Continue is its flag that picks the last conversation back up; ""
	// when it has none.
	Continue string
	// NoAsk are its arguments that turn permission prompts off, and
	// NoAskEnv what it needs in its environment to take them: every
	// session runs so, attached or not, since the box is the sandbox.
	// Empty for an agent whose configuration allows everything already.
	NoAsk    []string
	NoAskEnv string
	// Task is its command for an unattended run (TaskRunner): the prompt in
	// "$d/prompt.txt" carried out to the end with nothing asked, one JSON
	// event a line on stdout. args are the run's extra ones, quoted.
	Task func(args string) string
}

// Claude is Claude Code. Its installer is Anthropic's, which installs to
// ~/.local/bin and keeps itself updated; the claude-agent image has it
// already.
var Claude = &Agent{
	Name: "claude", Title: "Claude", Product: "Claude Code",
	Bin: "claude", BinDir: ".local/bin", Install: "curl -fsSL https://claude.ai/install.sh | bash",
	Mux: "herdr", Continue: "--continue",
	// Claude refuses the flag as root unless it's told it's in a sandbox.
	NoAsk: []string{"--dangerously-skip-permissions"}, NoAskEnv: "IS_SANDBOX=1",
	Task: func(args string) string {
		return `claude -p "$(cat "$d/prompt.txt")" --dangerously-skip-permissions --output-format stream-json --verbose ` + args
	},
}

// path is shell that puts the agent's directory on PATH.
func (a *Agent) path() string { return `PATH="$HOME/` + a.BinDir + `:$PATH"` }

// SetupScript makes sure the box can run the agent in m. On the
// claude-agent image only the agent's install (and the multiplexer's,
// for herdr) does anything, once; other images (a cloud VM's) get tmux,
// git, curl and jq (StateScript's) from apt -- after cloud-init is done
// with apt, on a VM that was just created -- and the multiplexer its own
// way (m.Setup). The
// agent's directory goes on an interactive shell's PATH too (~/.bashrc),
// which a non-login shell -- a pane you open, ssh -- doesn't have
// otherwise.
func (a *Agent) SetupScript(m Multiplexer) string {
	return `set -e
export ` + a.path() + `
grep -qsF ` + ShellQuote("export "+a.path()) + ` "$HOME/.bashrc" || printf '%s\n' ` + ShellQuote("export "+a.path()) + ` >>"$HOME/.bashrc"
missing=""; for t in tmux git curl jq; do command -v $t >/dev/null || missing="$missing $t"; done
if [ -n "$missing" ]; then
  ! command -v cloud-init >/dev/null || cloud-init status --wait >/dev/null 2>&1 || true
  echo "Installing$missing..." >&2; apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq $missing >/dev/null
fi
` + m.Setup() + `
command -v ` + a.Bin + ` >/dev/null || { echo "Installing ` + a.Product + `..." >&2; ` + a.Install + ` >&2; }`
}

// commandLine is the agent started with args, then prompt as its first
// message: after PromptFlag, or as a plain argument. With shellAfter, a
// shell is left when the agent exits, so the session -- and a box that
// outlives the run -- keeps a place to start it again. An agent's Continue
// with no conversation to continue exits at once, so it's tried again
// without.
func (a *Agent) commandLine(prompt string, args []string, shellAfter bool) string {
	var fresh []string
	for _, arg := range args {
		if a.Continue == "" || arg != a.Continue {
			fresh = append(fresh, arg)
		}
	}
	retry := len(fresh) != len(args)
	env := a.path()
	if a.NoAskEnv != "" {
		env += " " + a.NoAskEnv
	}
	line := env + " exec " + a.invocation(prompt, args)
	if shellAfter || retry {
		// No exec, and PATH exported, for the shell that follows or the
		// retry.
		line = "export " + env + "; " + a.invocation(prompt, args)
	}
	if retry {
		line += " || " + a.invocation(prompt, fresh)
	}
	if shellAfter {
		hint := ""
		if a.Continue != "" {
			hint = " (" + a.Continue + " resumes the conversation)"
		}
		line += "; echo; echo " + ShellQuote(a.Title+" exited. This shell keeps the session; "+a.Bin+" starts it again"+hint+".") + "; exec bash"
	}
	if a.Warm != "" && prompt != "" {
		line = a.path() + " " + a.Warm + " >/dev/null 2>&1; " + line
	}
	return line
}

// invocation is the agent's command with args and prompt, quoted.
func (a *Agent) invocation(prompt string, args []string) string {
	words := append([]string{a.Bin}, a.NoAsk...)
	for _, arg := range args {
		words = append(words, ShellQuote(arg))
	}
	if prompt != "" {
		if a.PromptFlag != "" {
			words = append(words, a.PromptFlag)
		}
		words = append(words, ShellQuote(prompt))
	}
	return strings.Join(words, " ")
}
