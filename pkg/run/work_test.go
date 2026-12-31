package run

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// workRepos is a GitHub stand-in (a bare origin) and a box's clone of it
// on a branch of its own, as CloneScript makes one.
func workRepos(t *testing.T) (origin, box string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	origin = filepath.Join(t.TempDir(), "origin.git")
	seed := t.TempDir()
	runIn(t, seed, "git", "init", "-q", "-b", "main")
	runIn(t, seed, "git", "config", "user.name", "Box User")
	runIn(t, seed, "git", "config", "user.email", "box@example.com")
	write(t, filepath.Join(seed, "a.txt"), "a")
	write(t, filepath.Join(seed, "gone.txt"), "to be deleted")
	runIn(t, seed, "git", "add", "-A")
	runIn(t, seed, "git", "commit", "-qm", "init")
	runIn(t, seed, "git", "clone", "-q", "--bare", seed, origin)
	box = filepath.Join(t.TempDir(), "r")
	sh(t, CloneScript(origin, box, "onctl/1a2b3c"))
	runIn(t, box, "git", "config", "user.name", "Box User")
	runIn(t, box, "git", "config", "user.email", "box@example.com")
	return origin, box
}

// What the agent had on its box -- commits it hadn't pushed, and changes
// it hadn't committed, on the branch it was on -- is on the new box as it
// was: the same branch by name, the same commits, the same working tree
// with the changes uncommitted again. A pushed commit isn't carried, it
// is on origin; what the box's clone is called doesn't matter either.
func TestSaveAndRestoreWorkPutsTheTreeBack(t *testing.T) {
	origin, box := workRepos(t)
	write(t, filepath.Join(box, "a.txt"), "a, pushed")
	runIn(t, box, "git", "commit", "-qam", "pushed")
	runIn(t, box, "git", "push", "-q", "-u", "origin", "onctl/1a2b3c")
	write(t, filepath.Join(box, "b.txt"), "b")
	runIn(t, box, "git", "add", "b.txt")
	runIn(t, box, "git", "commit", "-qm", "not pushed")
	head := gitOut(t, box, "rev-parse", "HEAD")
	write(t, filepath.Join(box, "b.txt"), "b, edited")
	write(t, filepath.Join(box, "new.txt"), "new")
	require.NoError(t, os.Remove(filepath.Join(box, "gone.txt")))

	assert.NotEqual(t, "0", sh(t, "( "+saveWorkScript(box)+" ) | wc -c | tr -d ' '"), "a bundle came out")
	// The box is as it was: still on its branch, its changes uncommitted.
	assert.Equal(t, "onctl/1a2b3c", gitOut(t, box, "branch", "--show-current"))
	assert.Equal(t, head, gitOut(t, box, "rev-parse", "HEAD"))
	assert.Contains(t, gitOut(t, box, "status", "--porcelain"), "?? new.txt")

	fresh := filepath.Join(t.TempDir(), "r")
	sh(t, CloneScript(origin, fresh, "onctl/9z8y7x"))
	runIn(t, fresh, "git", "fetch", "-q", "origin") // as Session.restoreWork does: the pushed commit isn't in a clone of main
	out := sh(t, "( "+saveWorkScript(box)+" ) | sh -c "+ShellQuote(restoreWorkScript(fresh)))
	assert.Equal(t, "onctl/1a2b3c", out, "the branch it was on, said back")
	assert.Equal(t, "onctl/1a2b3c", gitOut(t, fresh, "branch", "--show-current"))
	assert.Equal(t, head, gitOut(t, fresh, "rev-parse", "HEAD"), "the unpushed commit is HEAD again")
	assert.Equal(t, "b, edited", read(t, filepath.Join(fresh, "b.txt")))
	assert.Equal(t, "new", read(t, filepath.Join(fresh, "new.txt")))
	assert.NoFileExists(t, filepath.Join(fresh, "gone.txt"), "a deleted file stays deleted")
	st := gitOut(t, fresh, "status", "--porcelain")
	assert.Contains(t, st, "M b.txt")
	assert.Contains(t, st, "?? new.txt")
	assert.Contains(t, st, " D gone.txt")
	assert.Empty(t, gitOut(t, fresh, "for-each-ref", "refs/onctl/"), "nothing of the bundle's own is left behind")
	assert.Equal(t, "1", gitOut(t, fresh, "rev-list", "--count", "HEAD", "--not", "--remotes=origin"), "only the unpushed commit is new")
}

// A box whose work is all pushed has nothing to keep, and says so with
// nothing: the bundle kept from an earlier turn would put the tree back
// to before the push.
func TestSaveWorkWritesNothingWhenAllIsPushed(t *testing.T) {
	_, box := workRepos(t)
	assert.Equal(t, "0", sh(t, "( "+saveWorkScript(box)+" ) | wc -c | tr -d ' '"), "a fresh clone")
	write(t, filepath.Join(box, "a.txt"), "a, pushed")
	runIn(t, box, "git", "commit", "-qam", "pushed")
	runIn(t, box, "git", "push", "-q", "-u", "origin", "onctl/1a2b3c")
	assert.Equal(t, "0", sh(t, "( "+saveWorkScript(box)+" ) | wc -c | tr -d ' '"))
	// A directory that isn't a clone, likewise.
	assert.Equal(t, "0", sh(t, "( "+saveWorkScript(filepath.Join(t.TempDir(), "none"))+" ) | wc -c | tr -d ' '"))
}

