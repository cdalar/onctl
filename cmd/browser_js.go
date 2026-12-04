//go:build js

package cmd

// onctl in a web page (GOOS=js GOARCH=wasm, built by web/wasm/build.sh):
// the tui, drawn by xterm.js. The page calls the functions ServeBrowser
// puts on globalThis.onctl:
//
//	onctl.start({cols, rows, env, write, exit})  runs the tui
//	onctl.input(data)                           what was typed (xterm's onData)
//	onctl.resize(cols, rows)                    the terminal's new size
//	onctl.quit()                                ends the tui, as :q does
//
// write(Uint8Array) is the tui's output for xterm.write, exit(error) is
// called when it quits ("" when it quit cleanly), and env holds the
// variables a provider takes its credentials from (HCLOUD_TOKEN,
// ONCTL_BOXES_TOKEN) and ONCTL_CLOUD, the provider to open on.
//
// A browser can't start processes, open ssh connections or read
// ~/.onctl, and only reaches APIs that answer cross-origin requests, so:
// the providers are demo (an in-memory one, browserdemo_js.go), hetzner
// and boxes; the config is the built-in onctl.yaml; create runs in this
// process, on demo and boxes; ssh on a demo VM boots Linux in the page,
// and on a box is the service's terminal (browserShell); :repos lists
// GitHub's answer, and enter there is a local LLM session on a new box
// (browserrepos_js.go); ssh on a Hetzner server, claude, the backlog and
// creating a Hetzner server say they need onctl installed.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"sync"
	"syscall/js"

	"github.com/cdalar/onctl/internal/files"
	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/cloud"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"github.com/spf13/viper"
)

// browserProviders are the providers that work from a web page.
var browserProviders = []string{"demo", "hetzner", "boxes"}

// browserCredential is, per provider, the variable its token is in and
// what to tell someone who hasn't given one: the page has a field for
// each, and a button that gets the boxes one by a login on boxctl.io.
var browserCredential = map[string]struct{ env, need string }{
	"hetzner": {"HCLOUD_TOKEN", "a Hetzner Cloud API token: add it above the terminal and start again"},
	"boxes":   {"ONCTL_BOXES_TOKEN", "a boxctl.io token: press Connect boxctl.io above the terminal"},
}

// browserTerm is the page's terminal: where output goes, and the input
// and size of the tui running in it.
type browserTerm struct {
	mu         sync.Mutex
	write      js.Value
	cols, rows int
	in         *browserInput
	prog       *tea.Program
}

var bt = &browserTerm{}

// Write sends p to xterm.js as bytes, so a UTF-8 sequence split across
// two writes is still put back together there.
func (t *browserTerm) Write(p []byte) (int, error) {
	a := js.Global().Get("Uint8Array").New(len(p))
	js.CopyBytesToJS(a, p)
	t.write.Invoke(a)
	return len(p), nil
}

// browserInput is one run of the tui's stdin: what onctl.input was
// given while it ran. Closing it ends a Read that waits, so a tui that
// quit doesn't keep the next one's keys.
type browserInput struct {
	ch     chan []byte
	buf    []byte
	done   chan struct{}
	closed sync.Once
}

func newBrowserInput() *browserInput {
	return &browserInput{ch: make(chan []byte, 256), done: make(chan struct{})}
}

func (in *browserInput) Read(p []byte) (int, error) {
	if len(in.buf) == 0 {
		select {
		case b := <-in.ch:
			in.buf = b
		case <-in.done:
			return 0, io.EOF
		}
	}
	n := copy(p, in.buf)
	in.buf = in.buf[n:]
	return n, nil
}

func (in *browserInput) Close() error {
	in.closed.Do(func() { close(in.done) })
	return nil
}

// wake ends a Read that waits, with nothing read: bubbletea's input loop,
// stuck in one when tea.Exec lets go of the input, sees its reader was
// cancelled and stops, instead of taking the first key typed once the
// tui is back.
func (in *browserInput) wake() {
	select {
	case in.ch <- nil:
	default:
	}
}

