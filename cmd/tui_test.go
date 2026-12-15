package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// tuiFakeProvider is a CloudProviderInterface (with sizes and images)
// that records the calls the tui makes, so the tests check the tui
// drives the provider exactly as the subcommands would.
type tuiFakeProvider struct {
	vms     []cloud.Vm // what List returns (a stopped one among them)
	paused  []cloud.Vm // what ListPaused returns
	listErr error      // what List fails with, when set
	calls   []string
}

func (f *tuiFakeProvider) Deploy(v cloud.Vm) (cloud.Vm, error) {
	f.calls = append(f.calls, "deploy "+v.Name)
	return v, nil
}
func (f *tuiFakeProvider) Destroy(v cloud.Vm) error {
	f.calls = append(f.calls, "destroy "+v.Name)
	return nil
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
// stopped one List returned filed as paused), newest first, and 0/1/2,
// the filter and shift+letter narrow or reorder it without touching
// the data.
func TestTUIRowsSortAndFilter(t *testing.T) {
	withCloudProvider(t, "hetzner") // the fixture's provider: its "off" is paused
	m := listed(t, tuiFixture(), 120, 40)
	if got, want := keys(m.rows()), "booting db web powered-off old-paused"; got != want {
		t.Fatalf("rows = %q, want %q", got, want)
	}
	m.stateFilter = showLiveVMs
	if got, want := keys(m.rows()), "booting db web"; got != want {
		t.Errorf("running = %q, want %q", got, want)
	}
	m.stateFilter = showPausedVMs
	if got, want := keys(m.rows()), "powered-off old-paused"; got != want {
		t.Errorf("paused = %q, want %q", got, want)
	}
	m.stateFilter = showAllVMs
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
	// shift-n sorts by name, again the other way; shift-a by age keeps
	// newest first.
	m.top().sortCol, m.top().sortDesc = 0, false
	if got, want := keys(m.rows()), "booting db old-paused powered-off web"; got != want {
		t.Errorf("by name = %q, want %q", got, want)
	}
	m.top().sortDesc = true
	if got, want := keys(m.rows()), "web powered-off old-paused db booting"; got != want {
		t.Errorf("by name desc = %q, want %q", got, want)
	}
	m.top().sortCol, m.top().sortDesc = 6, false
	if got, want := keys(m.rows()), "booting db web powered-off old-paused"; got != want {
		t.Errorf("by age = %q, want %q", got, want)
	}
	// shift-c: the VM with a price sorts after the ones without.
	m.top().sortCol = 7
	if got := keys(m.rows()); !strings.HasSuffix(got, " web") {
		t.Errorf("by cost = %q, want web last", got)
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
	tuiFlashFor = time.Millisecond
	withCloudProvider(t, "hetzner")
	f := tuiFixture()
	m := listed(t, f, 140, 40)

	view := m.View()
	for _, want := range []string{"web", "db", "booting", "powered-off", "old-paused", "1.2.3.4", "cpx21", "0.0084EUR",
		"VMs(all)[5]", "<vms>", "3 running, 2 paused", "hetzner", "<enter/s>", "shell", `\___/`} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}

	// 1 shows the running ones; the cursor stays on the first VM.
	m, _ = press(t, m, "1")
	if strings.Contains(m.View(), "old-paused") || !strings.Contains(m.View(), "VMs(running)[3]") {
		t.Errorf("1 didn't narrow to running VMs:\n%s", m.View())
	}
	m, _ = press(t, m, "0")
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

	// Pausing a paused VM is refused here, not sent.
	m, cmd := press(t, m, "p")
	if hasAction(cmd) != nil || !m.flashErr || !strings.Contains(m.flash, "not running") {
		t.Errorf("p on a paused VM: flash=%q", m.flash)
	}
	m = ack(t, m)
	// So is ssh.
	m, cmd = press(t, m, "s")
	if cmd == nil || !strings.Contains(m.flash, "resume it first") {
		t.Errorf("s on a paused VM: cmd=%v flash=%q", cmd, m.flash)
	}
	m = ack(t, m)
	// enter on a VM is its shell too (d describes it): it refuses the same way.
	m, cmd = press(t, m, "enter")
	if cmd == nil || !strings.Contains(m.flash, "resume it first") {
		t.Errorf("enter on a paused VM: cmd=%v flash=%q", cmd, m.flash)
	}
	m = ack(t, m)
	// Resuming is sent, the way resume.go does it (the SSH key first),
	// and the VM is pending meanwhile.
	m, cmd = press(t, m, "r")
	if m.pending["old-paused"] != "resume" {
		t.Fatalf("r on a paused VM: pending=%v", m.pending)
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

	// :images and :sizes are the other listings; `:vms web` filters.
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "images")
	m, cmd = press(t, m, "enter")
	for _, msg := range runCmd(cmd) {
		next, _ = m.Update(msg)
		m = next.(tuiModel)
	}
	if m.top().view != imagesView || !strings.Contains(m.View(), "Images[2]") || !strings.Contains(m.View(), "Debian 12") {
		t.Errorf(":images: view:\n%s", m.View())
	}
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "sizes")
	m, cmd = press(t, m, "enter")
	for _, msg := range runCmd(cmd) {
		next, _ = m.Update(msg)
		m = next.(tuiModel)
	}
	if m.top().view != sizesView || !strings.Contains(m.View(), "Sizes[2]") || !strings.Contains(m.View(), "16 GiB") {
		t.Errorf(":sizes: view:\n%s", m.View())
	}
	// A sorts by ARCH (R is taken by refresh). A tick refreshes the VMs
	// only -- the catalog was listed when the view opened and is a
	// handful of API calls on some providers -- and R lists it again.
	m, _ = press(t, m, "A")
	if m.top().sortCol != 4 {
		t.Errorf("A: sortCol=%d, want ARCH (4)", m.top().sortCol)
	}
	next, _ = m.Update(tuiTickMsg(time.Now()))
	m = next.(tuiModel)
	if m.loading["sizes"] || !m.loading["vms"] {
		t.Errorf("tick: loading=%v, want vms only", m.loading)
	}
	next, _ = m.Update(tuiListMsg{resource: "vms", vms: m.vms})
	m = next.(tuiModel)
	m, _ = press(t, m, "R")
	if !m.loading["sizes"] || !m.loading["vms"] {
		t.Errorf("R: loading=%v, want sizes and vms", m.loading)
	}
	next, _ = m.Update(tuiListMsg{resource: "vms", vms: m.vms})
	m = next.(tuiModel)
	next, _ = m.Update(tuiListMsg{resource: "sizes", sizes: m.sizes})
	m = next.(tuiModel)
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "vms web")
	m, _ = press(t, m, "enter")
	if m.top().view != vmsView || keys(m.rows()) != "web" {
		t.Errorf(":vms web: rows=%q", keys(m.rows()))
	}

	// An unknown command is refused; :q quits.
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "pods")
	m, _ = press(t, m, "enter")
	if !m.flashErr || !strings.Contains(m.flash, "unknown command") {
		t.Errorf(":pods: flash=%q", m.flash)
	}
	m = ack(t, m)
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
	tuiFlashFor = time.Millisecond
	m := newTUI(nil)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = next.(tuiModel)
	m.pages = []page{{kind: pageTable, view: imagesView, sortCol: -1}}
	next, _ = m.Update(tuiListMsg{resource: "images", err: errors.New("no api token")})
	m = next.(tuiModel)
	// The popup says so now, and the table says so after it's closed: a
	// failed listing is not "Loading…" for ever.
	m = ack(t, m)
	if m.flash != "" || !m.loaded["images"] ||
		!strings.Contains(m.View(), "Listing images failed: no api token") {
		t.Errorf("flash=%q loaded=%v view:\n%s", m.flash, m.loaded, m.View())
	}
	// A listing that works clears it.
	next, _ = m.Update(tuiListMsg{resource: "images", images: []cloud.CloudImage{{Name: "debian-12"}}})
	m = next.(tuiModel)
	if m.listErr["images"] != nil || strings.Contains(m.View(), "failed") || !strings.Contains(m.View(), "debian-12") {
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
	tuiFlashFor = time.Millisecond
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
	// `onctl claude` exits with the attach's status, like ssh: quiet
	// when nothing was said, its own last word otherwise.
	m.flash = ""
	next, _ = m.Update(tuiChildDoneMsg{verb: "claude", name: "claude-app", err: errors.New("exit status 1")})
	m = next.(tuiModel)
	if m.flash != "" {
		t.Errorf("flash = %q, want none", m.flash)
	}
	next, _ = m.Update(tuiChildDoneMsg{verb: "claude", name: "claude-app", err: errors.New("exit status 1"),
		stderr: "Error: claude-app holds /x, not /y -- run onctl claude from there, or pick another box with --box\n"})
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
	// a / :claude <vm> is `onctl claude --box <vm>` on the same cloud.
	got = strings.Join(claudeArgs("web"), " ")
	if got != "claude --box web --provider gcp --gcp-project my-proj" {
		t.Errorf("claude args = %q", got)
	}
}

