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
// be taken for a file or a subcommand. No prompt, no flag.
func TestAgentCommandPlacesThePrompt(t *testing.T) {
	assert.Equal(t, `PATH="$HOME/.local/bin:$PATH" exec claude '--model' 'opus' 'fix it'`,
		Claude.commandLine("fix it", []string{"--model", "opus"}, false))
	other := &Agent{Bin: "agent", BinDir: "bin", PromptFlag: "-p"}
	assert.Equal(t, `PATH="$HOME/bin:$PATH" exec agent -p 'fix it'`, other.commandLine("fix it", nil, false))
	assert.Equal(t, `PATH="$HOME/bin:$PATH" exec agent`, other.commandLine("", nil, false))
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
	assert.Equal(t, "claude \n\nClaude exited. This shell keeps the session; claude starts it again (--continue resumes the conversation).\nbash\n", got)
	assert.Equal(t, "claude \n", runLine(t, Claude.commandLine("", nil, false), "0"))
}

// --continue with no conversation to continue exits at once: the session
// tries again without it, rather than ending (or leaving only a shell).
func TestContinueFallsBackToANewConversation(t *testing.T) {
	got := runLine(t, Claude.commandLine("go", []string{"--continue", "--model", "opus"}, false), "1")
	assert.Equal(t, "claude --continue --model opus go\nclaude --model opus go\n", got)
	got = runLine(t, Claude.commandLine("", []string{"--continue"}, false), "0")
	assert.Equal(t, "claude --continue\n", got, "a conversation continued isn't started again")
}
