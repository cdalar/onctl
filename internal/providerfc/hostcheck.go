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

// HostProblems is what this host lacks to make a box with cfg, a line
// each that says what to do about it; none when it is ready. Creating a
// box finds the same things, but one at a time, and only after a task has
// been written and its start has failed. Nothing is asked of the network.
func HostProblems(cfg cloud.FCConfig) []string {
	var problems []string
	if geteuid() != 0 {
		problems = append(problems, "onctl isn't running as root, which a box's network devices need: quit, then sudo -i and onctl. Root has its own ~/.onctl: its own Board and logins.")
	}
	bin := NewProcessManager(cfg.BinPath).(ProcessManager).BinPath
	if _, err := exec.LookPath(bin); err != nil {
		problems = append(problems, fmt.Sprintf("no firecracker binary (%s): get it from github.com/firecracker-microvm/firecracker/releases, or name yours in fc.binPath.", bin))
	}
	if _, err := os.Stat(kvmDevice); err != nil {
		problems = append(problems, "no "+kvmDevice+": KVM is off on this machine, or it is a VM without nested virtualization.")
	}
	if !isFile(cfg.KernelImage) {
		problems = append(problems, fmt.Sprintf("no kernel at %[1]s: `onctl images -p fc` has boxctl-kernel's URL; curl -fsSL <url> | zstd -d -o %[1]s", cfg.KernelImage))
	}
	// A container image is built, and a published image downloaded, when
	// the first box needs it.
	if image := cfg.RootfsImage; !strings.HasPrefix(image, cloud.OCIImagePrefix) && !cloud.IsFCImageName(image) && !isFile(image) {
		problems = append(problems, fmt.Sprintf("no root filesystem at %s: set fc.rootfsImage in onctl.yaml to a published image's name (`onctl images -p fc`), like claude-agent-go, and the first box downloads it.", image))
	}
	return problems
}
