package run

import (
	"testing"

	"github.com/cdalar/onctl/pkg/box"
	"github.com/stretchr/testify/assert"
)

// The hint printed after a session brings the user back to the same box
// and workspace, with the CLI's own command (which names the provider);
// --repo's replaces it, as --box from a directory here would be another
// project.
func TestSessionAttachHint(t *testing.T) {
	s := &Session{o: Options{Command: "onctl -p ac claude"}, Name: "b1", Workspace: Workspace{Name: "fix-ci"}}
	assert.Equal(t, "onctl -p ac claude --box b1 --workspace fix-ci", s.attachHint())
	s.Workspace = Workspace{}
	assert.Equal(t, "onctl -p ac claude --box b1", s.attachHint())
	s.o.AttachHint = "onctl claude --repo o/r"
	assert.Equal(t, "onctl claude --repo o/r", s.attachHint())
}

// A box the project never reached, or a project that isn't a repository,
// has nothing to fetch: the box can go without a connection to it (Box
// is nil here and must not be touched).
func TestSaveWorkWithNothingToSave(t *testing.T) {
	s := &Session{Name: "x", Dir: t.TempDir(), NeedsCopy: true}
	assert.True(t, s.saveWork(t.Context()), "a box without the project must go")
	s.NeedsCopy = false
	assert.True(t, s.saveWork(t.Context()), "a box with a non-git project must go")
}

// Without the box image's helpers the forwarded socket has no reader, so
// forward turns into off on a VM that lacks them; a boxes box always has
// them, and isn't even asked.
func TestResolveGitHubOnAVMWithoutHelpers(t *testing.T) {
	unreachable := NewSSH("x", "-o", "ConnectTimeout=2", "root@x.invalid")
	vm := &Session{o: Options{GitHub: GitHubForward}, boxes: &VMBoxes{Client: box.Wrap("hetzner", nil)}, Box: unreachable}
	vm.resolveGitHub(t.Context())
	assert.Equal(t, GitHubOff, vm.o.GitHub)

	svc := &Session{o: Options{GitHub: GitHubForward}, boxes: &ServiceBoxes{}, Box: unreachable}
	svc.resolveGitHub(t.Context())
	assert.Equal(t, GitHubForward, svc.o.GitHub)
	assert.Contains(t, ForwardHelpersCheck, "git-credential-boxctl")
}
