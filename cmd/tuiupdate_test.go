package cmd

import (
	"errors"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// withVersion makes the build a release one (or not) for a test.
func withVersion(t *testing.T, v string) {
	t.Helper()
	old := Version
	Version = v
	t.Cleanup(func() { Version = old })
}

// A newer release is told on the header, where it stays, and said once
// when it's found -- unless the start already said something, which a
// notice mustn't push out. Nothing newer leaves the header as it was.
func TestTUIUpdateNotice(t *testing.T) {
	withVersion(t, "v0.1.50-abc1234")
	m := listed(t, tuiFixture(), 120, 40)
	next, _ := m.Update(tuiUpdateCheckMsg{})
	m = next.(tuiModel)
	if m.newRelease != "" || m.flash != "" || strings.Contains(strings.Join(m.infoBlock(), "\n"), "→") {
		t.Errorf("no newer release: newRelease=%q flash=%q", m.newRelease, m.flash)
	}

	next, _ = m.Update(tuiUpdateCheckMsg{latest: "v0.1.51"})
	m = next.(tuiModel)
	info := strings.Join(m.infoBlock(), "\n")
	if m.newRelease != "v0.1.51" || !strings.Contains(info, "v0.1.50-abc1234") || !strings.Contains(info, "v0.1.51 (:update)") {
		t.Errorf("header = %q, want Rev with v0.1.51 and :update", info)
	}
	if m.flashErr || !strings.Contains(m.flash, "v0.1.51") || !strings.Contains(m.flash, ":update") {
		t.Errorf("flash = %q, want the release and how to install it", m.flash)
	}
	// The help page says what :update is.
	m.pushHelp()
	if !strings.Contains(strings.Join(m.top().lines, "\n"), ":update") {
		t.Error("help doesn't mention :update")
	}

	// A start flash (a provider switch) stays; the header still tells.
	m = listed(t, tuiFixture(), 120, 40)
	m.setFlash("switched to boxes", false)
	next, _ = m.Update(tuiUpdateCheckMsg{latest: "v0.1.51"})
	m = next.(tuiModel)
	if m.flash != "switched to boxes" || m.newRelease != "v0.1.51" {
		t.Errorf("flash=%q newRelease=%q, want the start flash kept", m.flash, m.newRelease)
	}
}

// The check runs only where the notice would: on a release build, not
// turned off, and never in a web page (checkUpdate is nil there).
func TestTUIUpdateCheckWanted(t *testing.T) {
	t.Setenv("ONCTL_NO_UPDATE_NOTIFIER", "")
	t.Setenv("CI", "")
	withVersion(t, "Not Set")
	if newTUI(nil).checkUpdate() != nil {
		t.Error("a development build checked for releases")
	}
	withVersion(t, "v0.1.50-abc1234")
	if newTUI(nil).checkUpdate() == nil {
		t.Error("a release build didn't check")
	}
	t.Setenv("ONCTL_NO_UPDATE_NOTIFIER", "1")
	if newTUI(nil).checkUpdate() != nil {
		t.Error("ONCTL_NO_UPDATE_NOTIFIER=1 didn't turn the check off")
	}
	t.Setenv("ONCTL_NO_UPDATE_NOTIFIER", "")
	childInProcess = func(string, string, []string) tea.Cmd { return nil }
	t.Cleanup(func() { childInProcess = nil })
	if newTUI(nil).checkUpdate() != nil {
		t.Error("a web page checked for releases it can't install")
	}
}

// :update asks first and says what follows; a development build is
// refused with where a release comes from, as `onctl update` says. It
// works before a provider is picked: it has nothing to do with one.
func TestTUIUpdateCommand(t *testing.T) {
	if !slices.Contains(tuiCommands(), "update") {
		t.Error("tab doesn't complete :update")
	}
	withVersion(t, "Not Set")
	m := listed(t, tuiFixture(), 120, 40)
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "update")
	m, _ = press(t, m, "enter")
	if !m.flashErr || !strings.Contains(m.flash, "no release version") || !strings.Contains(m.flash, "get.sh") {
		t.Errorf("development build: flash=%q", m.flash)
	}
	m = ack(t, m)

	withVersion(t, "v0.1.50-abc1234")
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "update")
	m, _ = press(t, m, "enter")
	if m.dialog == nil || m.dialog.title != "Update onctl?" || m.dialog.yes == nil {
		t.Fatalf("dialog = %+v, want the update question", m.dialog)
	}
	body := strings.Join(m.dialog.body, " ")
	if !strings.Contains(body, "latest release") || !strings.Contains(body, "v0.1.50") || !strings.Contains(body, "start onctl again") {
		t.Errorf("body = %q, want what it does and that the tui stays on v0.1.50", body)
	}
	declined, cmd := press(t, m, "n")
	if declined.dialog != nil || cmd != nil {
		t.Error("n didn't leave things as they were")
	}
	// With a release known, the question names it.
	m.dialog = nil
	m.newRelease = "v0.1.51"
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "update")
	m, _ = press(t, m, "enter")
	if m.dialog == nil || !strings.Contains(strings.Join(m.dialog.body, " "), "with v0.1.51") {
		t.Errorf("dialog = %+v, want v0.1.51 named", m.dialog)
	}
	m, cmd = press(t, m, "y")
	if m.dialog != nil || cmd == nil {
		t.Error("y didn't start onctl update")
	}

	// Before a provider is picked.
	p := newTUI(nil)
	p.picking = true
	p.pages = []page{{kind: pageTable, view: providersView}}
	p, _ = press(t, p, ":")
	p = typeIn(t, p, "update")
	p, _ = press(t, p, "enter")
	if p.dialog == nil || p.dialog.title != "Update onctl?" {
		t.Errorf("picking: dialog=%+v, want the update question", p.dialog)
	}

	// In a web page there is nothing to replace.
	childInProcess = func(string, string, []string) tea.Cmd { return nil }
	t.Cleanup(func() { childInProcess = nil })
	w := listed(t, tuiFixture(), 120, 40)
	w, _ = press(t, w, ":")
	w = typeIn(t, w, "update")
	w, _ = press(t, w, "enter")
	if !w.flashErr || !strings.Contains(w.flash, "web page") {
		t.Errorf("web page: flash=%q", w.flash)
	}
}

