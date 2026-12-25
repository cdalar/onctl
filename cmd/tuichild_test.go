package cmd

import (
	"errors"
	"testing"

	"github.com/cdalar/onctl/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
)

// The browser build (browser_js.go) can't start a process, so a set
// childInProcess must take over every child the tui would run -- create,
// ssh, claude -- and its answer must reach the tui as the child's would.
func TestRunChildInProcess(t *testing.T) {
	var gotVerb, gotName string
	var gotArgs []string
	childInProcess = func(verb, name string, args []string) tea.Cmd {
		gotVerb, gotName, gotArgs = verb, name, args
		return func() tea.Msg {
			return tuiChildDoneMsg{verb: verb, name: name, err: errors.New("no processes here"), stderr: "no processes here"}
		}
	}
	t.Cleanup(func() { childInProcess = nil })

	_, cmd := newTUI(nil).runChild("create", "web", []string{"create", "-n", "web"})
	if gotVerb != "create" || gotName != "web" || len(gotArgs) != 3 {
		t.Fatalf("childInProcess got %q %q %v, want the child's verb, name and args", gotVerb, gotName, gotArgs)
	}
	if cmd == nil {
		t.Fatal("runChild returned no command: the tui would never hear back")
	}
	msg, ok := cmd().(tuiChildDoneMsg)
	if !ok || msg.err == nil || msg.stderr == "" {
		t.Errorf("runChild's command gave %#v, want childInProcess's tuiChildDoneMsg", cmd())
	}
}

// A child's stderr is a pipe the tui copies to the terminal, so the child
// can't see the terminal behind it and prints for a log: a line per fifth
// of a download. It has to be told -- and not when the tui's own stderr is
// a file, where a bar's redraws would be garbage.
func TestChildEnv(t *testing.T) {
	env := []string{"HOME=/root"}
	got := childEnv(env, true)
	if len(got) != 2 || got[1] != ui.StderrForwardedEnv+"=1" {
		t.Errorf("childEnv on a terminal = %v, want %s set", got, ui.StderrForwardedEnv)
	}
	if len(env) != 1 {
		t.Errorf("childEnv changed the tui's own environment: %v", env)
	}
	if got := childEnv(env, false); len(got) != 1 {
		t.Errorf("childEnv without a terminal = %v, want it unchanged", got)
	}
}

// What the Board says about a failed start is the command's own error,
// not main's log line around it: the reason is what you act on.
func TestClaudeFailureIsTheReason(t *testing.T) {
	stderr := "the LLM didn't answer at https://llm:8080/v1/models\n" +
		"2026/12/19 06:05:59 setting Claude up for the LLM at https://llm:8080: the LLM didn't answer at https://llm:8080/v1/models\n"
	want := "setting Claude up for the LLM at https://llm:8080: the LLM didn't answer at https://llm:8080/v1/models"
	if got := claudeFailure(stderr, errors.New("exit status 1")); got != want {
		t.Fatalf("claudeFailure = %q, want %q", got, want)
	}
	if got := claudeFailure("", errors.New("exit status 1")); got != "exit status 1" {
		t.Fatalf("claudeFailure with no stderr = %q, want the error", got)
	}
	if got := claudeFailure("Error: no such repo\nUsage: ...", nil); got != "no such repo" {
		t.Fatalf("claudeFailure = %q, want cobra's error", got)
	}
}
