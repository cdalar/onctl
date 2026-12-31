//go:build darwin || linux

package vm

import (
	"os"

	"golang.org/x/sys/unix"
)

func readHost() host {
	h := host{memMiB: hostMemMiB()}
	home, err := os.UserHomeDir()
	if err != nil {
		return h
	}
	var st unix.Statfs_t
	if err := unix.Statfs(home, &st); err != nil {
		return h
	}
	bsize := uint64(st.Bsize) //nolint:unconvert // int64 on linux, uint32 on darwin
	h.diskFreeMiB = int64(uint64(st.Bavail) * bsize >> 20)
	h.diskMiB = int64(uint64(st.Blocks) * bsize >> 20) //nolint:unconvert // as bsize
	return h
}
