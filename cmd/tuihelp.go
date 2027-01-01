package cmd

import (
	"strings"

	"github.com/cdalar/onctl/pkg/board"
	"github.com/charmbracelet/lipgloss"
)

// The help page (?, :help) is read, not studied: boxes side by side, with
// what the screens are, how to move, the keys of the view you're on and,
// on the Board, a legend of its marks and how a task goes from added to
// done. It says what things are for; the docs say how they work.

// helpBox is one framed box of the help page: a title in its top edge
// and either keys (two aligned columns: a key or a mark, and what it
// means) or prose (paragraphs, wrapped to the box).
type helpBox struct {
	title string
	keys  [][2]string
	text  []string
	// styled: the keys are coloured already (a legend's marks), so the
	// hotkey colour isn't put over them.
	styled bool
}

// helpProseWidth is how wide a prose box wants to be: a line of text
// stays readable. helpMeaningWidth is how much of a key's meaning a box
// asks room for; a longer one wraps, so two boxes of keys fit side by side.
const (
	helpProseWidth   = 76
	helpMeaningWidth = 40
)

// want is the outer width the box reads best at: its keys on one line
// each, its prose at helpProseWidth.
func (b helpBox) want() int {
	w := lipgloss.Width(b.title) + 4
	if len(b.keys) > 0 {
		kw, lw := b.keyWidths()
		w = max(w, kw+1+min(lw, helpMeaningWidth)+4)
	}
	for _, t := range b.text {
		w = max(w, min(lipgloss.Width(t), helpProseWidth)+4)
	}
	return w
}

// keyWidths is the width of the box's key column and of its widest meaning.
func (b helpBox) keyWidths() (kw, lw int) {
	for _, k := range b.keys {
		kw = max(kw, lipgloss.Width(k[0]))
		lw = max(lw, lipgloss.Width(k[1]))
	}
	return kw, lw
}

// render draws the box width cells wide: the frame in the tables' blue,
// the title in their aqua, a meaning or a paragraph wrapped when the
// box is narrower than it wants.
func (b helpBox) render(width int) []string {
	width = max(width, 8)
	bw := width - 4 // the body's width, inside "│ " and " │"
	var body []string
	if len(b.keys) > 0 {
		kw, _ := b.keyWidths()
		kw = min(kw, max(bw-8, 1))
		for _, k := range b.keys {
			key := fit(k[0], kw)
			if !b.styled {
				key = k9s.hotKey.Render(key)
			}
			lines := wrapLines(k[1], max(bw-kw-1, 1))
			if len(lines) == 0 {
				lines = []string{""}
			}
			body = append(body, padRight(key, kw)+" "+lines[0])
			for _, l := range lines[1:] {
				body = append(body, strings.Repeat(" ", kw+1)+l)
			}
		}
	}
	for i, t := range b.text {
		if i > 0 || len(b.keys) > 0 {
			body = append(body, "")
		}
		body = append(body, wrapLines(t, bw)...)
	}
	title := k9s.title.Render(fit(b.title, max(bw-2, 1)))
	top := helpFrame("┌─ ") + title + helpFrame(" "+strings.Repeat("─", max(width-lipgloss.Width(title)-5, 0))+"┐")
	out := []string{top}
	for _, l := range body {
		out = append(out, helpFrame("│")+" "+padRight(fit(l, bw), bw)+" "+helpFrame("│"))
	}
	return append(out, helpFrame("└"+strings.Repeat("─", width-2)+"┘"))
}

// helpFrame colours a piece of a box's frame as the tables' border is.
func helpFrame(s string) string { return k9s.border.Render(s) }

// helpRow lays boxes out in width cells: side by side, sharing the width
// between them, when they all fit at the width they want; one under the
// other, each the full width, when they don't.
func helpRow(width int, boxes ...helpBox) []string {
	total := 2 * (len(boxes) - 1)
	for _, b := range boxes {
		total += b.want()
	}
	if total > width || len(boxes) == 1 {
		var lines []string
		for i, b := range boxes {
			if i > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, b.render(width)...)
		}
		return lines
	}
	spare := width - total
	blocks := make([][]string, len(boxes))
	widths := make([]int, len(boxes))
	height := 0
	for i, b := range boxes {
		widths[i] = b.want() + spare/len(boxes)
		if i == len(boxes)-1 {
			widths[i] += spare % len(boxes)
		}
		blocks[i] = b.render(widths[i])
		height = max(height, len(blocks[i]))
	}
	lines := make([]string, height)
	for i, block := range blocks {
		for r := 0; r < height; r++ {
			cell := strings.Repeat(" ", widths[i])
			if r < len(block) {
				cell = block[r]
			}
			if i > 0 {
				lines[r] += "  "
			}
			lines[r] += cell
		}
	}
	return lines
}

