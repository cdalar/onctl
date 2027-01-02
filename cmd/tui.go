package cmd

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/cdalar/onctl/pkg/box"
	boxrun "github.com/cdalar/onctl/pkg/run"

	"github.com/cdalar/onctl/internal/tools"
	"github.com/cdalar/onctl/pkg/board"
	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/cdalar/onctl/pkg/harness"
	bspinner "github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// onctl's tui (bare `onctl`): your VMs the way k9s shows a cluster (Bubble Tea), after
// boxctl's tui. A header with an info block, the current view's hotkeys
// and a logo; a bordered table per resource view (tuiviews.go), switched
// with a `:` command and filtered with `/`; describe/json pages you drill
// into with esc to come back; breadcrumbs and flash messages at the
// bottom. It is a front end to the provider calls the subcommands make
// -- List/ListPaused, Pause, Resume, Destroy, ListImages, ListSizes --
// and runs `onctl ssh`, `onctl create` and `onctl agent` as child
// processes for a terminal, a new VM and Claude Code on a VM (or, from
// the Board, on a box with a repository cloned -- tuiboard.go), so
// nothing here changes how those commands behave. `:provider` switches clouds
// like k9s's `:ctx`: the tui restarts on the other provider.

// runTUI is the tui, until it quits, started again on the provider
// `:provider` switched to.
func runTUI() error {
	if !term.IsTerminal(int(os.Stdout.Fd())) || !term.IsTerminal(int(os.Stdin.Fd())) {
		return fmt.Errorf("onctl's tui needs a terminal; use `onctl ls` on a pipe")
	}
	var flash string
	var flashErr bool
	// Where it opens: the Board; after a provider switch, on that
	// provider's VMs (or, when the switch was the first pick, the Board).
	start := startBoard
	for {
		m := newTUI(provider)
		switch {
		case provider == nil:
			// No provider asked for (no -p or ONCTL_CLOUD): the tui opens
			// on the providers list, and enter on one restarts it there.
			m.picking = true
			m.pages = []page{{kind: pageTable, view: providersView}}
		case start == startBoard:
			m.goBoard()
		}
		m.startFlash, m.startFlashErr = flash, flashErr
		startIdleWatch()
		restore := quietLogs()
		tuiOnScreen.Store(true)
		final, err := tea.NewProgram(m, tea.WithAltScreen()).Run()
		tuiOnScreen.Store(false)
		restore()
		if err != nil {
			return err
		}
		name := final.(tuiModel).switchTo
		if name == "" {
			return nil
		}
		if !final.(tuiModel).picking {
			start = startVMs
		}
		// `:provider name` quit the tui to switch: it starts again
		// on the other provider, or on this one with the reason it
		// couldn't.
		flash, flashErr = "switched to "+name, false
		if err := switchProvider(name); err != nil {
			flash, flashErr = err.Error(), true
		} else {
			saveTUIProvider(name)
		}
	}
}

// switchProvider makes name the provider the tui and its children use,
// as `onctl -p name tui` would have: ONCTL_CLOUD, the config and the
// client are redone. A config that can't be loaded leaves the current
// provider in place. It runs between two runs of the tui, with the
// screen and the logs back to normal, because a provider's client
// exits the process when its credentials are missing (boxes without
// onctl login) -- as `onctl -p name tui`
// does, with the same message.
func switchProvider(name string) error {
	if !tools.Contains(cloudProviderList, name) {
		return fmt.Errorf("unsupported provider %q; use one of: %s", name, strings.Join(cloudProviderList, ", "))
	}
	prev := cloudProvider
	prevEnv, hadEnv := os.LookupEnv("ONCTL_CLOUD")
	if err := os.Setenv("ONCTL_CLOUD", name); err != nil {
		return err
	}
	if err := initState(); err != nil {
		cloudProvider = prev
		if hadEnv {
			_ = os.Setenv("ONCTL_CLOUD", prevEnv)
		} else {
			_ = os.Unsetenv("ONCTL_CLOUD")
		}
		return fmt.Errorf("switching to %s: %w", name, err)
	}
	initProvider(name)
	return nil
}

// tuiStartAt is the page the tui opens on.
type tuiStartAt int

const (
	startBoard tuiStartAt = iota // the Board
	startVMs                     // the VMs table, after a provider switch
)

// userOnctlCloud is ONCTL_CLOUD as the shell set it, before -p or a
// switch in the tui overwrites it. Commands take it over the provider
// saved here; the tui takes the saved one over it (tuiProvider).
var userOnctlCloud = os.Getenv("ONCTL_CLOUD")

// userProviderFlag is -p as given to the tui, before the saved pick or a
// switch fills providerFlag in (providerSource).
var userProviderFlag string

// tuiProviderPath, ~/.onctl/tui-provider, holds the provider last
// picked in the tui, which every later onctl command uses when neither
// -p nor ONCTL_CLOUD says one (useSavedProvider).
func tuiProviderPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".onctl", "tui-provider"), nil
}

// loadTUIProvider is the provider last picked in the tui; "" when none
// was, or the file names one onctl no longer has or this host can't run
// (fc saved before the pick refused it on a Mac).
func loadTUIProvider() string {
	path, err := tuiProviderPath()
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	name := strings.TrimSpace(string(b))
	if !tools.Contains(cloudProviderList, name) || box.LocalVMMCheck(name, hostOS) != nil {
		return ""
	}
	return name
}

