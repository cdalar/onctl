package cmd

import (
	"errors"
	"testing"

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
