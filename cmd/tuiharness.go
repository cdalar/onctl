package cmd

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/cdalar/onctl/pkg/board"
	"github.com/cdalar/onctl/pkg/harness"
	tea "github.com/charmbracelet/bubbletea"
)

// The harness pick, where the harnesses are listed (`onctl harness ls`):
// enter on Settings' Harness, which it sets, and h on a Board task with
// no box (harnessFor), whose agent alone works under the one picked. The
// default, none, a name typed in, then yours and the harness
// repository's, the one in use marked; enter picks the row's.

// The harness pick's rows that aren't one of the listed harnesses.
const (
	harnessPickDefault = "<default>"
	harnessPickNone    = "<none>"
	harnessPickOther   = "<other>"
)

// harnessAsk is what Settings' Harness asks when typed in.
const harnessAsk = "What the agent works under on the box: none, pr-only, pr-merge, another harness's name or a directory"

// defaultHarnessDescription is what a run gets when Settings name no
// harness.
const defaultHarnessDescription = "~/.onctl/harness/default when it is there, else pr-only for a task"

var harnessPickView = &tableView{
	name:     "harness",
	title:    "Harness",
	resource: "harnesses",
	columns:  []string{"HARNESS", "SOURCE", "DESCRIPTION", "CURRENT"},
	stateCol: -1,
	hotkeys:  []hotkey{{"enter", "pick"}},
	rows: func(m *tuiModel) []tableRow {
		set, _ := findAgentSetting("harness").value(agentFileSettings())
		def := defaultHarnessDescription
		if m.harnessFor != 0 {
			// For one task: the default is Settings', and what's marked
			// the task's own.
			if set != "" {
				def = "Settings' Harness: " + set
			} else {
				def = "Settings' Harness: " + def
			}
			set = ""
			if t := m.boardTask(strconv.Itoa(m.harnessFor)); t != nil {
				set = t.Harness
			}
		}
		mark := func(on bool) string {
			if on {
				return "*"
			}
			return ""
		}
		listed := false
		var rows []tableRow
		for _, h := range m.harnesses {
			desc := orDash(h.Description)
			if h.Error != "" {
				desc = "(unusable: " + h.Error + ")"
			}
			listed = listed || h.Name == set
			rows = append(rows, tableRow{key: h.Name, cells: []string{h.Name, h.Source, desc, mark(h.Name == set)}})
		}
		other := "a directory, or a name the list doesn't have: type it"
		if set != "" && set != harness.None && !listed {
			other = set
		}
		return append([]tableRow{
			{key: harnessPickDefault, cells: []string{"default", "", def, mark(set == "")}},
			{key: harnessPickNone, cells: []string{harness.None, "", "no harness: the agent works under your ~/.claude alone", mark(set == harness.None)}},
			{key: harnessPickOther, cells: []string{"other…", "", other, mark(set != "" && set != harness.None && !listed)}},
		}, rows...)
	},
}

// tuiListHarnesses is `onctl harness ls`: yours, then the harness
// repository's. A repository that can't be reached only leaves its own
// out, and err says why.
func tuiListHarnesses() ([]harness.Entry, error) {
	s, err := harnessStore(nil)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	return s.List(ctx)
}

// openHarnessPick opens the pick over the page you're on, so esc comes
// back to it: for the Board task item, or Settings' Harness when 0.
func (m tuiModel) openHarnessPick(item int) (tea.Model, tea.Cmd) {
	m.harnessFor = item
	m.push(page{kind: pageTable, view: harnessPickView})
	m.filter.SetValue("")
	cmds := []tea.Cmd{m.list("harnesses"), m.spinIfBusy()}
	if item != 0 {
		cmds = append(cmds, m.say("which harness does #%d's agent work under? enter on default takes Settings'; esc cancels", item))
	}
	return m, tea.Batch(cmds...)
}

// closeHarnessPick leaves the pick, when it is open: picked, or typed.
func (m *tuiModel) closeHarnessPick() {
	if m.top().view == harnessPickView {
		m.pop()
		m.filter.SetValue("")
	}
}

// pickHarness is enter on the harness pick's row key.
func (m tuiModel) pickHarness(key string) (tea.Model, tea.Cmd) {
	forTask := m.harnessFor != 0
	switch key {
	case harnessPickOther:
		if forTask {
			return m.askTaskHarness(m.harnessFor)
		}
		return askSetting("harness", harnessAsk)(m)
	case harnessPickDefault:
		key = ""
	case harnessPickNone:
		key = harness.None
	default:
		for _, h := range m.harnesses {
			if h.Name == key && h.Error != "" {
				return m, m.fail("%s can't be used: %s", key, h.Error)
			}
		}
	}
	if forTask {
		return m.saveTaskHarness(m.harnessFor, key)
	}
	return m.saveHarnessSetting(key)
}

// saveHarnessSetting writes Settings' Harness.
func (m tuiModel) saveHarnessSetting(value string) (tea.Model, tea.Cmd) {
	if err := saveAgentSetting("harness", value); err != nil {
		return m, m.fail("saving the setting: %v", err)
	}
	m.closeHarnessPick()
	if value == "" {
		return m, m.say("agents get the default harness: %s", defaultHarnessDescription)
	}
	return m, m.say("new agents work under the harness %s", value)
}

// askTaskHarness asks for the Board task item's harness by name.
func (m tuiModel) askTaskHarness(item int) (tea.Model, tea.Cmd) {
	t := m.boardTask(strconv.Itoa(item))
	if t == nil {
		return m, m.fail("#%d isn't on the Board any more", item)
	}
	next, cmd := m.askText(taskForRules, strconv.Itoa(item), "The harness for this task's agent: none, pr-only, pr-merge, another's name or a directory (empty: Settings' Harness)")
	nm := next.(tuiModel)
	nm.task.SetValue(t.Harness)
	nm.task.CursorEnd()
	return nm, cmd
}

// saveTaskHarness writes the Board task item's own harness into the
// file: "" for Settings'.
func (m tuiModel) saveTaskHarness(item int, value string) (tea.Model, tea.Cmd) {
	m.closeHarnessPick()
	return m, m.boardAct(item, "harness", func(f *board.File) error {
		t := f.Get(item)
		if t == nil {
			return fmt.Errorf("no task #%d on the Board", item)
		}
		t.Harness = value
		return nil
	})
}
