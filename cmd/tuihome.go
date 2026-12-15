package cmd

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// The tui has two sides, as boxctl's does, on one model, its tables and
// rendering:
//
//   - vmsApp: the VMs and what makes them -- images, sizes, providers.
//   - agentsApp: the agent work -- Claude's runs on boxes and the GitHub
//     repositories to start one from.
//
// Bare `onctl` starts above both, on the split: a tile per side with a
// live summary. `onctl tui` starts on the VMs side's home. Each side's
// home has a tile per view; enter opens one, esc from a view comes back
// to its side's home and esc there goes up to the split (`:home` from
// anywhere). ctrl-t switches sides from anywhere, each kept where it was
// left. A view of the other side at the : prompt switches to it.
//
// The runs are polled over ssh, so nothing on the agents side is listed
// until its view is opened, as before the split: a session that only
// looks at VMs never connects to a box.

// tuiApp is one side: its views, as tiles on its home.
type tuiApp struct {
	label string // its title on the split and its crumb: "VMs"
	blurb string // what it is, on the split
	tiles []homeTile
}

// homeTile is one tile: the view it opens and the line saying what it is.
type homeTile struct {
	view  *tableView
	blurb string
	noun  string // what a row is, for the count: "image" -> "3 images"
}

var vmsApp = &tuiApp{
	label: "VMs",
	blurb: "Your machines, and the images, sizes and clouds",
	tiles: []homeTile{
		{vmsView, "Your VMs, running and paused", "VM"},
		{imagesView, "What a new VM boots from", "image"},
		{sizesView, "CPU, memory and disk presets", "size"},
		{providersView, "The clouds onctl creates VMs on", "provider"},
	},
}

var agentsApp = &tuiApp{
	label: "Agents",
	blurb: "Claude's runs on boxes, and your GitHub repos",
	tiles: []homeTile{
		{runsView, "Claude's runs: status and PRs", "run"},
		{backlogView, "Tasks dispatch runs to a PR each", "item"},
		{projectsView, "Projects: their repos, notes and backlog", "project"},
		{reposView, "GitHub repos to start Claude on", "repo"},
	},
}

// tuiApps are the sides, in the split's order.
var tuiApps = []*tuiApp{vmsApp, agentsApp}

// other is the side ctrl-t switches to.
func (a *tuiApp) other() *tuiApp {
	if a == agentsApp {
		return vmsApp
	}
	return agentsApp
}

// viewNames are the side's views as `:name`s, for the split's tiles.
func (a *tuiApp) viewNames() string {
	var names []string
	for _, t := range a.tiles {
		names = append(names, ":"+t.view.name)
	}
	return strings.Join(names, " ")
}

// appOf is the side with view v.
func appOf(v *tableView) *tuiApp {
	for _, a := range tuiApps {
		for _, t := range a.tiles {
			if t.view == v {
				return a
			}
		}
	}
	return vmsApp
}

// appIndex is a's place on the split.
func appIndex(a *tuiApp) int {
	for i, o := range tuiApps {
		if o == a {
			return i
		}
	}
	return 0
}

// homePage is a side's home, crumbed with the side's name.
func homePage(a *tuiApp) page { return page{kind: pageHome, title: strings.ToLower(a.label)} }

// goHome makes this side's home the only page.
func (m *tuiModel) goHome() {
	m.atTop = false
	m.pages = []page{homePage(m.app)}
	m.filter.SetValue("")
}

// goTop shows the split. The side's pages stay, for enter to come back to.
func (m *tuiModel) goTop() {
	m.atTop = true
	m.topCursor = appIndex(m.app)
	m.filter.SetValue("")
}

// enter shows side a where it was left (its home the first time).
func (m *tuiModel) enter(a *tuiApp) tea.Cmd {
	m.atTop = false
	if a == m.app {
		return nil
	}
	m.stacks[m.app] = m.pages
	m.app = a
	m.pages = m.stacks[a]
	if len(m.pages) == 0 {
		m.pages = []page{homePage(a)}
	}
	m.filter.SetValue("")
	if t := m.top(); t.kind == pageTable {
		return tea.Batch(m.list(t.view.resource), m.spinIfBusy())
	}
	return nil
}

// --- a side's home ---------------------------------------------------------