// browserShell is ssh on a demo VM: the page boots Linux for it in v86
// (docs/static/play/linux.js, globalThis.onctlLinux) and has the terminal
// until it calls done, on Ctrl-] or when the shell exits. On a box, it is the
// service's own terminal: a ticket minted with the personal token and a
// WebSocket to /ws/terminal/{id}, as boxctl.io's dashboard opens
// (docs/static/play/boxterm.js, globalThis.onctlTerminal). Run through
// tea.Exec, so the tui lets go of the screen first, as it does for the
// `onctl ssh` child it runs natively.
type browserShell struct {
	name  string
	box   *cloud.ProviderBoxes // set for a box
	input string               // typed into a box's shell once it opens (a local LLM session's command)
}

func (s browserShell) SetStdin(io.Reader)  {}
func (s browserShell) SetStdout(io.Writer) {}
func (s browserShell) SetStderr(io.Writer) {}

func (s browserShell) Run() error {
	bt.mu.Lock()
	in := bt.in
	bt.mu.Unlock()
	if in != nil {
		in.wake()
	}
	target, args := js.Global().Get("onctlLinux"), []any{s.name}
	if s.box != nil {
		url, err := boxTerminalURL(s.box, s.name)
		if err != nil {
			return err
		}
		target, args = js.Global().Get("onctlTerminal"), []any{url, s.input}
	}
	if !target.Truthy() {
		return errNeedsOnctl
	}
	done := make(chan string, 1)
	cb := js.FuncOf(func(_ js.Value, args []js.Value) any {
		msg := ""
		if len(args) > 0 && args[0].Truthy() {
			msg = args[0].String()
		}
		done <- msg
		return nil
	})
	defer cb.Release()
	// onctlLinux.open(name, done), onctlTerminal.open(url, input, done)
	target.Call("open", append(args, cb)...)
	if msg := <-done; msg != "" {
		return errors.New(msg)
	}
	return nil
}

// boxTerminalURL is the WebSocket URL of a shell on box name: a
// single-use ticket for it, on the service's /ws/terminal/{id}. It is
// the box's persistent shell (persist=1), as boxctl.io's dashboard
// opens: Ctrl-] leaves it running, and the next s comes back to it -- to
// a local LLM session, say (browserrepos_js.go).
func boxTerminalURL(p *cloud.ProviderBoxes, name string) (string, error) {
	ticket, id, err := p.Client.MintTerminalTicket(context.Background(), name)
	if err != nil {
		return "", fmt.Errorf("opening a terminal on %s: %w", name, err)
	}
	base := strings.Replace(p.Client.BaseURL(), "http", "ws", 1)
	return base + "/ws/terminal/" + url.PathEscape(id) + "?ticket=" + url.QueryEscape(ticket) + "&persist=1", nil
}