// SaveWork keeps a box's bundle in place of the one before, and takes it
// away once the box has nothing unpushed; what it couldn't copy leaves
// the last bundle where it was. The ssh here is a shell on this machine.
func TestSaveWorkKeepsTheLastGoodBundle(t *testing.T) {
	_, box := workRepos(t)
	sshLocal(t)
	dir := filepath.Join(t.TempDir(), "work")
	write(t, filepath.Join(box, "new.txt"), "new")
	require.NoError(t, SaveWork(t.Context(), NewSSH("b", "root@b"), dir, []string{box}))
	assert.True(t, HasWork(dir))
	before, err := os.ReadFile(filepath.Join(dir, "r.bundle"))
	require.NoError(t, err)

	// The copy fails: the bundle from before stays.
	err = SaveWork(t.Context(), NewSSH("b", "root@b"), dir, []string{box + "-not-there/x"})
	require.NoError(t, err, "a directory that isn't a clone is nothing to save")
	assert.True(t, HasWork(dir), "r.bundle is for another clone")
	t.Setenv("SSH_LOCAL_FAIL", "1")
	assert.Error(t, SaveWork(t.Context(), NewSSH("b", "root@b"), dir, []string{box}))
	after, _ := os.ReadFile(filepath.Join(dir, "r.bundle"))
	assert.Equal(t, before, after)
	t.Setenv("SSH_LOCAL_FAIL", "")

	// Everything is committed and pushed: nothing to keep any more.
	runIn(t, box, "git", "add", "-A")
	runIn(t, box, "git", "commit", "-qm", "all of it")
	runIn(t, box, "git", "push", "-q", "-u", "origin", "onctl/1a2b3c")
	require.NoError(t, SaveWork(t.Context(), NewSSH("b", "root@b"), dir, []string{box}))
	assert.False(t, HasWork(dir))
}

// sshLocal puts an ssh on PATH that runs the remote command here, in a
// shell, with its stdin and stdout: the box is this machine. With
// SSH_LOCAL_FAIL set it fails instead, as a box that can't be reached.
func sshLocal(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	script := "#!/bin/sh\n[ \"$1\" = -O ] && exit 0\n[ -z \"$SSH_LOCAL_FAIL\" ] || exit 255\nfor a; do last=$a; done\nexec sh -c \"$last\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o755))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

// RestoreWork puts each clone's bundle back where there is one, and a
// clone without is left alone; it says what it did.
func TestRestoreWorkSkipsClonesWithoutABundle(t *testing.T) {
	origin, box := workRepos(t)
	sshLocal(t)
	write(t, filepath.Join(box, "new.txt"), "new")
	dir := filepath.Join(t.TempDir(), "work")
	require.NoError(t, SaveWork(t.Context(), NewSSH("b", "root@b"), dir, []string{box}))

	fresh := filepath.Join(t.TempDir(), "r")
	sh(t, CloneScript(origin, fresh, "onctl/9z8y7x"))
	other := filepath.Join(t.TempDir(), "other")
	var progress strings.Builder
	require.NoError(t, RestoreWork(t.Context(), NewSSH("b", "root@b"), dir, []string{other, fresh}, &progress))
	assert.Equal(t, "new", read(t, filepath.Join(fresh, "new.txt")))
	assert.NoDirExists(t, other)
	assert.Contains(t, progress.String(), "on branch onctl/1a2b3c")

	// A bundle that can't be put back is the error, said with where.
	broken := filepath.Join(t.TempDir(), "r")
	require.NoError(t, os.MkdirAll(broken, 0o755))
	err := RestoreWork(t.Context(), NewSSH("b", "root@b"), dir, []string{broken}, &progress)
	require.Error(t, err)
	assert.Contains(t, err.Error(), broken)
}

// A run given work (Options.Work) puts it back once the repository is
// cloned, and not on a box that has the project already: that clone is
// the agent's own, with its work in it.
func TestPrepareRestoresWorkAfterTheClone(t *testing.T) {
	for _, tc := range []struct {
		name      string
		needsCopy bool
		restored  bool
	}{{"cloned", true, true}, {"already there", false, false}} {
		t.Run(tc.name, func(t *testing.T) {
			logged := sshLogging(t)
			work := t.TempDir()
			write(t, filepath.Join(work, "r.bundle"), "# v2 git bundle\n")
			// No Progress: Prepare's setup goroutines write to it at once,
			// which a test's writer isn't for. What is said is RestoreWork's
			// test's.
			s := &Session{o: Options{GitHub: GitHubOff, Repos: []string{"o/r"}, Branch: "onctl/1a2b3c", Work: work},
				boxes: &ServiceBoxes{}, Name: "b", Dir: "/root/r", RepoDirs: []string{"/root/r"}, NeedsCopy: tc.needsCopy, Box: NewSSH("b", "root@b"), Mux: Tmux{}}
			require.NoError(t, s.Prepare(t.Context()))
			lines := logged()
			clone := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "git clone") })
			restore := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "git bundle verify") })
			fetch := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "fetch -q origin") })
			if !tc.restored {
				assert.Equal(t, -1, restore, "%v", lines)
				return
			}
			require.GreaterOrEqual(t, clone, 0, "%v", lines)
			assert.Greater(t, fetch, clone, "origin is fetched into the clone first: %v", lines)
			assert.Greater(t, restore, fetch, "the work lands on the clone: %v", lines)
		})
	}
}