// Tile geometry: tileW/tileH include the tile's own border.
const (
	homeTileW   = 36
	homeTileH   = 5
	homeTileGap = 2
	topTileH    = 6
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
	case providersView:
		return "on " + orDash(cloudProvider)
	case projectsView:
		if !m.loaded["projects"] {
			return "open to list"
		}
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

// homeView renders the side's tiles, scrolled so the selected one's row
// shows.
func (m tuiModel) homeView(w, inner int) (string, []string) {
	t := m.top()
	tiles := m.app.tiles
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
	return k9s.title.Render(m.app.label) + k9s.count.Render(fmt.Sprintf("[%d]", len(tiles))), lines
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

// homeHotkeys are the header's keys on a side's home.
var homeHotkeys = []hotkey{{"enter", "open"}, {"←↑↓→", "move"}}

// handleHomeKey is a side's home's keys.
func (m tuiModel) handleHomeKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	t := m.top()
	tiles := m.app.tiles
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
	case "c":
		if m.app == vmsApp {
			return m.openCreate("", "")
		}
	case "R", "ctrl+r", "f5":
		return m, m.refresh()
	case "esc":
		m.goTop()
	case "q":
		return m, tea.Quit
	}
	return m, nil
}

// --- the split -------------------------------------------------------------

// topHotkeys are the header's keys on the split.
var topHotkeys = []hotkey{{"enter", "open"}, {"←→", "move"}, {"ctrl-t", "switch side"}}

// handleTopKey is the split's keys.
func (m tuiModel) handleTopKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "right", "l", "tab", "down", "j":
		m.topCursor = min(m.topCursor+1, len(tuiApps)-1)
	case "left", "h", "shift+tab", "up", "k":
		m.topCursor = max(m.topCursor-1, 0)
	case "enter":
		return m, m.enter(tuiApps[m.topCursor])
	case ":":
		m.commanding = true
		m.command.SetValue("")
		return m, m.command.Focus()
	case "?":
		m.atTop = false
		m.pushHelp()
	case "R", "ctrl+r", "f5":
		return m, m.refresh()
	case "q":
		return m, tea.Quit
	}
	return m, nil
}

// topView renders the split: the two sides' tiles, side by side when they
// fit, else one above the other.
func (m tuiModel) topView(w, inner int) (string, []string) {
	tileW := min(max((w-4-homeTileGap)/2, homeTileW), 60)
	side := 2+2*tileW+homeTileGap <= w
	if !side {
		tileW = min(max(w-4, 20), 60)
	}
	var tiles [][]string
	for i, a := range tuiApps {
		tiles = append(tiles, m.topTile(a, tileW, i == m.topCursor))
	}
	lines := []string{""}
	if side {
		for row := 0; row < topTileH; row++ {
			lines = append(lines, " "+tiles[0][row]+strings.Repeat(" ", homeTileGap)+tiles[1][row])
		}
	} else {
		for _, t := range tiles {
			for _, l := range t {
				lines = append(lines, " "+l)
			}
		}
	}
	lines = append(lines, "", " "+k9s.dim.Render("ctrl-t switches between the two from anywhere; esc on a side's home comes back here."))
	return k9s.title.Render("Home"), lines
}

// topTile is one side's tile: its name and views, what it is, and two
// lines of what's going on there.
func (m tuiModel) topTile(a *tuiApp, width int, selected bool) []string {
	inner := width - 2
	border, name := k9s.border, k9s.header.Render(" "+a.label+" ")
	if selected {
		border, name = selectedBorder, k9s.selected.Render(" "+a.label+" ")
	}
	views := k9s.hotKey.Render(a.viewNames())
	head := name + strings.Repeat(" ", max(inner-lipgloss.Width(name)-lipgloss.Width(views)-1, 1)) + views
	first, second := m.topSummary(a)
	return boxed(border, inner, []string{head, " " + k9s.dim.Render(fit(a.blurb, inner-1)), " " + fit(first, inner-1), " " + fit(second, inner-1)})
}

// topSummary is a side's two live lines on the split.
func (m tuiModel) topSummary(a *tuiApp) (string, string) {
	if a == vmsApp {
		if !m.loaded["vms"] {
			return k9s.dim.Render("Loading…"), ""
		}
		return k9s.infoVal.Render(m.vmCounts()), k9s.dim.Render("on " + orDash(cloudProvider))
	}
	if !m.loaded["runs"] {
		if m.loading["runs"] {
			return k9s.dim.Render("Loading…"), ""
		}
		return k9s.dim.Render("the runs are polled once you open :runs"), ""
	}
	second := ""
	if m.loaded["repos"] {
		second = k9s.dim.Render(plural(len(m.repos), "repo"))
	}
	return k9s.infoVal.Render(m.tileCount(homeTile{view: runsView})), second
}
