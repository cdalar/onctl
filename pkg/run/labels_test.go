package run

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// specBoxes records the spec Open was given.
type specBoxes struct{ spec BoxSpec }

func (b *specBoxes) Open(_ context.Context, name string, spec BoxSpec, _ bool) (*SSH, bool, error) {
	b.spec = spec
	return NewSSH(name, "root@"+name), true, nil
}
func (b *specBoxes) Destroy(context.Context, string) error   { return nil }
func (b *specBoxes) List(context.Context) ([]BoxInfo, error) { return nil, nil }

// A box made for a run says what runs there, in the labels boxctl-cli
// sets too: ls, the server and Runs read them instead of connecting to
// every box. Its kind is the run's -- an ephemeral run's own box, the
// project's kept one, or repositories cloned from GitHub -- and a label
// the CLI gave is kept as it is.
func TestOpenLabelsTheBox(t *testing.T) {
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\necho copy\n"), 0o755))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	dir := t.TempDir()
	runIn(t, dir, "git", "init", "-q")
	runIn(t, dir, "git", "remote", "add", "origin", "https://github.com/acme/api.git")
	write(t, filepath.Join(dir, "a.txt"), "a")
	runIn(t, dir, "git", "add", ".")
	runIn(t, dir, "git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "a")

	open := func(o Options) map[string]string {
		t.Helper()
		b := &specBoxes{}
		o.Mux, o.Agent = Tmux{}, Claude
		_, err := Open(t.Context(), b, o)
		require.NoError(t, err)
		return b.spec.Labels
	}
	assert.Equal(t, map[string]string{LabelRun: RunSession, LabelAgent: "claude", LabelProject: dir, LabelRepo: "acme/api", LabelBranch: "onctl/x"},
		open(Options{Dir: dir, Branch: "onctl/x", Ephemeral: true, Create: true}))
	assert.Equal(t, RunBox, open(Options{Dir: dir, Create: true})[LabelRun])
	repo := open(Options{Repos: []string{"acme/api", "acme/web"}, Branch: "onctl/y", Create: true})
	assert.Equal(t, map[string]string{LabelRun: RunRepo, LabelAgent: "claude", LabelRepo: "acme/api,acme/web", LabelBranch: "onctl/y"}, repo)
	assert.Equal(t, map[string]string{"mine": "1"}, open(Options{Dir: dir, Create: true, Spec: BoxSpec{Labels: map[string]string{"mine": "1"}}}))
	plain := t.TempDir()
	assert.NotContains(t, open(Options{Dir: plain, Branch: "onctl/z", Create: true, Force: true}), LabelBranch,
		"a copied project is on its own branch, not the one a clone would get")
}

// The server keeps a label's value up to 255 characters: a longer one
// is left out rather than refused with the box.
func TestRunLabelsLeaveOutWhatsTooLong(t *testing.T) {
	long := "/" + strings.Repeat("p", maxLabel)
	got := RunLabels(RunBox, "claude", long, nil, "")
	assert.NotContains(t, got, LabelProject)
	assert.NotContains(t, got, LabelRepo, "no repository is no label, not an empty one")
}