// saveTUIProvider remembers name for the next onctl command. Failing to is only
// logged: the provider is picked again next time.
func saveTUIProvider(name string) {
	path, err := tuiProviderPath()
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o755)
	}
	if err == nil {
		err = os.WriteFile(path, []byte(name+"\n"), 0o644)
	}
	if err != nil {
		log.Println("[DEBUG] saving the tui's provider:", err)
	}
}

func init() {
	rootCmd.RunE = runBareRoot
}

// runBareRoot is `onctl` with no subcommand: the tui (the provider is
// asked, or taken from -p/ONCTL_CLOUD). Off a terminal -- a pipe, a
// script -- it prints the help, which `onctl --help` always does.
func runBareRoot(cmd *cobra.Command, args []string) error {
	if !term.IsTerminal(int(os.Stdout.Fd())) || !term.IsTerminal(int(os.Stdin.Fd())) {
		return cmd.Help()
	}
	if err := tuiProvider(); err != nil {
		return err
	}
	return runTUI()
}

// tuiProvider sets the provider up as rootCmd's PersistentPreRunE does
// for a subcommand, which it skips for the bare root. -p wins, then the
// provider picked in the tui before, then ONCTL_CLOUD: a pick made here
// sticks even with ONCTL_CLOUD exported for the other commands. With none
// of them, it sets none: the tui asks for one on its providers list
// (picking).
func tuiProvider() error {
	userProviderFlag = providerFlag
	providerFlag = tuiProviderOverEnv()
	if providerFlag == "" && os.Getenv("ONCTL_CLOUD") == "" {
		return nil
	}
	if err := applyProviderFlag(); err != nil {
		return err
	}
	if err := initState(); err != nil {
		return err
	}
	initProvider(cloudProvider)
	return nil
}

// tuiProviderOverEnv is the provider the tui takes over ONCTL_CLOUD: -p,
// else the one last picked in the tui; "" leaves it to ONCTL_CLOUD.
func tuiProviderOverEnv() string {
	if providerFlag != "" {
		return providerFlag
	}
	return loadTUIProvider()
}

// quietLogs keeps the provider code's log lines (main.go sends them to
// stderr) off the alternate screen while the tui runs: dropped, or, with
// ONCTL_LOG set, written to a file whose name is printed on exit. The
// returned func puts the previous writer back.
func quietLogs() func() {
	prev := log.Writer()
	if os.Getenv("ONCTL_LOG") == "" {
		log.SetOutput(io.Discard)
		return func() { log.SetOutput(prev) }
	}
	f, err := os.CreateTemp("", "onctl-tui-*.log")
	if err != nil {
		log.SetOutput(io.Discard)
		return func() { log.SetOutput(prev) }
	}
	log.SetOutput(f)
	return func() {
		log.SetOutput(prev)
		_ = f.Close()
		fmt.Fprintln(os.Stderr, "onctl's tui log:", f.Name())
	}
}

// tuiRefreshEvery paces the list's own refreshes while nothing else is
// going on; an action's completion refreshes at once.
const tuiRefreshEvery = 15 * time.Second

// Messages from the commands the model runs.
type (
	tuiListMsg struct {
		resource  string // vms, repos, projects, runs, board, capacity
		vms       []cloud.Vm
		agentVMs  map[string]bool // of vms, those onctl agent ran on
		images    []cloud.CloudImage
		sizes     []cloud.CloudSize
		harnesses []harness.Entry
		repos     []ghRepo
		projects  *projectCache
		runs      []boxrun.Run
		tasks     []*board.Task
		capacity  []capacitySection
		saved     map[string]string // of tasks' boxes, the conversation kept for each
		err       error
	}
	tuiActionMsg struct {
		name, verb string
		err        error
		result     string      // what to flash on success, "" for the default
		relist     string      // a resource to list again after it, success or not
		added      *board.Task // add: the task added, on the Board at once (showAdded)
	}
	tuiChildDoneMsg struct { // `onctl ssh`/`onctl create`/`onctl agent` exited
		verb   string // ssh, create, claude
		name   string
		err    error
		stderr string
	}
	tuiAttachMsg struct { // the ssh that attaches to a box's agent is ready, or the box didn't answer (attachRun)
		box  string
		cmd  *exec.Cmd
		done func()
		err  error
	}
	tuiClaudeDoneMsg struct { // `onctl agent --repo` for a task of the Board ended
		repo   string
		box    string // the box it ran on; "" for the repo's own
		item   int    // the Board's task the session was started for; 0 for none
		err    error
		stderr string
		said   string // what to say when it went well, instead of that it ended (the page's local LLM session)
	}
	tuiFlashMsg struct { // something to flash (the start flash)
		text  string
		isErr bool
	}
	tuiTickMsg time.Time
)

// pageKind is what a page of the navigation stack shows.
type pageKind int

const (
	pageTable pageKind = iota
	pageText
)

