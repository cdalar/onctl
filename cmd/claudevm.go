package cmd

import (
	"context"
	"errors"
	"fmt"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/cdalar/onctl/pkg/run/vm"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/spf13/viper"
)

// onctl agent on a VM of any provider but boxes: `onctl -p hetzner
// claude` (aws, fc, ac, ...) creates the project's VM through the
// provider, as onctl create does, and reaches it over plain ssh at its
// address with the key onctl.yaml names (ssh.privateKey) -- the follow-up
// docs/plans/boxes-provider.md ("onctl agent") describes. Boxes (-p
// boxes) need nothing set up, and their image has the GitHub helpers
// --github forward relies on. A VM gets tmux, git and curl from
// apt on first use (boxrun.Agent.SetupScript) and Claude Code from its installer.
//
// Everything on the VM runs as root, like on a box, so the project can go
// to the same absolute path and the box-side scripts stay the same. Where
// the provider's user isn't root (aws's ubuntu, gcp, azure), the first
// connection uses that user to let root in with the same key.

// onBoxes reports whether the selected provider is boxes.
func onBoxes() bool {
	_, ok := provider.(*cloud.ProviderBoxes)
	return ok
}

// requireBoxes is the boxes service's client for a command (what, e.g.
// "exec") that only the service can serve. On any other provider it
// fails, naming the provider and wrapping box.ErrUnsupported, with the
// flag that selects the service.
func requireBoxes(what string) (*boxesapi.Client, error) {
	p, ok := provider.(*cloud.ProviderBoxes)
	if !ok {
		return nil, fmt.Errorf("%s: %s needs the boxes service: %w -- use -p boxes",
			cloudProvider, what, box.ErrUnsupported)
	}
	return p.Client, nil
}

// onAC reports whether the selected provider is ac (Apple containers).
func onAC() bool {
	_, ok := provider.(*cloud.ProviderAC)
	return ok
}

// vmClaudeImage is the image a VM for Claude is made from when --image
// isn't given: on ac, which runs OCI images the way a box does, the
// claude-agent image; elsewhere "" for the provider's configured default.
func vmClaudeImage() string {
	if onAC() {
		return acClaudeImage
	}
	return ""
}

// boxImage is the image a box for an agent is made from: --image's
// (flag, when given), else the one Settings names for the provider, both
// as they are. With neither it is the default -- a box's, on ac too,
// elsewhere the provider's own -- with Go for a project that has a go.mod.
func boxImage(flag string, given bool, hasGoMod func() bool) string {
	if given {
		return flag
	}
	if image := agentImageSetting(); image != "" {
		return image
	}
	if !onBoxes() {
		flag = vmClaudeImage()
	}
	if hasGoMod() {
		return goImage(flag)
	}
	return flag
}

// boxSize is the size a box for an agent is made in: --size's (flag, when
// given), else the one Settings names for the provider. With neither it
// is the default: a box's medium; 2 vCPUs and 8 GiB on fc, ch and ac,
// whose sizes are vCPUs and memory; elsewhere the provider's own ("").
func boxSize(flag string, given bool) string {
	if given {
		return flag
	}
	if size := agentSizeSetting(); size != "" {
		return size
	}
	switch {
	case onBoxes():
		return claudeDefaultSize
	case sizedInVCPUs(cloudProvider):
		return microVMDefaultSize
	}
	return ""
}

// sizedInVCPUs reports whether provider's sizes are <vcpus>vcpu-<MiB>mb,
// any number of each, rather than a list of named ones: the providers
// that make their VMs on this machine (fc, ch, ac).
func sizedInVCPUs(provider string) bool {
	caps, err := cloud.CapabilitiesOf(provider)
	return err == nil && caps.Local()
}

// vcpuSizePattern is such a size, as fc, ch and ac parse it (parseFCType).
var vcpuSizePattern = regexp.MustCompile(`^[1-9][0-9]*vcpu-[1-9][0-9]*mb$`)

// goImage is image's counterpart with Go, for a project with a go.mod:
// claude-agent becomes claude-agent-go. Other images (a cloud VM's) are
// kept.
func goImage(image string) string {
	switch image {
	case claudeDefaultImage:
		return claudeGoImage
	case acClaudeImage:
		return acClaudeGoImage
	}
	return image
}

