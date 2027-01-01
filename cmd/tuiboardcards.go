package cmd

import (
	"fmt"
	"strings"

	"github.com/cdalar/onctl/pkg/board"
	"github.com/charmbracelet/lipgloss"
)

// The Board's other layout, which v switches to and back: a card per
// task instead of a row, with room for what a row cuts off -- the whole
// title, the task's text under it, its repo, pull request, box and
// harness. The cards are the table's rows, in its order and under its
// filter, so every key on a task does what it does on a row; the arrows
// move across them as well as down.

// Card geometry: boardCardW/boardCardH include the card's own border.
const (
	boardCardW   = 48
	boardCardH   = 8
	boardCardGap = 2
)

// boardCols is how many cards fit across the box (its borders and margin off).
func (m tuiModel) boardCols() int {
	return max(1, (max(m.width-2, 1)-1+boardCardGap)/(boardCardW+boardCardGap))
}

// boardCardsView renders the Board's tasks as cards, scrolled so the
// selected one's row shows.
func (m tuiModel) boardCardsView(w, inner int) (string, []string) {
	rows := m.rows()
	if len(rows) == 0 {
		return m.table(w, inner) // why it is empty, as the rows say it
	}
	t := m.top()
	title := k9s.title.Render(t.view.title)
	if m.boardOnly != "" {
		title += k9s.title.Render("<" + m.boardOnly + ">")
	}
	if f := m.filter.Value(); f != "" {
		title += k9s.title.Render("</" + f + ">")
	}
	title += k9s.count.Render(fmt.Sprintf("[%d]", len(rows))) + m.boardTally()
	if n := m.selectedCount(); n > 0 {
		title += k9s.count.Render(fmt.Sprintf(" %d selected", n))
	}

	cols := m.boardCols()
	rowsFit := max(1, (inner-1)/boardCardH)
	// As in the table (tuirender.go): the window of card rows stays until
	// the selected card leaves it.
	rowsAll := (len(rows) + cols - 1) / cols
	first := min(max(t.offset, 0), max(rowsAll-rowsFit, 0))
	switch r := t.cursor / cols; {
	case r < first:
		first = r
	case r >= first+rowsFit:
		first = r - rowsFit + 1
	}
	t.offset = first
	lines := []string{""}
	for start := first * cols; start < len(rows) && len(lines)+boardCardH <= inner+1; start += cols {
		var row [][]string
		for i := start; i < min(start+cols, len(rows)); i++ {
			if task := m.boardTask(rows[i].key); task != nil {
				row = append(row, m.taskCard(task, i == t.cursor))
			}
		}
		for l := 0; l < boardCardH; l++ {
			var parts []string
			for _, c := range row {
				parts = append(parts, c[l])
			}
			lines = append(lines, " "+strings.Join(parts, strings.Repeat(" ", boardCardGap)))
		}
	}
	return title, lines
}

