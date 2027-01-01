package vm

import (
	"testing"

	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/stretchr/testify/assert"
)

// The board's "how many more" must be what a new box really does: each
// one it counts is made at once, and the one after them waits.
func TestFitAgreesWithTheWaitForRoom(t *testing.T) {
	m := Machine{MemMiB: 31 << 10, DiskFreeMiB: 100 << 10}
	running := []cloud.Vm{boxOf("a")}
	more, total, why := Fit(m, running, 8192)
	assert.Equal(t, int64(2), more)
	assert.Equal(t, int64(3), total)
	assert.Empty(t, why)

	h := host{memMiB: m.MemMiB, diskFreeMiB: m.DiskFreeMiB}
	for range more {
		assert.Empty(t, noRoom(h, running, 8192))
		running = append(running, boxOf("new"))
	}
	assert.NotEmpty(t, noRoom(h, running, 8192))
}

func TestFitSaysWhatStopsAnotherBox(t *testing.T) {
	more, total, why := Fit(Machine{MemMiB: 32 << 10, DiskFreeMiB: 5 << 10}, nil, 8192)
	assert.Zero(t, more, "a short disk stops a box that memory has room for")
	assert.Equal(t, int64(4), total)
	assert.Contains(t, why, "disk")

	more, _, why = Fit(Machine{MemMiB: 8 << 10}, []cloud.Vm{boxOf("a"), boxOf("b")}, 8192)
	assert.Zero(t, more, "never fewer than none")
	assert.Contains(t, why, "memory")

	_, _, why = Fit(Machine{}, nil, 8192)
	assert.NotEmpty(t, why, "an unread machine is not one with room for none")
}
