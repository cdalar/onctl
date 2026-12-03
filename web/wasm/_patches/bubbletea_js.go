//go:build js

// Added to github.com/charmbracelet/bubbletea by web/wasm/build.sh (in a
// copy of the module that a go.work swaps in), so it compiles for
// GOOS=js: the browser has no TTY, no signals and no process to suspend.
// Input and output are the io.Reader/io.Writer onctl's browser build
// (cmd/browser_js.go) hands the Program, and the terminal's size comes in
// as tea.WindowSizeMsg, sent from xterm.js.

package tea

import (
	"errors"
	"os"
)

func (p *Program) initInput() error { return nil }

func openInputTTY() (*os.File, error) {
	return nil, errors.New("no TTY in the browser")
}

const suspendSupported = false

func suspendProcess() {}

func (p *Program) listenForResize(done chan struct{}) { close(done) }
