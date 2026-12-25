package controlplane

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const webStatus = "dir=/root/web\nmux=tmux\nbranch=fix\norigin=https://github.com/acme/web\n"

// A box with a status stream is not asked over ssh: what it said last is
// its run, and something new is told at once (Changed), so the Board
// doesn't wait for its tick. When the stream ends the box is asked again.
func TestPolledRunsFromAStream(t *testing.T) {
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\n[ \"$1\" = -O ] && exit 0\nexit 255\n"), 0o755))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())

	box, host := net.Pipe()
	changed := make(chan struct{}, 8)
	streams := &Streams{
		Dial:    func(context.Context, string) (net.Conn, error) { return host, nil },
		Changed: func() { changed <- struct{}{} },
	}
	connect, connected := connecting()
	p := &Polled{
		Boxes: func(context.Context) ([]run.BoxInfo, error) {
			return []run.BoxInfo{{Name: "web", State: "running"}}, nil
		},
		Ours:    func(string) (string, bool) { return "acme/web", true },
		Connect: connect,
		Streams: streams,
	}
	said := func() {
		t.Helper()
		select {
		case <-changed:
		case <-time.After(5 * time.Second):
			t.Fatal("nothing was told")
		}
	}

	// Nothing heard yet: asked over ssh, this once.
	_, err := p.List(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"web"}, connected())

	_, err = box.Write([]byte(webStatus + run.StatusFrameEnd + "\n"))
	require.NoError(t, err)
	said()
	runs, err := p.List(t.Context())
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, "fix", runs[0].Branch)
	assert.Empty(t, runs[0].Err)
	assert.Equal(t, []string{"web"}, connected(), "not asked again")

	// The same again (the box repeats itself) is no news.
	_, err = box.Write([]byte(webStatus + run.StatusFrameEnd + "\n"))
	require.NoError(t, err)
	_, err = box.Write([]byte("dir=/root/web\nmux=tmux\nbranch=other\n" + run.StatusFrameEnd + "\n"))
	require.NoError(t, err)
	said()
	assert.Empty(t, changed)

	// The box is paused, or its listener gone: back to asking.
	require.NoError(t, box.Close())
	require.Eventually(t, func() bool { _, following := streamOf(streams, "web"); return !following }, 5*time.Second, 10*time.Millisecond)
}

func streamOf(s *Streams, name string) (*string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	said, ok := s.boxes[name]
	return said, ok
}

// A box with no listener (made before this, or not Firecracker) costs a
// failed dial and is asked over ssh, every time.
func TestStreamsWithoutAListener(t *testing.T) {
	var dials atomic.Int32
	s := &Streams{Dial: func(context.Context, string) (net.Conn, error) { dials.Add(1); return nil, errors.New("refused") }}
	_, ok := s.Latest("web")
	assert.False(t, ok)
	require.Eventually(t, func() bool { _, following := streamOf(s, "web"); return !following }, 5*time.Second, 10*time.Millisecond)
	_, ok = s.Latest("web")
	assert.False(t, ok)
	require.Eventually(t, func() bool { return dials.Load() == 2 }, 5*time.Second, 10*time.Millisecond, "tried again")
}
