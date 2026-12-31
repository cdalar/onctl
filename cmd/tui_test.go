package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/cloud"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// tuiFakeProvider is a CloudProviderInterface (with sizes and images)
// that records the calls the tui makes, so the tests check the tui
// drives the provider exactly as the subcommands would.
type tuiFakeProvider struct {
	vms        []cloud.Vm // what List returns (a stopped one among them)
	paused     []cloud.Vm // what ListPaused returns
	listErr    error      // what List fails with, when set
	destroyErr error      // what Destroy fails with, when set
	calls      []string
}

func (f *tuiFakeProvider) Deploy(v cloud.Vm) (cloud.Vm, error) {
	f.calls = append(f.calls, "deploy "+v.Name)
	return v, nil
}
func (f *tuiFakeProvider) Destroy(v cloud.Vm) error {
	f.calls = append(f.calls, "destroy "+v.Name)
	return f.destroyErr
}
func (f *tuiFakeProvider) Pause(v cloud.Vm, hot bool) error {
	f.calls = append(f.calls, "pause "+v.Name)
	return nil
}
func (f *tuiFakeProvider) Resume(v cloud.Vm) (cloud.Vm, error) {
	f.calls = append(f.calls, "resume "+v.Name+" key="+v.SSHKeyID)
	return cloud.Vm{Name: v.Name, IP: "10.0.0.9"}, nil
}
func (f *tuiFakeProvider) List() (cloud.VmList, error) {
	return cloud.VmList{List: f.vms}, f.listErr
}
func (f *tuiFakeProvider) ListPaused() (cloud.VmList, error) {
	return cloud.VmList{List: f.paused}, nil
}
func (f *tuiFakeProvider) CreateSSHKey(string) (string, error) {
	f.calls = append(f.calls, "sshkey")
	return "key-1", nil
}
func (f *tuiFakeProvider) SSHInto(string, int, string, []string, cloud.Stdio) error { return nil }
func (f *tuiFakeProvider) GetByName(name string) (cloud.Vm, error) {
	for _, v := range append(f.vms, f.paused...) {
		if v.Name == name {
			return v, nil
		}
	}
	return cloud.Vm{}, errors.New("not found")
}
func (f *tuiFakeProvider) ListImages() ([]cloud.CloudImage, error) {
	return []cloud.CloudImage{{Name: "debian-12", Description: "Debian 12"}, {Name: "ubuntu-24.04", Description: "Ubuntu 24.04"}}, nil
}
func (f *tuiFakeProvider) ListSizes() ([]cloud.CloudSize, error) {
	return []cloud.CloudSize{{Name: "small", VCPU: 2, MemoryMiB: 2048, Default: true}, {Name: "large", VCPU: 8, MemoryMiB: 16384}}, nil
}

func tuiFixture() *tuiFakeProvider {
	now := time.Now()
	return &tuiFakeProvider{
		vms: []cloud.Vm{
			{ID: "2", Name: "web", Status: "running", IP: "1.2.3.4", Type: "cpx21", Image: "ubuntu-24.04", Location: "fsn1", Provider: "hetzner",
				CreatedAt: now.Add(-2 * time.Hour), Cost: cloud.CostStruct{Currency: "EUR", CostPerHour: 0.0084, CostPerMonth: 5.49}},
			{ID: "3", Name: "db", Status: "running", IP: "1.2.3.5", Type: "cpx31", Image: "debian-12", Location: "nbg1", Provider: "hetzner", CreatedAt: now.Add(-1 * time.Hour)},
			{ID: "4", Name: "booting", Status: "BUILD", Provider: "hetzner", CreatedAt: now},
			// Powered off outside onctl: a server in List, which hetzner declares
			// paused ("off"); ls files it under PAUSED.
			{ID: "5", Name: "powered-off", Status: "off", Provider: "hetzner", CreatedAt: now.Add(-3 * time.Hour)},
		},
		paused: []cloud.Vm{
			{ID: "1", Name: "old-paused", Status: "paused", Provider: "hetzner", CreatedAt: now.Add(-48 * time.Hour)},
		},
	}
}

// withCloudProvider sets the provider name global for one test.
func withCloudProvider(t *testing.T, name string) {
	t.Helper()
	orig := cloudProvider
	cloudProvider = name
	t.Cleanup(func() { cloudProvider = orig })
}

// withInitNeeded says whether the machine has no .onctl directory yet, as
// far as the tui's switch to a provider is concerned.
func withInitNeeded(t *testing.T, needed bool) {
	t.Helper()
	orig := tuiNeedsInit
	tuiNeedsInit = func() bool { return needed }
	t.Cleanup(func() { tuiNeedsInit = orig })
}

func keys(rows []tableRow) string {
	var out []string
	for _, r := range rows {
		out = append(out, r.key)
	}
	return strings.Join(out, " ")
}

// listed is a model with the fixture's VMs in, as the real listing
// (through listVMs) delivers them.
func listed(t *testing.T, f *tuiFakeProvider, w, h int) tuiModel {
	t.Helper()
	m := newTUI(f)
	next, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m = next.(tuiModel)
	next, _ = m.Update(m.list("vms")())
	m = next.(tuiModel)
	if m.loading["vms"] {
		t.Fatal("still loading after the listing arrived")
	}
	return m
}

// The vms view is ls's two sections in one table: live VMs first (the
// stopped one List returned filed as paused), newest first, a fixed
// order no key changes; / narrows it without touching the data.
func TestTUIRowsOrderAndFilter(t *testing.T) {
	withCloudProvider(t, "hetzner") // the fixture's provider: its "off" is paused
	m := listed(t, tuiFixture(), 120, 40)
	if got, want := keys(m.rows()), "booting db web powered-off old-paused"; got != want {
		t.Fatalf("rows = %q, want %q", got, want)
	}
	for filter, want := range map[string]string{
		"WEB":     "web", // name, case-insensitively
		"nbg1":    "db",  // location
		"debian":  "db",  // image
		"1.2.3.":  "db web",
		"nothing": "",
	} {
		m.filter.SetValue(filter)
		if got := keys(m.rows()); got != want {
			t.Errorf("filter %q = %q, want %q", filter, got, want)
		}
	}
	m.filter.SetValue("")
	for _, key := range []string{"N", "A", "C", "0"} {
		m, _ = press(t, m, key)
		if got, want := keys(m.rows()), "booting db web powered-off old-paused"; got != want {
			t.Errorf("after %s: rows = %q, want the fixed order %q", key, got, want)
		}
	}
}

// 1-3 list only the VMs in one state, so the paused ones or the dead ones
// are found without reading the table. The hidden sessions are looked
// through too: a paused one still costs, and mustn't look like it isn't.
func TestTUIVMsStateFilter(t *testing.T) {
	withCloudProvider(t, "hetzner")
	f := tuiFixture()
	f.vms[1].Labels = map[string]string{boxrun.LabelRun: boxrun.RunRepo} // db
	m := listed(t, f, 140, 40)
	all := keys(m.rows())
	for key, want := range map[string]string{
		"1": "g:AI SESSIONS db g:OTHER VMS booting web",
		"2": "g:OTHER VMS powered-off old-paused",
		"3": "",
	} {
		one, _ := press(t, m, key)
		if got := keys(one.rows()); got != want {
			t.Errorf("%s: rows = %q, want %q", key, got, want)
		}
		for _, back := range []string{key, "0", "esc"} {
			two, _ := press(t, one, back)
			if got := keys(two.rows()); got != all || two.top().view != vmsView {
				t.Errorf("%s then %s: rows = %q, want %q", key, back, got, all)
			}
		}
	}

	m, _ = press(t, m, "3")
	if v := m.View(); !strings.Contains(v, "VMs<dead>[0]") || !strings.Contains(v, "No dead VMs. 0 shows them all.") {
		t.Errorf("view:\n%s", v)
	}
}

// runCmd runs cmd and returns the messages it produces, a batch
// flattened.
func runCmd(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	batch, ok := msg.(tea.BatchMsg)
	if !ok {
		return []tea.Msg{msg}
	}
	var out []tea.Msg
	for _, c := range batch {
		out = append(out, runCmd(c)...)
	}
	return out
}

// press sends one key to the model.
func press(t *testing.T, m tuiModel, key string) (tuiModel, tea.Cmd) {
	t.Helper()
	var msg tea.KeyMsg
	switch key {
	case "enter":
		msg = tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		msg = tea.KeyMsg{Type: tea.KeyEsc}
	case "ctrl+d":
		msg = tea.KeyMsg{Type: tea.KeyCtrlD}
	case "ctrl+a":
		msg = tea.KeyMsg{Type: tea.KeyCtrlA}
	case "ctrl+r":
		msg = tea.KeyMsg{Type: tea.KeyCtrlR}
	case "tab":
		msg = tea.KeyMsg{Type: tea.KeyTab}
	case "shift+tab":
		msg = tea.KeyMsg{Type: tea.KeyShiftTab}
	case "backspace":
		msg = tea.KeyMsg{Type: tea.KeyBackspace}
	case "left":
		msg = tea.KeyMsg{Type: tea.KeyLeft}
	case "right":
		msg = tea.KeyMsg{Type: tea.KeyRight}
	default:
		msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
	}
	next, cmd := m.Update(msg)
	return next.(tuiModel), cmd
}

// ack is OK on the error popup a refusal opens -- the error stays, in
// full, until it's acknowledged -- after which keys act again.
func ack(t *testing.T, m tuiModel) tuiModel {
	t.Helper()
	if m.dialog == nil || !m.dialog.alert || !strings.Contains(m.View(), "<enter> OK") {
		t.Fatalf("no error popup (flash %q)", m.flash)
	}
	m, _ = press(t, m, "enter")
	if m.dialog != nil {
		t.Fatal("OK didn't close the error popup")
	}
	return m
}

// typeIn sends s one key at a time.
func typeIn(t *testing.T, m tuiModel, s string) tuiModel {
	t.Helper()
	for _, r := range s {
		m, _ = press(t, m, string(r))
	}
	return m
}

// hasAction finds a tuiActionMsg among a command's messages, running
// the provider call behind it.
func hasAction(cmd tea.Cmd) *tuiActionMsg {
	for _, msg := range runCmd(cmd) {
		if am, ok := msg.(tuiActionMsg); ok {
			return &am
		}
	}
	return nil
}

