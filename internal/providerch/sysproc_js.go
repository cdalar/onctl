//go:build js

package providerch

import (
	"os"
	"os/exec"
)

// setSysProcAttr is a no-op in the browser (GOOS=js), where Cloud Hypervisor
// never runs: there are no processes to start.
func setSysProcAttr(_ *exec.Cmd) {}

// hupSignal is what reloads dnsmasq; never sent in the browser.
var hupSignal = os.Interrupt
