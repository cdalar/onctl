package vm

import (
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// procRoot is where /proc and /etc are read from; a variable for tests.
var procRoot = ""

func readDetails() Machine {
	var m Machine
	read := func(path string) string {
		b, _ := os.ReadFile(procRoot + path)
		return string(b)
	}
	for _, line := range strings.Split(read("/proc/meminfo"), "\n") {
		var key string
		var kb int64
		if _, err := fmt.Sscanf(line, "%s %d kB", &key, &kb); err != nil {
			continue
		}
		switch key {
		case "MemAvailable:":
			m.MemAvailableMiB = kb >> 10
		case "SwapTotal:":
			m.SwapMiB = kb >> 10
		case "SwapFree:":
			m.SwapFreeMiB = kb >> 10
		}
	}
	for _, line := range strings.Split(read("/proc/cpuinfo"), "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == "model name" {
			m.CPUModel = strings.TrimSpace(v)
			break
		}
	}
	for _, line := range strings.Split(read("/etc/os-release"), "\n") {
		if v, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
			m.OS = strings.Trim(v, `"'`)
		}
	}
	if f := strings.Fields(read("/proc/loadavg")); len(f) >= 3 {
		m.Load = strings.Join(f[:3], " ")
	}
	var u unix.Utsname
	if unix.Uname(&u) == nil {
		m.Kernel = unix.ByteSliceToString(u.Release[:])
	}
	return m
}