// Every key is the subcommand's provider call, made only when it can
// succeed (pause needs a live VM, resume a paused one, nothing twice
// while one is in flight) and destroy asks first -- the tui must never
// be a faster way to make a mistake than the CLI.
func TestTUIListAndKeys(t *testing.T) {
	withCloudProvider(t, "hetzner")
	f := tuiFixture()
	m := listed(t, f, 140, 40)

	view := m.View()
	for _, want := range []string{"web", "db", "booting", "powered-off", "old-paused", "1.2.3.4", "cpx21", "0.0084EUR",
		"VMs[5]", "<vms>", "3 running, 2 paused", "hetzner", "<enter>", "shell", "<p>", "pause/resume", `\___/`} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}

	if m.currentRow().key != "booting" {
		t.Errorf("cursor on %s, want booting", m.currentRow().key)
	}
	m, _ = press(t, m, "j")
	m, _ = press(t, m, "j")
	if m.currentRow().key != "web" {
		t.Errorf("cursor on %s after j j, want web", m.currentRow().key)
	}
	// Two keys that arrived in one message are two keypresses.
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("kk")})
	m = next.(tuiModel)
	if m.currentRow().key != "booting" {
		t.Errorf("cursor on %s after kk, want booting", m.currentRow().key)
	}
	m, _ = press(t, m, "G")
	if m.currentRow().key != "old-paused" {
		t.Errorf("cursor on %s after G, want old-paused", m.currentRow().key)
	}

	// ssh on a paused VM is refused here, not sent.
	m, cmd := press(t, m, "s")
	if !strings.Contains(m.flash, "resume it first") {
		t.Errorf("s on a paused VM: cmd=%v flash=%q", cmd, m.flash)
	}
	m = ack(t, m)
	// enter on a VM is its shell too (d describes it): it refuses the same way.
	m, cmd = press(t, m, "enter")
	if !strings.Contains(m.flash, "resume it first") {
		t.Errorf("enter on a paused VM: cmd=%v flash=%q", cmd, m.flash)
	}
	m = ack(t, m)
	// p on a paused VM resumes it, at once, the way resume.go does it
	// (the SSH key first), and the VM is pending meanwhile.
	m, cmd = press(t, m, "p")
	if m.pending["old-paused"] != "resume" {
		t.Fatalf("p on a paused VM: pending=%v", m.pending)
	}
	if !strings.Contains(m.View(), "resuming") {
		t.Error("pending VM's row doesn't say resuming")
	}
	am := hasAction(cmd)
	if am == nil || am.err != nil || am.result != "resumed old-paused (IP 10.0.0.9)" {
		t.Fatalf("resume's result: %#v", am)
	}
	if got := strings.Join(f.calls, ", "); got != "sshkey, resume old-paused key=key-1" {
		t.Errorf("provider saw %q", got)
	}
	f.calls = nil
	// Keys on a pending VM are refused until it's done.
	m, _ = press(t, m, "ctrl+d")
	if !strings.Contains(m.flash, "being resumed") {
		t.Errorf("ctrl+d on a pending VM: flash=%q", m.flash)
	}
	m = ack(t, m) // the refusal, not destroy's question
	next, _ = m.Update(*am)
	m = next.(tuiModel)
	if _, ok := m.pending["old-paused"]; ok || m.flash != am.result {
		t.Errorf("after the action: pending=%v flash=%q", m.pending, m.flash)
	}

	// Destroy asks first, in destroy's words; n cancels.
	m, _ = press(t, m, "g")
	m, _ = press(t, m, "ctrl+d")
	if m.dialog == nil || !strings.Contains(m.View(), "Destroy booting?") || !strings.Contains(m.View(), "cannot be undone") {
		t.Errorf("ctrl+d: view:\n%s", m.View())
	}
	m, cmd = press(t, m, "n")
	if m.dialog != nil || hasAction(cmd) != nil {
		t.Errorf("n: dialog=%v", m.dialog)
	}
	// So does enter: destroy's own prompt is [y/N], and a VM is not
	// something to lose to a reflex.
	m, _ = press(t, m, "ctrl+d")
	m, cmd = press(t, m, "enter")
	if m.dialog != nil || hasAction(cmd) != nil {
		t.Errorf("enter: dialog=%v", m.dialog)
	}
	// The arrows move the highlight between yes and no without answering;
	// enter on no (where it starts, and where right leaves it) declines.
	m, _ = press(t, m, "ctrl+d")
	m, cmd = press(t, m, "right")
	if m.dialog == nil || cmd != nil {
		t.Fatalf("right closed the dialog or acted: dialog=%v", m.dialog)
	}
	m, cmd = press(t, m, "enter")
	if m.dialog != nil || hasAction(cmd) != nil {
		t.Errorf("right, enter: dialog=%v", m.dialog)
	}
	m, _ = press(t, m, "ctrl+d")
	m, _ = press(t, m, "left")
	m, _ = press(t, m, "right")
	m, cmd = press(t, m, "enter")
	if m.dialog != nil || hasAction(cmd) != nil {
		t.Errorf("left, right, enter: dialog=%v", m.dialog)
	}
	// left onto yes, then enter, sends it -- the same as y below.
	m, _ = press(t, m, "ctrl+d")
	m, _ = press(t, m, "left")
	m, cmd = press(t, m, "enter")
	if m.pending["booting"] != "destroy" {
		t.Fatalf("left, enter: pending=%v", m.pending)
	}
	if am := hasAction(cmd); am == nil || am.err != nil {
		t.Fatalf("left, enter: destroy's result: %#v", am)
	}
	if got := strings.Join(f.calls, ", "); got != "destroy booting" {
		t.Errorf("left, enter: provider saw %q", got)
	}
	f.calls = nil
	delete(m.pending, "booting")
	// y sends it.
	m, _ = press(t, m, "ctrl+d")
	m, cmd = press(t, m, "y")
	if m.pending["booting"] != "destroy" {
		t.Fatalf("y: pending=%v", m.pending)
	}
	if am := hasAction(cmd); am == nil || am.err != nil {
		t.Fatalf("destroy's result: %#v", am)
	}
	if got := strings.Join(f.calls, ", "); got != "destroy booting" {
		t.Errorf("provider saw %q", got)
	}
	f.calls = nil
	next, _ = m.Update(tuiActionMsg{name: "booting", verb: "destroy"})
	m = next.(tuiModel)
	if m.flash != "destroyed booting" {
		t.Errorf("flash = %q", m.flash)
	}

	// The filter narrows the rows as it's typed; esc clears it.
	m, _ = press(t, m, "/")
	m = typeIn(t, m, "web")
	if got := keys(m.rows()); got != "web" {
		t.Errorf("filtered rows = %q", got)
	}
	m, _ = press(t, m, "enter")
	if m.filtering || !strings.Contains(m.View(), "</web>") {
		t.Errorf("enter keeps the filter: view:\n%s", m.View())
	}
	m, cmd = press(t, m, "esc")
	if cmd != nil || keys(m.rows()) != "booting db web powered-off old-paused" {
		t.Errorf("esc with a filter: rows=%q", keys(m.rows()))
	}

	// Describe and json drill in; esc comes back.
	m, _ = press(t, m, "g")
	m, _ = press(t, m, "j")
	m, _ = press(t, m, "j") // web
	m, _ = press(t, m, "d")
	if len(m.pages) != 3 || m.top().kind != pageText || !strings.Contains(m.View(), "Public IP:      1.2.3.4") || !strings.Contains(m.View(), "<web>") {
		t.Errorf("d didn't describe web:\n%s", m.View())
	}
	m, _ = press(t, m, "y")
	if len(m.pages) != 4 || !strings.Contains(m.View(), `"Name": "web"`) || !strings.Contains(m.View(), "<web.json>") {
		t.Errorf("y didn't show web's json:\n%s", m.View())
	}
	// The page's VM takes the VM keys too. p asks first, as pause.go does
	// without -f: a pause deletes the server, so a stray key mustn't.
	m, cmd = press(t, m, "p")
	if v := m.View(); hasAction(cmd) != nil || m.pending["web"] != "" || !strings.Contains(v, "Pause web?") || !strings.Contains(v, "onctl resume web") {
		t.Fatalf("p on web's json page didn't ask first: pending=%v\n%s", m.pending, v)
	}
	m, _ = press(t, m, "esc")
	if m.dialog != nil || len(f.calls) != 0 {
		t.Fatalf("esc on the pause question: dialog=%v calls=%v", m.dialog, f.calls)
	}
	// y on the question is pause.go's call, by name.
	m, _ = press(t, m, "p")
	m, cmd = press(t, m, "y")
	if hasAction(cmd) == nil || m.pending["web"] != "pause" {
		t.Errorf("y on the pause question: pending=%v", m.pending)
	}
	if got := strings.Join(f.calls, ", "); got != "pause web" {
		t.Errorf("provider saw %q", got)
	}
	next, _ = m.Update(tuiActionMsg{name: "web", verb: "pause"})
	m = next.(tuiModel)
	m, _ = press(t, m, "esc")
	m, _ = press(t, m, "esc")
	if len(m.pages) != 2 || m.top().view != vmsView {
		t.Errorf("esc esc didn't come back: %d pages", len(m.pages))
	}

	// `:vms web` filters.
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "vms web")
	m, _ = press(t, m, "enter")
	if m.top().view != vmsView || keys(m.rows()) != "web" {
		t.Errorf(":vms web: rows=%q", keys(m.rows()))
	}

	// An unknown command is refused -- :images and :sizes too, gone with
	// one Home (`onctl images` and `onctl sizes` list them); :q quits.
	for _, c := range []string{"pods", "images", "sizes"} {
		m, _ = press(t, m, ":")
		m = typeIn(t, m, c)
		m, _ = press(t, m, "enter")
		if !m.flashErr || !strings.Contains(m.flash, "unknown command") {
			t.Errorf(":%s: flash=%q", c, m.flash)
		}
		m = ack(t, m)
	}
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "q")
	_, cmd = press(t, m, "enter")
	if cmd == nil {
		t.Fatal(":q returned no command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error(":q didn't quit")
	}
}

// A failed listing is shown, not fatal, and partial VM data (one of
// List/ListPaused failing) is still worth showing.
func TestTUIListError(t *testing.T) {
	m := newTUI(nil)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = next.(tuiModel)
	m.pages = []page{{kind: pageTable, view: vmsView}}
	next, _ = m.Update(tuiListMsg{resource: "vms", err: errors.New("no api token")})
	m = next.(tuiModel)
	// The popup says so now, and the table says so after it's closed: a
	// failed listing is not "Loading…" for ever.
	m = ack(t, m)
	if m.flash != "" || !m.loaded["vms"] ||
		!strings.Contains(m.View(), "Listing vms failed: no api token") {
		t.Errorf("flash=%q loaded=%v view:\n%s", m.flash, m.loaded, m.View())
	}
	// A listing that works clears it.
	next, _ = m.Update(tuiListMsg{resource: "vms", vms: []cloud.Vm{{Name: "db", Status: "running"}}})
	m = next.(tuiModel)
	if m.listErr["vms"] != nil || strings.Contains(m.View(), "failed") || !strings.Contains(m.View(), "db") {
		t.Errorf("after a good listing: listErr=%v view:\n%s", m.listErr, m.View())
	}
	next, _ = m.Update(tuiListMsg{resource: "vms", vms: []cloud.Vm{{Name: "web", Status: "running"}}, err: errors.New("snapshots: 403")})
	m = next.(tuiModel)
	if len(m.vms) != 1 || !m.loaded["vms"] || m.dialog == nil || !strings.Contains(m.flash, "snapshots: 403") {
		t.Errorf("partial listing: vms=%d loaded=%v flash=%q", len(m.vms), m.loaded, m.flash)
	}
}

