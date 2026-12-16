package cmd

import (
	"context"
	"errors"
	"fmt"

	"os"
	"os/exec"
	"strings"
	"time"

	boxrun "github.com/cdalar/onctl/pkg/run"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// The Board's sessions (tuiboard.go): the boxes running an agent
// (runs.go), with what it is doing -- herdr's status: working, blocked,
// idle, done -- and its pull request; and the task prompt the tui's n
// and r ask in.

// gotRuns takes a poll's runs, notifying for each that started
// waiting since the last one.
func (m *tuiModel) gotRuns(runs []boxrun.Run) {
	for _, s := range boxrun.NewlyWaiting(m.runStatuses, runs) {
		go notifyDesktop("Claude is waiting: "+s.Box, orDash(s.Repo)+" -- "+s.Status)
	}
	m.runStatuses = map[string]string{}
	for _, s := range runs {
		m.runStatuses[s.Box] = s.Status
	}
	m.runs = runs
}

// landOn shows view after :repos started something for it: back to it
// when :repos was opened by its n, opened otherwise.
func (m *tuiModel) landOn(view *tableView) tea.Cmd {
	if len(m.pages) > 1 && m.top().view == reposView && m.pages[len(m.pages)-2].view == view {
		m.pop()
		return nil
	}
	return m.openView(view)
}

// taskKind is what the task prompt is for.
type taskKind int

const (
	taskForBacklog taskKind = iota // a new task (the Board, :repos)
	taskForRedo                    // r on the Board: what to change on the pull request taskItem
	taskForSetting                 // an agent setting typed in (:settings); taskRepo is its key
)

// askText opens the task prompt for kind, about repo (and item).
func (m tuiModel) askText(kind taskKind, repo string, item int, ask string) (tea.Model, tea.Cmd) {
	m.startTask(kind, repo, item, ask)
	return m, m.task.Focus()
}

// startTask readies the prompt for kind, asking ask; the caller focuses it.
func (m *tuiModel) startTask(kind taskKind, repo string, item int, ask string) {
	m.tasking, m.taskRepo, m.taskFor, m.taskItem, m.taskAsk = true, repo, kind, item, ask
	m.taskProject, m.redoItem = "", 0
	m.task.SetValue("")
	m.task.EchoMode = textinput.EchoNormal
}

// taskTitle is the task dialog's title: what the text typed is for.
func (m tuiModel) taskTitle() string {
	switch m.taskFor {
	case taskForRedo:
		return fmt.Sprintf("Redo %s#%d", m.taskRepo, m.taskItem)
	case taskForSetting:
		return "Settings: " + m.taskRepo
	}
	return "New task on " + m.taskRepo
}

func (m tuiModel) handleTaskKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.tasking = false
		m.task.Blur()
		return m, nil
	case tea.KeyEnter:
		task := strings.TrimSpace(m.task.Value())
		if m.taskFor == taskForSetting { // empty is the default
			m.tasking = false
			m.task.Blur()
			return m.saveSetting(m.taskRepo, task)
		}
		if task == "" {
			return m, nil
		}
		m.tasking = false
		m.task.Blur()
		if m.taskFor == taskForRedo {
			return m.redo(m.taskRepo, m.taskItem, task)
		}
		return m.addBacklogTask(m.taskRepo, task)
	}
	var cmd tea.Cmd
	m.task, cmd = m.task.Update(msg)
	return m, cmd
}

// attachRun hands the terminal to the run on its box.
func (m tuiModel) attachRun(s boxrun.Run) (tea.Model, tea.Cmd) {
	b := agentConn(context.Background(), s.Box)
	if b == nil {
		return m, m.fail("can't reach %s", s.Box)
	}
	c := exec.Command("ssh", b.AttachArgs(boxrun.AttachScript(s), nil)...)
	c.Env = append(os.Environ(), "TERM=xterm-256color")
	return m, tea.ExecProcess(c, func(err error) tea.Msg {
		// Leaving herdr or tmux ends ssh with their status; there's
		// nothing to tell then.
		return tuiChildDoneMsg{verb: "attach", name: s.Box}
	})
}

// openPR is P: the box's branch pushed and a pull request opened from
// it, its URL flashed.
func (m tuiModel) openPR(s boxrun.Run) tea.Cmd {
	return func() tea.Msg {
		msg := tuiActionMsg{name: s.Box, verb: "push"}
		b := agentConn(context.Background(), s.Box)
		if b == nil {
			msg.err = errUnreachable
			return msg
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		out, err := b.Output(ctx, boxrun.OpenPRScript(s.Dir))
		if err != nil {
			msg.err = err
			return msg
		}
		msg.result = "pull request: " + strings.TrimSpace(string(out))
		return msg
	}
}

var errUnreachable = errors.New("can't reach the box")
