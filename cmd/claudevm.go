package cmd

import (
	"context"
	"errors"
	"fmt"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"os"
	"path/filepath"
	"time"

	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/spf13/viper"
)

// onctl claude on a VM of any provider but boxes: `onctl -p hetzner
// claude` (aws, fc, ac, ...) creates the project's VM through the
// provider, as onctl create does, and reaches it over plain ssh at its
// address with the key onctl.yaml names (ssh.privateKey) -- the follow-up
// docs/plans/boxes-provider.md ("onctl claude") describes. Boxes stay the
// default: they need nothing set up, and their image has the GitHub
// helpers --github forward relies on. A VM gets tmux, git and curl from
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
// go.mod at its top: --repo's on GitHub, else the local project's.
func projectHasGoMod(ctx context.Context) bool {
	if claudeRepo != "" {
		repo, err := boxrun.ParseRepo(claudeRepo)
		return err == nil && repoHasGoMod(ctx, repo)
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

// forwardHelpersCheck tells whether a VM has the box image's GitHub
// forwarding helpers (git-credential-boxctl and the gh wrapper beside it).
const forwardHelpersCheck = "test -x /usr/local/bin/git-credential-boxctl"

// resolveVMGitHub settles --github forward on a VM once it's reachable:
// it stays where the VM has the box image's helpers (the claude-agent
// image, on ac) and becomes off where it doesn't -- the helpers are what
// the forwarded socket is for. explicit is whether --github was given.
// Boxes always have them.
func resolveVMGitHub(ctx context.Context, box *boxSSH, explicit bool) {
	if onBoxes() || claudeGitHub != githubForward {
		return
	}
	if box.Run(ctx, forwardHelpersCheck, nil) == nil {
		return
	}
	claudeGitHub = vmGitHubWithoutHelpers(explicit)
}

// vmGitHubWithoutHelpers is what --github forward becomes on a VM without
// the helpers, said more pointedly when forward was asked for.
func vmGitHubWithoutHelpers(explicit bool) string {
	if explicit {
		fmt.Fprintf(os.Stderr, "--github forward needs the box image's helpers, which this %s VM doesn't have; Claude gets no GitHub credentials (--github store keeps a token there).\n", cloudProvider)
	} else {
		fmt.Fprintf(os.Stderr, "Claude on %s gets no GitHub credentials (--github store keeps a token there).\n", cloudProvider)
	}
	return githubOff
}

// claudeBoxes is where onctl claude's boxes come from: the boxes
// service with -p boxes (the default), else the selected provider's VMs,
// with the key pair onctl.yaml names (ssh.privateKey).
func claudeBoxes() (boxrun.Boxes, error) {
	if onBoxes() {
		self, err := os.Executable()
		if err != nil {
			return nil, err
		}
		return &boxrun.ServiceBoxes{Client: newClient(), ProxyBin: self, ReadyTimeout: claudeReadyTimeout,
			Where: providerWhere(), Progress: os.Stderr, Stderr: os.Stderr}, nil
	}
	publicKeyFile, privateKeyFile := getSSHKeyFilePaths("")
	return &boxrun.VMBoxes{Client: boxClient(), User: viper.GetString(cloudProvider + ".vm.username"),
		PublicKey: publicKeyFile, PrivateKey: privateKeyFile, ReadyTimeout: claudeReadyTimeout,
		Where: providerWhere(), Progress: os.Stderr, Stderr: os.Stderr}, nil
}

// openBox is root ssh to the box named name, resumed, or created from
// --image and --size when create is set; setTTL sets --idle-ttl on a box
// that's already there.
func openBox(ctx context.Context, name string, create, setTTL bool) (*boxSSH, error) {
	boxes, err := claudeBoxes()
	if err != nil {
		return nil, err
	}
	if vms, ok := boxes.(*boxrun.VMBoxes); ok {
		if _, err := os.Stat(vms.PrivateKey); err != nil {
			return nil, fmt.Errorf("ssh key for %s VMs (ssh.privateKey in onctl.yaml): %w", cloudProvider, err)
		}
	}
	spec := boxrun.BoxSpec{Image: claudeImage, Size: claudeSize, IdleTTL: claudeIdle, SetIdleTTL: setTTL}
	box, _, err := boxes.Open(ctx, name, spec, create)
	switch {
	case !errors.Is(err, boxrun.ErrNoBox):
		return box, err
	case onBoxes():
		return nil, fmt.Errorf("no box %s -- start one with onctl claude", name)
	default:
		return nil, fmt.Errorf("no VM %s on %s -- start one with onctl -p %s claude", name, cloudProvider, cloudProvider)
	}
}

// claudeVM is a VM of the provider as onctl claude ls shows it.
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