// What `onctl update` did: its reason when it failed; up to date, with
// the header's notice gone; or installed -- then the tui, still the old
// binary, says so in a popup and on the header until it's restarted, and
// :update doesn't install it twice.
func TestTUIUpdated(t *testing.T) {
	withVersion(t, "v0.1.50-abc1234")
	m := listed(t, tuiFixture(), 120, 40)
	m.newRelease = "v0.1.51"

	next, _ := m.Update(tuiUpdatedMsg{err: errors.New("exit status 1"), stderr: "Error: could not look up the latest release: GitHub answered 403 Forbidden\n"})
	f := next.(tuiModel)
	if !f.flashErr || f.flash != "onctl update: could not look up the latest release: GitHub answered 403 Forbidden" || f.newRelease != "v0.1.51" {
		t.Errorf("failed: flash=%q newRelease=%q", f.flash, f.newRelease)
	}

	next, _ = m.Update(tuiUpdatedMsg{})
	u := next.(tuiModel)
	if u.flashErr || !strings.Contains(u.flash, "up to date") || u.newRelease != "" || u.updatedTo != "" || u.updateNotice() != "" {
		t.Errorf("up to date: flash=%q newRelease=%q updatedTo=%q", u.flash, u.newRelease, u.updatedTo)
	}

	next, _ = m.Update(tuiUpdatedMsg{changed: true, installed: "v0.1.51"})
	m = next.(tuiModel)
	if m.updatedTo != "v0.1.51" || m.newRelease != "" {
		t.Errorf("installed: updatedTo=%q newRelease=%q", m.updatedTo, m.newRelease)
	}
	if m.dialog == nil || !m.dialog.alert {
		t.Fatalf("dialog = %+v, want a popup", m.dialog)
	}
	body := strings.Join(m.dialog.body, " ")
	if !strings.Contains(body, "onctl v0.1.51 is installed") || !strings.Contains(body, "still runs v0.1.50-abc1234") || !strings.Contains(body, "start onctl again") {
		t.Errorf("body = %q", body)
	}
	info := strings.Join(m.infoBlock(), "\n")
	if !strings.Contains(info, "v0.1.51 installed") || !strings.Contains(info, "restart onctl") {
		t.Errorf("header = %q, want the installed release and a restart", info)
	}
	m = ack(t, m)
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "update")
	m, _ = press(t, m, "enter")
	if m.dialog == nil || !m.dialog.alert || !strings.Contains(m.flash, "installed already") {
		t.Errorf(":update again: dialog=%+v flash=%q, want it refused", m.dialog, m.flash)
	}

	// A new binary whose version couldn't be read is still an update.
	next, _ = u.Update(tuiUpdatedMsg{changed: true})
	n := next.(tuiModel)
	if n.updatedTo == "" || n.dialog == nil || !strings.Contains(strings.Join(n.dialog.body, " "), "A new onctl release is installed") {
		t.Errorf("unknown version: updatedTo=%q dialog=%+v", n.updatedTo, n.dialog)
	}
}