// The child's own last line is the reason shown, not exec's "exit
// status 1".
func TestTUIChildDone(t *testing.T) {
	m := newTUI(nil)
	next, _ := m.Update(tuiChildDoneMsg{verb: "ssh", name: "web", err: errors.New("exit status 1"),
		stderr: "2026/10/21 [DEBUG] dialing\nError: vm web not found\n\n"})
	m = next.(tuiModel)
	if !m.flashErr || m.flash != "ssh web: vm web not found" {
		t.Errorf("flash = %q", m.flash)
	}
	// A non-zero status with nothing on stderr is the remote shell's
	// (`onctl ssh` exits with it), not a connection that failed.
	m.flash = ""
	next, _ = m.Update(tuiChildDoneMsg{verb: "ssh", name: "web", err: errors.New("exit status 1")})
	m = next.(tuiModel)
	if m.flash != "" {
		t.Errorf("flash = %q, want none", m.flash)
	}
	next, _ = m.Update(tuiChildDoneMsg{verb: "create", name: "", err: errors.New("exit status 1")})
	m = next.(tuiModel)
	if m.flash != "create a VM: exit status 1" {
		t.Errorf("flash = %q", m.flash)
	}
	next, _ = m.Update(tuiChildDoneMsg{verb: "create", name: "my-vm"})
	m = next.(tuiModel)
	if m.flashErr || m.flash != "created my-vm" {
		t.Errorf("flash = %q", m.flash)
	}
	// `onctl agent` exits with the attach's status, like ssh: quiet
	// when nothing was said, its own last word otherwise.
	m.flash = ""
	next, _ = m.Update(tuiChildDoneMsg{verb: "claude", name: "claude-app", err: errors.New("exit status 1")})
	m = next.(tuiModel)
	if m.flash != "" {
		t.Errorf("flash = %q, want none", m.flash)
	}
	next, _ = m.Update(tuiChildDoneMsg{verb: "claude", name: "claude-app", err: errors.New("exit status 1"),
		stderr: "Error: claude-app holds /x, not /y -- run onctl agent from there, or pick another box with --box\n"})
	m = next.(tuiModel)
	if !m.flashErr || !strings.HasPrefix(m.flash, "claude on claude-app: claude-app holds /x") {
		t.Errorf("flash = %q", m.flash)
	}
}

// The children land on the same cloud and account as the tui: the
// resolved provider always, and any root flag that was given.
func TestTUIChildArgs(t *testing.T) {
	withCloudProvider(t, "gcp")
	flag := rootCmd.PersistentFlags().Lookup("gcp-project")
	if err := flag.Value.Set("my-proj"); err != nil {
		t.Fatal(err)
	}
	flag.Changed = true
	t.Cleanup(func() { flag.Changed = false; _ = flag.Value.Set("") })
	got := strings.Join(tuiChildArgs("ssh", "web"), " ")
	if got != "ssh web --provider gcp --gcp-project my-proj" {
		t.Errorf("args = %q", got)
	}
	got = strings.Join(createArgs("", "debian-12", ""), " ")
	if got != "create --image debian-12 --provider gcp --gcp-project my-proj" {
		t.Errorf("create args = %q", got)
	}
	// a / :claude <vm> is `onctl agent --box <vm>` on the same cloud.
	got = strings.Join(claudeArgs("web"), " ")
	if got != "agent --box web --provider gcp --gcp-project my-proj" {
		t.Errorf("claude args = %q", got)
	}
}

// a hands the terminal to `onctl agent --box <vm>` -- a child process,
// never a provider call from here.
func TestTUIClaudeKeys(t *testing.T) {
	withCloudProvider(t, "hetzner")
	f := tuiFixture()
	m := listed(t, f, 140, 40)
	if !strings.Contains(m.View(), "<a>") || !strings.Contains(m.View(), "agent") {
		t.Errorf("header lacks the a/agent hotkey:\n%s", m.View())
	}
	m, _ = press(t, m, "G") // old-paused: onctl agent resumes it itself
	m, cmd := press(t, m, "a")
	if cmd == nil || m.flash != "" {
		t.Errorf("a: cmd=%v flash=%q", cmd, m.flash)
	}
	if len(f.calls) != 0 {
		t.Errorf("provider saw %v, want nothing", f.calls)
	}
}

// :provider switches clouds the way k9s's :ctx switches clusters: a
// name is checked here, the current one is a no-op, and a switch quits
// the tui for tuiCmd to start it again on the other provider; without
// a name, the providers view lists them and enter picks one.
func TestTUIProviderSwitch(t *testing.T) {
	withCloudProvider(t, "hetzner")
	withInitNeeded(t, false)
	m := listed(t, tuiFixture(), 120, 40)
	run := func(m tuiModel, line string) (tuiModel, tea.Cmd) {
		m, _ = press(t, m, ":")
		m = typeIn(t, m, line)
		return press(t, m, "enter")
	}
	m, _ = run(m, "provider nope")
	if !m.flashErr || !strings.Contains(m.flash, "unknown provider") || m.switchTo != "" {
		t.Errorf(":provider nope: flash=%q switchTo=%q", m.flash, m.switchTo)
	}
	m = ack(t, m)
	m, _ = run(m, "provider hetzner")
	if m.flashErr || m.flash != "already on hetzner" || m.switchTo != "" {
		t.Errorf(":provider hetzner: flash=%q switchTo=%q", m.flash, m.switchTo)
	}
	m, cmd := run(m, "provider aws")
	if m.switchTo != "aws" || cmd == nil {
		t.Fatalf(":provider aws: switchTo=%q cmd=%v", m.switchTo, cmd)
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error(":provider aws didn't quit")
	}

	m = listed(t, tuiFixture(), 120, 40)
	m, cmd = run(m, "provider")
	if cmd != nil && len(runCmd(cmd)) != 0 {
		t.Errorf(":provider listed something: %v", runCmd(cmd))
	}
	if m.top().view != providersView || keys(m.rows()) != strings.Join(cloudProviderList, " ") {
		t.Errorf(":provider: view=%v rows=%q", m.top().view, keys(m.rows()))
	}
	// Each provider by its full name and where it runs -- "ac" or "ch"
	// alone tells you nothing -- the current one marked.
	if view := regexp.MustCompile(`\x1b\[[0-9;]*m`).ReplaceAllString(m.View(), ""); !strings.Contains(view, "Providers["+strconv.Itoa(len(cloudProviderList))+"]") ||
		!regexp.MustCompile(`hetzner +Hetzner Cloud +cloud, your account +\*`).MatchString(view) ||
		!regexp.MustCompile(`ac +Apple Container +local `).MatchString(view) {
		t.Errorf(":provider view:\n%s", view)
	}
	// A provider added without a full name would show as "-" here.
	for _, r := range m.rows() {
		if r.cells[1] == "-" {
			t.Errorf("provider %s has no full name in providerPlaces", r.key)
		}
	}
	m, _ = press(t, m, "j")
	m, _ = press(t, m, "j") // azure
	m, cmd = press(t, m, "enter")
	if m.switchTo != "azure" || cmd == nil {
		t.Errorf("enter on azure: switchTo=%q cmd=%v", m.switchTo, cmd)
	}
	// The tui's next run says how it went.
	useBoard(t) // Init lists the Board: not this machine's
	withRuns(t)
	m = newTUI(tuiFixture())
	m.startFlash, m.startFlashErr = "switching to azure: no config", true
	var flashed bool
	for _, msg := range runCmd(m.Init()) {
		if fm, ok := msg.(tuiFlashMsg); ok {
			next, _ := m.Update(fm)
			m = next.(tuiModel)
			flashed = true
		}
	}
	if !flashed || !m.flashErr || m.flash != "switching to azure: no config" {
		t.Errorf("start flash: flashed=%v flash=%q", flashed, m.flash)
	}
}

// A switch whose config can't be loaded leaves the provider the tui
// had, in the global and in ONCTL_CLOUD (which the children read), so
// the tui comes back on it with the reason.
// Tab at the `:` prompt completes the command: a unique prefix fills in
// (the point: `:prov` means provider, not a typo to retype); with
// several candidates the first fills in, they are flashed, and tab again
// goes round them (shift-tab back) -- `:pro` is projects, then provider;
// an argument is left alone.
func TestTUICommandComplete(t *testing.T) {
	m := listed(t, tuiFixture(), 120, 40)
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "prov")
	m, _ = press(t, m, "tab")
	if got := m.command.Value(); got != "provider " {
		t.Errorf(":prov<tab> = %q, want %q", got, "provider ")
	}
	m, _ = press(t, m, "esc")

	m, _ = press(t, m, ":")
	m, _ = press(t, m, "tab") // nothing typed: every command
	if got := m.command.Value(); got != "board " {
		t.Errorf(":<tab> = %q, want %q", got, "board ")
	}
	if m.flashErr || !strings.Contains(m.flash, "[board]") || !strings.Contains(m.flash, "settings") {
		t.Errorf(":<tab> flash=%q, want the candidates, board marked", m.flash)
	}
	for _, want := range []string{"capacity ", "help ", "provider ", "q "} {
		m, _ = press(t, m, "tab")
		if got := m.command.Value(); got != want {
			t.Errorf("tab again = %q, want %q", got, want)
		}
	}
	m, _ = press(t, m, "shift+tab")
	if got := m.command.Value(); got != "provider " {
		t.Errorf("shift-tab = %q, want %q", got, "provider ")
	}
	m, _ = press(t, m, "esc")

	// Typing after a completion starts afresh from what's typed.
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "S")
	m, _ = press(t, m, "tab")
	if got := m.command.Value(); got != "settings " {
		t.Errorf(":S<tab> = %q, want %q", got, "settings ")
	}
	for range 8 {
		m, _ = press(t, m, "backspace")
	}
	m = typeIn(t, m, "e")
	m, _ = press(t, m, "tab")
	if got := m.command.Value(); got != "settings " {
		t.Errorf(":se<tab> = %q, want %q", got, "settings ")
	}
	m, _ = press(t, m, "esc")

	m, _ = press(t, m, ":")
	m = typeIn(t, m, "vms we")
	m, _ = press(t, m, "tab")
	if got := m.command.Value(); got != "vms we" {
		t.Errorf(":vms we<tab> = %q, want it unchanged", got)
	}
	m, _ = press(t, m, "esc")

	// Each command has one spelling, the one tab completes to: the
	// old aliases and the commands that went are unknown.
	for _, line := range []string{"providers", "ctx", "vm", "repo", "home", "create", "ssh web", "claude"} {
		m, _ = press(t, m, ":")
		m = typeIn(t, m, line)
		m, _ = press(t, m, "enter")
		if !m.flashErr || !strings.Contains(m.flash, "unknown command") {
			t.Errorf(":%s: flash=%q, want unknown", line, m.flash)
		}
		m = ack(t, m)
	}
}

