package vm

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The other tests make VMs on whatever machine runs them: it has room.
func init() { hostNow = func() host { return host{} } }

// onHost makes this machine h for the test; each look at it calls look.
func onHost(t *testing.T, h host, look func()) {
	old, poll := hostNow, RoomPoll
	hostNow, RoomPoll = func() host {
		if look != nil {
			look()
		}
		return h
	}, time.Millisecond
	t.Cleanup(func() { hostNow, RoomPoll = old, poll })
}

func boxOf(name string) cloud.Vm {
	return cloud.Vm{Name: name, Status: "running", Type: "2vcpu-8192mb", Provider: "ac", IP: "192.168.66.2"}
}

// Boxes given more memory than the machine has are what filled its swap
// and then its disk: the memory they are given is what counts, not what
// is free right now, as each one grows to what it was given.
func TestNoRoom(t *testing.T) {
	mac := host{memMiB: 32 << 10, diskFreeMiB: 100 << 10}
	three := []cloud.Vm{boxOf("a"), boxOf("b"), boxOf("c")}
	assert.Empty(t, noRoom(mac, three, 8192), "the fourth 8 GB box fits in 32 GB")
	assert.Equal(t, "its 4 running boxes are given 32 GB of its 32 GB of memory, and the new one takes 8",
		noRoom(mac, append(three, boxOf("d")), 8192), "the fifth doesn't")
	assert.Empty(t, noRoom(mac, append(three, cloud.Vm{Name: "d", Type: "cx22"}), 8192), "a type that doesn't say its memory counts for none")

	assert.Equal(t, "15 GB of its disk is free, and a new box waits for 20",
		noRoom(host{memMiB: 32 << 10, diskFreeMiB: 15 << 10}, nil, 8192), "a box's disk grows as it is written")
	assert.Empty(t, noRoom(host{}, append(three, boxOf("d"), boxOf("e")), 8192), "a machine that can't be read is not waited for")
}

// The new box is made only once another is gone, and says what it waits
// for meanwhile.
func TestBoxesWaitForRoomBeforeCreating(t *testing.T) {
	v, fake := vmBoxes("ac", boxOf("a"), boxOf("b"), boxOf("c"), boxOf("d"))
	var out bytes.Buffer
	v.Progress = &out
	looks := 0
	onHost(t, host{memMiB: 32 << 10}, func() {
		looks++
		if looks == 3 {
			require.NotContains(t, fake.calls, "deploy claude-onctl", "not made while there's no room")
			fake.vms = fake.vms[1:] // one is deleted: the next look sees it gone
		}
	})

	_, created, err := v.ensure(context.Background(), "claude-onctl", run.BoxSpec{Size: "2vcpu-8192mb"}, true)
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, 4, looks, "made at the first look with room")
	assert.Contains(t, fake.calls, "deploy claude-onctl")
	assert.Equal(t, "Waiting for room on this machine: its 4 running boxes are given 32 GB of its 32 GB of memory, and the new one takes 8. Deleting or pausing a box makes room.\n"+
		"Creating claude-onctl ...\n", out.String(), "said once, not at every look")
}

// Giving up on the wait makes nothing.
func TestBoxesWaitingForRoomCanBeGivenUp(t *testing.T) {
	v, fake := vmBoxes("ac", boxOf("a"))
	ctx, cancel := context.WithCancel(context.Background())
	onHost(t, host{memMiB: 8 << 10}, cancel)

	_, _, err := v.ensure(ctx, "claude-onctl", run.BoxSpec{Size: "2vcpu-8192mb"}, true)
	require.ErrorIs(t, err, context.Canceled)
	assert.NotContains(t, fake.calls, "deploy claude-onctl")
}

// A VM in a cloud takes nothing from this machine.
func TestBoxesInACloudDontWaitForRoom(t *testing.T) {
	v, fake := vmBoxes("hetzner")
	onHost(t, host{memMiB: 1, diskFreeMiB: 1}, func() { t.Error("this machine isn't looked at") })

	_, created, err := v.ensure(context.Background(), "claude-onctl", run.BoxSpec{}, true)
	require.NoError(t, err)
	assert.True(t, created)
	assert.Contains(t, fake.calls, "deploy claude-onctl")
}
