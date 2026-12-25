package providerfc

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/cdalar/onctl/pkg/cloud"
)

// What HostProblems asks the host; variables for tests.
var (
	geteuid   = os.Geteuid
	kvmDevice = "/dev/kvm"
)

// HostCheck is one thing a host needs to make a box.
type HostCheck struct {
	Name string
	// About says in a few words what it is, Fix what to do when it is
	// missing: each a part of one line, where Problem is whole sentences.
	About, Fix string
	// Problem says what is missing and what to do about it; empty when
	// the host has it.
	Problem string
	// Optional is a check a host may fail and still be ready: its Problem
	// is said, and not counted.
	Optional bool
}

// HostProblems is what this host lacks to make a box with cfg, a line
// each that says what to do about it; none when it is ready. Creating a
// box finds the same things, but one at a time, and only after a task has
// been written and its start has failed. Nothing is asked of the network.
func HostProblems(cfg cloud.FCConfig) []string {
	var problems []string
	for _, c := range HostChecks(cfg) {
		if c.Problem != "" {
			problems = append(problems, c.Problem)
		}
	}
	return problems
}

// HostChecks is HostProblems with what the host does have too.
func HostChecks(cfg cloud.FCConfig) []HostCheck {
	const install = "sudo onctl host install"
	checks := []HostCheck{
		{Name: "root", About: "onctl runs as root, which boxes' network devices need", Fix: "run it as root: sudo -i, then onctl"},
		{Name: "firecracker", About: "the program that runs each box as a microVM", Fix: install},
		{Name: "KVM", About: "hardware virtualization, which microVMs run on", Fix: "no " + kvmDevice + ": turn virtualization on (in a VM: nested)"},
		{Name: "kernel", About: "the Linux kernel boxes boot", Fix: install},
		{Name: "root filesystem", About: "the image a new box starts from", Fix: install},
	}
	if geteuid() != 0 {
		checks[0].Problem = "onctl isn't running as root, which a box's network devices need: quit, then sudo -i and onctl. Root has its own ~/.onctl: its own Board and logins."
	}
	bin := NewProcessManager(cfg.BinPath).(ProcessManager).BinPath
	if _, err := exec.LookPath(bin); err != nil {
		checks[1].Problem = fmt.Sprintf("no firecracker binary (%s): `sudo onctl host install` gets it, or name yours in fc.binPath.", bin)
	}
	if _, err := os.Stat(kvmDevice); err != nil {
		checks[2].Problem = "no " + kvmDevice + ": KVM is off on this machine, or it is a VM without nested virtualization."
	}
	if !isFile(cfg.KernelImage) {
		checks[3].Problem = fmt.Sprintf("no kernel at %[1]s: `onctl images -p fc` has onctl-kernel's URL; curl -fsSL <url> | zstd -d -o %[1]s", cfg.KernelImage)
	}
	// A container image is built, and a published image downloaded, when
	// the first box needs it.
	if image := cfg.RootfsImage; !strings.HasPrefix(image, cloud.OCIImagePrefix) && !cloud.IsFCImageName(image) && !isFile(image) {
		checks[4].Problem = fmt.Sprintf("no root filesystem at %s: set fc.rootfsImage in onctl.yaml to a published image's name (`onctl images -p fc`), like claude-agent-go, and the first box downloads it.", image)
	}
	return checks
}
