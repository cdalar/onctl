//go:build js

// Added to github.com/chzyer/readline by web/wasm/build.sh (in a copy of
// the module that a go.work swaps in), so it compiles for GOOS=js.
// onctl's browser build never prompts with it (promptui); it only has to
// link.

package readline

import (
	"errors"
	"io"
)

type State struct{}

func IsTerminal(fd int) bool                 { return false }
func MakeRaw(fd int) (*State, error)         { return nil, errors.New("no terminal") }
func GetState(fd int) (*State, error)        { return nil, errors.New("no terminal") }
func restoreTerm(fd int, state *State) error { return nil }
func ReadPassword(fd int) ([]byte, error)    { return nil, errors.New("no terminal") }
func SuspendMe()                             {}
func GetScreenWidth() int                    { return 80 }
func ClearScreen(w io.Writer) (int, error)   { return w.Write([]byte("\033[H")) }
func DefaultIsTerminal() bool                { return false }
func GetStdin() int                          { return 0 }
func DefaultOnWidthChanged(f func())         {}
