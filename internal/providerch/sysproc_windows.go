//go:build windows

package providerch

import (
	"os/exec"
	"syscall"
)

// setSysProcAttr is a no-op on Windows; Cloud Hypervisor does not run on
// Windows.
func setSysProcAttr(_ *exec.Cmd) {}

// hupSignal makes dnsmasq reread its hosts file.
var hupSignal = syscall.SIGHUP
