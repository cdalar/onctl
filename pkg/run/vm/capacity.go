package vm

import (
	"os"
	"runtime"

	"github.com/cdalar/onctl/pkg/cloud"
)

// What `onctl capacity` shows of this machine, and how many boxes it has
// room for, by the rule a new box waits on (room.go).

// Machine is this machine. Zero or "" is unknown.
type Machine struct {
	Hostname, OS, Kernel, Arch, CPUModel, Load string
	CPUs                                       int
	MemMiB, MemAvailableMiB                    int64
	SwapMiB, SwapFreeMiB                       int64
	// DiskMiB and DiskFreeMiB are of the disk the user's home is on.
	DiskMiB, DiskFreeMiB int64
	KVM                  bool // /dev/kvm is there
}

// ReadMachine reads this machine.
func ReadMachine() Machine {
	m := readDetails()
	h := hostNow()
	m.MemMiB, m.DiskMiB, m.DiskFreeMiB = h.memMiB, h.diskMiB, h.diskFreeMiB
	m.Hostname, _ = os.Hostname()
	m.Arch, m.CPUs = runtime.GOARCH, runtime.NumCPU()
	_, err := os.Stat("/dev/kvm")
	m.KVM = err == nil
	return m
}

// Fit is how many boxes of boxMiB of memory m has room for: more beside
// the running ones, and total on a machine running none. A disk short of
// room takes more to 0, and why says so. All 0 and why when m's memory
// or the box's isn't known.
func Fit(m Machine, running []cloud.Vm, boxMiB int64) (more, total int64, why string) {
	if m.MemMiB <= 0 || boxMiB <= 0 {
		return 0, 0, "this machine's memory isn't known"
	}
	total = m.MemMiB / boxMiB
	more = max(m.MemMiB-GivenMiB(running), 0) / boxMiB
	// The same question a new box asks, for the reason it would wait.
	why = noRoom(host{memMiB: m.MemMiB, diskFreeMiB: m.DiskFreeMiB}, running, boxMiB)
	if why != "" {
		more = 0
	}
	return more, total, why
}

// MinFreeDiskMiB is the free disk a new box waits for.
const MinFreeDiskMiB = minFreeDiskMiB