func TestTUISwitchProviderRestores(t *testing.T) {
	withCloudProvider(t, "hetzner")
	origConfig := flagConfigFile
	flagConfigFile = t.TempDir() + "/missing.yaml"
	t.Cleanup(func() { flagConfigFile = origConfig })

	if err := switchProvider("nope"); err == nil || !strings.Contains(err.Error(), "unsupported provider") {
		t.Errorf("switchProvider(nope) = %v", err)
	}
	t.Setenv("ONCTL_CLOUD", "hetzner")
	err := switchProvider("aws")
	if err == nil || !strings.Contains(err.Error(), "switching to aws") || !strings.Contains(err.Error(), "missing.yaml") {
		t.Errorf("switchProvider(aws) = %v", err)
	}
	if cloudProvider != "hetzner" || os.Getenv("ONCTL_CLOUD") != "hetzner" {
		t.Errorf("after a failed switch: cloudProvider=%q ONCTL_CLOUD=%q", cloudProvider, os.Getenv("ONCTL_CLOUD"))
	}
	if err := os.Unsetenv("ONCTL_CLOUD"); err != nil {
		t.Fatal(err)
	}
	if err := switchProvider("aws"); err == nil {
		t.Error("switchProvider(aws) with no config succeeded")
	}
	if _, set := os.LookupEnv("ONCTL_CLOUD"); set || cloudProvider != "hetzner" {
		t.Errorf("after a failed switch from no ONCTL_CLOUD: set=%v cloudProvider=%q", set, cloudProvider)
	}
}

func TestTUIDescribe(t *testing.T) {
	lines := strings.Join(describeVM(tuiFixture().vms[0]), "\n")
	for _, want := range []string{"Name:           web", "State:          running", "Public IP:      1.2.3.4", "Type:           cpx21",
		"Per Hour:       0.0084 EUR", "Per Month:      5.49 EUR"} {
		if !strings.Contains(lines, want) {
			t.Errorf("describe lacks %q:\n%s", want, lines)
		}
	}
	// No cost block without a price; fc says whether sshd is up.
	lines = strings.Join(describeVM(cloud.Vm{Name: "mv", Provider: "fc", Status: "running", SSHReady: true}), "\n")
	if strings.Contains(lines, "Cost:") || !strings.Contains(lines, "SSH Ready:      yes") {
		t.Errorf("fc describe:\n%s", lines)
	}
	// So does every provider that sets SSHReady, and no other: a "no"
	// from one that never sets it would read as a VM you can't reach.
	lines = strings.Join(describeVM(cloud.Vm{Name: "c1", Provider: "ac", Status: "stopped"}), "\n")
	if !strings.Contains(lines, "SSH Ready:      no") {
		t.Errorf("ac describe:\n%s", lines)
	}
	lines = strings.Join(describeVM(cloud.Vm{Name: "web", Provider: "aws", Status: "running"}), "\n")
	if strings.Contains(lines, "SSH Ready") {
		t.Errorf("aws describe:\n%s", lines)
	}
}

// The form is `onctl create`'s flags: typed, or walked through the
// provider's catalog, and left off when empty so create's own defaults
// apply. A name that exists is refused before anything runs.
func TestTUICreateForm(t *testing.T) {
	withCloudProvider(t, "test")
	f := tuiFixture()
	m := listed(t, f, 100, 24)
	m, cmd := press(t, m, "n")
	if m.create == nil {
		t.Fatal("n opened no form")
	}
	// Enter before the catalog is in is refused.
	m, _ = press(t, m, "enter")
	if m.create == nil || !strings.Contains(m.flash, "still listing") {
		t.Errorf("early enter: flash=%q", m.flash)
	}
	m = ack(t, m)
	for _, msg := range runCmd(cmd) {
		if c, ok := msg.(tuiCatalogMsg); ok {
			next, _ := m.Update(c)
			m = next.(tuiModel)
		}
	}
	form := m.create
	if !form.loaded || len(form.images) != 2 || len(form.sizes) != 2 {
		t.Fatalf("catalog: loaded=%v images=%d sizes=%d", form.loaded, len(form.images), len(form.sizes))
	}
	// Type a name, then tab to type and walk it: right from empty is the
	// first size, left from the first wraps to the last.
	m = typeIn(t, m, "my-vm")
	m, _ = press(t, m, "tab")
	m, _ = press(t, m, "tab")
	m, _ = press(t, m, "right")
	if form.field != createFieldType || form.typ.Value() != "small" {
		t.Errorf("after tab tab right: field=%d type=%q", form.field, form.typ.Value())
	}
	m, _ = press(t, m, "left")
	if form.typ.Value() != "large" {
		t.Errorf("after left: type=%q", form.typ.Value())
	}
	view := m.View()
	for _, want := range []string{"my-vm", "large", "8 vCPU, 16 GiB", "Create a VM", "<create>", "2 images listed"} {
		if !strings.Contains(view, want) {
			t.Errorf("form lacks %q:\n%s", want, view)
		}
	}
	// A name that exists is refused.
	form.name.SetValue("web")
	m, _ = press(t, m, "enter")
	if m.create == nil || !strings.Contains(m.flash, "already exists") {
		t.Errorf("enter with an existing name: flash=%q", m.flash)
	}
	m = ack(t, m)
	if m.create == nil {
		t.Fatal("OK on the refusal closed the form too")
	}
	form.name.SetValue("my-vm")
	m, cmd = press(t, m, "enter")
	if m.create != nil || cmd == nil {
		t.Fatalf("enter: form=%v cmd=%v", m.create, cmd)
	}
	if got := strings.Join(createArgs("my-vm", "", "large"), " "); got != "create -n my-vm --type large --provider test" {
		t.Errorf("create args = %q", got)
	}

	m, _ = press(t, m, "n")
	if m.create == nil {
		t.Fatal("n didn't open the form again")
	}
	m, _ = press(t, m, "esc")
	if m.create != nil {
		t.Error("esc didn't close the form")
	}
}

// The repo pick is gh's listing, not the provider's: the rows come from
// the cache when there is one and from GitHub otherwise (or when stale,
// or on R), never on the tick. It is the Board's n and nothing else: no
// `:repos`, no keys of its own but enter.
func TestTUIRepos(t *testing.T) {
	withCloudProvider(t, "hetzner")
	cache := filepath.Join(t.TempDir(), "repos.json")
	origPath, origList := repoCachePath, listGitHubRepos
	t.Cleanup(func() { repoCachePath, listGitHubRepos = origPath, origList })
	repoCachePath = func() (string, error) { return cache, nil }
	now := time.Now()
	fetched := 0
	listGitHubRepos = func(context.Context) ([]ghRepo, error) {
		fetched++
		return []ghRepo{
			{FullName: "cdalar/onctl", Description: "the CLI", Language: "Go", PushedAt: now.Add(-time.Hour)},
			{FullName: "acme/web", Private: true, Fork: true, Language: "TypeScript", PushedAt: now.Add(-48 * time.Hour)},
			{FullName: "acme/old", Archived: true, PushedAt: now.Add(-24 * 30 * time.Hour)},
		}, nil
	}

	f := tuiFixture()
	m := listed(t, f, 140, 40)
	// It is no view to switch to.
	if findView("repos") != nil || slices.Contains(tuiCommands(), "repos") {
		t.Error(":repos is still a view")
	}
	// n on the Board, with no cache, asks GitHub.
	_ = m.openView(boardView)
	m, cmd := press(t, m, "n")
	if m.top().view != reposView || cmd == nil || !m.loading["repos"] {
		t.Fatalf("view=%v loading=%v cmd=%v", m.top().view, m.loading, cmd != nil)
	}
	var listedMsg *tuiListMsg
	for _, msg := range runCmd(cmd) {
		if lm, ok := msg.(tuiListMsg); ok && lm.resource == "repos" {
			listedMsg = &lm
		}
	}
	if listedMsg == nil || listedMsg.err != nil || fetched != 1 {
		t.Fatalf("listing: %#v fetched=%d", listedMsg, fetched)
	}
	next, _ := m.Update(*listedMsg)
	m = next.(tuiModel)
	if got, want := keys(m.rows()), "cdalar/onctl acme/web acme/old"; got != want {
		t.Fatalf("rows = %q, want %q", got, want)
	}
	view := m.View()
	for _, want := range []string{"Repos[3]", "<repos>", "private fork", "archived public", "TypeScript", "the CLI", "<enter>", "pick"} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}
	for _, gone := range []string{"<a>", "<y>", "<n>"} {
		if strings.Contains(view, gone) {
			t.Errorf("view still has %q:\n%s", gone, view)
		}
	}
	// The tick refreshes the VMs only; GitHub isn't asked again.
	next, _ = m.Update(tuiTickMsg(now))
	m = next.(tuiModel)
	if m.loading["repos"] || fetched != 1 {
		t.Errorf("the tick asked GitHub: loading=%v fetches=%d", m.loading, fetched)
	}
	// It opens with the filter ready: typing narrows the list.
	if !m.filtering {
		t.Fatal("the pick didn't open with its filter ready")
	}
	m = typeIn(t, m, "acme")
	if got, want := keys(m.rows()), "acme/web acme/old"; got != want {
		t.Errorf("filtered = %q, want %q", got, want)
	}
	// esc clears the filter and stays on the pick.
	m, _ = press(t, m, "esc")
	if m.filtering || m.top().view != reposView || len(m.rows()) != 3 {
		t.Fatalf("esc: filtering=%v view=%s rows=%d", m.filtering, m.top().view.name, len(m.rows()))
	}
	// The keys it had -- a an agent on the repo, y its json, n a task --
	// and the VMs' do nothing here: enter is the one way on.
	for _, k := range []string{"a", "y", "n", "p", "s", "ctrl+d", "ctrl+r", "r", "b", "d", "0", "c"} {
		m, cmd = press(t, m, k)
		if cmd != nil || m.dialog != nil || m.tasking || m.top().view != reposView {
			t.Errorf("%s in the repo pick: cmd=%v dialog=%v tasking=%v", k, cmd != nil, m.dialog != nil, m.tasking)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("provider saw %v, want nothing", f.calls)
	}

	// The list was cached: a fresh model shows it at once and doesn't
	// ask GitHub again...
	m2 := newTUI(f)
	cmd = m2.openView(reposView)
	if !m2.loaded["repos"] || m2.loading["repos"] || len(m2.repos) != 3 || cmd != nil && fetched != 1 {
		t.Fatalf("from the cache: loaded=%v loading=%v repos=%d fetched=%d", m2.loaded, m2.loading, len(m2.repos), fetched)
	}
	// ...R does...
	m2, cmd = press(t, m2, "R")
	runCmd(cmd)
	if fetched != 2 {
		t.Errorf("R: fetched %d times in all, want 2", fetched)
	}
	// ...and so does opening it once the cache is an hour old, with the
	// cache shown meanwhile.
	stale, _ := json.Marshal(repoCache{FetchedAt: now.Add(-2 * time.Hour), Repos: []ghRepo{{FullName: "cdalar/stale"}}})
	if err := os.WriteFile(cache, stale, 0o600); err != nil {
		t.Fatal(err)
	}
	m3 := newTUI(f)
	cmd = m3.openView(reposView)
	if keys(m3.rows()) != "cdalar/stale" || !m3.loading["repos"] {
		t.Errorf("stale cache: rows=%q loading=%v", keys(m3.rows()), m3.loading)
	}
	// applyRepos feeds a listing's outcome back to the model.
	applyRepos := func(m tuiModel, cmd tea.Cmd) tuiModel {
		for _, msg := range runCmd(cmd) {
			if lm, ok := msg.(tuiListMsg); ok && lm.resource == "repos" {
				next, _ := m.Update(lm)
				m = next.(tuiModel)
			}
		}
		return m
	}
	m3 = applyRepos(m3, cmd)
	if fetched != 3 || keys(m3.rows()) != "cdalar/onctl acme/web acme/old" {
		t.Errorf("stale cache: fetched %d times in all, want 3; rows=%q", fetched, keys(m3.rows()))
	}
	if c := readRepoCache(); c == nil || len(c.Repos) != 3 || time.Since(c.FetchedAt) > time.Minute {
		t.Errorf("cache after the fetch: %#v", c)
	}

	// A listing that fails keeps what was shown and says why.
	listGitHubRepos = func(context.Context) ([]ghRepo, error) { return nil, errors.New("gh isn't installed") }
	m3, cmd = press(t, m3, "R")
	m3 = applyRepos(m3, cmd)
	if keys(m3.rows()) != "cdalar/onctl acme/web acme/old" || !m3.flashErr || !strings.Contains(m3.flash, "gh isn't installed") {
		t.Errorf("failed listing: rows=%q flash=%q", keys(m3.rows()), m3.flash)
	}
}