// projectHasGoMod tells whether the project Claude will work on has a
// go.mod at its top: any of --repo's on GitHub, else the local project's.
func projectHasGoMod(ctx context.Context) bool {
	if len(claudeRepos) > 0 {
		repos, err := parseRepos(claudeRepos)
		return err == nil && slices.ContainsFunc(repos, func(repo string) bool { return repoHasGoMod(ctx, repo) })
	}
	dir, err := projectDir()
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(dir, "go.mod"))
	return err == nil
}

// repoHasGoMod asks GitHub whether repo has a go.mod at its top; when
// it can't tell (no gh, no answer), it's taken not to.
var repoHasGoMod = func(ctx context.Context, repo string) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := ghAPI(ctx, "repos/"+repo+"/contents/go.mod")
	return err == nil
}

// claudeBoxes is where onctl agent's boxes come from: the boxes
// service with -p boxes, else the selected provider's VMs,
// with the key pair onctl.yaml names (ssh.privateKey).
func claudeBoxes() (boxrun.Boxes, error) {
	// The tui has the terminal while it's up: a line written there, its
	// own or ssh's, lands across the screen it draws.
	var out io.Writer = os.Stderr
	if tuiOnScreen.Load() {
		out = nil
	}
	if onBoxes() {
		self, err := os.Executable()
		if err != nil {
			return nil, err
		}
		return &boxrun.ServiceBoxes{Client: newClient(), Proxy: shellQuote(self) + " ssh-proxy -p boxes", ReadyTimeout: claudeReadyTimeout,
			Where: providerWhere(), Progress: out, Stderr: out}, nil
	}
	publicKeyFile, privateKeyFile := getSSHKeyFilePaths("")
	return &vm.Boxes{Client: boxClient(), User: viper.GetString(cloudProvider + ".vm.username"),
		PublicKey: publicKeyFile, PrivateKey: privateKeyFile, ReadyTimeout: claudeReadyTimeout,
		Where: providerWhere(), Progress: out, Stderr: out}, nil
}

// openBoxes is claudeBoxes for opening one: a VM needs the key pair it's
// reached with.
func openBoxes() (boxrun.Boxes, error) {
	boxes, err := claudeBoxes()
	if err != nil {
		return nil, err
	}
	if vms, ok := boxes.(*vm.Boxes); ok {
		if _, err := os.Stat(vms.PrivateKey); err != nil {
			return nil, fmt.Errorf("ssh key for %s VMs (ssh.privateKey in onctl.yaml): %w", cloudProvider, err)
		}
	}
	return boxes, nil
}

// noBoxHint is err, or for a box that isn't there the command that
// starts one; name "" is the project dir's.
func noBoxHint(err error, name, dir string) error {
	if !errors.Is(err, boxrun.ErrNoBox) {
		return err
	}
	if name == "" {
		name = boxrun.BoxName(dir)
	}
	if onBoxes() {
		return fmt.Errorf("no box %s -- start one with onctl agent", name)
	}
	return fmt.Errorf("no VM %s on %s -- start one with onctl -p %s claude", name, cloudProvider, cloudProvider)
}

// openBox is root ssh to the box named name, which is there.
func openBox(ctx context.Context, name string) (*boxSSH, error) {
	boxes, err := openBoxes()
	if err != nil {
		return nil, err
	}
	box, _, err := boxes.Open(ctx, name, boxrun.BoxSpec{}, false)
	return box, noBoxHint(err, name, "")
}

// claudeVM is a VM of the provider as onctl agent ls shows it.
type claudeVM struct {
	name, state string
}

// listClaudeVMs lists the provider's VMs with their state, "running" for
// one Claude can be reached on.
func listClaudeVMs(ctx context.Context) ([]claudeVM, error) {
	boxes, err := claudeBoxes()
	if err != nil {
		return nil, err
	}
	list, err := boxes.List(ctx)
	if err != nil {
		return nil, err
	}
	var out []claudeVM
	for _, b := range list {
		out = append(out, claudeVM{name: b.Name, state: b.State})
	}
	return out, nil
}
