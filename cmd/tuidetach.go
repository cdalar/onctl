package cmd

import (
	"os"
	"path/filepath"

	boxrun "github.com/cdalar/onctl/pkg/run"

	tea "github.com/charmbracelet/bubbletea"
)

// Before the tui hands the terminal to an agent's session, it says how to
// get back: once there, the screen is herdr's or tmux's, and someone who
// doesn't know the key is stuck in it. "Don't show again" leaves a file in
// ~/.onctl, not a setting in onctl.yaml, which not every provider has.

// detachNoticeFile, in ~/.onctl, is there once the notice isn't wanted.
const detachNoticeFile = "no-detach-notice"

// detachNoticeOff is whether the notice was turned off (a variable so
// tests needn't depend on the home directory they run in).
var detachNoticeOff = func() bool {
	dir, err := onctlHome()
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(dir, detachNoticeFile))
	return err == nil
}

// turnOffDetachNotice keeps the notice from being shown again.
func turnOffDetachNotice() error {
	dir, err := onctlHome()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, detachNoticeFile), nil, 0o600)
}

// sayingDetachKey goes into a session with enter, after saying which key
// comes back to back, unless that was turned off. Esc stays.
func (m tuiModel) sayingDetachKey(back string, enter func(m tuiModel) (tea.Model, tea.Cmd)) (tea.Model, tea.Cmd) {
	if detachNoticeOff() {
		return enter(m)
	}
	// herdr's and tmux's are the same key.
	key := boxrun.Herdr{}.DetachKeys()
	body := wrapLines("Press "+key+" in the session to leave it and come back to "+back+". The agent keeps running.", m.alertWidth())
	m.choose("Before you go in: "+key+" comes back", body,
		tuiChoice{key: "enter", label: "go in", do: enter},
		tuiChoice{key: "d", label: "don't show again", do: func(m tuiModel) (tea.Model, tea.Cmd) {
			err := turnOffDetachNotice()
			next, cmd := enter(m)
			if err != nil { // flashed: a popup would keep the session from opening
				nm := next.(tuiModel)
				return nm, tea.Batch(cmd, nm.say("couldn't save that, so it will be shown again: %v", err))
			}
			return next, cmd
		}},
	)
	m.dialog.sel = 0 // enter goes in, which is what was asked for
	return m, nil
}
