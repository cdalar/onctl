package run

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Claude takes its first message as a plain argument after the others;
// an agent with a PromptFlag gets the flag before it, or the prompt would
// be taken for a file or a subcommand. No prompt, no flag.
func TestAgentCommandPlacesThePrompt(t *testing.T) {
	assert.Equal(t, []string{`PATH="$HOME/.local/bin:$PATH"`, "exec", "claude", "'--model'", "'opus'", "'fix it'"},
		Claude.command("fix it", []string{"--model", "opus"}))
	other := &Agent{Bin: "agent", BinDir: "bin", PromptFlag: "-p"}
	assert.Equal(t, []string{`PATH="$HOME/bin:$PATH"`, "exec", "agent", "-p", "'fix it'"}, other.command("fix it", nil))
	assert.Equal(t, []string{`PATH="$HOME/bin:$PATH"`, "exec", "agent"}, other.command("", nil))
}
