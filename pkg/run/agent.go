package run

// Agent is a coding agent run on a box -- Claude Code today -- or rather
// the little that is its own: what it's called, and how it's installed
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
	// Mux is the multiplexer its sessions run in when the CLI isn't told
	// otherwise.
	Mux string
}

// Claude is Claude Code. Its installer is Anthropic's, which installs to
// ~/.local/bin and keeps itself updated; the claude-agent image has it
// already.
var Claude = &Agent{
	Name: "claude", Title: "Claude", Product: "Claude Code",
	Bin: "claude", BinDir: ".local/bin", Install: "curl -fsSL https://claude.ai/install.sh | bash",
	Mux: "herdr",
}

// path is shell that puts the agent's directory on PATH.
func (a *Agent) path() string { return `PATH="$HOME/` + a.BinDir + `:$PATH"` }

// SetupScript makes sure the box can run the agent in m. On the
// claude-agent image only the agent's install (and the multiplexer's,
// for herdr) does anything, once; other images (a cloud VM's) get tmux,
// git and curl from apt -- after cloud-init is done with apt, on a VM that
// was just created -- and the multiplexer its own way (m.Setup). The
// agent's directory goes on an interactive shell's PATH too (~/.bashrc),
// which a non-login shell -- a pane you open, ssh -- doesn't have
// otherwise.
func (a *Agent) SetupScript(m Multiplexer) string {
	return `set -e
export ` + a.path() + `
grep -qsF ` + ShellQuote("export "+a.path()) + ` "$HOME/.bashrc" || printf '%s\n' ` + ShellQuote("export "+a.path()) + ` >>"$HOME/.bashrc"
missing=""; for t in tmux git curl; do command -v $t >/dev/null || missing="$missing $t"; done
if [ -n "$missing" ]; then
  ! command -v cloud-init >/dev/null || cloud-init status --wait >/dev/null 2>&1 || true
  echo "Installing$missing..." >&2; apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq $missing >/dev/null
fi
` + m.Setup() + `
command -v ` + a.Bin + ` >/dev/null || { echo "Installing ` + a.Product + `..." >&2; ` + a.Install + ` >&2; }`
}

// command is the agent started with args, then prompt as its first
// message: after PromptFlag, or as a plain argument.
func (a *Agent) command(prompt string, args []string) []string {
	words := []string{a.path(), "exec", a.Bin}
	for _, arg := range args {
		words = append(words, ShellQuote(arg))
	}
	if prompt != "" {
		if a.PromptFlag != "" {
			words = append(words, a.PromptFlag)
		}
		words = append(words, ShellQuote(prompt))
	}
	return words
}