// page is one level of the navigation stack: a table view with its own
// cursor, or a text page (describe, json, help).
type page struct {
	kind     pageKind
	view     *tableView // pageTable
	cursor   int
	selected string // the row key under the cursor, to find it again after a refresh
	offset   int    // the first row shown (the Board's cards: of card rows); it moves only when the cursor leaves the window

	title  string   // pageText: the crumb
	vm     string   // pageText: the VM it describes, "" when not about one
	task   int      // pageText: the Board task it describes (a shows its proxy audit), 0 when not about one
	lines  []string // pageText
	scroll int
	// tail: the page opens at its end and stays there as lines are added
	// to it (a task's log).
	tail bool
	// refresh regenerates lines from the model's data after a refresh
	// (describe/json pages); nil for fixed text.
	refresh func(m *tuiModel) []string
}

// tuiDialog is a modal: a y/N question (yes), a choice between a few
// keys (choices), or an error to acknowledge (alert). Any other key
// closes it.
type tuiDialog struct {
	title   string
	body    []string
	yes     func(m tuiModel) (tea.Model, tea.Cmd)
	choices []tuiChoice
	alert   bool
	// sel is the highlighted button, which arrows move and enter presses:
	// yes, no for a question; each choice, then cancel, for a choice. It
	// starts on the last -- no, cancel -- so enter alone still declines.
	sel int
}

// tuiChoice is one key of a choice dialog and what it does.
type tuiChoice struct {
	key, label string
	do         func(m tuiModel) (tea.Model, tea.Cmd)
}

type tuiModel struct {
	c *box.Client

	vms      []cloud.Vm      // every VM, running then paused, as sortVMs orders them
	agentVMs map[string]bool // those onctl agent ran on (agentVMs), as of the last listing
	images   []cloud.CloudImage
	sizes    []cloud.CloudSize
	repos    []ghRepo         // GitHub's, newest push first (tuirepos.go)
	reposAt  time.Time        // when repos came from GitHub, or the cache did
	loaded   map[string]bool  // resources listed at least once
	loading  map[string]bool  // listings in flight
	listErr  map[string]error // why a resource's last listing failed
	// listAgain are the listings an action asked for while one was in
	// flight, which may have read the list from before the action.
	listAgain map[string]bool
	// listErrShown is the error text of each resource's failing listing the
	// popup has been opened for, so a refresh that fails the same way
	// doesn't open it again every 15 seconds.
	listErrShown map[string]string

	// imageFor is the Board task the image pick is open for: its new box
	// is made from the image picked. 0 is Settings' Default image.
	imageFor int
	// harnessFor is the Board task the harness pick is open for
	// (tuiharness.go). 0 is Settings' Harness.
	harnessFor int
	harnesses  []harness.Entry // the harness pick's rows

	runs        []boxrun.Run      // the Board's sessions (tuiruns.go)
	runStatuses map[string]string // each box's status at the last poll; nil before the first
	tasking     bool              // typing in the task prompt: a new run's task, or taskFor's
	task        textinput.Model
	taskRepo    string
	taskFor     taskKind // what the task prompt is for
	taskAsk     string   // the task prompt's question, shown in its dialog

	azureRepos []string // the Azure DevOps collections' repositories, by URL
	forge      string   // forgeGitHub or forgeAzure: whose repositories Repos and the Board show
	projectsAt time.Time

	capacity []capacitySection // :capacity's (capacity.go)

	tasks []*board.Task // the Board's: board.json's (tuiboard.go)
	// saved is, for a task's box, the conversation kept on this machine
	// for it (conversation.go): a task whose box is gone carries on with it.
	saved map[string]string

	pages      []page // the navigation stack; the last is shown
	filter     textinput.Model
	filtering  bool // typing in the filter prompt
	command    textinput.Model
	commanding bool // typing in the : prompt
	// completions are what tab completed the : prompt's word to, the one
	// filled in at completeAt: tab again goes on to the next.
	completions []string
	completeAt  int
	dialog      *tuiDialog
	create      *tuiCreateForm
	restartForm *tuiRestartForm   // the Board's restart form (tuiboardrestart.go)
	pending     map[string]string // VM -> verb in flight
	attaching   string            // the box whose agent is being gone to, "" for none (attachRun)
	progress    map[string]string // of pending[...], the last line of what a start has got to (taskPending)
	marked      map[string]bool   // the VMs space selected, which ctrl-d destroys together
	markedTasks map[int]bool      // the Board's tasks space selected (ctrl-a: all listed), which ctrl-d deletes together
	autoTried   map[int]bool      // the tasks started this run, which don't start by themselves again (tuiautostart.go)
	autoHalted  bool              // a start failed: none starts by itself until R
	boardOnly   string            // the Board lists only these tasks (0-4, boardFilters); "" for all
	vmOnly      string            // :vms lists only the VMs in this state (0-3, vmFilters); "" for all
	boardCards  bool              // the Board shows a card per task, not a row (v, tuiboardcards.go)
	prChecked   map[int]time.Time // of tasks, when GitHub was last asked for its pull request (tuiboardpr.go)
	prRechecked map[int]time.Time // and, of those with no box, for the one they have
	doneDeleted map[string]bool   // the boxes of done tasks deleted this run, or tried (tuiboarddone.go)
	spin        bspinner.Model
	spinning    bool

	flash    string
	flashErr bool
	// startFlash is flashed when the tui starts: how a provider switch
	// went, since it runs between two runs of the tui.
	startFlash    string
	startFlashErr bool
	// hostProblems is what this host lacks to make a box on the
	// provider, said on the Board (tuiboard.go).
	hostProblems []string
	// switchTo is the provider `:provider` asked for; set, the tui
	// quits and tuiCmd starts it again on that provider.
	switchTo string
	// picking is the tui opened without a provider: only the providers
	// list (and :q, :help) work until one is picked.
	picking bool
	// initThen is the provider to switch to once the `onctl init` the tui
	// ran has finished.
	initThen string
	// newRelease is a release newer than this build, as the start's check
	// found (tuiupdate.go); "" when none is known. updatedTo is the release
	// :update installed over this binary, which runs the old one until it
	// is started again.
	newRelease string
	updatedTo  string

	width, height int
	refreshedAt   time.Time
}

