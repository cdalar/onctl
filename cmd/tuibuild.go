package cmd

import (
	"strings"

	"github.com/cdalar/onctl/internal/providerfc"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// The tui's build form, b on :images on fc: `onctl images build SOURCE
// -n name` as two fields, run in the foreground like create. Back here,
// the cursor is on the new image, where c creates a VM from it.
type tuiBuildForm struct {
	source, name textinput.Model
	onName       bool
}

func (m tuiModel) openBuild() (tea.Model, tea.Cmd) {
	if !buildsImages() {
		return m, m.fail("images are built for Firecracker only: switch with :provider fc")
	}
	in := func(placeholder string) textinput.Model {
		t := textinput.New()
		t.Prompt = ""
		t.Placeholder = placeholder
		t.CharLimit = 400
		return t
	}
	m.build = &tuiBuildForm{source: in("./Dockerfile, a directory, or nginx:1.29"), name: in("from the source")}
	return m, m.build.source.Focus()
}

// active is the field with the cursor.
func (f *tuiBuildForm) active() *textinput.Model {
	if f.onName {
		return &f.name
	}
	return &f.source
}

func (f *tuiBuildForm) update(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	*f.active(), cmd = f.active().Update(msg)
	return cmd
}

func (m tuiModel) handleBuildKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	f := m.build
	switch msg.Type {
	case tea.KeyEsc:
		m.build = nil
		return m, nil
	case tea.KeyTab, tea.KeyDown, tea.KeyShiftTab, tea.KeyUp:
		f.active().Blur()
		f.onName = !f.onName
		return m, f.active().Focus()
	case tea.KeyEnter:
		source, name := strings.TrimSpace(f.source.Value()), strings.TrimSpace(f.name.Value())
		// Checked here too: the form is still open to correct it in.
		image, err := providerfc.BuiltImage(source, name)
		if err != nil {
			return m, m.fail("%v", err)
		}
		m.build = nil
		return m.runChild("build", image, buildArgs(source, name))
	}
	return m, f.update(msg)
}

// buildArgs is the `onctl images build` command line for the form.
func buildArgs(source, name string) []string {
	args := []string{"images", "build", source}
	if name != "" {
		args = append(args, "-n", name)
	}
	return tuiChildArgs(args...)
}

// lines is the form, drawn inside the box.
func (f *tuiBuildForm) lines(width int) []string {
	field := func(label string, in *textinput.Model, active bool) string {
		mark := "   "
		if active {
			mark = k9s.prompt.Render(" ▸ ")
		}
		return fit(mark+k9s.infoKey.Render(padRight(label, 7))+in.View(), width)
	}
	return []string{"",
		field("From", &f.source, !f.onName),
		field("Name", &f.name, f.onName),
		"",
		" " + k9s.hotKey.Render("<tab>") + " " + k9s.hotLabel.Render("next field") + "   " +
			k9s.hotKey.Render("<enter>") + " " + k9s.hotLabel.Render("build") + "   " +
			k9s.hotKey.Render("<esc>") + " " + k9s.hotLabel.Render("cancel"),
		"",
		fit(" "+k9s.dim.Render("From is a Dockerfile, a directory with one, or a container image. Debian, Ubuntu or RHEL-like; not Alpine."), width),
		fit(" "+k9s.dim.Render("Runs `onctl images build` in the foreground; you're back here when it's done."), width)}
}