// taskCard is one task's card: a border around its id and state with
// what its agent says, the title, what else the task says, the repo with
// its pull request, and the box with the harness the agent works under
// and the task's own agent and model. The border is in the agent's
// colour -- green at work, yellow waiting for you, red gone -- so the
// cards that need you stand out before a word is read; a done task's is
// grey, as its text is, and the selected card's is aqua.
func (m tuiModel) taskCard(t *board.Task, selected bool) []string {
	inner := boardCardW - 2
	border := k9s.border
	label := fmt.Sprintf(" #%d ", t.ID)
	if m.markedTasks[t.ID] {
		label = fmt.Sprintf(" *#%d ", t.ID) // selected, as the row's * says
	}
	id := k9s.header.Render(label)
	agent, colour := m.taskAgent(t)
	agentStyle, hasAgent := stateStyle(colour)
	done := t.State == board.Done
	switch {
	case selected:
		border = selectedBorder
		id = k9s.selected.Render(label)
	case hasAgent:
		border = agentStyle.UnsetBold() // as selectedBorder: not bold
	case done:
		border = k9s.dim
	}
	agent = agentCell(agent, colour)
	if _, ok := m.pending[fmt.Sprintf("#%d", t.ID)]; ok {
		agent = k9s.title.Render(agent)
	} else if hasAgent {
		agent = agentStyle.Render(agent)
	}
	if a := m.taskActivity(t); a != "" {
		agent += k9s.dim.Render(" · " + a)
	}
	titleStyle := k9s.infoVal
	if done {
		titleStyle = k9s.dim
	}
	lines := []string{spread(id+" "+k9s.state[string(t.State)].Render(stateCell(t.State)), agent, inner-1)}

	// Three lines of text: the title, then what's left of the task.
	const textLines = 3
	text := wrapLines(boardTitle(t), inner-2)
	text = text[:min(len(text), textLines)]
	for i, l := range text {
		text[i] = " " + titleStyle.Render(l)
	}
	rest := t.Task
	if t.Session == "" {
		_, rest, _ = strings.Cut(strings.TrimSpace(rest), "\n") // its first line is the title
	}
	// A task being started says how far that has got, where the rest of
	// the task is otherwise: under a title kept short enough to leave room.
	if _, progress, _ := m.taskPending(t); progress != "" {
		rest = progress
		text = text[:min(len(text), textLines-1)]
	}
	if rest = strings.Join(strings.Fields(plain(rest)), " "); rest != "" {
		for _, l := range wrapLines(rest, inner-2) {
			if len(text) == textLines {
				break
			}
			text = append(text, " "+k9s.dim.Render(l))
		}
	}
	for len(text) < textLines {
		text = append(text, "")
	}
	lines = append(lines, text...)

	lines = append(lines, spread(" "+orDash(repoLabel(t.Repo)), k9s.state[prColour(t.PRState)].Render(prCell(t)), inner-1))
	details := []string{"no box"}
	switch {
	case t.Box != "":
		details = []string{t.Box}
	case t.State == board.Todo:
		details = []string{"no box yet"}
	}
	for _, d := range []string{taskHarness(t, unaskedHarness()), t.Agent, t.Model} {
		if d != "" {
			details = append(details, d)
		}
	}
	lines = append(lines, " "+k9s.dim.Render(fit(strings.Join(details, " · "), inner-2)))
	return boxed(border, inner, lines)
}

// taskActivity is what t's agent is at this moment, in a word after its
// AGENT cell: thinking, or the tool it is using, as the hooks on its box
// say (pkg/run/agentstatus.go). "" when the box says nothing, or the
// task has no agent on the Board.
func (m *tuiModel) taskActivity(t *board.Task) string {
	if agent, _ := m.taskAgent(t); agent == "" {
		return ""
	}
	r := findRun(m.runs, t.Box)
	if r == nil {
		return ""
	}
	return activityWord(r.Activity)
}

// activityWord is the card's word for what the box's hooks wrote as the
// agent's activity: a word of the hooks' own (thinking) as it is, a tool's
// name as what it does -- Claude Code's in CamelCase, OpenCode's in lower
// case, the same tools -- an MCP tool's as its server's name, and any
// other tool's name in lower case.
func activityWord(activity string) string {
	switch strings.ToLower(activity) {
	case "read", "glob", "grep", "ls", "list", "notebookread", "todoread":
		return "reading"
	case "edit", "write", "multiedit", "notebookedit", "patch":
		return "editing"
	case "bash", "bashoutput", "killshell":
		return "running"
	case "websearch", "webfetch":
		return "browsing"
	case "agent", "task":
		return "delegating"
	case "todowrite", "enterplanmode", "exitplanmode":
		return "planning"
	}
	if server, ok := strings.CutPrefix(activity, "mcp__"); ok {
		server, _, _ = strings.Cut(server, "__")
		return strings.ToLower(server)
	}
	return strings.ToLower(activity)
}

// spread is left and right at the two ends of a line w wide; left gives
// way when both don't fit.
func spread(left, right string, w int) string {
	left = fit(left, max(w-lipgloss.Width(right)-1, 1))
	return left + strings.Repeat(" ", max(w-lipgloss.Width(left)-lipgloss.Width(right), 1)) + right
}

// selectedBorder is a selected card's border: the title's aqua, not its
// bold. A bold box-drawing character comes out narrower than its cell in
// some fonts -- xterm.js on onctl.sh/play draws from the font -- and the
// border breaks into dashes.
var selectedBorder = k9s.title.UnsetBold()

// boxed draws lines in a rounded border inner columns wide.
func boxed(border lipgloss.Style, inner int, lines []string) []string {
	out := []string{border.Render("╭" + strings.Repeat("─", inner) + "╮")}
	for _, l := range lines {
		out = append(out, border.Render("│")+padRight(fit(l, inner), inner)+border.Render("│"))
	}
	return append(out, border.Render("╰"+strings.Repeat("─", inner)+"╯"))
}