// helpMark is a legend entry's key: the mark and its word, in the colour
// the Board gives that state.
func helpMark(mark, word, colour string) string {
	s := mark + " " + word
	if st, ok := stateStyle(colour); ok {
		return st.Render(s)
	}
	return s
}

// helpMeanings is what a view's keys do, said in a line: the header's
// one-word labels, spelt out. A key not here keeps its label.
var helpMeanings = map[*tableView]map[string]string{
	boardView: {
		"enter":  "go to the task's agent: attached to its box, or started on a new one (ctrl-q comes back; it keeps working)",
		"d":      "the task in full: its text, repo, state, agent, box, pull request and harness",
		"r":      "start its agent now, asking nothing (a paused or stopped one carries on); on a done task that has its box, pick the task up again; on one whose agent is running, the restart form of ctrl-r",
		"s":      "stop it: its box is deleted, after asking, and the task stays; r starts it again on a new box",
		"ctrl-r": "delete its box and start it over on a new one: a form asks for the agent, its LLM and model, and the box's size and image",
		"n":      "add a task: pick its repository, then say what to do (or nothing, for a blank session)",
		"h":      "give the task a harness of its own; a started task moves to a new box under it",
		"o":      "open its pull request in the browser",
		"l":      "its conversation so far: you, the agent and the tools it used",
		"space":  "select the task (* before its id) for ctrl-d; again unselects, esc unselects all",
		"ctrl-a": "select every task listed, after the state and / filters; again unselects them",
		"ctrl-d": "take it off the Board and delete its box, unpushed work and all (asks first): the selected tasks, else the one under the cursor",
		"v":      "cards instead of rows, with the whole task; v again for the rows",
		"0-4":    "only the tasks to do (1), under way (2), done (3) or waiting for you (4); 0 for all",
	},
	vmsView: {
		"enter":  "a shell on the box",
		"n":      "make a box by hand (the create form)",
		"a":      "a coding agent on the box, with this directory's project; on an AI session, back to its conversation",
		"s":      "a shell on the box",
		"p":      "pause a running box (asks), or resume a paused one",
		"d":      "the box in full",
		"y":      "the box as the provider returns it",
		"ctrl-r": "restart the box from its own disk: a dead one at once, any other after asking",
		"space":  "select the box for ctrl-d; again unselects, esc unselects all",
		"ctrl-d": "delete the box (asks): the selected ones, else the one under the cursor",
		"0-3":    "only the running (1), paused (2) or dead (3) boxes; 0 for all",
	},
	settingsView: {
		"enter": "change the setting under the cursor; the Provider opens the provider pick",
		"←↑↓→":  "move across the boxes",
	},
	reposView: {
		"enter": "pick the repository the task is on (/ filters)",
	},
}

