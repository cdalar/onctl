//go:build js

// Added to github.com/atotto/clipboard by web/wasm/build.sh (in a copy of
// the module that a go.work swaps in), so it compiles for GOOS=js. There
// is no clipboard to reach synchronously from Go in the browser.

package clipboard

import "errors"

var errNoClipboard = errors.New("no clipboard in the browser")

func readAll() (string, error)   { return "", errNoClipboard }
func writeAll(text string) error { return errNoClipboard }
