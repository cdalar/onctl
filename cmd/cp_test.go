package cmd

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseCp(t *testing.T) {
	ok := []struct {
		src, dst string
		r        bool
		want     cpPlan
	}{
		{"web:/etc/hosts", "./hosts", false, cpPlan{box: "web", remote: "/etc/hosts", local: "./hosts"}},
		{"./a", "web:/tmp/a", true, cpPlan{box: "web", remote: "/tmp/a", local: "./a", upload: true, recursive: true}},
		{"./a:b", "box:x", false, cpPlan{box: "box", remote: "x", local: "./a:b", upload: true}},
	}
	for _, c := range ok {
		got, err := parseCp(c.src, c.dst, c.r)
		require.NoError(t, err, "%s %s", c.src, c.dst)
		assert.Equal(t, c.want, *got, "%s %s", c.src, c.dst)
	}
	_, err := parseCp("x:/a", "y:/b", false)
	assert.ErrorContains(t, err, "both sides")
	_, err = parseCp("./a", "./b", false)
	assert.ErrorContains(t, err, "neither side")
}

// A local path must never be mistaken for a box: a "/" before the first
// colon, or a Windows drive on Windows, keeps it local.
func TestSplitBoxPath(t *testing.T) {
	cases := []struct {
		in      string
		windows bool
		box     string // "" means local
	}{
		{`C:\out`, true, ""}, {"C:/out", true, ""}, {"C:", true, ""}, {"c:rel", true, "c"},
		{`C:\out`, false, "C"}, {"C:/out", false, "C"}, // on Unix a box can be named C
		{"foo:", false, ""}, {"./a:b", false, ""}, {"/tmp/a:b", false, ""}, {"a:b", false, "a"}, {"web:/x", false, "web"}, {":x", false, ""}, {"plain", false, ""},
	}
	for _, c := range cases {
		box, _, remote := splitBoxPath(c.in, c.windows)
		assert.Equal(t, c.box != "", remote, "%q windows=%v", c.in, c.windows)
		assert.Equal(t, c.box, box, "%q windows=%v", c.in, c.windows)
	}
}

// cpFakeSSH puts a fake ssh on PATH that answers "test -d P" by looking in
// $FAKE_ROOT/P, for the checks that don't need a real copy.
func cpFakeSSH(t *testing.T, root string) {
	t.Helper()
	dir := t.TempDir()
	ssh := `#!/bin/sh
for a in "$@"; do last="$a"; done
case "$last" in
  "test -d "*) p="${last#test -d }"; p="${p#\'}"; p="${p%\'}"; [ -d "$FAKE_ROOT$p" ] ;;
esac
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ssh"), []byte(ssh), 0o755))
	if p, err := exec.LookPath("sh"); err == nil {
		_ = os.Symlink(p, filepath.Join(dir, "sh"))
	}
	t.Setenv("PATH", dir)
	t.Setenv("FAKE_ROOT", root)
}

func cpTestBox() *boxSSH { return boxrun.NewSSH("web", "root@web") }

// A directory copied without -r would make scp fail halfway with a cryptic
// message, so either direction is refused up front, naming -r.
func TestCopyDirectoryNeedsR(t *testing.T) {
	root := t.TempDir()
	cpFakeSSH(t, root)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "d"), 0o755))

	p, _ := parseCp("web:/d", t.TempDir(), false)
	err := p.run(context.Background(), cpTestBox())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "-r")

	p, _ = parseCp(t.TempDir(), "web:/d", false)
	err = p.run(context.Background(), cpTestBox())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "-r")
}

// The scp command line carries the box's own ssh options, so the copy
// reaches the box the way onctl ssh does; a name that scp could read as an
// option or a host stays a path.
func TestScpArgs(t *testing.T) {
	b := boxrun.NewSSH("x", "-F", "/dev/null", "-o", "ProxyCommand=a b", "root@web")
	pre := []string{"-o", "BatchMode=yes", "-F", "/dev/null", "-o", "ProxyCommand=a b"}
	cases := []struct {
		p       cpPlan
		quiet   bool
		windows bool
		tail    []string
	}{
		{cpPlan{remote: "/r/a b", local: "-v"}, true, false, []string{"-q", "--", "root@web:/r/a b", "./-v"}},
		{cpPlan{remote: "/r", local: "-oProxyCommand=x", upload: true, recursive: true}, false, false, []string{"-r", "--", "./-oProxyCommand=x", "root@web:/r"}},
		{cpPlan{remote: "/r", local: "foo:", upload: true}, false, false, []string{"--", "./foo:", "root@web:/r"}},
		{cpPlan{remote: "/r", local: "a:b"}, false, false, []string{"--", "root@web:/r", "./a:b"}},
		{cpPlan{remote: "/r", local: "/tmp/a:b"}, false, false, []string{"--", "root@web:/r", "/tmp/a:b"}},
		{cpPlan{remote: "/r", local: `C:\out`}, false, true, []string{"--", "root@web:/r", `C:\out`}},
	}
	for _, c := range cases {
		want := append(append([]string{}, pre...), c.tail...)
		got := scpArgs(b, &c.p, c.quiet, c.windows)
		assert.True(t, reflect.DeepEqual(got, want), "%+v:\n got %q\nwant %q", c.p, got, want)
	}
}

// A typo like "foo:bar" for a local file looks like a box that isn't
// there; the error says how to write a local name.
func TestCpNoBoxHintsAtLocalPath(t *testing.T) {
	orig := cpOpenBox
	t.Cleanup(func() { cpOpenBox = orig })
	cpOpenBox = func(context.Context, string) (*boxSSH, error) {
		return nil, fmt.Errorf("no box ghost: %w", boxrun.ErrNoBox)
	}
	cpRecursive = false
	err := cpCmd.RunE(cpCmd, []string{"ghost:/x", t.TempDir()})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write ./ghost:/x")
}

func cpSumTree(t *testing.T, dir string) map[string][sha256.Size]byte {
	t.Helper()
	out := map[string][sha256.Size]byte{}
	require.NoError(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		out[rel] = sha256.Sum256(b)
		return nil
	}))
	return out
}