// pushHelp shows the help page for the table view you're on: the
// screens, how to move and the commands, the view's keys, and on the
// Board its legend and the way of a task.
func (m *tuiModel) pushHelp() {
	v := vmsView
	for i := len(m.pages) - 1; i >= 0; i-- {
		if m.pages[i].kind == pageTable {
			v = m.pages[i].view
			break
		}
	}
	width := 96
	if m.width > 0 {
		width = max(min(m.width-4, 120), 40)
	}
	var lines []string
	add := func(boxes ...helpBox) {
		lines = append(lines, helpRow(width, boxes...)...)
		lines = append(lines, "")
	}

	add(helpBox{title: "What you're looking at", keys: [][2]string{
		{"Board", "your tasks, one row each: where each one is, and what the agent on it is up to"},
		{"VMs", "the boxes: the machines the agents work on, and any other VM onctl made"},
		{"Capacity", "how much room is left for more boxes"},
		{"Settings", "where boxes are made and what runs on them; , opens it over any page"},
	}, text: []string{
		"A task is a piece of work for a coding agent, on one repository. Starting it makes a box, a fresh machine of its own, and the agent begins there with the task as its first message. " +
			"The agent works under a harness: the rules and tools it is given. It delivers a pull request, for you to review and merge. A done task's box is deleted once all its work is pushed.",
	}})

	add(helpBox{title: "Moving around", keys: [][2]string{
		{"j/k ↑/↓", "move"},
		{"ctrl-f/b", "page down / up"},
		{"g/G", "top / bottom"},
		{"/text", "filter the rows; esc clears"},
		{"esc", "back a page; from a view, to the Board"},
		{"q", "quit; on a page, back"},
		{"R", "refresh now (the boxes also every " + tuiRefreshEvery.String() + ")"},
	}}, helpBox{title: "Commands", keys: [][2]string{
		{":board", "a view: board, vms, capacity, settings"},
		{":vms text", "a view, filtered"},
		{":provider", "switch cloud provider; a name, or a list to pick from"},
		{":settings  ,", "Settings over this page; esc comes back"},
		{":update", "install the latest onctl release; Rev in the header says when one is out"},
		{"tab", "complete the command; again for the next"},
		{":help  ?", "this page"},
		{":q  ctrl-c", "quit"},
	}})

	if v == boardView {
		add(helpBox{title: "Legend: where a task is (STATE)", styled: true, keys: [][2]string{
			{helpMark(stateIcons[board.Todo], "todo", "todo"), "waiting to be started; no box yet"},
			{helpMark(stateIcons[board.Active], "active", "active"), "started: a box is on it"},
			{helpMark(stateIcons[board.Done], "done", "done"), "finished (greyed); its box goes"},
		}, text: []string{
			"Its pull request (PR): " + helpMark(prIcons[board.PROpen], "open", "pr-open") + "  " + helpMark(prIcons[board.PRMerged], "merged", "pr-merged") + "  " + helpMark(prIcons[board.PRClosed], "closed", "pr-closed"),
		}}, helpBox{title: "Legend: what its agent is at (AGENT)", styled: true, keys: [][2]string{
			{helpMark("●", "working", "running"), "leave it be"},
			{helpMark(waitingIcon, "asking you / your turn", "blocked"), "it needs you: enter goes to it"},
			{helpMark("◌", "starting", "BUILD"), "its box is being made"},
			{helpMark("‖", "paused / stopped / saved", "paused"), "enter carries on"},
			{helpMark("✘", "not started / box gone", "dead"), "enter starts, or starts over"},
			{helpMark("!", "unreachable", "blocked"), "the box doesn't answer"},
		}})
		for _, l := range wrapLines("The title tallies the tasks by the same marks. On the cards (v), a card's border is its agent's colour. A desktop notification goes out when an agent starts waiting.", width-1) {
			lines = append(lines, " "+k9s.dim.Render(l))
		}
		lines = append(lines, "")

		add(helpBox{title: "The way of a task", styled: true, keys: [][2]string{
			{k9s.hotKey.Render("n"), "add it: pick the repository, say what to do"},
			{k9s.dim.Render("↓"), ""},
			{k9s.hotKey.Render("enter") + " / " + k9s.hotKey.Render("r"), "start it: a box is made and the agent begins; you can watch, or leave it. On fc, ch and ac a todo task starts by itself when there is room"},
			{k9s.dim.Render("↓"), ""},
			{helpMark("●", "", "running") + "→ " + helpMark(waitingIcon, "", "blocked"), "it works; when it asks, or its turn ends, it waits for you: enter takes you to it"},
			{k9s.dim.Render("↓"), ""},
			{k9s.hotKey.Render("o"), "it opens a pull request; o opens that in the browser"},
			{k9s.dim.Render("↓"), ""},
			{helpMark(stateIcons[board.Done], "done", "done"), "mark the task done (`onctl board done`); its box is deleted once all its work is pushed"},
		}})
	}

	keys := make([][2]string, 0, len(v.hotkeys))
	for _, h := range v.hotkeys {
		meaning := h.label
		if s := helpMeanings[v][h.key]; s != "" {
			meaning = s
		}
		keys = append(keys, [2]string{h.key, meaning})
	}
	box := helpBox{title: "Keys on the " + v.title, keys: keys}
	switch v {
	case vmsView:
		box.text = []string{"The boxes agents ran on are AI sessions, listed under their own heading; the rest are other VMs. Running first, newest first."}
	case settingsView:
		box.text = []string{"FROM says where each value comes from: a flag beats the environment, which beats the file. The API key is only ever read from the environment, never written down."}
	case reposView:
		box.text = []string{"n on the Board brought you here, to pick the repository the task is on. The list is your account's repositories, newest push first; R asks for it again."}
	}
	add(box)

	m.push(page{kind: pageText, title: "help", lines: lines[:len(lines)-1]})
}