func newTUI(p cloud.CloudProviderInterface) tuiModel {
	f := textinput.New()
	f.Prompt = ""
	f.Placeholder = "filter"
	f.CharLimit = 80
	cmd := textinput.New()
	cmd.Prompt = ""
	cmd.Placeholder = "repos, board, vms, capacity, settings, provider, help, q"
	cmd.CharLimit = 80
	task := textinput.New()
	task.Prompt = ""
	task.CharLimit = 2000
	sp := bspinner.New(bspinner.WithSpinner(bspinner.Spinner{Frames: tuiSpinnerFrames, FPS: 80 * time.Millisecond}))
	sp.Style = k9s.logo
	m := tuiModel{
		c:            newBoxClient(p),
		loaded:       map[string]bool{},
		loading:      map[string]bool{},
		listAgain:    map[string]bool{},
		listErr:      map[string]error{},
		listErrShown: map[string]string{},
		pages:        []page{{kind: pageTable, view: boardView}, {kind: pageTable, view: vmsView}},
		filter:       f,
		command:      cmd,
		task:         task,
		pending:      map[string]string{},
		doneDeleted:  map[string]bool{},
		marked:       map[string]bool{},
		markedTasks:  map[int]bool{},
		autoTried:    map[int]bool{},
		spin:         sp,
	}
	m.hostProblems = hostProblems()
	m.forge, _ = loadForge()
	// The Azure DevOps repositories found last, for the repo pick before they
	// are looked for again.
	if c := readProjectCache(); c != nil {
		m.gotProjects(c)
	}
	return m
}

var tuiSpinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

func (m tuiModel) Init() tea.Cmd {
	var cmds []tea.Cmd
	if !m.picking {
		// The Board is under every page, a view's esc away: listed from
		// the start, wherever the tui opens.
		cmds = append(cmds, m.list("vms"), m.list("board"), m.tick(), m.spin.Tick)
	}
	if m.startFlash != "" {
		flash := tuiFlashMsg{text: m.startFlash, isErr: m.startFlashErr}
		cmds = append(cmds, func() tea.Msg { return flash })
	}
	cmds = append(cmds, m.checkUpdate())
	return tea.Batch(cmds...)
}

// top is the page shown.
func (m *tuiModel) top() *page { return &m.pages[len(m.pages)-1] }

// push shows p on top of the current page.
func (m *tuiModel) push(p page) {
	m.clearFlash()
	m.pages = append(m.pages, p)
}

// pop goes back one page; the root stays.
func (m *tuiModel) pop() {
	m.clearFlash()
	if len(m.pages) > 1 {
		m.pages = m.pages[:len(m.pages)-1]
	}
}

// listAfterAction lists resource again now that an action changed it: at
// once, or, with a listing already in flight, once that one is back.
func (m *tuiModel) listAfterAction(resource string) tea.Cmd {
	if m.loading[resource] {
		if m.listAgain == nil {
			m.listAgain = map[string]bool{}
		}
		m.listAgain[resource] = true
		return nil
	}
	return m.list(resource)
}

// list fetches one resource; "" (a view made of what's known) is
// nothing to fetch.
func (m *tuiModel) list(resource string) tea.Cmd {
	if resource == "repos" {
		if cmd := m.listRepos(false); cmd != nil {
			return cmd // the Azure DevOps listing follows
		}
		return m.listProjects(false)
	}
	if resource == "projects" {
		return m.listProjects(false)
	}
	if resource == "board" {
		return m.listBoard()
	}
	if resource == "tasks" {
		return m.listTasks()
	}
	if resource == "" || m.loading[resource] {
		return nil
	}
	m.loading[resource] = true
	c := m.c
	return func() tea.Msg {
		msg := tuiListMsg{resource: resource}
		switch resource {
		case "vms":
			running, paused, err := c.List()
			msg.vms = append(append([]cloud.Vm{}, running.List...), paused.List...)
			msg.agentVMs = agentVMs(msg.vms)
			msg.err = err
		case "images":
			msg.images, msg.err = tuiListImages(c)
		case "sizes":
			msg.sizes, msg.err = tuiListSizes(c)
		case "harnesses":
			msg.harnesses, msg.err = tuiListHarnesses()
		case "runs":
			msg.runs, msg.err = pollRuns()
		case "capacity":
			msg.capacity = capacityReport(c) // says its own failures
		}
		return msg
	}
}

