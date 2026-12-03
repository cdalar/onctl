//go:build js

package tools

import "os"

// Flock and Funlock are no-ops in the browser (GOOS=js): one tab runs one
// onctl, and it has no shared filesystem to guard.
func Flock(f *os.File) error   { return nil }
func Funlock(f *os.File) error { return nil }
