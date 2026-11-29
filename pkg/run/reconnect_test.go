package run

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sshExiting puts an ssh on PATH that exits with the given codes in turn,
// one per call, then with the last one; `ssh -O exit` (Close) exits 0
// and doesn't count.
func sshExiting(t *testing.T, codes ...string) {
	bin, dir := t.TempDir(), t.TempDir()
	n, list := filepath.Join(dir, "n"), filepath.Join(dir, "codes")
	require.NoError(t, os.WriteFile(list, []byte(strings.Join(codes, "\n")+"\n"), 0o644))
	script := `#!/bin/sh
[ "$1" = -O ] && exit 0
i=$(( $(cat ` + n + ` 2>/dev/null || echo 0) + 1 )); echo $i >` + n + `
c=$(sed -n "${i}p" ` + list + `); [ -n "$c" ] || c=$(tail -n 1 ` + list + `)
exit $c
`
	require.NoError(t, os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o755))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	saved := []time.Duration{reconnectFirstDelay, reconnectMaxDelay}
	reconnectFirstDelay, reconnectMaxDelay = time.Millisecond, time.Millisecond
	t.Cleanup(func() { reconnectFirstDelay, reconnectMaxDelay = saved[0], saved[1] })
}

// ssh's own failure (255) is the connection dropping under the attach;
// any other exit -- detaching, quitting -- is the session ending, not an
// error.
func TestAttachTellsALostConnectionFromAnEnd(t *testing.T) {
	b := NewSSH("x", "root@x")
	sshExiting(t, "255")
	assert.ErrorIs(t, b.Attach(t.Context(), "tmux", nil, Stdio{}), ErrConnectionLost)
	sshExiting(t, "1")
	assert.NoError(t, b.Attach(t.Context(), "tmux", nil, Stdio{}))
}

// While the box can't be reached the run keeps trying; once it answers,
// it says whether the session is still there to attach to.
func TestAwaitBoxWaitsForTheBoxToAnswer(t *testing.T) {
	s := &Session{Name: "x", Box: NewSSH("x", "root@x"), Mux: Tmux{}}
	sshExiting(t, "255", "255", "0")
	running, err := s.awaitBox(t.Context())
	require.NoError(t, err)
	assert.True(t, running)

	sshExiting(t, "255", "1")
	running, err = s.awaitBox(t.Context())
	require.NoError(t, err)
	assert.False(t, running, "reached, and the session is gone")
}

// Ctrl-C (the context) stops the waiting.
func TestAwaitBoxStopsWhenCancelled(t *testing.T) {
	s := &Session{Name: "x", Box: NewSSH("x", "root@x"), Mux: Tmux{}}
	sshExiting(t, "255")
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := s.awaitBox(ctx)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

// A probe the context cuts short (its timeout, or Ctrl-C) never reached
// the box: ssh killed mid-connect is not the box answering "no session",
// which would end the run instead of trying again.
func TestReachableCutShortIsNotAnAnswer(t *testing.T) {
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\nsleep 5\nexit 255\n"), 0o755))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	running, err := NewSSH("x", "root@x").Reachable(ctx, "true")
	assert.False(t, running)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}
