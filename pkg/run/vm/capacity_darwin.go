package vm

import "golang.org/x/sys/unix"

// Load, available memory and swap aren't read on a Mac.
func readDetails() Machine {
	m := Machine{OS: "macOS"}
	if v, err := unix.Sysctl("kern.osproductversion"); err == nil {
		m.OS += " " + v
	}
	m.Kernel, _ = unix.Sysctl("kern.osrelease")
	m.CPUModel, _ = unix.Sysctl("machdep.cpu.brand_string")
	return m
}
