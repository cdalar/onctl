//go:build windows || js

package cmd

import "errors"

// The idle watch is for fc and ch, which need Linux.

const canWatch = false

var errNoIdleWatch = errors.New("not on this system")

func startDetached(string, ...string) error { return errNoIdleWatch }

func lockFile(string) (unlock func(), ok bool, err error) { return nil, false, errNoIdleWatch }

func replaceProcess(string, []string) error { return errNoIdleWatch }
