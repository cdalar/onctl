package cmd

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/cdalar/onctl/pkg/board"
	tea "github.com/charmbracelet/bubbletea"
)

// d on a task: its details, a page with room for what a row or a card
// cuts off -- the whole of the task's text first of all -- and what the
// Board knows of the task besides: its repo, state, agent, box, pull
// request, harness, what it was started with, when it was added and
// whether its conversation is kept here; then the agent's run on the box
// (its branch, directory, multiplexer) and the box's VM as d on :vms has
// it, its size included. It follows the Board's data, as
// a VM's describe does, so the agent's word on it changes as the row's
// does.

// describeTask is t's details page.
func (m *tuiModel) describeTask(t *board.Task) []string {
	kv := func(k, v string) string { return fmt.Sprintf("%-10s%s", k+":", v) }
	lines := []string{kv("Task", "#"+strconv.Itoa(t.ID))}
	if t.Session != "" {
		lines = append(lines, kv("Title", t.Session))
	}
	lines = append(lines, kv("Repo", orDash(repoLabel(t.Repo))))
	state := stateCell(t.State)
	if !t.Done.IsZero() {
		state += ", " + stamp(t.Done) + " (" + ago(time.Since(t.Done)) + ")"
	}
	lines = append(lines, kv("State", state))
	agent, colour := m.taskAgent(t)
	if cell := m.agentWithProgress(t, agentCell(agent, colour)); cell != "" {
		if a := m.taskActivity(t); a != "" {
			cell += " · " + a
		}
		lines = append(lines, kv("Agent", cell))
	}
	box := orDash(t.Box)
	if t.Box == "" && t.State == board.Todo {
		box = "no box yet"
	}
	lines = append(lines, kv("Box", box))
	pr := orDash(t.PR)
	if t.PR != "" && t.PRState != "" {
		pr += " (" + string(t.PRState) + ")"
	}
	lines = append(lines, kv("PR", pr))
	lines = append(lines, kv("Harness", orDash(taskHarness(t, unaskedHarness()))))
	// The task's own, picked when it was started again (ctrl-r).
	for _, own := range [][2]string{{"Coder", t.Agent}, {"LLM", t.LLM}, {"Model", t.Model}} {
		if own[1] != "" {
			lines = append(lines, kv(own[0], own[1]))
		}
	}
	if !t.Created.IsZero() {
		lines = append(lines, kv("Created", stamp(t.Created)+" ("+ago(time.Since(t.Created))+")"))
	}
	switch {
	case m.saved[t.Box] != "":
		lines = append(lines, kv("Log", "kept on this machine: l shows it"))
	case t.Box != "":
		lines = append(lines, kv("Log", "nothing kept on this machine yet"))
	}
	if t.Box != "" {
		lines = append(lines, kv("Network", "a shows what its box asked of sandbox-proxy"))
	}
	lines = append(lines, m.describeTaskBox(t)...)
	lines = append(lines, "")
	text := strings.TrimSpace(plain(t.Task))
	if text == "" {
		return append(lines, noTask)
	}
	width := max(m.width-4, 40)
	for _, para := range strings.Split(text, "\n") {
		if strings.TrimSpace(para) == "" {
			lines = append(lines, "")
			continue
		}
		lines = append(lines, wrapLines(para, width)...)
	}
	return lines
}

// describeTaskBox is the details page's word on t's box: the agent's run
// there, when the box answered for it, and the VM (describeVM), when the
// provider lists it. Nothing for a task with no box, or whose box is gone.
func (m *tuiModel) describeTaskBox(t *board.Task) []string {
	if t.Box == "" {
		return nil
	}
	var lines []string
	if r := findRun(m.runs, t.Box); r != nil && r.Err == "" {
		kv := func(k, v string) string { return fmt.Sprintf("  %-16s%s", k+":", v) }
		attached := "no"
		if r.Attached {
			attached = "yes"
		}
		lines = append(lines, "", "Run:",
			kv("Branch", orDash(r.Branch)),
			kv("Dir", orDash(r.Dir)),
			kv("Mux", orDash(r.Mux)),
			kv("Attached", attached))
	}
	if vm := m.vm(t.Box); vm != nil {
		lines = append(lines, "", "VM:")
		for _, l := range describeVM(*vm) {
			if l != "" {
				l = "  " + l
			}
			lines = append(lines, l)
		}
	}
	return lines
}

// openTaskDetails is d on t: its details page, which follows the Board.
func (m tuiModel) openTaskDetails(t board.Task) (tea.Model, tea.Cmd) {
	id := t.ID
	m.push(page{kind: pageText, title: "#" + strconv.Itoa(id), task: id, lines: m.describeTask(&t),
		refresh: func(m *tuiModel) []string {
			if t := m.boardTask(strconv.Itoa(id)); t != nil {
				return m.describeTask(t)
			}
			return nil
		}})
	return m, nil
}
