package vm

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/cdalar/onctl/pkg/cloud"
)

// A new VM on this machine waits for room. A microVM takes its memory
// from this machine and keeps what it once used, so VMs given more
// memory than the machine has push it into swap; the swap fills the
// disk, and a VM whose disk can't grow loses its filesystem. So a VM is
// made only while the running ones and the new one are together given
// no more memory than the machine has, and minFreeDiskMiB of disk is
// free. A VM that's deleted or paused makes room.

// minFreeDiskMiB is the free disk a new VM waits for.
const minFreeDiskMiB = 20 << 10

// RoomWait starts the line a waiting VM says, before why it waits. The
// Board reads a start's progress for it, to say the task waits rather
// than starts.
const RoomWait = "Waiting for room on this machine: "

// RoomPoll is how often a waiting VM looks again. A variable so a test
// needn't wait.
var RoomPoll = 30 * time.Second

// host is this machine's memory and the free space of the disk its
// user's home is on. Zero is unknown, and is not waited for.
type host struct {
	memMiB, diskFreeMiB, diskMiB int64
}

// hostNow reads this machine; tests set it.
var hostNow = readHost

// memMiB is the memory of a VM of this type ("2vcpu-8192mb"), 0 when the
// type doesn't say.
func memMiB(vmType string) int64 {
	var cpus, mem int64
	if _, err := fmt.Sscanf(strings.ToLower(vmType), "%dvcpu-%dmb", &cpus, &mem); err != nil {
		return 0
	}
	return mem
}

// GivenMiB is the memory the running VMs are given.
func GivenMiB(running []cloud.Vm) int64 {
	var given int64
	for _, vm := range running {
		given += memMiB(vm.Type)
	}
	return given
}

// noRoom is why h has no room for a VM of needMiB beside the running
// ones, "" when it has.
func noRoom(h host, running []cloud.Vm, needMiB int64) string {
	given := GivenMiB(running)
	if h.memMiB > 0 && given+needMiB > h.memMiB {
		return fmt.Sprintf("its %d running boxes are given %d GB of its %d GB of memory, and the new one takes %d",
			len(running), given>>10, h.memMiB>>10, needMiB>>10)
	}
	if h.diskFreeMiB > 0 && h.diskFreeMiB < minFreeDiskMiB {
		return fmt.Sprintf("%d GB of its disk is free, and a new box waits for %d", h.diskFreeMiB>>10, minFreeDiskMiB>>10)
	}
	return ""
}

// Room is why this machine has no room for a new VM of type vmType beside
// the running ones, "" when it has: what a new VM waits for.
func Room(running []cloud.Vm, vmType string) string {
	return noRoom(hostNow(), running, memMiB(vmType))
}

// waitForRoom returns once this machine has room for want, a VM the
// provider is about to make here. Providers that make their VMs
// elsewhere don't wait.
func (v *Boxes) waitForRoom(ctx context.Context, want cloud.Vm) error {
	caps, err := cloud.CapabilitiesOf(v.Client.ID())
	if err != nil || !caps.Local() {
		return nil
	}
	said := ""
	for {
		running, _, err := v.Client.List()
		if err != nil {
			return err
		}
		var alive []cloud.Vm
		for _, vm := range running.List {
			if !v.Client.IsDead(vm) {
				alive = append(alive, vm)
			}
		}
		why := noRoom(hostNow(), alive, memMiB(want.Type))
		if why == "" {
			return nil
		}
		if why != said {
			say(v.Progress, RoomWait+"%s. Deleting or pausing a box makes room.", why)
			said = why
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(RoomPoll):
		}
	}
}
