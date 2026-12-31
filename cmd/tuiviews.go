package cmd

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/cdalar/onctl/pkg/board"
	"github.com/cdalar/onctl/pkg/cloud"
	boxrun "github.com/cdalar/onctl/pkg/run"
)

// The tui's resource views, k9s-style: each is a table over one of the
// listings the CLI has (`:vms`) or gh has (the Board's repo pick,
// tuirepos.go), with its own columns and hotkeys. A view's rows are computed from the
// model's data every render, in the view's own fixed order, so a refresh
// or a filter never has to patch a table.

// tableRow is one line of a view: key finds the thing again (a VM name,
// an image or size name), cells are the columns, and state colours the
// STATE column.
type tableRow struct {
	key   string
	cells []string
	state string
	// colours are other cells coloured as the STATE column is: the column,
	// and the status whose colour it takes (the Board's task state, its PR).
	colours map[int]string
	dim     bool // the cells with no colour of their own are greyed: a task that is done
	heading bool // a group's title (Settings' AGENT, VMs' AI SESSIONS, ...): the cursor passes over it
}

// hotkey is one entry of the header's legend and the help page.
type hotkey struct{ key, label string }

type tableView struct {
	name     string   // the `:name` that opens it, and its crumb
	title    string   // the table's title: "VMs"
	resource string   // the listing it needs: vms, images, sizes, repos; "" for none
	columns  []string // the titles
	rows     func(m *tuiModel) []tableRow
	hotkeys  []hotkey // the view's own, before the common ones
	stateCol int      // the column coloured by row.state, -1 for none
	empty    string   // what to say with no rows at all
	// ownFilter: rows applies the / filter itself (:vms keeps a
	// group's heading over the repositories that match).
	ownFilter bool
	// lastVaries: the last column is only shown when its cells differ
	// from row to row (the Board's HARNESS: it tells the tasks apart, and
	// says nothing when every task works under the same harness).
	lastVaries bool
	// optionalCol: this column is left out when no row has anything in
	// it (every cell is "-"): the VMs' TASK, which says nothing on a
	// machine the Board isn't used on, and would crowd the others. 0 for
	// none: the first column is never optional.
	optionalCol int
}

// commonHotkeys apply in every table view.
var commonHotkeys = []hotkey{
	{":", "command"}, {"/", "filter"}, {"?", "help"}, {",", "settings"}, {"R", "refresh"}, {"esc", "back"}, {"q", "quit"},
}

// rowKeys is what a key on a row means, in every view that has it
// (docs/plans/tui-simplification.md, §2): a view gives a key this
// meaning or leaves it out, so `r` can't mean redo on one table and
// resume on the next. enter is each view's own (open, as fits the row).
// TestTUIOneSetOfKeys holds every view's hotkeys to it.
var rowKeys = map[string]string{
	"n":      "new",
	"a":      "agent",
	"s":      "shell",
	"u":      "use",
	"p":      "pause/resume",
	"o":      "open PR",
	"l":      "log",     // Board only: a task's conversation, as kept here
	"h":      "harness", // Board only: a task's own
	"e":      "edit",    // Board only: a todo task's text, before an agent has it
	"r":      "start",   // Board only: a task's agent, without going to it
	"v":      "cards",   // Board only: a card per task, or the rows again
	"0-4":    "state",   // Board only: only the tasks in one state (boardFilters)
	"0-3":    "state",   // VMs only: only the VMs in one state (vmFilters)
	"y":      "json",
	"ctrl-r": "restart",
	"ctrl-d": "delete",
	"space":  "select",     // a VM or a task: ctrl-d then takes all the selected
	"ctrl-a": "select all", // Board only: every task listed
	"d":      "describe",   // a VM, or a task's details: enter is the shell or the agent there
	"+":      "add to project",
	"x":      "AI sessions", // VMs only: shows or hides them
	"←↑↓→":   "move",        // Settings: across its boxes
}

// tuiViews are the views `:name` opens. providersView isn't one: it is
// the provider pick, which `:provider` opens; nor is reposView, the repo
// pick, which n on the Board opens.
var tuiViews = []*tableView{boardView, vmsView, capacityView, settingsView}

// findView is the view `:name` means, nil for none.
func findView(name string) *tableView {
	name = strings.ToLower(strings.TrimSpace(name))
	for _, v := range tuiViews {
		if v.name == name {
			return v
		}
	}
	return nil
}

