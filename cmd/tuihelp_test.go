package cmd

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// helpOn is the help page's lines, opened from view v on a screen w wide,
// colours stripped.
func helpOn(t *testing.T, v *tableView, w int) []string {
	t.Helper()
	m := newTUI(tuiFixture())
	next, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: 50})
	m = next.(tuiModel)
	m.pages = []page{{kind: pageTable, view: v}}
	m.pushHelp()
	require.Equal(t, pageText, m.top().kind)
	require.Equal(t, "help", m.top().title)
	lines := make([]string, len(m.top().lines))
	for i, l := range m.top().lines {
		lines[i] = stripANSI(l)
	}
	return lines
}

// The Board is read by its marks; the help explains every one of them,
// so a mark the Board draws is never one the help leaves you to guess.
// The marks come from the Board's own code: a new mark fails here until
// the legend has it.
func TestTUIHelpLegendHasEveryBoardMark(t *testing.T) {
	lines := helpOn(t, boardView, 120)
	page := strings.Join(lines, "\n")
	legend := strings.Join(lines[indexOfLine(t, lines, "Legend: where a task is (STATE)"):indexOfLine(t, lines, "The way of a task")], "\n")

	for state, icon := range stateIcons {
		assert.Contains(t, legend, icon+" "+string(state), "the task's state %s", state)
	}
	for state, icon := range prIcons {
		assert.Contains(t, legend, icon+" "+string(state), "the pull request's state %s", state)
	}
	// Every mark agentCell puts before an agent's words, with those words.
	for _, c := range []struct{ agent, colour, want string }{
		{"working", "running", "● working"},
		{agentAsks, "blocked", "▲ asking you"},
		{agentYourTurn, "blocked", "your turn"},
		{"starting", "pending", "◌ starting"},
		{"paused", "paused", "‖ paused"},
		{agentSaved, "paused", "saved"},
		{"not started", "dead", "✘ not started"},
		{"box gone", "dead", "box gone"},
		{"unreachable", "blocked", "! unreachable"},
	} {
		cell := agentCell(c.agent, c.colour)
		assert.Contains(t, legend, string([]rune(cell)[0]), "the mark of %q", cell)
		assert.Contains(t, legend, c.want, "the words of %q", cell)
	}
	assert.Contains(t, page, "The way of a task", "how a task goes, from n to done")
	assert.Contains(t, page, "Keys on the Board")
	for _, h := range boardView.hotkeys {
		assert.Contains(t, page, h.key, "the Board's key %s", h.key)
	}
	assert.NotContains(t, page, "board.json", "what things are for, not where they are kept")
}

// The legend is the Board's; the other views get their own keys, spelt
// out, and no Board legend.
func TestTUIHelpIsTheViewsOwn(t *testing.T) {
	lines := helpOn(t, vmsView, 120)
	page := strings.Join(lines, "\n")
	assert.NotContains(t, page, "Legend")
	assert.Contains(t, page, "Keys on the VMs")
	assert.Contains(t, page, "only the running (1), paused (2) or dead (3) boxes", "1-3, said in a line")
	for _, h := range vmsView.hotkeys {
		assert.Contains(t, page, h.key, "the VMs' key %s", h.key)
	}
	assert.Contains(t, page, "What you're looking at", "the screens are explained everywhere")

	page = strings.Join(helpOn(t, settingsView, 120), "\n")
	assert.Contains(t, page, "Keys on the Settings")
	assert.Contains(t, page, "FROM says where each value comes from")
}

// Boxes, not paragraphs: every box is framed, no line is wider than the
// screen, and two boxes share a wide screen side by side while a narrow
// one stacks them.
func TestTUIHelpBoxesFitTheScreen(t *testing.T) {
	for _, w := range []int{80, 120, 200} {
		lines := helpOn(t, boardView, w)
		for _, l := range lines {
			assert.LessOrEqual(t, lipgloss.Width(l), w-2, "width %d: %q", w, l)
		}
		opened, closed := 0, 0
		for _, l := range lines {
			opened += strings.Count(l, "┌")
			closed += strings.Count(l, "└")
		}
		assert.Equal(t, opened, closed, "width %d: every box is closed", w)
		assert.GreaterOrEqual(t, opened, 6, "width %d: the screens, moving, commands, two legends, the way, the keys", w)
	}
	wide := helpOn(t, boardView, 120)
	assert.Contains(t, strings.Join(wide, "\n"), "┐  ┌─ Commands", "at 120 columns Moving around and Commands sit side by side")
	narrow := helpOn(t, boardView, 80)
	assert.NotContains(t, strings.Join(narrow, "\n"), "┐  ┌─", "at 80 columns the boxes stack")
	assert.Contains(t, strings.Join(narrow, "\n"), "┌─ Commands", "and are all there")
}

// The whole screen draws it: the frame and the marks come through the
// text page, inside the tui's own box, with the legend in colour.
func TestTUIHelpOnScreen(t *testing.T) {
	m := newTUI(tuiFixture())
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = next.(tuiModel)
	m.pages = []page{{kind: pageTable, view: boardView}}
	m, _ = press(t, m, "?")
	view := stripANSI(m.View())
	assert.Contains(t, view, "┌─ What you're looking at")
	assert.Contains(t, view, "Board    your tasks")
	m, _ = press(t, m, "G")
	view = stripANSI(m.View())
	assert.Contains(t, view, "Keys on the Board", "G is the page's end")
	m, _ = press(t, m, "esc")
	assert.Equal(t, pageTable, m.top().kind, "esc comes back to the Board")
}

func indexOfLine(t *testing.T, lines []string, s string) int {
	t.Helper()
	for i, l := range lines {
		if strings.Contains(l, s) {
			return i
		}
	}
	t.Fatalf("no line has %q", s)
	return -1
}

// stripANSI is s without its colours.
func stripANSI(s string) string { return ansi.Strip(s) }
