package run

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNewlyWaiting(t *testing.T) {
	blocked := Run{Box: "a", Status: "blocked"}
	done := Run{Box: "a", Status: "done"}
	working := Run{Box: "a", Status: "working"}

	// Opening the view must not fire a notification for every run
	// that was already waiting: you'd be told what you can see.
	assert.Empty(t, NewlyWaiting(nil, []Run{blocked}))

	// The point of the view: Claude went from working to asking you.
	assert.Equal(t, []Run{blocked}, NewlyWaiting(map[string]string{"a": "working"}, []Run{blocked}))

	// Still blocked on the next poll is the same question: one
	// notification per wait, not one every ten seconds.
	assert.Empty(t, NewlyWaiting(map[string]string{"a": "blocked"}, []Run{blocked}))

	// Answering a permission and Claude then finishing is a new reason
	// to come back.
	assert.Equal(t, []Run{done}, NewlyWaiting(map[string]string{"a": "blocked"}, []Run{done}))

	// Back to work needs nothing from you.
	assert.Empty(t, NewlyWaiting(map[string]string{"a": "blocked"}, []Run{working}))

	// A run started after the view opened that is already waiting
	// by its first poll still needs you.
	assert.Equal(t, []Run{blocked}, NewlyWaiting(map[string]string{}, []Run{blocked}))
}

func TestParseRunStatus(t *testing.T) {
	// A box without a project isn't a run, whatever runs on it.
	_, ok := ParseStatus("plain", "")
	assert.False(t, ok)

	herdr := `{"result":{"workspaces":[{"label":"claude-other","agent_status":"working","workspace_id":"w2"},{"label":"claude","agent_status":"blocked","workspace_id":"w1"}]}}`
	out := strings.Join([]string{
		"dir=/root/onctl", "mux=herdr", "origin=https://github.com/cdalar/onctl.git",
		"branch=onctl/a1b2c3", "pr=https://github.com/cdalar/onctl/pull/7", "herdr=" + herdr,
	}, "\n")
	s, ok := ParseStatus("onctl-fix-x-1a2b", out)
	assert.True(t, ok)
	// The status is the main session's, not another workspace's on the
	// same box: that's the Claude this row starts and attaches to.
	assert.Equal(t, Run{
		Box: "onctl-fix-x-1a2b", Repo: "cdalar/onctl", Dir: "/root/onctl", Branch: "onctl/a1b2c3",
		Mux: "herdr", Status: "blocked", PR: "https://github.com/cdalar/onctl/pull/7", OthersBusy: true,
	}, s)

	// Claude exited: its workspace is gone, and the row must not keep
	// showing it as working.
	s, _ = ParseStatus("b", "dir=/root/x\nmux=herdr\nherdr="+`{"result":{"workspaces":[]}}`)
	assert.Equal(t, "stopped", s.Status)

	// tmux can't tell what Claude is doing, so such a box never claims
	// to be waiting (and never notifies).
	s, _ = ParseStatus("c", "dir=/root/x\nmux=tmux")
	assert.Equal(t, "tmux", s.Status)
	assert.False(t, s.Waiting())
}

func TestOriginRepo(t *testing.T) {
	for _, url := range []string{"git@github.com:o/r.git", "https://github.com/o/r.git", "ssh://git@github.com/o/r"} {
		assert.Equal(t, "o/r", originRepo(url), url)
	}
	assert.Equal(t, "", originRepo(""))
}

// A box whose runs haven't started yet (no multiplexer recorded) says
// so rather than looking stopped.
func TestParseRunStatusNotStarted(t *testing.T) {
	s, ok := ParseStatus("b", "dir=/root/x")
	assert.True(t, ok)
	assert.Equal(t, "not started", s.Status)
}

// What decides whether a box may be paused, beside the main agent's own
// status: a pause freezes every session on it, and whoever is typing there.
func TestParseStatusWhoElseIsThere(t *testing.T) {
	ws := func(label, status string) string {
		return `{"label":"` + label + `","agent_status":"` + status + `"}`
	}
	for _, tc := range []struct {
		name, mux, extra string
		workspaces       []string
		attached, busy   bool
	}{
		{"the main one alone", "herdr", "tty=0", []string{ws("claude", "working")}, false, false},
		{"another working", "herdr", "tty=0", []string{ws("claude", "done"), ws("claude-x", "working")}, false, true},
		{"another asking", "herdr", "tty=0", []string{ws("claude", "done"), ws("claude-x", "blocked")}, false, true},
		{"another herdr knows nothing of", "herdr", "tty=0", []string{ws("claude", "done"), ws("claude-x", "unknown")}, false, true},
		{"another done", "herdr", "tty=0", []string{ws("claude", "idle"), ws("claude-x", "done")}, false, false},
		{"the main one gone, another working", "herdr", "tty=0", []string{ws("claude-x", "working")}, false, true},
		{"a terminal open", "herdr", "tty=1", []string{ws("claude", "done")}, true, false},
		{"tmux, one session", "tmux", "tty=0\nsessions=1", nil, false, false},
		{"tmux, two", "tmux", "tty=0\nsessions=2", nil, false, true},
	} {
		s, ok := ParseStatus("b", "dir=/root/x\nmux="+tc.mux+"\n"+tc.extra+"\nherdr="+`{"result":{"workspaces":[`+strings.Join(tc.workspaces, ",")+`]}}`)
		assert.True(t, ok, tc.name)
		assert.Equal(t, tc.attached, s.Attached, tc.name)
		assert.Equal(t, tc.busy, s.OthersBusy, tc.name)
	}
}