// The flash after `onctl agent --repo` ends is cobra's Error line --
// usage and main's log line come after it on stderr -- or, failing
// that, whatever was said last.
func TestTUIClaudeDone(t *testing.T) {
	m := newTUI(nil)
	next, _ := m.Update(tuiClaudeDoneMsg{repo: "cdalar/onctl", err: errors.New("exit status 1"),
		stderr: "Cloning cdalar/onctl on claude-onctl...\nfatal: repository not found\nError: cloning cdalar/onctl on claude-onctl: exit status 128\nUsage:\n  onctl agent [-- claude-args...] [flags]\n\n2026/10/23 10:00:00 cloning cdalar/onctl on claude-onctl: exit status 128\n"})
	m = next.(tuiModel)
	if !m.flashErr || m.flash != "claude on cdalar/onctl: cloning cdalar/onctl on claude-onctl: exit status 128" {
		t.Errorf("flash = %q", m.flash)
	}
	next, _ = m.Update(tuiClaudeDoneMsg{repo: "cdalar/onctl", err: errors.New("signal: killed"), stderr: "ssh: connection closed\n"})
	m = next.(tuiModel)
	if m.flash != "claude on cdalar/onctl: ssh: connection closed" {
		t.Errorf("flash = %q", m.flash)
	}
	next, _ = m.Update(tuiClaudeDoneMsg{repo: "cdalar/onctl", err: errors.New("exit status 1")})
	m = next.(tuiModel)
	if m.flash != "claude on cdalar/onctl: exit status 1" {
		t.Errorf("flash = %q", m.flash)
	}
	next, _ = m.Update(tuiClaudeDoneMsg{repo: "cdalar/onctl", box: "onctl-quiet-otter-1a2b"})
	m = next.(tuiModel)
	if m.flashErr || m.flash != "claude on cdalar/onctl ended (onctl-quiet-otter-1a2b is kept)" {
		t.Errorf("flash = %q", m.flash)
	}
	// On the repo's own box there's no box to name: it's the usual one.
	next, _ = m.Update(tuiClaudeDoneMsg{repo: "cdalar/onctl"})
	m = next.(tuiModel)
	if m.flashErr || m.flash != "claude on cdalar/onctl ended" {
		t.Errorf("flash = %q", m.flash)
	}
}

// A box for a repository is named anew each time -- the repository's
// name, two words and an id, never one of the VMs listed -- so that two
// pieces of work on a repository never share a box.
func TestTUIRepoBoxName(t *testing.T) {
	withCloudProvider(t, "hetzner")
	m := newTUI(nil)
	m.vms = []cloud.Vm{{Name: "claude-onctl"}, {Name: "onctl-brave-otter-1a2b"}}
	seen := map[string]bool{}
	for range 5 {
		name, err := m.repoBoxName("cdalar/Onctl")
		if err != nil {
			t.Fatal(err)
		}
		if !regexp.MustCompile(`^onctl-[a-z]+-[a-z]+-[0-9a-f]{4}$`).MatchString(name) || name == "onctl-brave-otter-1a2b" {
			t.Errorf("box name %q", name)
		}
		if seen[name] {
			t.Errorf("box name %q twice", name)
		}
		seen[name] = true
	}
}

func TestParseRepoPage(t *testing.T) {
	repos, err := parseRepoPage([]byte(`[{"full_name":"cdalar/onctl","description":null,"private":false,"fork":false,"archived":false,
		"language":"Go","default_branch":"main","pushed_at":"2026-10-23T14:17:26Z","html_url":"https://github.com/cdalar/onctl","permissions":{"push":true}},
		{"full_name":"acme/empty","pushed_at":null,"permissions":{"push":false}}]`))
	if err != nil || len(repos) != 2 {
		t.Fatalf("parse: %v, %d repos", err, len(repos))
	}
	if r := repos[0]; r.FullName != "cdalar/onctl" || r.Language != "Go" || !r.Permissions.Push || r.PushedAt.Year() != 2026 {
		t.Errorf("repo = %#v", r)
	}
	if r := repos[1]; !r.PushedAt.IsZero() || r.Permissions.Push {
		t.Errorf("empty repo = %#v", r)
	}
	if _, err := parseRepoPage([]byte(`{"message":"Bad credentials"}`)); err == nil {
		t.Error("an error page parsed")
	}
}

// TestTUIActionRefreshes: the periodic tick is slow, so an action's
// completion, succeeded or failed, must list the VMs at once; the row
// would otherwise show a stale state for up to tuiRefreshEvery.
func TestTUIActionRefreshes(t *testing.T) {
	for _, msg := range []tea.Msg{
		tuiActionMsg{name: "web", verb: "pause"},
		tuiActionMsg{name: "web", verb: "pause", err: errors.New("boom")},
		tuiChildDoneMsg{verb: "create", name: "my-vm"},
		tuiChildDoneMsg{verb: "ssh", name: "web", err: errors.New("exit status 1")},
		tuiClaudeDoneMsg{repo: "app"},
		tuiClaudeDoneMsg{repo: "app", err: errors.New("boom")},
	} {
		m := newTUI(nil)
		next, cmd := m.Update(msg)
		m = next.(tuiModel)
		if !m.loading["vms"] || cmd == nil {
			t.Errorf("%T did not refresh the VMs", msg)
		}
	}
}

// Without -p or ONCTL_CLOUD the tui opens on the providers list instead
// of a prompt before it: each row has the full name and where it runs
// (a reader who doesn't know "ac" sees "Apple Container"), enter on one
// quits for tuiCmd to start again there, and nothing that needs a
// provider -- listing, :vms, create -- is attempted before then.
func TestTUIPickProvider(t *testing.T) {
	withCloudProvider(t, "")
	withInitNeeded(t, false)
	m := newTUI(nil)
	m.picking = true
	m.pages = []page{{kind: pageTable, view: providersView}}
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = next.(tuiModel)
	if cmd := m.Init(); cmd != nil && len(runCmd(cmd)) != 0 {
		t.Errorf("Init while picking did something: %v", runCmd(cmd))
	}
	if got, want := keys(m.rows()), strings.Join(cloudProviderList, " "); got != want {
		t.Fatalf("rows = %q, want %q", got, want)
	}
	for _, r := range m.rows() {
		if r.cells[1] == "-" {
			t.Errorf("provider %q has no full name", r.key)
		}
	}
	if cmd := m.refresh(); cmd != nil {
		t.Error("refresh while picking listed something")
	}

	m, _ = press(t, m, "n")
	if m.create != nil {
		t.Error("n opened the create form before a provider was picked")
	}
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "vms")
	m, _ = press(t, m, "enter")
	if !m.flashErr || !strings.Contains(m.flash, "pick a provider") || m.top().view != providersView {
		t.Errorf(":vms while picking: flash=%q view=%s", m.flash, m.top().view.name)
	}
	m = ack(t, m)

	m, _ = press(t, m, "j")
	m, cmd := press(t, m, "enter")
	if m.switchTo != cloudProviderList[1] || cmd == nil {
		t.Fatalf("enter: switchTo=%q cmd=%v", m.switchTo, cmd)
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("enter on a provider didn't quit")
	}
}

