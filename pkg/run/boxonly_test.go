package run

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// boxHolding is Boxes whose box answers the project check with the
// project it holds (through an ssh on PATH that prints it).
type boxHolding struct{}

func (boxHolding) Open(context.Context, string, BoxSpec, bool) (*SSH, bool, error) {
	return NewSSH("b", "root@b"), false, nil
}
func (boxHolding) Destroy(context.Context, string) error   { return nil }
func (boxHolding) List(context.Context) ([]BoxInfo, error) { return nil, nil }

func sshHolding(t *testing.T, project string) {
	bin := t.TempDir()
	script := "#!/bin/sh\n[ \"$1\" = -O ] && exit 0\nprintf 'other %s\\n' '" + project + "'\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o755))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
}

// A --repo box's clone exists only on the box, so `--box <it>` from any
// directory here means that project. Another project here's box is
// still refused, and so is a box-only project when --project names a
// different one.
func TestOpenTakesABoxOnlyProjectWithBox(t *testing.T) {
	sshHolding(t, "/root/app")
	s, err := Open(t.Context(), boxHolding{}, Options{Dir: "/Users/me/elsewhere", Box: "b", Mux: Tmux{}, MuxSet: true})
	require.NoError(t, err)
	assert.Equal(t, "/root/app", s.Dir)
	assert.False(t, s.NeedsCopy)

	_, err = Open(t.Context(), boxHolding{}, Options{Dir: "/Users/me/elsewhere", DirSet: true, Box: "b", Mux: Tmux{}, MuxSet: true})
	var other *OtherProjectError
	require.ErrorAs(t, err, &other)

	sshHolding(t, "/Users/me/app")
	_, err = Open(t.Context(), boxHolding{}, Options{Dir: "/Users/me/elsewhere", Box: "b", Mux: Tmux{}, MuxSet: true})
	require.ErrorAs(t, err, &other)
	assert.Contains(t, err.Error(), "b holds /Users/me/app, not /Users/me/elsewhere")
}