// tuiListImages is `onctl images`: the provider's images, when it lists
// them.
func tuiListImages(c *box.Client) ([]cloud.CloudImage, error) {
	images, err := c.Images()
	if errors.Is(err, box.ErrUnsupported) {
		return nil, fmt.Errorf("the %s provider does not list images", cloudProvider)
	}
	return images, err
}

// tuiListSizes is `onctl sizes`: the provider's sizes, when it lists them.
func tuiListSizes(c *box.Client) ([]cloud.CloudSize, error) {
	sizes, err := c.Sizes()
	if errors.Is(err, box.ErrUnsupported) {
		first, _, _ := strings.Cut(sizesUnsupported(cloudProvider), "\n")
		return nil, errors.New(first)
	}
	return sizes, err
}

// refresh lists the VMs (the header and most pages need them). The
// catalogs (images, sizes) are listed when their view opens and on R,
// not on every tick: they hardly change, and some providers list them
// through several API calls.
func (m *tuiModel) refresh() tea.Cmd {
	if m.picking {
		return nil
	}
	m.hostProblems = hostProblems() // a few stats: the notice goes once they're fixed
	var boardCmd tea.Cmd
	if t := m.top(); t.kind == pageTable && (t.view == boardView || t.view == vmsView) {
		boardCmd = m.listTasks() // a file: cheap to read on every tick; :vms shows each VM's task
	} else if t.kind == pageTable && t.view == capacityView {
		boardCmd = m.list("capacity") // load, memory and boxes move
	}
	if m.loaded["runs"] {
		// Once the Board has been opened its sessions are polled in
		// every view, so an agent waiting for you is noticed wherever
		// you are.
		return tea.Batch(m.list("vms"), m.list("runs"), boardCmd, m.spinIfBusy())
	}
	return tea.Batch(m.list("vms"), boardCmd, m.spinIfBusy())
}

// refreshAll is R: the VMs and the top page's catalog too.
func (m *tuiModel) refreshAll() tea.Cmd {
	if m.picking {
		return nil
	}
	m.hostProblems = hostProblems() // as refresh does: R is how you say they're fixed
	m.autoHalted = false
	cmds := []tea.Cmd{m.list("vms")}
	if t := m.top(); t.kind == pageTable && t.view.resource != "vms" {
		cmds = append(cmds, m.list(t.view.resource))
	}
	cmds = append(cmds, m.spinIfBusy())
	return tea.Batch(cmds...)
}

// tick is the next refresh: in tuiRefreshEvery, or as soon as a box says
// something new on its status stream (statusChanged), so the Board shows
// it without waiting.
func (m tuiModel) tick() tea.Cmd {
	return func() tea.Msg {
		select {
		case t := <-time.After(tuiRefreshEvery):
			return tuiTickMsg(t)
		case <-statusChanged:
			return tuiTickMsg(time.Now())
		}
	}
}

// busy reports whether something is in flight, i.e. the spinner should
// turn.
func (m tuiModel) busy() bool {
	return len(m.loading) > 0 || len(m.pending) > 0
}

// spinIfBusy starts the spinner when work begins and it isn't turning.
func (m *tuiModel) spinIfBusy() tea.Cmd {
	if m.busy() && !m.spinning {
		m.spinning = true
		return m.spin.Tick
	}
	return nil
}

// say flashes a message on the crumbs line for a while.
func (m *tuiModel) say(format string, a ...any) tea.Cmd {
	return m.setFlash(fmt.Sprintf(format, a...), false)
}

// fail flashes an error.
// fail shows an error in a popup until it's acknowledged -- the crumbs
// line cuts a long one off, and a flash goes before it can be read --
// and flashes it too.
func (m *tuiModel) fail(format string, a ...any) tea.Cmd {
	s := fmt.Sprintf(format, a...)
	m.dialog = &tuiDialog{title: "Error", body: wrapLines(s, m.alertWidth()), alert: true}
	return m.setFlash(s, true)
}

// alertWidth is how wide an error popup's text is: at most 76 columns,
// less on a narrow screen.
func (m *tuiModel) alertWidth() int {
	if m.width == 0 {
		return 76
	}
	return max(min(m.width-12, 76), 20)
}

