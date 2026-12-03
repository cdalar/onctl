//go:build !windows && !js

package providerch

import (
	"os/exec"
	"syscall"
)

// setSysProcAttr starts the cloud-hypervisor process in a new session so it
// outlives the parent onctl process. Setsid is Unix-only.
func setSysProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// hupSignal makes dnsmasq reread its hosts file.
var hupSignal = syscall.SIGHUP
