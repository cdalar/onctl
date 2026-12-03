//go:build js

package providerfc

import "os/exec"

// setSysProcAttr is a no-op in the browser (GOOS=js), where Firecracker
// never runs: there are no processes to start.
func setSysProcAttr(_ *exec.Cmd) {}