var vmsView = &tableView{
	name:     "vms",
	title:    "VMs",
	resource: "vms",
	columns: []string{
		"NAME", "TASK", "STATE", "PUBLIC IP", "TYPE", "IMAGE", "LOCATION", "AGE", "COST/H",
	},
	stateCol:    2,
	optionalCol: 1,
	empty:       "No VMs yet. Press n to create one.",
	hotkeys: []hotkey{
		{"enter", "shell"}, {"n", "new"}, {"a", "agent"}, {"s", "shell"}, {"p", "pause/resume"},
		{"d", "describe"}, {"y", "json"}, {"ctrl-r", "restart"}, {"space", "select"}, {"ctrl-d", "delete"},
		{"x", "AI sessions"}, {"0-3", "state"},
	},
	// A group's heading stays over its rows that match the / filter.
	ownFilter: true,
	// The VMs onctl agent ran on, then the others, each under a heading;
	// no headings when there are no sessions to tell apart. The sessions'
	// is only their count until x shows them, or a filter looks for one:
	// they're running all the same, so never hidden without a word. m.vms
	// is in sortVMs' order: running first, newest first. TASK is the
	// Board's task on the VM, coloured by its state as the Board's STATE
	// is, so the / filter finds a VM by its task too.
	rows: func(m *tuiModel) []tableRow {
		var agents, others []tableRow
		sessions := false // there are some, whatever 1-3 leaves of them
		for i := range m.vms {
			vm := &m.vms[i]
			isAgent := m.agentVMs[vm.Name]
			sessions = sessions || isAgent
			if m.vmOnly != "" && vmFilterState(vm.Status) != m.vmOnly {
				continue
			}
			state := vm.Status
			if v, ok := m.pending[vm.Name]; ok {
				state = presentTense(v)
			}
			task := m.boxTask(vm.Name)
			row := tableRow{
				key:   vm.Name,
				state: vm.Status,
				cells: []string{vm.Name, orDash(vmTaskCell(task, vmTaskWidth)), state, orDash(vm.IP), orDash(vm.Type), imageCell(*vm), orDash(vm.Location), vmAge(vm.CreatedAt), costPerHour(*vm)},
			}
			if task != nil {
				row.colours = map[int]string{1: string(task.State)}
			}
			if isAgent {
				agents = append(agents, row)
			} else {
				others = append(others, row)
			}
		}
		filter := m.filter.Value()
		if !sessions {
			return filterRows(others, filter)
		}
		var rows []tableRow
		if !m.showAgents && m.vmOnly == "" && strings.TrimSpace(filter) == "" {
			rows = append(rows, tableRow{key: "g:AI SESSIONS", heading: true, cells: []string{fmt.Sprintf("AI SESSIONS (%d) hidden, x shows them", len(agents))}})
			agents = nil
		}
		for _, g := range []struct {
			title string
			rows  []tableRow
		}{{"AI SESSIONS", agents}, {"OTHER VMS", others}} {
			if shown := filterRows(g.rows, filter); len(shown) > 0 {
				rows = append(rows, tableRow{key: "g:" + g.title, heading: true, cells: []string{fmt.Sprintf("%s (%d)", g.title, len(shown))}})
				rows = append(rows, shown...)
			}
		}
		return rows
	},
}

// vmFilters are :vms's number keys, as the Board's are its own: each
// lists only the VMs in one state, in the table's order, and 0 lists them
// all again.
var vmFilters = map[string]string{
	"0": "",
	"1": "running",
	"2": "paused",
	"3": "dead",
}

// vmFilterState is which of vmFilters lists a VM with this status.
func vmFilterState(status string) string {
	return vmFilters[strconv.Itoa(vmStateRank(status)+1)]
}

// vmTaskWidth is the most of a task's title the VMs' TASK column shows:
// less than the Board's, the row has the VM's own columns to fit too.
const vmTaskWidth = 30

// boxTask is the Board's task on the box named name, nil when there is
// none. Two tasks naming the same box (one done, the box taken up for
// another) are told apart by their state: an open one wins over a done
// one, and between two alike the later in the file.
func (m *tuiModel) boxTask(name string) *board.Task {
	var found *board.Task
	for _, t := range m.tasks {
		if t.Box != name {
			continue
		}
		if found == nil || found.State == board.Done || t.State != board.Done {
			found = t
		}
	}
	return found
}

// vmTaskCell is a task as the VMs' TASK column shows it: its number and
// title, the title cut to width; "" with no task.
func vmTaskCell(t *board.Task, width int) string {
	if t == nil {
		return ""
	}
	return "#" + strconv.Itoa(t.ID) + " " + truncateLine(boardTitle(t), width)
}

// describeVMPage is a VM's d page: describeVM, and the Board's task on
// it when there is one, its title whole.
func (m *tuiModel) describeVMPage(vm cloud.Vm) []string {
	lines := describeVM(vm)
	if t := m.boxTask(vm.Name); t != nil {
		lines = append(lines, "", fmt.Sprintf("%-16s#%d %s (%s)", "Task:", t.ID, boardTitle(t), t.State))
	}
	return lines
}

// imageCell is the IMAGE column: the image's name alone, without the
// registry, directory or scheme in front of it (ubuntu:24.04, not
// docker.io/library/ubuntu:24.04), so a long reference doesn't push the
// columns after it off the screen. For fc and ch it's the base image
// the VM was cloned from: its own disk is <vm dir>/rootfs.ext4, the same
// name on every row. d shows the whole of both.
func imageCell(vm cloud.Vm) string {
	img := vm.Image
	if vm.BaseImage != "" {
		img = vm.BaseImage
	}
	img = strings.TrimRight(img, "/")
	if i := strings.LastIndex(img, "/"); i >= 0 {
		img = img[i+1:]
	}
	return orDash(img)
}

// agentRegistry is the VMs onctl agent ran on from this machine. A
// variable for tests.
var agentRegistry = boxrun.ReadRegistry

