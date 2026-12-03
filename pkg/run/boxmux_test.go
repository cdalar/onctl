package run

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sshWithTmux puts an ssh on PATH whose box has a tmux session running
// (any command naming tmux succeeds) when running is set, and nothing
// else.
func sshWithTmux(t *testing.T, running bool) {
	bin := t.TempDir()
	ok := "1"
	if running {
		ok = "0"
	}
	script := "#!/bin/sh\nfor a; do last=$a; done\ncase $last in *tmux*) exit " + ok + ";; esac\nexit 1\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o755))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
}

// A box from before the multiplexer record, with Claude still running in
// tmux there, is attached to in tmux -- not given a second Claude in
// herdr, the default now, beside it. Without such a session, or when
// --mux names one, the default (or the named one) stands.
func TestUseBoxMuxAttachesAnOldTmuxSession(t *testing.T) {
	box := NewSSH("x", "root@x")
	sshWithTmux(t, true)
	s := &Session{Dir: "/w/app", Mux: Herdr{}}
	require.NoError(t, s.useBoxMux(t.Context(), box, ""))
	assert.Equal(t, "tmux", s.Mux.Name())

	s = &Session{Dir: "/w/app", Mux: Herdr{}, o: Options{MuxSet: true}}
	require.NoError(t, s.useBoxMux(t.Context(), box, ""))
	assert.Equal(t, "herdr", s.Mux.Name(), "--mux herdr was asked for")

	sshWithTmux(t, false)
	s = &Session{Dir: "/w/app", Mux: Herdr{}}
	require.NoError(t, s.useBoxMux(t.Context(), box, ""))
	assert.Equal(t, "herdr", s.Mux.Name())
}
