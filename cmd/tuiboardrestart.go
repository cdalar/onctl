package cmd

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/cdalar/onctl/pkg/board"
	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// The Board's restart form (ctrl-r on a task): what the task's new
// attempt runs on, as six fields filled in with what Settings has now --
// the agent, its LLM and model, the size and image of the new box, and the
// harness for its agent.
// Each is typed; left/right walks the agent through the two there are,
// and the size and image through what the provider lists. Enter starts
// the task again from the beginning on a new box (restartingTask); the
// agent, LLM and model become the task's own.

// The form's fields, in order.
const (
	restartAgent = iota
	restartLLM
	restartModel
	restartSize
	restartImage
	restartHarness
	restartFields
)

var restartLabels = [restartFields]string{"Agent", "LLM", "Model", "Size", "Image", "Harness"}

type tuiRestartForm struct {
	id      int
	box     string // the one the task is on, which is deleted
	in      [restartFields]textinput.Model
	choices [restartFields][]string // what left/right walks through
	field   int
	loaded  bool // the provider's sizes and images are listed
}

func newTUIRestartForm(t board.Task, p restartPick) *tuiRestartForm {
	f := &tuiRestartForm{id: t.ID, box: t.Box}
	values := [restartFields]string{p.agent, p.llm, p.model, p.size, p.image, t.Harness}
	holders := [restartFields]string{"", "Anthropic, on Claude's login", "the default there", "the default", "the provider's default", "Settings' Harness"}
	for i := range f.in {
		in := textinput.New()
		in.Prompt = ""
		in.Placeholder = holders[i]
		in.CharLimit = 200
		in.SetValue(values[i])
		f.in[i] = in
	}
	f.choices[restartAgent] = []string{agentClaude, agentOpenCode}
	return f
}

// openRestart shows the form for t, filled in with Settings', and lists
// the sizes and images it can offer.
func (m tuiModel) openRestart(t board.Task) (tea.Model, tea.Cmd) {
	m.restartForm = newTUIRestartForm(t, settingsPick())
	c := m.c
	list := func() tea.Msg {
		var msg tuiCatalogMsg
		msg.images, _ = tuiListImages(c)
		msg.sizes, _ = tuiListSizes(c)
		return msg
	}
	return m, tea.Batch(list, m.restartForm.in[restartAgent].Focus())
}

// setCatalog fills the sizes and images in; fc's catalog also lists the
// kernel, which isn't an image to boot.
func (f *tuiRestartForm) setCatalog(msg tuiCatalogMsg) {
	f.loaded = true
	for _, s := range msg.sizes {
		f.choices[restartSize] = append(f.choices[restartSize], s.Name)
	}
	for _, img := range slices.DeleteFunc(msg.images, func(i cloud.CloudImage) bool { return i.Type == "kernel" }) {
		f.choices[restartImage] = append(f.choices[restartImage], img.Name)
	}
}

func (f *tuiRestartForm) update(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	f.in[f.field], cmd = f.in[f.field].Update(msg)
	return cmd
}

// cycle walks the active field by n through its choices, wrapping
// around; from a value that isn't one of them, right goes to the first
// and left to the last.
func (f *tuiRestartForm) cycle(n int) {
	names := f.choices[f.field]
	i := slices.Index(names, f.in[f.field].Value())
	if i == -1 && n < 0 {
		i = 0
	}
	f.in[f.field].SetValue(names[((i+n)%len(names)+len(names))%len(names)])
	f.in[f.field].CursorEnd()
}

// pick is the form's fields.
func (f *tuiRestartForm) pick() restartPick {
	return restartPick{agent: f.in[restartAgent].Value(), llm: f.in[restartLLM].Value(), model: f.in[restartModel].Value(),
		size: f.in[restartSize].Value(), image: f.in[restartImage].Value(),
		harness: f.in[restartHarness].Value(), harnessSet: true}
}

func (m tuiModel) handleRestartKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	f := m.restartForm
	move := func(n int) (tea.Model, tea.Cmd) {
		f.in[f.field].Blur()
		f.field = (f.field + n + restartFields) % restartFields
		return m, f.in[f.field].Focus()
	}
	switch msg.Type {
	case tea.KeyEsc:
		m.restartForm = nil
		return m, nil
	case tea.KeyTab, tea.KeyDown:
		return move(1)
	case tea.KeyShiftTab, tea.KeyUp:
		return move(-1)
	case tea.KeyLeft, tea.KeyRight:
		// A field with nothing to pick from is typed: the keys move in it.
		if len(f.choices[f.field]) > 0 {
			n := 1
			if msg.Type == tea.KeyLeft {
				n = -1
			}
			f.cycle(n)
			return m, nil
		}
	case tea.KeyEnter:
		return m.submitRestart()
	}
	var cmd tea.Cmd
	f.in[f.field], cmd = f.in[f.field].Update(msg)
	return m, cmd
}

