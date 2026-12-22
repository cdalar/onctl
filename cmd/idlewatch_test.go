package cmd

import (
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"

	boxrun "github.com/cdalar/onctl/pkg/run"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// watched is an idle watch over one box, "b", that onctl made for an
// agent, on a clock of its own.
type watched struct {
	*idleWatcher
	clock  time.Time
	run    boxrun.Run
	state  string
	mine   bool
	paused []string
	err    error
}

func watch(status string) *watched {
	w := &watched{clock: time.Unix(1e9, 0), state: "running", mine: true,
		run: boxrun.Run{Box: "b", Status: status, Said: "t0"}}
	w.idleWatcher = &idleWatcher{
		boxes: func() ([]claudeVM, error) { return []claudeVM{{name: "b", state: w.state}}, nil },
		runs:  func() ([]boxrun.Run, error) { return []boxrun.Run{w.run}, nil },
		mine:  func(string) bool { return w.mine },
		pause: func(name string) error {
			if w.err != nil {
				return w.err
			}
			w.paused = append(w.paused, name)
			w.state = "paused"
			return nil
		},
		limit: func() (time.Duration, error) { return 10 * time.Minute, nil },
		now:   func() time.Time { return w.clock },
		log:   io.Discard,
	}
	return w
}

// minutes checks once a minute, n times.
func (w *watched) minutes(n int) (more bool) {
	for range n {
		more = w.check()
		w.clock = w.clock.Add(time.Minute)
	}
	return more
}

// A finished session is paused after ten minutes, not before, and then
// there's nothing left to watch.
func TestIdleWatchPauses(t *testing.T) {
	for _, status := range []string{"done", "idle", "failed", boxrun.Stopped} {
		w := watch(status)
		assert.True(t, w.minutes(10), status)
		assert.Empty(t, w.paused, "%s for nine minutes only", status)
		w.minutes(1)
		assert.Equal(t, []string{"b"}, w.paused, status)
		assert.False(t, w.minutes(1), "nothing runs any more: the watch ends")
	}
}

// Pausing one of these would stop work, hide a question, or freeze
// someone's terminal -- or it isn't known not to.
func TestIdleWatchLeavesAlone(t *testing.T) {
	for name, change := range map[string]func(w *watched){
		"working":             func(w *watched) { w.run.Status = "working" },
		"asking you":          func(w *watched) { w.run.Status = "blocked" },
		"being set up":        func(w *watched) { w.run.Status = boxrun.NotStarted },
		"tmux can't tell":     func(w *watched) { w.run.Status = "tmux" },
		"unknown status":      func(w *watched) { w.run.Status = "-" },
		"unreachable":         func(w *watched) { w.run = boxrun.Run{Box: "b", Err: "timeout"} },
		"a terminal open":     func(w *watched) { w.run.Attached = true },
		"another one working": func(w *watched) { w.run.OthersBusy = true },
		"a VM of your own":    func(w *watched) { w.mine = false },
	} {
		w := watch("done")
		change(w)
		w.minutes(30)
		assert.Empty(t, w.paused, name)
	}
}

// The ten minutes are in a row, and only those the watch saw: work in
// between starts them over even when it fell between two checks, and so
// does a host that slept.
func TestIdleWatchStartsOver(t *testing.T) {
	for name, interrupt := range map[string]func(w *watched){
		"worked for a minute": func(w *watched) { w.run.Status = "working"; w.minutes(1); w.run.Status = "done" },
		"worked in between":   func(w *watched) { w.run.Said = "t1" },
		"the host slept":      func(w *watched) { w.clock = w.clock.Add(8 * time.Hour) },
	} {
		w := watch("done")
		w.minutes(9)
		interrupt(w)
		w.minutes(10)
		assert.Empty(t, w.paused, name)
		w.minutes(1)
		assert.Equal(t, []string{"b"}, w.paused, name)
	}
}

// Someone who comes back between the check and the pause isn't cut off.
func TestIdleWatchAsksAgainBeforePausing(t *testing.T) {
	w := watch("done")
	w.minutes(10)
	asked, runs := 0, w.runs
	w.runs = func() ([]boxrun.Run, error) {
		if asked++; asked == 2 {
			w.run.Attached = true
		}
		return runs()
	}
	w.minutes(1)
	assert.Equal(t, 2, asked)
	assert.Empty(t, w.paused)
}

// A failed pause is tried again at the next check.
func TestIdleWatchRetries(t *testing.T) {
	w := watch("done")
	w.err = errors.New("disk full")
	assert.True(t, w.minutes(12))
	assert.Empty(t, w.paused)
	w.err = nil
	w.minutes(1)
	assert.Equal(t, []string{"b"}, w.paused)
}

// Switched off, or set to something unreadable, it pauses nothing and
// ends.
func TestIdleWatchSetting(t *testing.T) {
	for in, want := range map[string]time.Duration{"": 10 * time.Minute, "2h": 2 * time.Hour, "1m": time.Minute, "off": 0} {
		got, err := parseIdlePause(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for _, in := range []string{"10", "5s", "-10m", "soon"} {
		_, err := parseIdlePause(in)
		assert.Error(t, err, in)
	}
	w := watch("done")
	w.minutes(10)
	w.limit = func() (time.Duration, error) { return 0, nil }
	assert.False(t, w.minutes(1))
	w.limit = func() (time.Duration, error) { return parseIdlePause("soon") }
	assert.False(t, w.minutes(1))
	assert.Empty(t, w.paused)
}

// Only where a pause keeps the agent running in memory, on this host's own
// microVMs: elsewhere it would end the session's processes, or cost money.
func TestIdlePausesOnlyOnThisHost(t *testing.T) {
	assert.True(t, idlePauses("fc"))
	assert.True(t, idlePauses("ch"))
	for _, p := range []string{"ac", "aws", "hetzner", "boxes", ""} {
		assert.False(t, idlePauses(p), p)
	}
}

// Two onctls start two watches; one goes on.
func TestIdleWatchLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	unlock, ok, err := lockFile(path)
	require.NoError(t, err)
	require.True(t, ok)
	_, ok, err = lockFile(path)
	require.NoError(t, err)
	assert.False(t, ok)
	unlock()
	unlock, ok, err = lockFile(path)
	require.NoError(t, err)
	assert.True(t, ok)
	unlock()
}

// Settings refuses a value the watch couldn't read, and saves one it can.
func TestTUISettingsIdlePause(t *testing.T) {
	withAgentConfig(t)
	m := listed(t, tuiFixture(), 160, 40)
	next, _ := m.saveSetting(idlePauseKey, "soon")
	assert.Empty(t, agentFileSettings()[idlePauseKey])
	next, _ = next.(tuiModel).saveSetting(idlePauseKey, "30m")
	assert.Equal(t, "30m", agentFileSettings()[idlePauseKey])
	_, _ = next.(tuiModel).saveSetting(idlePauseKey, "")
	assert.Empty(t, agentFileSettings()[idlePauseKey], "empty is the default")
}
