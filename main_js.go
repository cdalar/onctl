//go:build js

package main

import "github.com/cdalar/onctl/cmd"

// main in the browser: onctl's tui on a web page (cmd/browser_js.go).
func main() { cmd.ServeBrowser() }
