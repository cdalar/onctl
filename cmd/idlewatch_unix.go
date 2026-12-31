//go:build !windows && !js

package cmd

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// canWatch: the idle watch runs on this system.
const canWatch = true

// startDetached runs exe in a session of its own, with no terminal: it
// goes on when this process ends.
func startDetached(exe string, args ...string) error {
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }() // no zombie while this one runs
	return nil
}

// lockFile takes the lock at path; ok is false when another process has
// it. The lock goes with the process, however that ends.
func lockFile(path string) (unlock func(), ok bool, err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return func() { _ = f.Close() }, true, nil
}

// replaceProcess makes this process exe, run with args.
func replaceProcess(exe string, args []string) error {
	return syscall.Exec(exe, args, os.Environ())
}