// ServeBrowser sets up globalThis.onctl and never returns: the page
// calls into it for as long as it is open.
func ServeBrowser() {
	api := js.Global().Get("Object").New()
	api.Set("version", Version)
	api.Set("providers", js.ValueOf(toAny(browserProviders)))
	api.Set("start", js.FuncOf(func(_ js.Value, args []js.Value) any {
		opts := args[0]
		bt.mu.Lock()
		bt.write = opts.Get("write")
		bt.cols, bt.rows = opts.Get("cols").Int(), opts.Get("rows").Int()
		bt.mu.Unlock()
		env := map[string]string{}
		if e := opts.Get("env"); e.Truthy() {
			keys := js.Global().Get("Object").Call("keys", e)
			for i := 0; i < keys.Length(); i++ {
				k := keys.Index(i).String()
				env[k] = e.Get(k).String()
			}
		}
		exit := opts.Get("exit")
		// A wrapped function must not block: the tui gets a goroutine.
		go func() {
			msg := ""
			if err := runBrowserTUI(env); err != nil {
				msg = err.Error()
			}
			exit.Invoke(msg)
		}()
		return nil
	}))
	api.Set("input", js.FuncOf(func(_ js.Value, args []js.Value) any {
		bt.mu.Lock()
		in := bt.in
		bt.mu.Unlock()
		if in == nil {
			return nil
		}
		select {
		case in.ch <- []byte(args[0].String()):
		default: // typing faster than the tui reads: drop it
		}
		return nil
	}))
	api.Set("resize", js.FuncOf(func(_ js.Value, args []js.Value) any {
		cols, rows := args[0].Int(), args[1].Int()
		bt.mu.Lock()
		bt.cols, bt.rows = cols, rows
		p := bt.prog
		bt.mu.Unlock()
		if p != nil {
			go p.Send(tea.WindowSizeMsg{Width: cols, Height: rows})
		}
		return nil
	}))
	api.Set("quit", js.FuncOf(func(_ js.Value, _ []js.Value) any {
		bt.mu.Lock()
		p := bt.prog
		bt.mu.Unlock()
		if p != nil {
			go p.Quit()
		}
		return nil
	}))
	js.Global().Set("onctl", api)
	js.Global().Call("dispatchEvent", js.Global().Get("Event").New("onctl-ready"))
	select {}
}

func toAny(s []string) []any {
	a := make([]any, len(s))
	for i, v := range s {
		a[i] = v
	}
	return a
}

// runBrowserTUI is tuiCmd's RunE for the page: the tui until it quits,
// started again on the provider `:provider` switched to.
func runBrowserTUI(env map[string]string) error {
	for k, v := range env {
		_ = os.Setenv(k, v)
	}
	// xterm.js draws 24-bit colour on a dark background; there is no
	// terminal for lipgloss to ask.
	lipgloss.SetColorProfile(termenv.TrueColor)
	lipgloss.SetHasDarkBackground(true)
	cloudProviderList = browserProviders
	browserRepos()
	tuiNeedsInit = func() bool { return false }
	childInProcess = browserChild
	resumeKey = browserResumeKey
	if err := loadBuiltinConfig(); err != nil {
		return err
	}

	var flash string
	var flashErr bool
	provider, cloudProvider = nil, ""
	if name := os.Getenv("ONCTL_CLOUD"); name != "" {
		if err := browserSwitch(name); err != nil {
			flash, flashErr = err.Error(), true
		}
	}
	start := startHome
	for {
		m := newTUI(provider)
		if provider == nil {
			m.picking = true
			m.pages = []page{{kind: pageTable, view: providersView, sortCol: -1}}
		} else if start == startHome {
			m.goHome()
		}
		m.startFlash, m.startFlashErr = flash, flashErr

		in := newBrowserInput()
		p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithInput(in), tea.WithOutput(bt))
		bt.mu.Lock()
		bt.in, bt.prog = in, p
		size := tea.WindowSizeMsg{Width: bt.cols, Height: bt.rows}
		bt.mu.Unlock()
		go p.Send(size)

		restore := quietLogs()
		final, err := p.Run()
		restore()
		_ = in.Close()
		bt.mu.Lock()
		bt.in, bt.prog = nil, nil
		bt.mu.Unlock()
		if err != nil {
			return err
		}
		name := final.(tuiModel).switchTo
		if name == "" {
			return nil
		}
		start = startVMs
		flash, flashErr = "switched to "+name, false
		if err := browserSwitch(name); err != nil {
			flash, flashErr = err.Error(), true
		}
	}
}

// loadBuiltinConfig loads the onctl.yaml `onctl init` would write: the
// page has no ~/.onctl to read one from.
func loadBuiltinConfig() error {
	f, err := files.EmbededFiles.Open("init/onctl.yaml")
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	viper.SetConfigType("yaml")
	return viper.ReadConfig(f)
}

// demoProvider is the demo provider, kept across switches so its VMs
// are still there when you come back to it.
var demoProvider = newDemoProvider()