// a and :claude hand the terminal to `onctl claude --box <vm>`; with
// no VM named, the box is the project's own (claude-<dir>), as the CLI
// would pick -- a child process, never a provider call from here.
func TestTUIClaudeKeys(t *testing.T) {
	tuiFlashFor = time.Millisecond
	withCloudProvider(t, "hetzner")
	f := tuiFixture()
	m := listed(t, f, 140, 40)
	if !strings.Contains(m.View(), "<a>") || !strings.Contains(m.View(), "claude") {
		t.Errorf("header lacks the a/claude hotkey:\n%s", m.View())
	}
	m, _ = press(t, m, "G") // old-paused: onctl claude resumes it itself
	m, cmd := press(t, m, "a")
	if cmd == nil || m.flash != "" {
		t.Errorf("a: cmd=%v flash=%q", cmd, m.flash)
	}
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "claude")
	m, cmd = press(t, m, "enter")
	if cmd == nil || m.flash != "" {
		t.Errorf(":claude: cmd=%v flash=%q", cmd, m.flash)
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
	tuiFlashFor = time.Millisecond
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
// (the point: `:prov` means providers, not a typo to retype); with
// several candidates the first fills in, they are flashed, and tab again
// goes round them (shift-tab back) -- `:pro` is projects, then providers;
// an argument is left alone.
func TestTUICommandComplete(t *testing.T) {
	tuiFlashFor = time.Millisecond
	m := listed(t, tuiFixture(), 120, 40)
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "prov")
	m, _ = press(t, m, "tab")
	if got := m.command.Value(); got != "providers " {
		t.Errorf(":prov<tab> = %q, want %q", got, "providers ")
	}
	m, _ = press(t, m, "esc")

	m, _ = press(t, m, ":")
	m = typeIn(t, m, "pro")
	m, _ = press(t, m, "tab")
	if got := m.command.Value(); got != "projects " {
		t.Errorf(":pro<tab> = %q, want %q", got, "projects ")
	}
	if m.flashErr || !strings.Contains(m.flash, "[projects]") || !strings.Contains(m.flash, "providers") {
		t.Errorf(":pro<tab> flash=%q, want the candidates, projects marked", m.flash)
	}
	for _, want := range []string{"providers ", "projects ", "providers "} {
		m, _ = press(t, m, "tab")
		if got := m.command.Value(); got != want {
			t.Errorf("tab again = %q, want %q", got, want)
		}
	}
	m, _ = press(t, m, "shift+tab")
	if got := m.command.Value(); got != "projects " {
		t.Errorf("shift-tab = %q, want %q", got, "projects ")
	}
	m, _ = press(t, m, "esc")

	// Typing after a completion starts afresh from what's typed.
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "S")
	m, _ = press(t, m, "tab")
	if got := m.command.Value(); got != "sizes " {
		t.Errorf(":S<tab> = %q, want %q", got, "sizes ")
	}
	m, _ = press(t, m, "backspace")
	m, _ = press(t, m, "backspace")
	m, _ = press(t, m, "backspace")
	m, _ = press(t, m, "backspace")
	m, _ = press(t, m, "backspace")
	m = typeIn(t, m, "sh")
	m, _ = press(t, m, "tab")
	if got := m.command.Value(); got != "ssh " {
		t.Errorf(":sh<tab> = %q, want %q", got, "ssh ")
	}
	m, _ = press(t, m, "esc")

	m, _ = press(t, m, ":")
	m = typeIn(t, m, "ssh we")
	m, _ = press(t, m, "tab")
	if got := m.command.Value(); got != "ssh we" {
		t.Errorf(":ssh we<tab> = %q, want it unchanged", got)
	}
	m, _ = press(t, m, "esc")

	// The completed word runs as typed: `:providers hetzner` switches
	// like `:provider hetzner`, so completion needs one spelling only.
	withCloudProvider(t, "hetzner")
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "providers nope")
	m, _ = press(t, m, "enter")
	if !m.flashErr || !strings.Contains(m.flash, "unknown provider") {
		t.Errorf(":providers nope: flash=%q", m.flash)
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
	// No cost block without a price; fc/ch say whether sshd is up.
	lines = strings.Join(describeVM(cloud.Vm{Name: "mv", Provider: "fc", Status: "running", SSHReady: true}), "\n")
	if strings.Contains(lines, "Cost:") || !strings.Contains(lines, "SSH Ready:      yes") {
		t.Errorf("fc describe:\n%s", lines)
	}
}