// Picking a provider on a machine without a .onctl directory offers the
// `onctl init` it would otherwise fail with; yes runs it, and once it has
// finished the tui goes on to the provider that was picked. boxes needs
// no config, so it isn't asked.
func TestTUIInitBeforeSwitch(t *testing.T) {
	withCloudProvider(t, "")
	withInitNeeded(t, true)
	m := newTUI(nil)
	m.picking = true
	m.pages = []page{{kind: pageTable, view: providersView}}
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = next.(tuiModel)

	next, cmd := m.switchProvider("boxes")
	if b := next.(tuiModel); b.switchTo != "boxes" || b.dialog != nil || cmd == nil {
		t.Errorf("boxes: switchTo=%q dialog=%v, want it switched without asking", b.switchTo, b.dialog)
	}

	next, cmd = m.switchProvider("aws")
	m = next.(tuiModel)
	if m.dialog == nil || !strings.Contains(m.dialog.title, "onctl init") || m.switchTo != "" || cmd != nil {
		t.Fatalf("aws: dialog=%v switchTo=%q cmd=%v, want the init question", m.dialog, m.switchTo, cmd)
	}
	// Anything but y declines: nothing runs, nothing switches.
	declined, cmd := press(t, m, "n")
	if declined.dialog != nil || declined.switchTo != "" || declined.initThen != "" || cmd != nil {
		t.Error("n didn't leave things as they were")
	}
	m, cmd = press(t, m, "y")
	if m.initThen != "aws" || cmd == nil {
		t.Fatalf("y: initThen=%q cmd=%v, want onctl init started for aws", m.initThen, cmd)
	}

	// init failed: its reason in a popup, no switch.
	failed, _ := m.Update(tuiChildDoneMsg{verb: "init", err: errors.New("exit status 1"), stderr: "Error: no home\n"})
	f := failed.(tuiModel)
	if f.switchTo != "" || f.dialog == nil || !strings.Contains(strings.Join(f.dialog.body, " "), "no home") || f.initThen != "" {
		t.Errorf("init failure: switchTo=%q dialog=%v", f.switchTo, f.dialog)
	}
	// init done: on to the provider picked.
	done, cmd := m.Update(tuiChildDoneMsg{verb: "init"})
	d := done.(tuiModel)
	if d.switchTo != "aws" || cmd == nil {
		t.Fatalf("init done: switchTo=%q cmd=%v", d.switchTo, cmd)
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("init done didn't quit for the switch")
	}
}

// An error opens a popup with the whole message, wrapped -- the crumbs
// line cut the end off one like a provider's setup hint, where the part
// you need is -- and stays until OK. A listing that fails is one the
// first time; it fails again on every refresh, so the same failure after
// that is only flashed, and the table says why it's empty.
func TestTUIErrorPopup(t *testing.T) {
	m := listed(t, tuiFixture(), 100, 30)
	long := `switching to gcp: gcp.project is required: set --gcp-project, edit .onctl/onctl.yaml, or run "gcloud config set project <id>"`
	m.fail("%s", long)
	view := regexp.MustCompile(`\x1b\[[0-9;]*m`).ReplaceAllString(m.View(), "")
	var text []string
	for _, l := range strings.Split(view, "\n") {
		if i := strings.Index(l, "│  "); i >= 0 && strings.Count(l, "│") >= 3 {
			text = append(text, strings.TrimSpace(strings.Trim(l[i:], "│ ")))
		}
	}
	joined := strings.Join(text, " ")
	if !strings.Contains(joined, "Error") || !strings.Contains(joined, `"gcloud config set project <id>"`) {
		t.Errorf("the popup doesn't hold the whole error:\n%s", view)
	}
	for _, l := range m.dialog.body {
		if lipgloss.Width(l) > m.alertWidth() {
			t.Errorf("line wider than the popup: %q", l)
		}
	}
	m = ack(t, m)

	// Why a :provider switch failed comes in when the tui starts again
	// (the screenshot that asked for this): a popup too.
	next, _ := m.Update(tuiFlashMsg{text: long, isErr: true})
	m = next.(tuiModel)
	m = ack(t, m)
	next, _ = m.Update(tuiFlashMsg{text: "switched to ac"})
	m = next.(tuiModel)
	if m.dialog != nil || m.flash != "switched to ac" {
		t.Errorf("a switch that worked: dialog=%v flash=%q", m.dialog, m.flash)
	}

	next, _ = m.Update(tuiListMsg{resource: "vms", err: errors.New("token expired")})
	m = next.(tuiModel)
	if m.dialog == nil || !strings.Contains(strings.Join(m.dialog.body, " "), "token expired") {
		t.Fatalf("a failed listing: dialog=%v flash=%q", m.dialog, m.flash)
	}
	m = ack(t, m)
	// The refresh that fails the same way doesn't open it again...
	next, _ = m.Update(tuiListMsg{resource: "vms", err: errors.New("token expired")})
	m = next.(tuiModel)
	if m.dialog != nil || !m.flashErr || !strings.Contains(m.flash, "token expired") {
		t.Errorf("the same failure again: dialog=%v flash=%q", m.dialog, m.flash)
	}
	// ...nor does it cover a question that is open, but it does once that is
	// answered...
	m.ask("Destroy web?", []string{"sure?"}, nil)
	m.listErrShown = map[string]string{}
	next, _ = m.Update(tuiListMsg{resource: "vms", err: errors.New("token expired")})
	m = next.(tuiModel)
	if m.dialog == nil || m.dialog.title != "Destroy web?" {
		t.Errorf("a failed listing replaced the open question: %v", m.dialog)
	}
	m.dialog = nil
	next, _ = m.Update(tuiListMsg{resource: "vms", err: errors.New("token expired")})
	m = next.(tuiModel)
	if m.dialog == nil || !m.dialog.alert {
		t.Errorf("the failure after the question: dialog=%v", m.dialog)
	}
	m = ack(t, m)
	// ...and a listing that works lets the next failure open it.
	next, _ = m.Update(tuiListMsg{resource: "vms", vms: []cloud.Vm{{Name: "web", Status: "running"}}})
	next, _ = next.Update(tuiListMsg{resource: "vms", err: errors.New("token expired")})
	m = next.(tuiModel)
	if m.dialog == nil || !m.dialog.alert {
		t.Errorf("a failure after a good listing: dialog=%v", m.dialog)
	}
}

// A VM created from anywhere (:create on Home) is shown where VMs are: the tui
// goes to :vms with the new VM under the cursor.
// A create that failed leaves you where you were, to try again.
func TestTUICreateGoesToVMs(t *testing.T) {
	m := listed(t, tuiFixture(), 140, 40)
	_ = m.openView(boardView)

	next, _ := m.Update(tuiChildDoneMsg{verb: "create", name: "db", err: errors.New("exit status 1")})
	m = ack(t, next.(tuiModel))
	if m.top().view != boardView {
		t.Fatalf("a failed create left :board for %s", m.top().view.name)
	}

	next, _ = m.Update(tuiChildDoneMsg{verb: "create", name: "db"})
	m = next.(tuiModel)
	if m.top().view != vmsView || len(m.pages) != 2 {
		t.Fatalf("after create: on %s (%d pages), want :vms", m.top().view.name, len(m.pages))
	}
	if r := m.currentRow(); r == nil || r.key != "db" {
		t.Errorf("cursor on %v, want the new VM db", r)
	}
}

// tuiSnapshotProvider is a provider whose paused VMs are only a snapshot,
// as Hetzner's are.
type tuiSnapshotProvider struct{ *tuiFakeProvider }

func (f tuiSnapshotProvider) DestroySnapshot(name string) error {
	f.calls = append(f.calls, "delete snapshot "+name)
	return nil
}

// Where a paused VM is only a snapshot, destroy says so before deleting
// it -- it can never be resumed after -- and deletes the snapshot, not a
// server that isn't there. A powered-off server (AWS's "stopped", filed
// with the paused ones) is still a server, destroyed as one.
func TestTUIDestroySnapshot(t *testing.T) {
	f := tuiFixture()
	m := newTUI(tuiSnapshotProvider{f})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m = next.(tuiModel)
	next, _ = m.Update(m.list("vms")())
	m = next.(tuiModel)

	m.top().selected = "old-paused"
	m, _ = press(t, m, "ctrl+d")
	v := m.View()
	if !strings.Contains(v, "Delete old-paused's snapshot?") || !strings.Contains(v, "all that's left of it is a snapshot") || !strings.Contains(v, "never be resumed") {
		t.Fatalf("ctrl+d on a paused VM:\n%s", v)
	}
	m, cmd := press(t, m, "y")
	am := hasAction(cmd)
	if am == nil || am.err != nil || am.result != "deleted old-paused's snapshot" {
		t.Fatalf("result: %#v", am)
	}
	if got := strings.Join(f.calls, ", "); got != "delete snapshot old-paused" {
		t.Errorf("provider saw %q", got)
	}
	f.calls = nil
	next, _ = m.Update(*am)
	m = next.(tuiModel)

	// A powered-off server is destroyed as one.
	m.top().selected = "powered-off"
	m, _ = press(t, m, "ctrl+d")
	if v = m.View(); !strings.Contains(v, "Destroy powered-off?") || strings.Contains(v, "never be resumed") {
		t.Fatalf("ctrl+d on a powered-off server:\n%s", v)
	}
	m, cmd = press(t, m, "y")
	runCmd(cmd)
	if got := strings.Join(f.calls, ", "); got != "destroy powered-off" {
		t.Errorf("provider saw %q", got)
	}
}

