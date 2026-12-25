package run

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Claude takes its first message as a plain argument after the others;
// an agent with a PromptFlag gets the flag before it, or the prompt would
// be taken for a file or a subcommand. No prompt, no flag. Every Claude
// session runs with permissions off -- the box is the sandbox, and a
// session nobody is attached to can't be asked -- which as root it only
// accepts with IS_SANDBOX.
func TestAgentCommandPlacesThePrompt(t *testing.T) {
	assert.Equal(t, `PATH="$HOME/.local/bin:$PATH" IS_SANDBOX=1 exec claude --dangerously-skip-permissions '--model' 'opus' 'fix it'`,
		Claude.commandLine("fix it", []string{"--model", "opus"}, false))
	other := &Agent{Bin: "agent", BinDir: "bin", PromptFlag: "-p"}
	assert.Equal(t, `PATH="$HOME/bin:$PATH" exec agent -p 'fix it'`, other.commandLine("fix it", nil, false))
	assert.Equal(t, `PATH="$HOME/bin:$PATH" exec agent`, other.commandLine("", nil, false))
}

// OpenCode sends a --prompt to its own hosted model when it hasn't loaded
// its configuration yet, so that's loaded first -- in the session, whose
// environment has the LLM's key. Without a prompt there's nothing to send.
func TestOpenCodeLoadsItsConfigurationBeforeAPrompt(t *testing.T) {
	const path = `PATH="$HOME/.opencode/bin:$PATH" `
	assert.Equal(t, path+"opencode models >/dev/null 2>&1; "+path+"exec opencode --prompt 'fix it'",
		OpenCode.commandLine("fix it", nil, false))
	assert.Equal(t, path+"exec opencode", OpenCode.commandLine("", nil, false))
}

// runLine runs a session's command line with a claude that prints its
// arguments and exits with code, and returns what was printed.
func runLine(t *testing.T, line, code string) string {
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\necho \"claude $*\"\nexit "+code+"\n"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(bin, "bash"), []byte("#!/bin/sh\necho bash\n"), 0o755))
	c := exec.Command("/bin/sh", "-c", line)
	c.Env = []string{"HOME=" + t.TempDir(), "PATH=" + bin + ":/usr/bin:/bin"}
	out, _ := c.CombinedOutput()
	return string(out)
}

// On a box that outlives the run, the session keeps a shell when Claude
// exits, saying how to start it again; an ephemeral run's session ends
// with Claude, since the run waits for that to fetch and delete the box.
func TestShellAfterOnAKeptBox(t *testing.T) {
	got := runLine(t, Claude.commandLine("", nil, true), "0")
	assert.Equal(t, "claude --dangerously-skip-permissions\n\nClaude exited. This shell keeps the session; claude starts it again (--continue resumes the conversation).\nbash\n", got)
	assert.Equal(t, "claude --dangerously-skip-permissions\n", runLine(t, Claude.commandLine("", nil, false), "0"))
}

// --continue with no conversation to continue exits at once: the session
// tries again without it, rather than ending (or leaving only a shell).
func TestContinueFallsBackToANewConversation(t *testing.T) {
	got := runLine(t, Claude.commandLine("go", []string{"--continue", "--model", "opus"}, false), "1")
	assert.Equal(t, "claude --dangerously-skip-permissions --continue --model opus go\nclaude --dangerously-skip-permissions --model opus go\n", got)
	got = runLine(t, Claude.commandLine("", []string{"--continue"}, false), "0")
	assert.Equal(t, "claude --dangerously-skip-permissions --continue\n", got, "a conversation continued isn't started again")
}