// The form is `onctl create`'s flags: typed, or walked through the
// provider's catalog, and left off when empty so create's own defaults
// apply. A name that exists is refused before anything runs.
func TestTUICreateForm(t *testing.T) {
	tuiFlashFor = time.Millisecond
	withCloudProvider(t, "test")
	f := tuiFixture()
	m := listed(t, f, 100, 24)
	m, cmd := press(t, m, "c")
	if m.create == nil {
		t.Fatal("c opened no form")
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
	m, cmd = press(t, m, "enter")
	if m.create == nil || cmd == nil || !strings.Contains(m.flash, "already exists") {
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

	// From the sizes view, c fills the row's size in.
	m.sizes, _ = f.ListSizes()
	m.loaded["sizes"] = true
	m.pages = []page{{kind: pageTable, view: sizesView, sortCol: -1}}
	m, _ = press(t, m, "G")
	m, _ = press(t, m, "c")
	if m.create == nil || m.create.typ.Value() != "large" {
		t.Errorf("c from sizes: form=%v", m.create)
	}
	m, _ = press(t, m, "esc")
	if m.create != nil {
		t.Error("esc didn't close the form")
	}
}

// :repos is gh's listing, not the provider's: the rows come from the
// cache when there is one and from GitHub otherwise (or when stale, or
// on R), never on the tick; enter hands the terminal to `onctl claude
// --repo` on the tui's provider, and d says so.
func TestTUIRepos(t *testing.T) {
	tuiFlashFor = time.Millisecond
	withCloudProvider(t, "hetzner")
	withTUIRepo(t, "")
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
	// :repos with no cache asks GitHub.
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "repos")
	m, cmd := press(t, m, "enter")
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
	for _, want := range []string{"GitHub Repos[3]", "<repos>", "private fork", "archived public", "TypeScript", "the CLI", "<a>", "claude on a box", "<r>", "run", "<b>", "backlog task"} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}
	// The tick refreshes the VMs only; GitHub isn't asked again.
	next, _ = m.Update(tuiTickMsg(now))
	m = next.(tuiModel)
	if m.loading["repos"] || fetched != 1 {
		t.Errorf("the tick asked GitHub: loading=%v fetches=%d", m.loading, fetched)
	}
	// shift-p by PUSHED keeps newest first; the other way round reverses it.
	m, _ = press(t, m, "P")
	if got, want := keys(m.rows()), "cdalar/onctl acme/web acme/old"; got != want {
		t.Errorf("by pushed = %q, want %q", got, want)
	}
	m, _ = press(t, m, "P")
	if got, want := keys(m.rows()), "acme/old acme/web cdalar/onctl"; got != want {
		t.Errorf("by pushed desc = %q, want %q", got, want)
	}
	m, _ = press(t, m, "P")
	m.filter.SetValue("acme")
	if got, want := keys(m.rows()), "acme/web acme/old"; got != want {
		t.Errorf("filtered = %q, want %q", got, want)
	}
	m.filter.SetValue("")
	m, _ = press(t, m, "g")

	// d describes the row; the page names the command enter runs, on
	// this provider.
	m, _ = press(t, m, "d")
	if m.top().kind != pageText || !strings.Contains(m.View(), "onctl claude --repo cdalar/onctl --provider hetzner") || !strings.Contains(m.View(), "claude-onctl") {
		t.Errorf("describe page:\n%s", m.View())
	}
	m, _ = press(t, m, "esc")
	// y is GitHub's record of it.
	m, _ = press(t, m, "y")
	if m.top().kind != pageText || m.top().title != "cdalar/onctl.json" || !strings.Contains(m.View(), `"full_name": "cdalar/onctl"`) {
		t.Errorf("json page: title=%q\n%s", m.top().title, m.View())
	}
	m, _ = press(t, m, "esc")
	// enter makes the row the active repo: marked in the list, on the
	// header of every page, and saved for the next tui, as a provider is.
	m, _ = press(t, m, "enter")
	if m.dialog != nil || m.activeRepo != "cdalar/onctl" {
		t.Fatalf("enter: dialog=%v active=%q", m.dialog != nil, m.activeRepo)
	}
	for _, want := range []string{"Repo:      cdalar/onctl", "● cdalar/onctl", "is the active repo"} {
		if !strings.Contains(m.View(), want) {
			t.Errorf("after enter, view lacks %q:\n%s", want, m.View())
		}
	}
	if got := newTUI(tuiFixture()).activeRepo; got != "cdalar/onctl" {
		t.Errorf("a new tui's active repo = %q: not saved", got)
	}
	m.flash = ""
	// a asks which box -- a new one, or the repo's own, claude-onctl,
	// not made yet here -- and esc cancels; n or r hands the terminal to
	// onctl claude --repo. The VM keys do nothing here (there's no VM
	// under the cursor).
	m, cmd = press(t, m, "a")
	if cmd != nil || m.dialog == nil || len(m.dialog.choices) != 2 {
		t.Fatalf("a: cmd=%v dialog=%v", cmd != nil, m.dialog)
	}
	for _, want := range []string{"Claude on cdalar/onctl", "<n> new box", "<r> repo's box", "<esc> cancel", "claude-onctl (not made yet", "onctl-<word>-<word>-<id>"} {
		if !strings.Contains(m.View(), want) {
			t.Errorf("dialog lacks %q:\n%s", want, m.View())
		}
	}
	m, cmd = press(t, m, "esc")
	if cmd != nil || m.dialog != nil || m.flash != "" {
		t.Errorf("esc: cmd=%v dialog=%v flash=%q", cmd != nil, m.dialog != nil, m.flash)
	}
	for _, k := range []string{"n", "r"} {
		m, _ = press(t, m, "a")
		m, cmd = press(t, m, k)
		if cmd == nil || m.dialog != nil || m.flash != "" {
			t.Errorf("a, %s: cmd=%v dialog=%v flash=%q", k, cmd != nil, m.dialog != nil, m.flash)
		}
	}
	// The highlight starts on cancel, so enter alone cancels; left onto a
	// choice and enter picks it, as its key would.
	m, _ = press(t, m, "a")
	m, cmd = press(t, m, "enter")
	if cmd != nil || m.dialog != nil {
		t.Errorf("a, enter: cmd=%v dialog=%v", cmd != nil, m.dialog != nil)
	}
	m, _ = press(t, m, "a")
	m, _ = press(t, m, "left")
	m, _ = press(t, m, "left")
	m, cmd = press(t, m, "enter")
	if cmd == nil || m.dialog != nil {
		t.Errorf("a, left, left, enter: cmd=%v dialog=%v", cmd != nil, m.dialog != nil)
	}
	// With the repo's box there, the dialog says so.
	m.vms = []cloud.Vm{{Name: "claude-onctl", Status: "running"}}
	m, _ = press(t, m, "a")
	if !strings.Contains(m.View(), "claude-onctl (running, with what was done on it)") {
		t.Errorf("dialog with the box there:\n%s", m.View())
	}
	m, _ = press(t, m, "esc")
	m.vms = nil
	// The VMs' keys do nothing here (r is :repos' run, tested with :runs).
	for _, k := range []string{"p", "s", "ctrl+d"} {
		m, cmd = press(t, m, k)
		if cmd != nil || m.dialog != nil {
			t.Errorf("%s in :repos: cmd=%v dialog=%v", k, cmd != nil, m.dialog != nil)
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

// The flash after `onctl claude --repo` ends is cobra's Error line --
// usage and main's log line come after it on stderr -- or, failing
// that, whatever was said last.
func TestTUIClaudeDone(t *testing.T) {
	tuiFlashFor = time.Millisecond
	m := newTUI(nil)
	next, _ := m.Update(tuiClaudeDoneMsg{repo: "cdalar/onctl", err: errors.New("exit status 1"),
		stderr: "Cloning cdalar/onctl on claude-onctl...\nfatal: repository not found\nError: cloning cdalar/onctl on claude-onctl: exit status 128\nUsage:\n  onctl claude [-- claude-args...] [flags]\n\n2026/10/23 10:00:00 cloning cdalar/onctl on claude-onctl: exit status 128\n"})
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

// enter in :repos names a new box each time -- the repository's name,
// two words and an id, never one of the VMs listed -- so that two
// pieces of work on a repository never share a box (--repo alone would
// come back to claude-<name>).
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
	if got := claudeRepoArgs("cdalar/onctl", "onctl-quiet-otter-1a2b"); strings.Join(got, " ") != "claude --repo cdalar/onctl --box onctl-quiet-otter-1a2b --provider hetzner" {
		t.Errorf("args = %q", got)
	}
	// "" is the repo's own box: --repo alone comes back to claude-<name>.
	if got := claudeRepoArgs("cdalar/onctl", ""); strings.Join(got, " ") != "claude --repo cdalar/onctl --provider hetzner" {
		t.Errorf("args = %q", got)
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
	tuiFlashFor = time.Millisecond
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
	tuiFlashFor = time.Millisecond
	withCloudProvider(t, "")
	withInitNeeded(t, false)
	m := newTUI(nil)
	m.picking = true
	m.pages = []page{{kind: pageTable, view: providersView, sortCol: -1}}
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

	m, _ = press(t, m, "c")
	if m.create != nil {
		t.Error("c opened the create form before a provider was picked")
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
	tuiFlashFor = time.Millisecond
	withCloudProvider(t, "")
	withInitNeeded(t, true)
	m := newTUI(nil)
	m.picking = true
	m.pages = []page{{kind: pageTable, view: providersView, sortCol: -1}}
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
	tuiFlashFor = time.Millisecond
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

// space marks VMs in :vms so one ctrl-d destroys them all: the question
// names every one (a wrong mark costs a VM), n keeps the marks, y
// destroys exactly the marked VMs, and a VM marked twice isn't marked.
func TestTUIDestroyMarked(t *testing.T) {
	f := tuiFixture()
	m := listed(t, f, 140, 40)
	for _, name := range []string{"web", "db", "booting", "booting"} {
		m.top().selected = name
		m, _ = press(t, m, " ")
	}
	if got := strings.Join(m.markedVMs(), ","); got != "db,web" {
		t.Fatalf("marked %q, want db and web (booting unmarked by its second space)", got)
	}
	if !strings.Contains(m.View(), "*db") || !strings.Contains(m.View(), "*web") {
		t.Errorf("marked rows don't show it:\n%s", m.View())
	}

	m, _ = press(t, m, "ctrl+d")
	v := m.View()
	if m.dialog == nil || !strings.Contains(v, "Destroy 2 VMs?") || !strings.Contains(v, "  db") || !strings.Contains(v, "  web") {
		t.Fatalf("ctrl+d with marks: view:\n%s", v)
	}
	m, cmd := press(t, m, "n")
	if hasAction(cmd) != nil || len(f.calls) != 0 || len(m.markedVMs()) != 2 {
		t.Fatalf("n: calls=%v marked=%v", f.calls, m.markedVMs())
	}

	m, _ = press(t, m, "ctrl+d")
	m, cmd = press(t, m, "y")
	if m.pending["db"] != "destroy" || m.pending["web"] != "destroy" || len(m.pending) != 2 {
		t.Errorf("y: pending=%v", m.pending)
	}
	runCmd(cmd)
	sort.Strings(f.calls)
	if got := strings.Join(f.calls, ", "); got != "destroy db, destroy web" {
		t.Errorf("provider saw %q", got)
	}
	if len(m.marked) != 0 {
		t.Errorf("marks kept after destroying: %v", m.marked)
	}
}

// A VM created from :images (or :sizes) is shown where VMs are: the tui
// goes to :vms with the new VM under the cursor, whatever filter was on.
// A create that failed leaves you where you were, to try again.
func TestTUICreateGoesToVMs(t *testing.T) {
	tuiFlashFor = time.Millisecond
	m := listed(t, tuiFixture(), 140, 40)
	m.stateFilter = 2 // paused only: would hide a new, running VM
	_ = m.openView(imagesView)

	next, _ := m.Update(tuiChildDoneMsg{verb: "create", name: "db", err: errors.New("exit status 1")})
	m = ack(t, next.(tuiModel))
	if m.top().view != imagesView {
		t.Fatalf("a failed create left :images for %s", m.top().view.name)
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

	// Marked together: the question counts and names the snapshot.
	for _, name := range []string{"web", "old-paused", "powered-off"} {
		m.top().selected = name
		m, _ = press(t, m, " ")
	}
	m, _ = press(t, m, "ctrl+d")
	v = m.View()
	if !strings.Contains(v, "Destroy 3 VMs, 1 of them snapshots?") || !strings.Contains(v, "old-paused  (paused: only a snapshot)") || strings.Contains(v, "powered-off  (paused") {
		t.Fatalf("ctrl+d with marks:\n%s", v)
	}
	m, cmd = press(t, m, "y")
	runCmd(cmd)
	sort.Strings(f.calls)
	if got := strings.Join(f.calls, ", "); got != "delete snapshot old-paused, destroy powered-off, destroy web" {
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

// tuiRestartProvider is a provider that can restart (cloud.Restarter),
// as fc is.
type tuiRestartProvider struct{ *tuiFakeProvider }

func (f tuiRestartProvider) Restart(v cloud.Vm, opts cloud.RestartOptions) (cloud.Vm, error) {
	f.calls = append(f.calls, "restart "+v.Name+" kernel="+opts.KernelImage)
	return cloud.Vm{Name: v.Name, IP: "10.0.0.7"}, nil
}

// t is `onctl restart`: a reboot loses what's only in the VM's memory,
// so, as the subcommand does, it asks first and restarts only on yes --
// on the VM's current kernel. Where the provider can't restart the key
// isn't offered, and pressing it says why instead of doing nothing.
func TestTUIRestart(t *testing.T) {
	f := tuiFixture()
	m := newTUI(tuiRestartProvider{f})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m = next.(tuiModel)
	next, _ = m.Update(m.list("vms")())
	m = next.(tuiModel)
	if !strings.Contains(m.View(), "restart") {
		t.Errorf("no restart hotkey on a provider that restarts:\n%s", m.View())
	}

	m.top().selected = "web"
	m, cmd := press(t, m, "t")
	if v := m.View(); hasAction(cmd) != nil || !strings.Contains(v, "Restart web?") || !strings.Contains(v, "memory is lost") {
		t.Fatalf("t didn't ask first:\n%s", v)
	}
	m, _ = press(t, m, "esc")
	if m.dialog != nil || len(f.calls) != 0 {
		t.Fatalf("esc on the question: dialog=%v calls=%v", m.dialog, f.calls)
	}

	m, _ = press(t, m, "t")
	m, cmd = press(t, m, "y")
	if m.pending["web"] != "restart" || !strings.Contains(m.View(), "restarting") {
		t.Fatalf("y on the question: pending=%v", m.pending)
	}
	am := hasAction(cmd)
	if am == nil || am.err != nil || am.result != "restarted web (IP 10.0.0.7)" {
		t.Fatalf("restart's result: %#v", am)
	}
	if got := strings.Join(f.calls, ", "); got != "restart web kernel=" {
		t.Errorf("provider saw %q", got)
	}

	// A provider that can't restart: no hotkey, and the key says so.
	f = tuiFixture()
	m = listed(t, f, 140, 40)
	if strings.Contains(m.View(), "restart") {
		t.Errorf("restart hotkey on a provider that can't:\n%s", m.View())
	}
	m, cmd = press(t, m, "t")
	if hasAction(cmd) != nil || !strings.Contains(m.flash, "does not support restart") {
		t.Errorf("t on a provider that can't restart: flash=%q", m.flash)
	}
}

// tuiFailingRestartProvider is a provider whose restart fails, as a VM
// whose disk is gone would.
type tuiFailingRestartProvider struct{ *tuiFakeProvider }

func (f tuiFailingRestartProvider) Restart(v cloud.Vm, _ cloud.RestartOptions) (cloud.Vm, error) {
	f.calls = append(f.calls, "restart "+v.Name)
	return cloud.Vm{}, errors.New("no disk")
}

// Restart's edges: a VM with a call already in flight isn't rebooted
// under it (nothing asked, nothing sent); one that's gone by the time
// the question is answered isn't restarted blind; and a failed restart
// is shown as an error, not a success with an empty IP.
func TestTUIRestartEdges(t *testing.T) {
	newModel := func(p cloud.CloudProviderInterface) tuiModel {
		m := newTUI(p)
		next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
		m = next.(tuiModel)
		next, _ = m.Update(m.list("vms")())
		m = next.(tuiModel)
		m.top().selected = "web"
		return m
	}

	// In flight: refused, with why.
	f := tuiFixture()
	m := newModel(tuiRestartProvider{f})
	m.pending["web"] = "pause"
	m, _ = press(t, m, "t")
	if !strings.Contains(m.flash, "web is being paused") {
		t.Errorf("t on a VM being paused: flash=%q", m.flash)
	}
	m = ack(t, m)
	if strings.Contains(m.View(), "Restart web?") || len(f.calls) != 0 {
		t.Errorf("t on a VM being paused asked or called: calls=%v", f.calls)
	}

	// Gone before yes: no restart of a VM that's no longer listed.
	f = tuiFixture()
	m = newModel(tuiRestartProvider{f})
	m, _ = press(t, m, "t")
	f.vms = f.vms[1:] // web is deleted elsewhere while the question is up
	next, _ := m.Update(m.list("vms")())
	m = next.(tuiModel)
	m, cmd := press(t, m, "y")
	if hasAction(cmd) != nil || len(f.calls) != 0 || m.pending["web"] != "" {
		t.Errorf("y after web vanished: calls=%v pending=%v", f.calls, m.pending)
	}

	// The provider fails: the error comes back, and is shown as one.
	f = tuiFixture()
	m = newModel(tuiFailingRestartProvider{f})
	m, _ = press(t, m, "t")
	m, cmd = press(t, m, "y")
	am := hasAction(cmd)
	if am == nil || am.err == nil || am.result != "" {
		t.Fatalf("failed restart's result: %#v", am)
	}
	next, _ = m.Update(*am)
	m = next.(tuiModel)
	if !strings.Contains(m.flash, "no disk") || m.dialog == nil || !m.dialog.alert {
		t.Errorf("failed restart not shown as an error: flash=%q", m.flash)
	}
}

// The tests' tuis keep their active repo (and project, and the projects
// found) in a directory of their own, not in ~/.onctl/tui-repo: a developer's saved repo would otherwise
// filter :backlog in every test, and enter on :repos would overwrite it.
func init() {
	dir, err := os.MkdirTemp("", "onctl-tui-repo-")
	if err != nil {
		panic(err)
	}
	tuiRepoPath = func() (string, error) { return filepath.Join(dir, "tui-repo"), nil }
	tuiProjectPath = func() (string, error) { return filepath.Join(dir, "tui-project"), nil }
	projectCachePath = func() (string, error) { return filepath.Join(dir, "projects.json"), nil }
	projectsDir = func() (string, error) { return filepath.Join(dir, "projects"), nil }
}

// withTUIRepo gives the test an active repo file of its own, saved as
// repo ("" for none), so what one test selects doesn't leak into others.
func withTUIRepo(t *testing.T, repo string) {
	t.Helper()
	orig := tuiRepoPath
	path := filepath.Join(t.TempDir(), "tui-repo")
	tuiRepoPath = func() (string, error) { return path, nil }
	t.Cleanup(func() { tuiRepoPath = orig })
	if repo != "" {
		if err := saveTUIRepo(repo); err != nil {
			t.Fatal(err)
		}
	}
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
	tuiFlashFor = time.Millisecond
	withCloudProvider(t, "")
	withInitNeeded(t, false)
	withHostOS(t, "darwin")
	t.Setenv("HOME", t.TempDir())
	m := newTUI(nil)
	m.picking = true
	m.pages = []page{{kind: pageTable, view: providersView, sortCol: -1}}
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