// wrapLines breaks s into lines of at most width columns, at spaces.
func wrapLines(s string, width int) []string {
	lines := strings.Split(lipgloss.NewStyle().Width(width).Render(s), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	return lines
}

// setFlash shows s at the right of the crumbs line. It stays until the
// next message or until another screen is opened (clearFlash).
func (m *tuiModel) setFlash(s string, isErr bool) tea.Cmd {
	m.flash, m.flashErr = s, isErr
	return nil
}

// clearFlash drops the flash: the screen it was said on is gone.
func (m *tuiModel) clearFlash() { m.flash, m.flashErr = "", false }

func (m tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil

	case tuiTickMsg:
		return m, tea.Batch(m.refresh(), m.tick())

	case bspinner.TickMsg:
		if !m.busy() {
			m.spinning = false
			return m, nil
		}
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd

	case tuiFlashMsg:
		if msg.isErr {
			// Why a provider switch failed: as any error, in a popup.
			return m, m.fail("%s", msg.text)
		}
		return m, m.setFlash(msg.text, false)

	case tuiListMsg:
		delete(m.loading, msg.resource)
		if m.listAgain[msg.resource] {
			delete(m.listAgain, msg.resource)
			return m, m.list(msg.resource)
		}
		// Listed, even when it failed: the table then says why it is
		// empty (the flash goes away) instead of "Loading…" for ever.
		m.loaded[msg.resource] = true
		delete(m.listErr, msg.resource)
		var cmd tea.Cmd
		if msg.err == nil {
			delete(m.listErrShown, msg.resource)
		} else {
			// A popup the first time it fails, like any error. A listing
			// fails again on every refresh, so the same failure after that
			// is only flashed (the table says why it's empty), and one
			// that comes while a question or a form is open waits for the
			// next refresh rather than replacing it.
			text := fmt.Sprintf("listing %s: %v", msg.resource, msg.err)
			// With Azure DevOps collections, no GitHub is how some hosts are,
			// and the projects' listing has those: flashed, not a popup.
			azure := msg.resource == "repos" && len(azureCollections()) > 0
			if azure {
				cmd = tea.Batch(m.setFlash(text, true), m.listProjects(true))
			} else if m.dialog == nil && m.create == nil && m.restartForm == nil && m.listErrShown[msg.resource] != text {
				m.listErrShown[msg.resource] = text
				cmd = m.fail("%s", text)
			} else {
				cmd = m.setFlash(text, true)
			}
			m.listErr[msg.resource] = msg.err
			// One of List/ListPaused failing still leaves the other's
			// VMs worth showing, and fc's catalog failing (no internet) the
			// images built here, and the harness repository failing (no
			// internet) your own harnesses; the rest are all or nothing.
			if len(msg.vms) == 0 && len(msg.images) == 0 && len(msg.harnesses) == 0 {
				return m, cmd
			}
		}
		switch msg.resource {
		case "capacity":
			m.capacity = msg.capacity
		case "vms":
			m.vms, m.agentVMs = msg.vms, msg.agentVMs
			sortVMs(m.vms)
			m.refreshedAt = time.Now()
			if msg.err == nil {
				// A VM that's gone is not selected any more: a later one of
				// the same name mustn't be. (A failed listing may only
				// lack some.)
				for name := range m.marked {
					if m.vm(name) == nil {
						delete(m.marked, name)
					}
				}
			}
		case "images":
			m.images = msg.images
		case "sizes":
			m.sizes = msg.sizes
		case "harnesses":
			m.harnesses = msg.harnesses
		case "repos":
			m.repos = msg.repos
			m.reposAt = time.Now()
			cmd = tea.Batch(cmd, m.listProjects(true)) // from the new listing
		case "projects":
			m.gotProjects(msg.projects)
		case "runs":
			m.gotRuns(msg.runs)
			cmd = tea.Batch(cmd, m.recordReported(), m.recordTaskDone(), m.followPRs(), m.deleteDoneBoxes())
		case "board":
			m.tasks, m.saved = msg.tasks, msg.saved
			m.pruneMarkedTasks()
			cmd = tea.Batch(cmd, m.recordReported(), m.recordTaskDone(), m.followPRs(), m.deleteDoneBoxes())
		}
		if msg.resource == "vms" || msg.resource == "board" {
			cmd = tea.Batch(cmd, m.autoStart())
		}
		m.refreshPages()
		return m, cmd

	case tuiAutoStartMsg:
		return m.gotAutoStart(msg.task)

	case tuiCopiedMsg:
		m.refreshPages() // the log has what the box said since
		return m, nil

	case tuiRestartMsg:
		delete(m.pending, fmt.Sprintf("#%d", msg.id))
		if msg.err != nil { // the task stays on its box, to try again
			return m, tea.Batch(m.fail("restarting #%d: deleting %s: %v", msg.id, msg.box, msg.err), m.refresh())
		}
		next, cmd := m.restartTask(msg.id, msg.pick)
		m = next.(tuiModel)
		return m, tea.Batch(cmd, m.listAfterAction("vms"))

	case tuiActionMsg:
		delete(m.pending, msg.name)
		if msg.added != nil && msg.err == nil {
			m.showAdded(msg.added)
		}
		var relist tea.Cmd
		if msg.relist != "" {
			relist = m.listAfterAction(msg.relist)
		}
		if msg.err != nil {
			m.autoHalted = m.autoHalted || msg.verb == "start"
			return m, tea.Batch(m.fail("%s %s: %v", presentTense(msg.verb), msg.name, msg.err), m.refresh(), relist)
		}
		if msg.verb == "destroy" {
			delete(m.marked, msg.name) // one that failed stays selected, to try again
		}
		result := msg.result
		if result == "" {
			result = fmt.Sprintf("%s %s", pastTense(msg.verb), msg.name)
		}
		return m, tea.Batch(m.say("%s", result), m.refresh(), relist)

	case tuiChildDoneMsg:
		if msg.verb == "init" {
			name := m.initThen
			m.initThen = ""
			if msg.err != nil {
				reason := strings.TrimPrefix(lastLine(msg.stderr), "Error: ")
				if reason == "" {
					reason = msg.err.Error()
				}
				return m, m.fail("onctl init: %s", reason)
			}
			m.switchTo = name
			return m, tea.Quit
		}
		what := msg.name
		if what == "" {
			what = "a VM"
		}
		verb := msg.verb
		if verb == "claude" {
			verb = "claude on"
		}
		if msg.err != nil {
			// The command's own last word (the alternate screen hides
			// what it printed), not exec's "exit status 1".
			reason := lastLine(msg.stderr)
			reason = strings.TrimPrefix(reason, "Error: ")
			if reason == "" && (msg.verb == "ssh" || msg.verb == "claude") {
				// `onctl ssh` exits with the remote shell's status, and
				// `onctl agent` with the attach's; a non-zero one with
				// nothing said is the remote's, not a connection that
				// failed.
				return m, m.refresh()
			}
			if reason == "" {
				reason = msg.err.Error()
			}
			return m, tea.Batch(m.fail("%s %s: %s", verb, what, reason), m.refresh())
		}
		if msg.verb == "create" {
			// To :vms, wherever it was asked from, on the new VM.
			list := m.openView(vmsView)
			m.vmOnly = "" // a filter on another state would hide it
			m.top().selected = msg.name
			return m, tea.Batch(m.say("created %s", what), list, m.refresh())
		}
		return m, m.refresh()

	case tuiChildLineMsg:
		// A start's progress, as far as it has got: on the crumbs line,
		// and kept for the task's own row and card.
		if m.progress == nil {
			m.progress = map[string]string{}
		}
		m.progress[msg.name] = msg.line
		return m, tea.Batch(m.say("%s: %s", msg.name, msg.line), msg.next)

	case tuiClaudeDoneMsg:
		if msg.item != 0 {
			// A task's start: back to todo when its box never got made.
			why := ""
			if msg.err != nil {
				why = claudeFailure(msg.stderr, msg.err)
			}
			return m, tea.Batch(m.refresh(), taskStartDone(msg.item, msg.box, why))
		}
		if msg.err != nil {
			why := claudeFailure(msg.stderr, msg.err)
			return m, tea.Batch(m.fail("claude on %s: %s", msg.repo, why), m.refresh())
		}
		if msg.said != "" {
			return m, tea.Batch(m.say("%s", msg.said), m.refresh())
		}
		if msg.box != "" {
			return m, tea.Batch(m.say("claude on %s ended (%s is kept)", msg.repo, msg.box), m.refresh())
		}
		return m, tea.Batch(m.say("claude on %s ended", msg.repo), m.refresh())

	case tuiAttachMsg:
		return m.gotAttach(msg)

	case tuiUpdateCheckMsg:
		return m.gotUpdateCheck(msg)

	case tuiUpdatedMsg:
		return m.updated(msg)

	case tuiHarnessCheckMsg:
		return m.askMoveTask(msg)

	case tuiHarnessMovedMsg:
		return m.movedTask(msg)

	case tuiCatalogMsg:
		if m.create != nil {
			m.create.setCatalog(msg)
		}
		if m.restartForm != nil {
			m.restartForm.setCatalog(msg)
		}
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)
	}

	// Anything else (cursor blinks and the like) belongs to whichever
	// input has focus.
	return m, m.updateInputs(msg)
}