// agentVMs are the names of the vms onctl agent ran on: those whose
// labels say so (boxes), or that this machine's registry has.
func agentVMs(vms []cloud.Vm) map[string]bool {
	reg := agentRegistry()
	out := map[string]bool{}
	for _, vm := range vms {
		if _, ok := reg[vm.Name]; ok || vm.Labels[boxrun.LabelRun] != "" {
			out[vm.Name] = true
		}
	}
	return out
}

// providersView is the provider pick: `:provider` with no name (k9s's
// `:ctx`), and the first page when no provider is set. The providers
// onctl knows, the current one marked; enter switches to the row's.
var providersView = &tableView{
	name:     "providers",
	title:    "Providers",
	resource: "",
	columns:  []string{"NAME", "PROVIDER", "WHERE", "CURRENT", "HERE"},
	stateCol: 4,
	empty:    "No providers.",
	hotkeys:  []hotkey{{"enter", "switch to provider"}},
	rows: func(m *tuiModel) []tableRow {
		var rows []tableRow
		for _, name := range cloudProviderList {
			// The current one says which won: -p, ONCTL_CLOUD or the
			// saved pick.
			current := ""
			if name == cloudProvider {
				current = strings.TrimSpace("* " + providerSource())
			}
			// The full name and where it runs (providerChoices); greyed
			// with why when this host can't run it.
			p := providerPlaces[name]
			here, state := "", ""
			if why := providerUnavailable(name); why != "" {
				here, state = why, "unavailable"
			}
			rows = append(rows, tableRow{key: name, state: state, cells: []string{name, orDash(p.title), p.kind.offering(), current, here}})
		}
		return rows
	},
}

// filterRows keeps the rows with filter (lowercase) in any cell.
func filterRows(rows []tableRow, filter string) []tableRow {
	filter = strings.ToLower(strings.TrimSpace(filter))
	if filter == "" {
		return rows
	}
	var out []tableRow
	for _, r := range rows {
		for _, c := range r.cells {
			if strings.Contains(strings.ToLower(c), filter) {
				out = append(out, r)
				break
			}
		}
	}
	return out
}

// describeVM is the `d` page: the VM as `kubectl describe` would lay it
// out, everything the provider says about it.
func describeVM(vm cloud.Vm) []string {
	kv := func(k, v string) string { return fmt.Sprintf("%-16s%s", k+":", v) }
	var lines []string
	lines = append(lines, kv("Name", vm.Name))
	if vm.ID != "" && vm.ID != vm.Name {
		lines = append(lines, kv("ID", vm.ID))
	}
	lines = append(lines, kv("State", vm.Status))
	lines = append(lines, kv("Provider", orDash(vm.Provider)))
	lines = append(lines, kv("Public IP", orDash(vm.IP)))
	lines = append(lines, kv("Private IP", orDash(vm.PrivateIP)))
	lines = append(lines, kv("Type", orDash(vm.Type)))
	lines = append(lines, kv("Image", orDash(vm.Image)))
	if vm.BaseImage != "" {
		lines = append(lines, kv("Base Image", vm.BaseImage))
	}
	lines = append(lines, kv("Location", orDash(vm.Location)))
	if vm.SSHPort > 0 {
		lines = append(lines, kv("SSH Port", strconv.Itoa(vm.SSHPort)))
	}
	if vm.SSHKeyID != "" {
		lines = append(lines, kv("SSH Key ID", vm.SSHKeyID))
	}
	if caps, err := cloud.CapabilitiesOf(vm.Provider); err == nil && caps.SSHReady.Value != cloud.ReadyNever {
		ready := "no"
		if vm.SSHReady {
			ready = "yes"
		}
		lines = append(lines, kv("SSH Ready", ready))
	}
	if !vm.CreatedAt.IsZero() {
		lines = append(lines, kv("Created", stamp(vm.CreatedAt)+" ("+vmAge(vm.CreatedAt)+" ago)"))
	}
	if c := vm.Cost; c.CostPerHour > 0 || c.CostPerMonth > 0 || c.AccumulatedCost > 0 {
		lines = append(lines, "", "Cost:")
		lines = append(lines, "  "+kv("Per Hour", fmt.Sprintf("%.4f %s", c.CostPerHour, c.Currency)))
		lines = append(lines, "  "+kv("Per Month", fmt.Sprintf("%.2f %s", c.CostPerMonth, c.Currency)))
		lines = append(lines, "  "+kv("Accumulated", fmt.Sprintf("%.4f %s", c.AccumulatedCost, c.Currency)))
	}
	return lines
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// vmAge is ls's AGE column; "-" when the provider didn't say.
func vmAge(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return durationFromCreatedAt(t)
}

// costPerHour is ls's COST/H column; "-" when the provider has no price.
func costPerHour(vm cloud.Vm) string {
	if vm.Cost.CostPerHour == 0 {
		return "-"
	}
	return fmt.Sprintf("%.4f%s", vm.Cost.CostPerHour, vm.Cost.Currency)
}

func stamp(t time.Time) string { return t.Local().Format(time.DateTime) }
