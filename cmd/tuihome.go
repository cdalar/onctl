package cmd

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Home is where the tui opens: a tile per view, each with a live count.
// enter opens a view; esc on a view comes back here (`:home` from
// anywhere), and esc here does nothing -- q quits.
//
// The runs are polled over ssh, so they aren't listed until :runs is
// opened: a session that only looks at VMs never connects to a box.

// homeTile is one tile: the view it opens and the line saying what it is.
type homeTile struct {
	view  *tableView
	blurb string
	noun  string // what a row is, for the count: "repo" -> "3 repos"
}

// homeTiles are Home's tiles, in order.
var homeTiles = []homeTile{
	{reposView, "Repos, grouped by project, to start an agent on", "repo"},
	{runsView, "Agents' runs: status and PRs", "run"},
	{backlogView, "Tasks, a PR each", "item"},
	{vmsView, "Your VMs, running and paused", "VM"},
	{settingsView, "Provider, agent, model, network", "setting"},
}

// homePage is Home.
func homePage() page { return page{kind: pageHome, title: "home"} }

// goHome makes Home the only page.
func (m *tuiModel) goHome() {
	m.pages = []page{homePage()}
	m.filter.SetValue("")
}

// --- Home ------------------------------------------------------------------

// Tile geometry: tileW/tileH include the tile's own border.
const (
	homeTileW   = 36
	homeTileH   = 5
	homeTileGap = 2
)

// homeCols is how many tiles fit across the box (its borders and margin off).
func (m tuiModel) homeCols() int {
	return max(1, (max(m.width-2, 1)-1+homeTileGap)/(homeTileW+homeTileGap))
}

// tileCount is the tile's live line, from the listings already loaded.
func (m tuiModel) tileCount(ht homeTile) string {
	switch ht.view {
	case vmsView:
		return m.vmCounts()
	case runsView:
		waiting := 0
		for _, r := range m.runs {
			if r.Waiting() {
				waiting++
			}
		}
		s := plural(len(m.runs), "run")
		if waiting > 0 {
			s += fmt.Sprintf(", %d waiting for you", waiting)
		}
		return s
	case backlogView:
		if !m.loaded["backlog"] {
			return "open to list"
		}
		return m.backlogCount()
	case settingsView:
		return m.settingsSummary()
	case reposView:
		s := plural(len(m.repos), "repo")
		if len(m.projects) > 0 {
			s += ", " + plural(len(m.projects), "project")
		}
		return s
	}
	return plural(len(ht.view.rows(&m)), ht.noun)
}

// vmCounts is "2 running, 1 paused".
func (m tuiModel) vmCounts() string {
	live, paused := 0, 0
	for _, vm := range m.vms {
		switch vmStateRank(vm.Status) {
		case 0:
			live++
		case 1:
			paused++
		}
	}
	return fmt.Sprintf("%d running, %d paused", live, paused)
}

// plural is "1 run", "3 images".
func plural(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// homeView renders Home's tiles, scrolled so the selected one's row
// shows.
func (m tuiModel) homeView(w, inner int) (string, []string) {
	t := m.top()
	tiles := homeTiles
	cols := m.homeCols()
	rowsFit := max(1, (inner-1)/homeTileH)
	first := 0
	if r := t.cursor / cols; r >= rowsFit {
		first = r - rowsFit + 1
	}
	lines := []string{""}
	for start := first * cols; start < len(tiles) && len(lines)+homeTileH <= inner+1; start += cols {
		end := min(start+cols, len(tiles))
		var row [][]string
		for i := start; i < end; i++ {
			row = append(row, m.tile(tiles[i], i == t.cursor))
		}
		for l := 0; l < homeTileH; l++ {
			var parts []string
			for _, tl := range row {
				parts = append(parts, tl[l])
			}
			lines = append(lines, " "+strings.Join(parts, strings.Repeat(" ", homeTileGap)))
		}
	}
	return k9s.title.Render("Home") + k9s.count.Render(fmt.Sprintf("[%d]", len(tiles))), lines
}

// tile is one tile's lines: a border (aqua when selected), the view's
// title with its `:name`, the blurb, and the count.
func (m tuiModel) tile(ht homeTile, selected bool) []string {
	inner := homeTileW - 2
	border := k9s.border
	name := k9s.header.Render(" " + ht.view.title + " ")
	if selected {
		border = selectedBorder
		name = k9s.selected.Render(" " + ht.view.title + " ")
	}
	key := ":" + ht.view.name
	head := name + strings.Repeat(" ", max(inner-lipgloss.Width(name)-lipgloss.Width(key)-1, 1)) + k9s.hotKey.Render(key)
	count := k9s.infoVal.Render(m.tileCount(ht))
	if r := ht.view.resource; r != "" && !m.loaded[r] {
		count = k9s.dim.Render("listed when opened")
		if m.loading[r] {
			count = k9s.dim.Render("Loading…")
		}
	}
	return boxed(border, inner, []string{head, " " + k9s.dim.Render(fit(ht.blurb, inner-1)), " " + fit(count, inner-1)})
}

// selectedBorder is a selected tile's border: the title's aqua, not its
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

// homeHotkeys are the header's keys on Home.
var homeHotkeys = []hotkey{{"enter", "open"}, {"←↑↓→", "move"}}

// handleHomeKey is Home's keys.
func (m tuiModel) handleHomeKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	t := m.top()
	tiles := homeTiles
	cols := m.homeCols()
	move := func(n int) { t.cursor = min(max(t.cursor+n, 0), len(tiles)-1) }
	switch msg.String() {
	case "right", "l", "tab":
		move(1)
	case "left", "h", "shift+tab":
		move(-1)
	case "down", "j":
		if t.cursor+cols < len(tiles) {
			move(cols)
		}
	case "up", "k":
		if t.cursor-cols >= 0 {
			move(-cols)
		}
	case "home", "g":
		t.cursor = 0
	case "end", "G":
		t.cursor = len(tiles) - 1
	case "enter":
		return m, m.openView(tiles[t.cursor].view)
	case ":":
		m.commanding = true
		m.command.SetValue("")
		return m, m.command.Focus()
	case "?":
		m.pushHelp()
	case "R", "ctrl+r", "f5":
		return m, m.refresh()
	case "q":
		return m, tea.Quit
	}
	return m, nil
}