// lastLine is the last non-empty line of s, trimmed.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return ""
}

// updateInputs passes msg to the focused text input, if any.
func (m *tuiModel) updateInputs(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	switch {
	case m.filtering:
		m.filter, cmd = m.filter.Update(msg)
	case m.commanding:
		m.command, cmd = m.command.Update(msg)
	case m.tasking:
		m.task, cmd = m.task.Update(msg)
	case m.create != nil:
		cmd = m.create.update(msg)
	case m.restartForm != nil:
		cmd = m.restartForm.update(msg)
	}
	return cmd
}

// rows is the top table's rows as shown: the view's, filtered. The cursor is clamped and put back on the selected row here,
// since that is the one place the rows are known.
func (m *tuiModel) rows() []tableRow {
	t := m.top()
	if t.kind != pageTable {
		return nil
	}
	rows := t.view.rows(m)
	if !t.view.ownFilter {
		rows = filterRows(rows, m.filter.Value())
	}
	t.cursor = 0
	for i, r := range rows {
		if r.key == t.selected {
			t.cursor = i
			break
		}
	}
	if len(rows) > 0 {
		t.cursor = rowAt(rows, t.cursor, 1)
		t.selected = rows[t.cursor].key
	}
	return rows
}

// rowAt is the first row from i on, in direction dir (1 down, -1 up),
// that isn't a heading; the nearest one the other way when there's none
// that way, and i when every row is a heading.
func rowAt(rows []tableRow, i, dir int) int {
	for _, d := range []int{dir, -dir} {
		for j := i; j >= 0 && j < len(rows); j += d {
			if !rows[j].heading {
				return j
			}
		}
	}
	return i
}

// currentRow is the row under the cursor, nil with none (or only headings).
func (m *tuiModel) currentRow() *tableRow {
	rows := m.rows()
	t := m.top()
	if t.cursor < 0 || t.cursor >= len(rows) || rows[t.cursor].heading {
		return nil
	}
	return &rows[t.cursor]
}

