package run

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The hint printed after a session brings the user back to the same box
// and workspace, with the CLI's own command (which names the provider);
// --repo's replaces it, as --box from a directory here would be another
// project.
func TestSessionAttachHint(t *testing.T) {
	s := &Session{o: Options{Command: "onctl -p ac agent"}, Name: "b1", Workspace: Workspace{Name: "fix-ci"}}
	assert.Equal(t, "onctl -p ac agent --box b1 --workspace fix-ci", s.attachHint())
	s.Workspace = Workspace{}
	assert.Equal(t, "onctl -p ac agent --box b1", s.attachHint())
	s.o.AttachHint = "onctl agent --repo o/r"
	assert.Equal(t, "onctl agent --repo o/r", s.attachHint())
	// Without its flags, coming back to OpenCode's box starts Claude Code.
	s.o.AttachArgs = []string{"--agent", "opencode", "--llm-base-url", "http://llm:8080"}
	assert.Equal(t, "onctl agent --repo o/r --agent opencode --llm-base-url http://llm:8080", s.attachHint())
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
	vm := &Session{o: Options{GitHub: GitHubForward}, boxes: fakeVMs("hetzner"), Box: unreachable}
	vm.resolveGitHub(t.Context())
	assert.Equal(t, GitHubOff, vm.o.GitHub)

	svc := &Session{o: Options{GitHub: GitHubForward}, boxes: &ServiceBoxes{}, Box: unreachable}
	svc.resolveGitHub(t.Context())
	assert.Equal(t, GitHubForward, svc.o.GitHub)
	assert.Contains(t, ForwardHelpersCheck, "git-credential-boxctl")
}

// fakeVMs is Boxes for a provider's VMs, as far as a Session tells them
// apart from the service's.
type fakeVMs string

func (f fakeVMs) Provider() string { return string(f) }
func (fakeVMs) Open(context.Context, string, BoxSpec, bool) (*SSH, bool, error) {
	return nil, false, ErrNoBox
}
func (fakeVMs) Destroy(context.Context, string) error   { return nil }
func (fakeVMs) List(context.Context) ([]BoxInfo, error) { return nil, nil }

// --github env is the default, so a machine with no GitHub login must
// still start the agent: the mode turns off and the run goes on.
func TestResolveGitHubEnvWithoutAToken(t *testing.T) {
	var said strings.Builder
	s := &Session{o: Options{GitHub: GitHubEnv, Progress: &said, GitHubToken: func(string, string) (string, error) { return "", errors.New("none") }}, Name: "b"}
	s.resolveGitHub(t.Context())
	assert.Equal(t, GitHubOff, s.o.GitHub)
	assert.Empty(t, s.githubEnv)
	assert.Contains(t, said.String(), "gh auth login")
}

// The token reaches git without a config file: the lines must work in a
// real shell with real git, where the helper the image set up (here: one
// that fails loudly) is dropped and gh is asked instead.
func TestGitHubEnvLinesGiveGitTheToken(t *testing.T) {
	bin, home := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\n[ \"$1 $2\" = \"auth git-credential\" ] && printf 'username=x-access-token\\npassword=%s\\n' \"$GH_TOKEN\"\n"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[credential \"https://github.com\"]\n\thelper = \"!echo image helper ran >&2; false\"\n"), 0o644))
	c := exec.Command("sh", "-c", GitHubEnvLines("gho it's")+`printf 'protocol=https\nhost=github.com\n\n' | git credential fill`)
	c.Env = []string{"HOME=" + home, "PATH=" + bin + ":" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0"}
	out, err := c.CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Contains(t, string(out), "password=gho it's")
	assert.NotContains(t, string(out), "image helper ran")
}
