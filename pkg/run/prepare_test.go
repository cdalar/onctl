package run

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sshLogging puts an ssh on PATH that logs each remote command (its last
// argument, on one line) and succeeds; it returns the log's lines.
func sshLogging(t *testing.T) func() []string {
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "log")
	script := "#!/bin/sh\n[ \"$1\" = -O ] && exit 0\nfor a; do last=$a; done\nl=$(printf '%s' \"$last\" | tr '\\n' ' '); printf '%s\\n' \"$l\" >>" + log + "\ncat >/dev/null\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o755))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())
	return func() []string {
		b, _ := os.ReadFile(log)
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
}

// On a VM from a plain image nothing else can run before the setup has
// installed git: it comes first. On a box (git in the image) it runs
// alongside the rest, and still runs.
func TestPrepareRunsAVMsSetupFirst(t *testing.T) {
	for _, tc := range []struct {
		name  string
		boxes Boxes
	}{{"vm", fakeVMs("hetzner")}, {"box", &ServiceBoxes{}}} {
		t.Run(tc.name, func(t *testing.T) {
			logged := sshLogging(t)
			s := &Session{o: Options{GitHub: GitHubOff}, boxes: tc.boxes, Name: "b", Dir: "/w/app", Box: NewSSH("b", "root@b"), Mux: Tmux{}}
			require.NoError(t, s.Prepare(t.Context()))
			lines := logged()
			setup := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "Installing Claude Code") })
			require.GreaterOrEqual(t, setup, 0, "%v", lines)
			if tc.name == "vm" {
				assert.Equal(t, 0, setup, "%v", lines)
			}
		})
	}
}

// A harness goes into ~/.claude on top of your configuration, so it has
// to land after it -- alongside, your CLAUDE.md could overwrite its rules.
// And an agent is never started without the rules it was meant to have:
// Configure's error fails Prepare.
func TestPrepareConfiguresAfterYourConfig(t *testing.T) {
	logged := sshLogging(t)
	home := os.Getenv("HOME")
	write(t, filepath.Join(home, ".claude", "CLAUDE.md"), "# mine\n")
	var before []string
	s := &Session{o: Options{GitHub: GitHubOff, Configure: func(context.Context, *SSH) error {
		before = logged()
		return errors.New("harness didn't arrive")
	}}, boxes: &ServiceBoxes{}, Name: "b", Dir: "/w/app", Box: NewSSH("b", "root@b"), Mux: Tmux{}}
	err := s.Prepare(t.Context())
	assert.ErrorContains(t, err, "harness didn't arrive")
	assert.True(t, slices.ContainsFunc(before, func(l string) bool { return strings.Contains(l, "tar -xzf - -C ~/.claude") }),
		"Configure ran before your configuration was copied: %v", before)
}

// A new session gets what NewSession gives (boxctl: the model chosen for
// it) ahead of the user's arguments; a session already running keeps its
// own, so NewSession isn't asked -- it would relabel the box with a model
// the running agent doesn't use.
func TestNewSessionOnlyForANewSession(t *testing.T) {
	for _, running := range []bool{false, true} {
		t.Run(map[bool]string{false: "new", true: "running"}[running], func(t *testing.T) {
			bin, log := t.TempDir(), filepath.Join(t.TempDir(), "log")
			code := "1"
			if running {
				code = "0"
			}
			script := "#!/bin/sh\n[ \"$1\" = -O ] && exit 0\nfor a; do last=$a; done\ncase $last in *has-session*) exit " + code + ";; esac\nprintf '%s\\n' \"$last\" | tr '\\n' ' ' >>" + log + "\ncat >/dev/null\n"
			require.NoError(t, os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o755))
			t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
			asked := 0
			s := &Session{o: Options{Detach: true, Args: []string{"--verbose"}, NewSession: func(context.Context) ([]string, error) {
				asked++
				return []string{"--model", "opus"}, nil
			}}, Name: "b", Dir: "/w/app", Box: NewSSH("b", "root@b"), Mux: Tmux{}, Workspace: NewWorkspace("/w/app", "")}
			require.NoError(t, s.Start(t.Context()))
			got, _ := os.ReadFile(log)
			if running {
				assert.Equal(t, 0, asked)
				return
			}
			assert.Equal(t, 1, asked)
			line := string(got)
			m, o, v := strings.Index(line, "--model"), strings.Index(line, "opus"), strings.Index(line, "--verbose")
			assert.True(t, m >= 0 && m < o && o < v, "the new session's arguments go first: %s", line)
		})
	}
}

// Open says whether it made the box: boxctl labels a box it didn't make
// with the new session's model, and one it made got the labels at create.
func TestOpenSaysWhetherItMadeTheBox(t *testing.T) {
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\necho copy\n"), 0o755))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	for _, made := range []bool{false, true} {
		s, err := Open(t.Context(), &madeBoxes{made: made}, Options{Dir: t.TempDir(), Mux: Tmux{}})
		require.NoError(t, err)
		assert.Equal(t, made, s.Created)
	}
}

type madeBoxes struct{ made bool }

func (b *madeBoxes) Open(_ context.Context, name string, _ BoxSpec, _ bool) (*SSH, bool, error) {
	return NewSSH(name, "root@"+name), b.made, nil
}
func (b *madeBoxes) Destroy(context.Context, string) error   { return nil }
func (b *madeBoxes) List(context.Context) ([]BoxInfo, error) { return nil, nil }

// Several repositories go side by side in the workspace, where the agent
// runs, and each is cloned there; one goes where --repo always put it.
// The agent is trusted in each clone, which it cds into. On a pull
// request's branch (BranchExists) the branch is cloned as it is, never
// made anew from the default branch -- that would lose the PR's commits.
func TestPrepareClonesEachRepo(t *testing.T) {
	dirs, work := RepoDirs([]string{"acme/api"})
	assert.Equal(t, []string{"/root/api"}, dirs)
	assert.Equal(t, "/root/api", work)
	dirs, work = RepoDirs([]string{"acme/api", "acme/web"})
	assert.Equal(t, []string{RepoWorkspace + "/api", RepoWorkspace + "/web"}, dirs)
	assert.Equal(t, RepoWorkspace, work)
	assert.True(t, BoxOnlyProject(RepoWorkspace), "a several-repository box's project is only on the box")

	logged := sshLogging(t)
	s := &Session{o: Options{GitHub: GitHubOff, Repos: []string{"acme/api", "acme/web"}, Branch: "fix-ci", BranchExists: true},
		boxes: &ServiceBoxes{}, Name: "b", Box: NewSSH("b", "root@b"), Mux: Tmux{}, NeedsCopy: true}
	s.RepoDirs, s.Dir = RepoDirs(s.o.Repos)
	require.NoError(t, s.Prepare(t.Context()))
	lines := strings.Join(logged(), "\n")
	for i, d := range dirs {
		assert.Contains(t, lines, "--single-branch --branch 'fix-ci' 'https://github.com/acme/"+filepath.Base(d)+".git' '"+d+"'")
		assert.Contains(t, lines, fmt.Sprintf("--arg d%d '%s'", i+1, d), "not trusted in %s", d)
	}
	assert.NotContains(t, lines, "checkout -q -b", "a pull request's branch was made anew")
}