// browserSwitch makes name the provider, as switchProvider does, but
// without initProvider's exit on missing credentials: in a page that
// would end the program.
func browserSwitch(name string) error {
	var p cloud.CloudProviderInterface
	switch name {
	case "demo":
		p = demoProvider
	case "hetzner", "boxes":
		cred := browserCredential[name]
		if os.Getenv(cred.env) == "" {
			return fmt.Errorf("%s needs %s", name, cred.need)
		}
		c, err := box.New(box.Options{Provider: name})
		if err != nil {
			return fmt.Errorf("switching to %s: %w", name, err)
		}
		p = c.Provider()
	default:
		return fmt.Errorf("%s doesn't work in the browser (one of %s does); install onctl for it", name, strings.Join(browserProviders, ", "))
	}
	provider, cloudProvider = p, name
	return os.Setenv("ONCTL_CLOUD", name)
}

// browserResumeKey is resumeKey for the page: a box and a demo VM come
// back as they were, with no key to attach; a Hetzner server is made
// again from its snapshot with your SSH key on it, and there is none in
// a page.
func browserResumeKey(*box.Client) (string, error) {
	if cloudProvider == "hetzner" {
		return "", errors.New("resuming a server on hetzner needs your SSH key, which a web page can't read: install onctl (onctl.sh)")
	}
	return "", nil
}

// errNeedsOnctl is what a child the page can't run answers.
var errNeedsOnctl = errors.New("needs a terminal on your own computer: install onctl (onctl.sh)")

// browserChild runs the tui's children in this process: create on demo
// and boxes through pkg/box, as `onctl create` would, and ssh on them in
// Linux the page boots or the boxes service's terminal (browserShell);
// claude, ssh and create anywhere else (they need ~/.ssh) can't run in a
// page.
func browserChild(verb, name string, args []string) tea.Cmd {
	inPage := cloudProvider == "demo"
	if verb == "ssh" && cloudProvider == "boxes" {
		if p, ok := provider.(*cloud.ProviderBoxes); ok {
			return tea.Exec(browserShell{name: name, box: p}, func(err error) tea.Msg {
				msg := tuiChildDoneMsg{verb: verb, name: name, err: err}
				if err != nil {
					msg.stderr = err.Error()
				}
				return msg
			})
		}
	}
	// A box needs no SSH key: the page reaches it through the service's
	// terminal, not ssh.
	creates := inPage || cloudProvider == "boxes"
	if verb == "ssh" && inPage {
		return tea.Exec(browserShell{name: name}, func(err error) tea.Msg {
			msg := tuiChildDoneMsg{verb: verb, name: name, err: err}
			if err != nil {
				msg.stderr = err.Error()
			}
			return msg
		})
	}
	return func() tea.Msg {
		if verb == "create" && !creates {
			// A server needs your SSH key on it, which onctl uploads from
			// ~/.ssh: there is none in a page.
			err := fmt.Errorf("creating a VM on %s needs your SSH key, which a web page can't read: install onctl (onctl.sh)", cloudProvider)
			return tuiChildDoneMsg{verb: verb, name: name, err: err, stderr: err.Error()}
		}
		if verb != "create" {
			// stderr carries the reason: with none, the tui takes a failed
			// ssh for the remote shell's exit status and says nothing.
			return tuiChildDoneMsg{verb: verb, name: name, err: errNeedsOnctl, stderr: errNeedsOnctl.Error()}
		}
		vm := cloud.Vm{Name: name}
		var image, size string
		for i := 0; i+1 < len(args); i++ {
			switch args[i] {
			case "--image":
				image = args[i+1]
			case "--type":
				size = args[i+1]
			}
		}
		c := box.Wrap(cloudProvider, provider)
		vm, err := c.WithSizeAndImage(vm, size, image)
		if err == nil {
			vm, err = c.Create(vm)
		}
		if err != nil {
			return tuiChildDoneMsg{verb: verb, name: name, err: err, stderr: err.Error()}
		}
		return tuiChildDoneMsg{verb: verb, name: vm.Name}
	}
}