// The provider picked in the tui is what the next bare `onctl` opens on,
// so it's not asked every time; a file naming a provider onctl doesn't
// have (an old version's, a typo) falls back to asking, not to an error.
func TestTUIProviderRemembered(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if got := loadTUIProvider(); got != "" {
		t.Fatalf("nothing picked yet: got %q", got)
	}
	saveTUIProvider("hetzner")
	if got := loadTUIProvider(); got != "hetzner" {
		t.Fatalf("after picking hetzner: got %q", got)
	}
	saveTUIProvider("ac")
	if got := loadTUIProvider(); got != "ac" {
		t.Fatalf("after switching to ac: got %q", got)
	}
	path, _ := tuiProviderPath()
	if err := os.WriteFile(path, []byte("nope\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := loadTUIProvider(); got != "" {
		t.Errorf("unknown provider in the file: got %q, want it asked again", got)
	}
}

// A provider picked in the tui is what the next bare `onctl` opens on even
// with ONCTL_CLOUD exported to another one: ONCTL_CLOUD stays the default
// for the other commands, the tui keeps its own pick. -p, typed for this
// run, still beats the pick, and with nothing picked ONCTL_CLOUD is used.
// The providers list and Settings say which of the three won.
func TestTUISavedProviderBeatsOnctlCloud(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	origFlag, origUserFlag, origUserEnv := providerFlag, userProviderFlag, userOnctlCloud
	t.Cleanup(func() { providerFlag, userProviderFlag, userOnctlCloud = origFlag, origUserFlag, origUserEnv })
	userOnctlCloud = "hetzner"

	saveTUIProvider("aws")
	providerFlag, userProviderFlag = "", ""
	if got := tuiProviderOverEnv(); got != "aws" {
		t.Errorf("saved aws, ONCTL_CLOUD=hetzner: tui on %q, want aws", got)
	}
	withCloudProvider(t, "aws")
	if got := providerSource(); got != "saved pick" {
		t.Errorf("source = %q, want saved pick", got)
	}

	providerFlag, userProviderFlag = "gcp", "gcp"
	if got := tuiProviderOverEnv(); got != "gcp" {
		t.Errorf("-p gcp, saved aws: tui on %q, want gcp", got)
	}
	cloudProvider = "gcp"
	if got := providerSource(); got != "-p" {
		t.Errorf("source = %q, want -p", got)
	}

	path, _ := tuiProviderPath()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	providerFlag, userProviderFlag = "", ""
	if got := tuiProviderOverEnv(); got != "" {
		t.Errorf("nothing saved or -p: got %q, want ONCTL_CLOUD left to decide", got)
	}
	cloudProvider = "hetzner"
	if got := providerSource(); got != "ONCTL_CLOUD" {
		t.Errorf("source = %q, want ONCTL_CLOUD", got)
	}
}

// The tests' tuis keep their active project, the projects found and the
// Board in a directory of their own, not in ~/.onctl: u on :repos would
// overwrite a developer's saved project, and opening the Board would copy
// their old backlog into a board.json of theirs.
func init() {
	dir, err := os.MkdirTemp("", "onctl-tui-repo-")
	if err != nil {
		panic(err)
	}
	tuiProjectPath = func() (string, error) { return filepath.Join(dir, "tui-project"), nil }
	projectCachePath = func() (string, error) { return filepath.Join(dir, "projects.json"), nil }
	boardPath = func() string { return filepath.Join(dir, "board.json") }
	// Nor the VMs the developer's own onctl agent ran on.
	agentRegistry = func() map[string]string { return nil }
	// It would run this test binary again.
	startIdleWatch = func() {}
	// No agent: settings but a test's own (withAgentConfig).
	agentConfigPath = func() (string, error) { return filepath.Join(dir, "onctl.yaml"), nil }
	// Nor the developer's own Azure DevOps login, from the keychain or az.
	gitStoredPassword = func(string) string { return "" }
	azAccessToken = func() string { return "" }
}

// A task is a paragraph, not a one-liner: typed past the dialog's width
// it wraps down onto new lines (issue #1484) rather than scrolling off
// to the right, so all of it stays readable while it's written.
func TestTUITaskPromptWraps(t *testing.T) {
	in := textinput.New()
	in.CharLimit = 2000
	in.Focus()
	task := strings.Repeat("fix the login form ", 10) // 190 runes
	in.SetValue(task)

	lines := taskLines(in, 40)
	if len(lines) != 5 {
		t.Fatalf("190 runes at 40 a line: got %d lines, want 5: %q", len(lines), lines)
	}
	var all string
	for _, l := range lines {
		plain := regexp.MustCompile(`\x1b\[[0-9;]*m`).ReplaceAllString(l, "")
		if w := lipgloss.Width(plain); w > 40 {
			t.Errorf("line %q is %d wide, past the 40 given", plain, w)
		}
		all += plain
	}
	if got := strings.TrimRight(all, " "); got != strings.TrimRight(task, " ") {
		t.Errorf("the lines hold %q, not the task typed %q", got, task)
	}

	// The token is hidden: it stays one line, its runes masked.
	in.EchoMode = textinput.EchoPassword
	in.SetValue("ghp_secret")
	lines = taskLines(in, 40)
	if len(lines) != 1 || strings.Contains(lines[0], "ghp_secret") {
		t.Errorf("the token shows as %q, want one masked line", lines)
	}
}

// fc and ch need KVM, so on a Mac picking one is refused at the pick,
// with the reason, instead of being saved and failing at the first
// create (mkdir /opt/fc/vms/...: permission denied). One saved before
// this check is ignored, so the next onctl asks again rather than
// keeps trying fc. ac, the Mac's own, is still picked.
func TestTUIPickProviderHostCantRun(t *testing.T) {
	withCloudProvider(t, "")
	withInitNeeded(t, false)
	withHostOS(t, "darwin")
	t.Setenv("HOME", t.TempDir())
	m := newTUI(nil)
	m.picking = true
	m.pages = []page{{kind: pageTable, view: providersView}}
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = next.(tuiModel)

	for _, id := range []string{"fc", "ch"} {
		next, _ = m.switchProvider(id)
		got := next.(tuiModel)
		if got.switchTo != "" {
			t.Errorf("%s on darwin: switched to %q, want it refused", id, got.switchTo)
		}
		if got.dialog == nil || !strings.Contains(strings.Join(got.dialog.body, " "), "Linux") {
			t.Errorf("%s on darwin: dialog=%v, want the reason (needs Linux)", id, got.dialog)
		}
	}
	if next, _ = m.switchProvider("ac"); next.(tuiModel).switchTo != "ac" {
		t.Error("ac on darwin was refused")
	}

	saveTUIProvider("fc")
	if got := loadTUIProvider(); got != "" {
		t.Errorf("fc saved on darwin: loaded %q, want it asked again", got)
	}
	withHostOS(t, "linux")
	if got := loadTUIProvider(); got != "fc" {
		t.Errorf("fc saved on linux: loaded %q", got)
	}
}

// withHostOS makes the tui believe it runs on name (darwin, linux).
func withHostOS(t *testing.T, name string) {
	prev := hostOS
	hostOS = name
	t.Cleanup(func() { hostOS = prev })
}

// TestTUIFlashStays: the last message stays at the bottom right until a
// new one replaces it or another screen is opened.
func TestTUIFlashStays(t *testing.T) {
	m := listed(t, tuiFixture(), 160, 40)
	cmd := m.say("hello %d", 1)
	if cmd != nil {
		t.Error("a timer would take the flash away")
	}
	m, _ = press(t, m, "j")
	if m.flash != "hello 1" {
		t.Errorf("flash %q", m.flash)
	}
	m.say("second")
	if m.flash != "second" {
		t.Errorf("flash %q", m.flash)
	}
	m.push(page{kind: pageText, title: "help"})
	if m.flash != "" {
		t.Errorf("flash %q after switching screen", m.flash)
	}
}

// rowLine is the index among the table's lines of the one showing name,
// -1 when it is off screen.
func rowLine(lines []string, name string) int {
	for i, l := range lines {
		if strings.Contains(l, " "+name+" ") {
			return i
		}
	}
	return -1
}

// Going back up from the end of a long list moves the highlight, not the
// list: a window that followed the cursor kept the highlight pinned to the
// bottom line while the rows slid under it.
func TestTUIListWindowStaysWhileCursorFits(t *testing.T) {
	withCloudProvider(t, "hetzner")
	f := &tuiFakeProvider{}
	now := time.Now()
	for i := range 30 {
		f.vms = append(f.vms, cloud.Vm{ID: fmt.Sprint(i), Name: fmt.Sprintf("vm%02d", i), Status: "running",
			Provider: "hetzner", CreatedAt: now.Add(-time.Duration(i) * time.Hour)})
	}
	m := listed(t, f, 120, 20)
	const inner = 8 // header row and 7 rows
	m, _ = press(t, m, "G")
	_, lines := m.table(120, inner)
	last := len(lines) - 1
	if got := rowLine(lines, "vm29"); got != last {
		t.Fatalf("after G, vm29 is on line %d, want the bottom line %d", got, last)
	}

	m, _ = press(t, m, "k")
	_, lines = m.table(120, inner)
	if got := rowLine(lines, "vm29"); got != last {
		t.Errorf("after k, vm29 moved to line %d: the list must not move while the cursor is on screen", got)
	}
	if got := m.currentRow().key; got != "vm28" {
		t.Errorf("cursor on %q, want vm28", got)
	}

	for range inner - 2 {
		m, _ = press(t, m, "k")
	}
	_, lines = m.table(120, inner)
	if got := rowLine(lines, "vm22"); got != 1 {
		t.Errorf("vm22 on line %d, want 1: the window stays until the cursor reaches its top", got)
	}
	m, _ = press(t, m, "k")
	_, lines = m.table(120, inner)
	if a, b := rowLine(lines, "vm21"), rowLine(lines, "vm22"); a != 1 || b != 2 {
		t.Errorf("vm21, vm22 on lines %d, %d, want 1, 2: past the top the list scrolls by one", a, b)
	}
}

// space selects VMs and ctrl-d destroys the selected ones -- all of them
// and nothing else, the cursor's VM included -- after one question that
// names them.
func TestTUIDestroySelected(t *testing.T) {
	withCloudProvider(t, "hetzner")
	f := tuiFixture()
	m := listed(t, f, 140, 40) // booting db web powered-off old-paused
	m, _ = press(t, m, "j")
	m, _ = press(t, m, " ") // db; the cursor goes on to web
	m, _ = press(t, m, " ") // web; on to powered-off
	if v := m.View(); m.currentRow().key != "powered-off" || !strings.Contains(v, "2 selected") || !strings.Contains(v, "*db") || !strings.Contains(v, "*web") {
		t.Fatalf("after selecting two, cursor on %s:\n%s", m.currentRow().key, v)
	}

	// n sends nothing and keeps the selection.
	m, _ = press(t, m, "ctrl+d")
	if v := m.View(); !strings.Contains(v, "Destroy 2 VMs?") || !strings.Contains(v, "db, web") || !strings.Contains(v, "cannot be undone") {
		t.Fatalf("ctrl+d with two selected:\n%s", v)
	}
	m, cmd := press(t, m, "n")
	if hasAction(cmd) != nil || len(m.pending) != 0 || len(m.markedVMs()) != 2 {
		t.Fatalf("n: pending=%v marked=%v", m.pending, m.marked)
	}

	m, _ = press(t, m, "ctrl+d")
	m, cmd = press(t, m, "y")
	if len(m.pending) != 2 || m.pending["db"] != "destroy" || m.pending["web"] != "destroy" {
		t.Fatalf("y: pending=%v", m.pending)
	}
	runCmd(cmd)
	if got := strings.Join(f.calls, ", "); got != "destroy db, destroy web" {
		t.Errorf("provider saw %q", got)
	}

	// The one destroyed is unselected; the one that failed is still
	// selected, to try again.
	next, _ := m.Update(tuiActionMsg{name: "db", verb: "destroy"})
	next, _ = next.(tuiModel).Update(tuiActionMsg{name: "web", verb: "destroy", err: errors.New("locked")})
	m = ack(t, next.(tuiModel))
	if m.marked["db"] || !m.marked["web"] {
		t.Errorf("after db went and web failed: marked=%v", m.marked)
	}
}

// A selection never outlives what the user can know about: esc drops it
// before leaving the page, a VM that's gone is dropped from it (a new one
// of its name isn't selected), and a describe page's ctrl-d is about that
// page's VM.
func TestTUISelectionEnds(t *testing.T) {
	withCloudProvider(t, "hetzner")
	f := tuiFixture()
	m := listed(t, f, 140, 40)
	m, _ = press(t, m, " ") // booting
	m, _ = press(t, m, " ") // db

	m, _ = press(t, m, "d") // describes web, where the cursor is now
	m, _ = press(t, m, "ctrl+d")
	if !strings.Contains(m.View(), "Destroy web?") {
		t.Errorf("ctrl+d on web's page:\n%s", m.View())
	}
	m, _ = press(t, m, "n")
	m, _ = press(t, m, "esc")

	all := f.vms
	f.vms = f.vms[:2] // booting is gone
	next, _ := m.Update(m.list("vms")())
	m = next.(tuiModel)
	f.vms = all // and one of its name is back
	next, _ = m.Update(m.list("vms")())
	m = next.(tuiModel)
	if m.marked["booting"] || !m.marked["db"] {
		t.Errorf("after booting went: marked=%v", m.marked)
	}

	pages := len(m.pages)
	m, _ = press(t, m, "esc")
	if len(m.markedVMs()) != 0 || len(m.pages) != pages {
		t.Errorf("esc: marked=%v, %d pages, want %d", m.marked, len(m.pages), pages)
	}
	m, _ = press(t, m, "g")
	m, _ = press(t, m, "ctrl+d")
	if !strings.Contains(m.View(), "Destroy booting?") {
		t.Errorf("ctrl+d with nothing selected:\n%s", m.View())
	}
}

// The VMs onctl agent ran on are told apart from the ones made for other
// things: by the registry, or by a box's labels where there's no registry
// entry (a session started from another machine). The headings are never
// a row a key could act on, nor counted as VMs.
func TestTUIVMsAgentSessionsApart(t *testing.T) {
	withCloudProvider(t, "hetzner")
	prev := agentRegistry
	t.Cleanup(func() { agentRegistry = prev })
	// "gone" was destroyed: the registry keeps it, the list doesn't.
	agentRegistry = func() map[string]string {
		return map[string]string{"web": "acme/web", "old-paused": "", "gone": "acme/web"}
	}
	f := tuiFixture()
	f.vms[1].Labels = map[string]string{boxrun.LabelRun: boxrun.RunRepo} // db
	f.vms[2].Labels = map[string]string{"team": "infra"}                 // booting: labelled, not by an agent
	m := listed(t, f, 140, 40)
	m, _ = press(t, m, "x") // shows the sessions

	if got, want := keys(m.rows()), "g:AI SESSIONS db web old-paused g:OTHER VMS booting powered-off"; got != want {
		t.Fatalf("rows = %q, want %q", got, want)
	}
	if v := m.View(); !strings.Contains(v, "AI SESSIONS (3)") || !strings.Contains(v, "OTHER VMS (2)") || !strings.Contains(v, "VMs[5]") {
		t.Errorf("view:\n%s", v)
	}

	// The cursor starts on a VM and passes over the headings.
	var visited []string
	for range 5 {
		visited = append(visited, m.currentRow().key)
		m, _ = press(t, m, "j")
	}
	if got := strings.Join(visited, " "); got != "db web old-paused booting powered-off" {
		t.Errorf("j visits %q", got)
	}

	// A filter hides a group with nothing left in it, heading and all.
	m.filter.SetValue("booting")
	if got := keys(m.rows()); got != "g:OTHER VMS booting" {
		t.Errorf("/booting: rows = %q", got)
	}
}

// In a window too short for the list, going back up to a group's first VM
// shows its heading again: without it the VM would read as the group's
// above.
func TestTUIVMsHeadingBackInView(t *testing.T) {
	withCloudProvider(t, "hetzner")
	f := tuiFixture()
	f.vms[1].Labels = map[string]string{boxrun.LabelRun: boxrun.RunRepo}
	m := listed(t, f, 140, 40)
	m, _ = press(t, m, "x")                                                                  // shows the sessions
	short := func() string { _, lines := m.table(130, 4); return strings.Join(lines, "\n") } // 3 rows
	for range 4 {
		m, _ = press(t, m, "j")
		short()
	}
	for range 4 {
		m, _ = press(t, m, "k")
		if got := short(); !strings.Contains(got, m.currentRow().key) {
			t.Fatalf("cursor on %s, not shown:\n%s", m.currentRow().key, got)
		}
	}
	if got := short(); m.currentRow().key != "db" || !strings.Contains(got, "AI SESSIONS") {
		t.Errorf("back on %s:\n%s", m.currentRow().key, got)
	}
}

// The AI sessions are out of the way until asked for, but never without
// saying they're there: their VMs run, and may cost, all the same. A VM
// out of sight can't be under the cursor or in the selection.
func TestTUIVMsAgentSessionsHidden(t *testing.T) {
	withCloudProvider(t, "hetzner")
	f := tuiFixture()
	f.vms[1].Labels = map[string]string{boxrun.LabelRun: boxrun.RunRepo} // db
	m := listed(t, f, 140, 40)
	hidden := "g:AI SESSIONS g:OTHER VMS booting web powered-off old-paused"
	if got := keys(m.rows()); got != hidden {
		t.Fatalf("rows = %q, want %q", got, hidden)
	}
	if v := m.View(); !strings.Contains(v, "AI SESSIONS (1) hidden, x shows them") || m.currentRow().key != "booting" {
		t.Errorf("cursor on %s:\n%s", m.currentRow().key, v)
	}

	// The filter looks through them too.
	m.filter.SetValue("db")
	if got := keys(m.rows()); got != "g:AI SESSIONS db" {
		t.Errorf("/db: rows = %q", got)
	}
	m.filter.SetValue("")

	// Hiding them unselects them, and only them.
	m, _ = press(t, m, "x")
	m, _ = press(t, m, "g")
	m, _ = press(t, m, " ") // db
	m, _ = press(t, m, " ") // booting
	if !m.marked["db"] || !m.marked["booting"] {
		t.Fatalf("marked=%v", m.marked)
	}
	m, _ = press(t, m, "x")
	if got := keys(m.rows()); got != hidden || m.marked["db"] || !m.marked["booting"] {
		t.Errorf("hidden again: rows=%q marked=%v", got, m.marked)
	}

	// With nothing but sessions there's no VM for a key to act on.
	f.vms, f.paused = f.vms[1:2], nil
	m = listed(t, f, 140, 40)
	for _, k := range []string{"enter", " ", "d", "ctrl+d", "p"} {
		m, _ = press(t, m, k)
		if len(m.marked) != 0 || len(m.pages) != len(listed(t, f, 140, 40).pages) || m.dialog != nil {
			t.Errorf("%q acted with every VM hidden: marked=%v dialog=%v", k, m.marked, m.dialog)
		}
	}
}

// fc's catalog lists the kernel next to the images; picking it would make
// a create that can only fail.
func TestTUICreateFormLeavesOutKernels(t *testing.T) {
	f := newTUICreateForm("", "")
	f.setCatalog(tuiCatalogMsg{images: []cloud.CloudImage{
		{Name: "alpine", Type: "rootfs"}, {Name: "boxctl-kernel", Type: "kernel"}, {Name: "ubuntu-26.04", Type: "rootfs"},
	}})
	f.field = createFieldImage
	for _, want := range []string{"alpine", "ubuntu-26.04", "alpine"} {
		f.cycle(1)
		if got := f.image.Value(); got != want {
			t.Errorf("image = %q, want %q", got, want)
		}
	}
}

// The IMAGE column is the image's name, not the whole reference: a
// registry path or a disk's directory would push the columns after it
// off the screen, and the name is what tells the rows apart. For fc and
// ch it's the base image, since every VM's own disk is rootfs.ext4.
func TestTUIImageCell(t *testing.T) {
	for _, tc := range []struct {
		vm   cloud.Vm
		want string
	}{
		{cloud.Vm{Image: "ubuntu-24.04"}, "ubuntu-24.04"},
		{cloud.Vm{Image: "docker.io/library/ubuntu:24.04"}, "ubuntu:24.04"},
		{cloud.Vm{Image: "ghcr.io/cdalar/onctl-agent:latest"}, "onctl-agent:latest"},
		{cloud.Vm{Image: "/var/lib/onctl/fc/vms/web/rootfs.ext4", BaseImage: "/opt/fc/images/ubuntu-24.04.ext4"}, "ubuntu-24.04.ext4"},
		{cloud.Vm{Image: "/var/lib/onctl/fc/vms/web/rootfs.ext4", BaseImage: "oci://ghcr.io/cdalar/agent:edge"}, "agent:edge"},
		{cloud.Vm{}, "-"},
	} {
		if got := imageCell(tc.vm); got != tc.want {
			t.Errorf("imageCell(%q, base %q) = %q, want %q", tc.vm.Image, tc.vm.BaseImage, got, tc.want)
		}
	}
}

// Every column of the VMs table is on the screen whatever the terminal's
// width: a long cell is clipped with an ellipsis rather than pushing
// LOCATION, AGE and COST/H past the right edge, where the box cut them off.
func TestTUITableFitsWidth(t *testing.T) {
	withCloudProvider(t, "hetzner")
	f := tuiFixture()
	f.vms[0].Name = "a-very-long-vm-name-that-goes-on-and-on-for-a-while"
	f.vms[0].Image = "projects/ubuntu-os-cloud/global/images/ubuntu-2404-noble-amd64-v20241115"
	m := listed(t, f, 80, 40)
	view := m.View()
	for _, want := range []string{"COST/H", "0.0084EUR", "fsn1", "…"} {
		if !strings.Contains(view, want) {
			t.Errorf("view at 80 columns lacks %q:\n%s", want, view)
		}
	}
	// Only the widest columns give: the short ones stay whole. At a width
	// that takes all of them, nothing is clipped.
	for _, want := range []string{"1.2.3.4", "cpx21", "debian-12", "old-paused"} {
		if !strings.Contains(view, want) {
			t.Errorf("a short cell was clipped, %q is gone:\n%s", want, view)
		}
	}
	if view := listed(t, f, 200, 40).View(); strings.Contains(view, "…") || !strings.Contains(view, f.vms[0].Name) {
		t.Errorf("view at 200 columns is clipped:\n%s", view)
	}
}