// submitRestart deletes the box the task is on and then starts it on a
// new one, as the form says (restartTask). A pick that can't run leaves
// the form open.
func (m tuiModel) submitRestart() (tea.Model, tea.Cmd) {
	f := m.restartForm
	p := f.pick()
	if err := p.check(); err != nil {
		return m, m.setFlash(err.Error(), true)
	}
	// Not listed yet, a box that is there would pass for gone, and stay.
	if !m.loaded["vms"] {
		return m, tea.Batch(m.list("vms"), m.say("listing the boxes first: enter again in a moment"))
	}
	m.restartForm = nil
	t := m.boardTask(strconv.Itoa(f.id))
	if t == nil {
		return m, m.list("board")
	}
	box := t.Box
	if m.vm(box) == nil {
		return m.restartTask(f.id, p) // gone already: nothing to delete
	}
	m.pending[fmt.Sprintf("#%d", f.id)] = "restart" // the task is left alone meanwhile
	m.doneDeleted[box] = true                       // a done task's box isn't deleted twice
	id, c := f.id, m.c
	return m, tea.Batch(func() tea.Msg {
		return tuiRestartMsg{id: id, box: box, pick: p, err: c.Destroy(box)}
	}, m.spinIfBusy())
}

// tuiRestartMsg says how deleting the box of a task being restarted went.
type tuiRestartMsg struct {
	id   int
	box  string
	pick restartPick
	err  error
}

// restartTask takes task id off its box, which is gone by now, and starts
// it on a new one with p.
func (m tuiModel) restartTask(id int, p restartPick) (tea.Model, tea.Cmd) {
	if _, err := restartingTask(id, p); err != nil {
		return m, m.fail("#%d: %v", id, err)
	}
	t := m.boardTask(strconv.Itoa(id))
	if t == nil {
		return m, m.list("board")
	}
	t.State, t.Box, t.PR, t.Session = board.Todo, "", "", "" // until the file is read again
	p.onto(t)
	return m.startNewTask(*t, p.image, sizeArgs(p.size)...)
}

// lines is the form, drawn inside the box.
func (f *tuiRestartForm) lines(width int) []string {
	lines := []string{""}
	for i := range f.in {
		mark := "   "
		if f.field == i {
			mark = k9s.prompt.Render(" ▸ ")
		}
		lines = append(lines, fit(mark+k9s.infoKey.Render(padRight(restartLabels[i], 7))+f.in[i].View()+"  "+k9s.dim.Render(f.hint(i)), width))
	}
	return append(lines, "",
		" "+k9s.hotKey.Render("<tab>")+" "+k9s.hotLabel.Render("next field")+"   "+
			k9s.hotKey.Render("<←/→>")+" "+k9s.hotLabel.Render("pick from the list")+"   "+
			k9s.hotKey.Render("<enter>")+" "+k9s.hotLabel.Render("restart")+"   "+
			k9s.hotKey.Render("<esc>")+" "+k9s.hotLabel.Render("cancel"),
		"",
		" "+k9s.dim.Render("A new box, the task as the agent's first message. Filled in with Settings'; the agent, LLM and model stay the task's own."),
		" "+k9s.dim.Render("Its conversation isn't carried over: to carry on with it, esc, then s."),
		" "+k9s.dim.Render(f.box+" is deleted, with whatever on it isn't pushed."))
}

// hint says what field i takes, or what's on offer for it.
func (f *tuiRestartForm) hint(i int) string {
	switch i {
	case restartAgent:
		return agentClaude + " or " + agentOpenCode
	case restartLLM:
		return "your LLM server's URL; empty for Anthropic"
	case restartModel:
		if strings.TrimSpace(f.in[restartLLM].Value()) == "" {
			return "Claude's: opus, sonnet, or a full name"
		}
		return "the LLM server's"
	case restartHarness:
		return "none, pr-only, pr-merge, a name or a directory; empty: Settings'"
	}
	switch n := len(f.choices[i]); {
	case !f.loaded:
		return "listing…"
	case n > 0:
		return fmt.Sprintf("%d listed", n)
	}
	return "typed as is"
}
