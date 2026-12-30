package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cdalar/onctl/pkg/board"

	boxrun "github.com/cdalar/onctl/pkg/run"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// The agents' boxes (runs.go), with what each is doing -- herdr's
// status: working, blocked, idle, done -- and its pull request, which the
// Board (tuiboard.go) shows on its tasks; and the prompt the tui's n asks
// in.

// gotRuns takes a poll's runs, notifying for each that started
// waiting since the last one.
func (m *tuiModel) gotRuns(runs []boxrun.Run) {
	for _, s := range boxrun.NewlyWaiting(m.runStatuses, runs) {
		title := "The agent's turn ended: " + s.Box
		if s.Status == "blocked" {
			title = "The agent asks you: " + s.Box
		}
		go notifyDesktop(title, orDash(s.Repo))
	}
	// The conversation is copied here whenever an agent stops for you --
	// the first time it is seen waiting too -- so it is there if the box
	// isn't any more.
	for _, s := range runs {
		if (s.Waiting() || s.Status == "idle") && m.runStatuses[s.Box] != s.Status {
			go saveConversationOf(s.Box)
		}
	}
	m.runStatuses = map[string]string{}
	for _, s := range runs {
		m.runStatuses[s.Box] = s.Status
	}
	m.runs = runs
}

// taskKind is what the task prompt is for.
type taskKind int

const (
	taskForBoard   taskKind = iota // a new task on the Board, on the repository picked; empty is a session with no task
	taskForSetting                 // an agent setting typed in (:settings); taskRepo is its key
	taskForRules                   // a Board task's harness (h on the Board); taskRepo is its id
	taskForImage                   // the image of a Board task's new box, typed in (the image pick's other…); taskRepo is its id
)

// askText opens the task prompt for kind, about repo.
func (m tuiModel) askText(kind taskKind, repo string, ask string) (tea.Model, tea.Cmd) {
	m.startTask(kind, repo, ask)
	return m, m.task.Focus()
}

// startTask readies the prompt for kind, asking ask; the caller focuses it.
func (m *tuiModel) startTask(kind taskKind, repo string, ask string) {
	m.tasking, m.taskRepo, m.taskFor, m.taskAsk = true, repo, kind, ask
	m.task.SetValue("")
	m.task.EchoMode = textinput.EchoNormal
}

// taskTitle is the task dialog's title: what the text typed is for.
func (m tuiModel) taskTitle() string {
	if m.taskFor == taskForSetting {
		return "Settings: " + m.taskRepo
	}
	if m.taskFor == taskForRules {
		return "Harness for #" + m.taskRepo
	}
	if m.taskFor == taskForImage {
		return "Image for #" + m.taskRepo
	}
	return "New task on " + repoLabel(m.taskRepo)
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
		m.tasking = false
		m.task.Blur()
		if m.taskFor == taskForImage {
			return m.startTaskWith(task)
		}
		if m.taskFor == taskForRules {
			id, _ := strconv.Atoi(m.taskRepo)
			return m, m.boardAct(id, "harness", func(f *board.File) error {
				t := f.Get(id)
				if t == nil {
					return fmt.Errorf("no task #%d on the Board", id)
				}
				t.Harness = task
				return nil
			})
		}
		return m.addTask(m.taskRepo, task)
	}
	var cmd tea.Cmd
	m.task, cmd = m.task.Update(msg)
	return m, cmd
}

// attachRun hands the terminal to the run on its box.
func (m tuiModel) attachRun(s boxrun.Run) (tea.Model, tea.Cmd) {
	c, done, err := attachCommand(s, nil)
	if err != nil {
		return m, m.fail("%v", err)
	}
	return m, tea.ExecProcess(c, func(err error) tea.Msg {
		done()
		// Leaving herdr or tmux ends ssh with their status; there's
		// nothing to tell then.
		return tuiChildDoneMsg{verb: "attach", name: s.Box}
	})
}

// attachCommand is the ssh that attaches this terminal to the run on its
// box. It lends the box this terminal's GitHub token while attached, as
// onctl agent's own attach does (--github forward): the agent's git push
// and gh go through it. done, once ssh has ended, takes it away again and
// says on progress (nil: nowhere) how often it was used.
func attachCommand(s boxrun.Run, progress io.Writer) (c *exec.Cmd, done func(), err error) {
	b := agentConn(context.Background(), s.Box)
	if b == nil {
		return nil, nil, fmt.Errorf("can't reach %s", s.Box)
	}
	extra, done := boxrun.ForwardGitHub(context.Background(), b, s.Box, boxrun.GitHubSocket, githubLogPath(), progress)
	c = exec.Command("ssh", b.AttachArgs(boxrun.AttachScript(s), extra)...)
	c.Env = append(os.Environ(), "TERM=xterm-256color")
	return c, done, nil
}

// githubLogPath is where the token server logs what it gave the boxes;
// "" without a home directory.
func githubLogPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".onctl", "claude", "github.log")
}