// currentVM is the VM the top page is about: the row's in the vms view,
// or a text page's VM.
func (m *tuiModel) currentVM() *cloud.Vm {
	t := m.top()
	var name string
	switch {
	case t.kind == pageText:
		name = t.vm
	case t.view == vmsView:
		if r := m.currentRow(); r != nil {
			name = r.key
		}
	case t.view == boardView:
		if r := m.currentRow(); r != nil {
			if t := m.boardTask(r.key); t != nil {
				name = t.Box
			}
		}
	}
	return m.vm(name)
}

// markedVMs are the VMs space selected, in sortVMs' order, whether or
// not the filter shows them.
func (m *tuiModel) markedVMs() []*cloud.Vm {
	var out []*cloud.Vm
	for i := range m.vms {
		if m.marked[m.vms[i].Name] {
			out = append(out, &m.vms[i])
		}
	}
	return out
}

// vm finds name among the VMs, nil when it isn't there.
func (m *tuiModel) vm(name string) *cloud.Vm {
	for i := range m.vms {
		if m.vms[i].Name == name {
			return &m.vms[i]
		}
	}
	return nil
}

// move shifts the cursor by n rows, within the list.
func (m *tuiModel) move(n int) {
	rows := m.rows()
	t := m.top()
	if len(rows) == 0 {
		return
	}
	dir := 1
	if n < 0 {
		dir = -1
	}
	t.cursor = rowAt(rows, min(max(t.cursor+n, 0), len(rows)-1), dir)
	t.selected = rows[t.cursor].key
}

// moveTo puts the cursor on the first or the last row.
func (m *tuiModel) moveTo(last bool) {
	rows := m.rows()
	t := m.top()
	if len(rows) == 0 {
		return
	}
	t.cursor = rowAt(rows, 0, 1)
	if last {
		t.cursor = rowAt(rows, len(rows)-1, -1)
	}
	t.selected = rows[t.cursor].key
}

// goBoard makes the Board the only page: where the tui opens.
func (m *tuiModel) goBoard() {
	m.clearFlash()
	m.pages = []page{{kind: pageTable, view: boardView}}
	m.filter.SetValue("")
	clear(m.markedTasks)
}

// openView makes v the only page over the Board (k9s's `:resource`),
// listing what it needs; the Board itself is the only page. Before a
// provider is picked there is no Board to go back to.
func (m *tuiModel) openView(v *tableView) tea.Cmd {
	m.clearFlash()
	m.pages = []page{{kind: pageTable, view: boardView}}
	if m.picking {
		m.pages = nil
	}
	if v != boardView || m.picking {
		m.pages = append(m.pages, page{kind: pageTable, view: v})
	}
	m.filter.SetValue("")
	clear(m.marked)
	clear(m.markedTasks)
	return tea.Batch(m.list(v.resource), m.spinIfBusy())
}

// vmStateRank groups statuses the way `onctl ls` does: 0 live, 1 paused
// (ls's PAUSED section, by the provider's capabilities: box.IsPaused),
// 2 gone for good (fc/ch "dead").
func vmStateRank(status string) int {
	switch {
	case box.IsPaused(cloudProvider, status):
		return 1
	case status == "dead" || status == "failed" || status == "error":
		return 2
	}
	return 0
}

// sortVMs orders vms live, paused, other; newest first within a group;
// name as the tiebreak. It is the vms view's order.
func sortVMs(vms []cloud.Vm) {
	sort.SliceStable(vms, func(i, j int) bool {
		ri, rj := vmStateRank(vms[i].Status), vmStateRank(vms[j].Status)
		if ri != rj {
			return ri < rj
		}
		if !vms[i].CreatedAt.Equal(vms[j].CreatedAt) {
			return vms[i].CreatedAt.After(vms[j].CreatedAt)
		}
		return vms[i].Name < vms[j].Name
	})
}

// presentTense/pastTense word the flash: "pausing my-vm", "paused
// my-vm".
func presentTense(verb string) string {
	switch verb {
	case "pause":
		return "pausing"
	case "resume":
		return "resuming"
	case "destroy":
		return "destroying"
	case "create":
		return "creating"
	case "stop":
		return "stopping"
	case "merge":
		return "merging"
	}
	return verb + "ing"
}

func pastTense(verb string) string {
	switch verb {
	case "pause", "resume", "create":
		return verb + "d"
	case "destroy":
		return "destroyed"
	case "stop":
		return "stopped"
	}
	return verb + "ed"
}

// refreshPages regenerates the text pages that follow something -- a VM
// described, a task's log -- from the model's data after a refresh. A
// page that is tailed stays at its end when lines are added to it.
func (m *tuiModel) refreshPages() {
	h := m.tableHeight()
	for i := range m.pages {
		p := &m.pages[i]
		if p.kind != pageText || p.refresh == nil {
			continue
		}
		lines := p.refresh(m)
		if lines == nil {
			continue
		}
		atEnd := p.scroll >= max(len(p.lines)-h, 0)
		p.lines = lines
		if p.tail && atEnd {
			p.scroll = max(len(lines)-h, 0)
		}
	}
}
