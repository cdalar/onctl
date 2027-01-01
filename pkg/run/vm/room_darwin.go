package vm

import "golang.org/x/sys/unix"

func hostMemMiB() int64 {
	b, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return 0
	}
	return int64(b >> 20)
}
