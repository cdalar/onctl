package cmd

import (
	"bytes"
	"context"
	"errors"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"sync"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/backlog"
	"github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type noBoxes struct{}

func (noBoxes) List(context.Context, ...string) ([]boxesapi.VM, error) { return nil, nil }
func (noBoxes) Destroy(context.Context, string) error                  { return nil }

// fakeDispatch is a tui dispatcher on the backlog file at path whose
// runs only record their items: *token is the saved GitHub token.
type fakeDispatch struct {
	*tuiDispatch
	fmu      sync.Mutex // token and launched
	token    string
	launched []int
}

// ran is the items whose runs started, once n have.
func (f *fakeDispatch) ran(t *testing.T, n int) []int {
	t.Helper()
	var got []int
	require.Eventually(t, func() bool {
		f.fmu.Lock()
		defer f.fmu.Unlock()
		got = append([]int(nil), f.launched...)
		return len(got) >= n
	}, 5*time.Second, time.Millisecond, "runs started: %v", got)
	return got
}

// is reports whether the dispatcher is in state s.
func (f *fakeDispatch) is(s dispatchState) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state == s
}

func (f *fakeDispatch) setToken(token string) {
	f.fmu.Lock()
	defer f.fmu.Unlock()
	f.token = token
}

func newFakeDispatch(t *testing.T, path, token string) *fakeDispatch {
	f := &fakeDispatch{token: token}
	// Runs still being started record how they went in the backlog file:
	// they finish before the test's directory goes.
	t.Cleanup(func() {
		f.mu.Lock()
		d := f.d
		f.mu.Unlock()
		if d != nil {
			d.Release()
		}
	})
	f.tuiDispatch = &tuiDispatch{
		path: path, owner: "mac:1 (onctl tui)", every: time.Hour,
		token: func() (string, error) { f.fmu.Lock(); defer f.fmu.Unlock(); return f.token, nil },
		start: func(string) (*backlog.Dispatcher, error) {
			return &backlog.Dispatcher{Store: &backlog.Local{Path: path}, Path: path, Boxes: noBoxes{},
				Launch: func(_ context.Context, a backlog.Action) error {
					f.fmu.Lock()
					defer f.fmu.Unlock()
					f.launched = append(f.launched, a.Item)
					return nil
				}}, nil
		},
	}
	return f
}

func queueOne(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, backlog.Update(path, func(q *backlog.Backlog) error {
		q.Add("o/r", "fix the bug", "", 0, time.Now())
		return nil
	}))
}

// The tui runs dispatch's passes itself: a queued item's run starts with
// no `onctl backlog dispatch` anywhere, the claim is the tui's while it's
// open, and given up when it quits so a terminal dispatch can start.
func TestTUIDispatchRunsThePasses(t *testing.T) {
	path := backlogFile(t)
	queueOne(t, path)
	f := newFakeDispatch(t, path, "github_pat_0123456789abcdefghij")
	f.run()
	assert.Equal(t, 1, f.ran(t, 1)[0])
	events, state, _ := f.drain()
	assert.Equal(t, dispatchHere, state)
	assert.Contains(t, eventTexts(events), "#1: starting a code run")
	q, _ := backlog.Load(path)
	assert.Equal(t, f.owner, q.Loop, "the passes are the tui's while it's open")

	f.stop(&bytes.Buffer{})
	q, _ = backlog.Load(path)
	assert.Empty(t, q.Loop, "quitting gives the passes up at once, not LoopStale later")
}

// While another process runs the passes the tui only watches -- two
// would start every run twice -- and takes over once that one stops.
func TestTUIDispatchLeavesThePassesToAnother(t *testing.T) {
	path := backlogFile(t)
	queueOne(t, path)
	require.NoError(t, backlog.Update(path, func(q *backlog.Backlog) error {
		q.Claim("server:42", time.Now())
		return nil
	}))
	f := newFakeDispatch(t, path, "github_pat_0123456789abcdefghij")
	f.pass(t.Context())
	_, state, why := f.drain()
	assert.Equal(t, dispatchElsewhere, state)
	assert.Equal(t, "server:42", why)
	f.fmu.Lock()
	assert.Empty(t, f.launched)
	f.fmu.Unlock()

	// That dispatch stopped: the next pass is the tui's.
	require.NoError(t, backlog.Update(path, func(q *backlog.Backlog) error { q.Release("server:42"); return nil }))
	f.pass(t.Context())
	_, state, _ = f.drain()
	assert.Equal(t, dispatchHere, state)
	assert.Equal(t, []int{1}, f.ran(t, 1))
}

// Without the GitHub token runs keep on their boxes nothing starts --
// a run can't ask for it -- until it's given; one the passes can't be
// made with says why.
func TestTUIDispatchWaitsForTheToken(t *testing.T) {
	path := backlogFile(t)
	queueOne(t, path)
	f := newFakeDispatch(t, path, "")
	f.pass(t.Context())
	_, state, _ := f.drain()
	assert.Equal(t, dispatchNeedsToken, state)

	f.setToken("github_pat_0123456789abcdefghij") // as saveBacklogToken does
	f.pass(t.Context())
	_, state, _ = f.drain()
	assert.Equal(t, dispatchHere, state)
	assert.Equal(t, []int{1}, f.ran(t, 1))

	f = newFakeDispatch(t, path, "github_pat_0123456789abcdefghij")
	f.start = func(string) (*backlog.Dispatcher, error) {
		return nil, errors.New("no saved Claude token -- run onctl claude login first")
	}
	f.pass(t.Context())
	events, state, _ := f.drain()
	assert.Equal(t, dispatchCant, state)
	assert.Contains(t, eventTexts(events), "can't run the backlog here: no saved Claude token -- run onctl claude login first")
}

// :backlog says who runs the passes, shows what they did as they do it,
// and asks for the token they wait for -- once by itself, hidden as it's
// typed, saved so the next tui and dispatch have it.
func TestTUIBacklogDispatch(t *testing.T) {
	path := stubBacklogHere(t, &mergeForge{})
	queueOne(t, path)
	f := newFakeDispatch(t, path, "")
	oldSave := saveBacklogToken
	saveBacklogToken = func(token string) (string, error) {
		f.setToken(token)
		return "in ~/.onctl/backlog/github-token", nil
	}
	t.Cleanup(func() { saveBacklogToken = oldSave })
	f.run()
	t.Cleanup(func() { f.stop(&bytes.Buffer{}) })
	require.Eventually(t, func() bool { return f.is(dispatchNeedsToken) }, time.Second, time.Millisecond)

	old := tuiFlashFor
	tuiFlashFor = time.Millisecond
	t.Cleanup(func() { tuiFlashFor = old })
	m := listed(t, tuiFixture(), 160, 40)
	m.disp = f.tuiDispatch
	m = deliver(t, m, m.openView(backlogView))
	m.gotDispatch()
	require.True(t, m.tasking, "asked for the token the passes wait for")
	assert.Equal(t, taskForToken, m.taskFor)
	// Asked in a dialog over :backlog, like every other question.
	assert.Contains(t, m.View(), "GitHub token")
	assert.Contains(t, m.View(), "<esc> cancel")
	m = typeIn(t, m, "github_pat_0123456789abcdefghij")
	assert.NotContains(t, m.View(), "github_pat_", "the token isn't shown as it's typed")
	m, cmd := press(t, m, "enter")
	m = deliver(t, m, cmd)
	assert.Contains(t, m.flash, "saved the GitHub token in ~/.onctl/backlog/github-token")

	// Given, the passes start at once: the run, flashed on :backlog.
	f.ran(t, 1)
	require.Eventually(t, func() bool { return f.is(dispatchHere) }, time.Second, time.Millisecond)
	m.gotDispatch()
	assert.Contains(t, m.flash, "#1: starting a code run")
	assert.Contains(t, m.View(), "dispatching here")
	m.gotDispatch()
	assert.False(t, m.tasking, "asked once by itself: t asks again")

	m, _ = press(t, m, "l")
	assert.Equal(t, "dispatch", m.top().title)
	assert.Contains(t, strings.Join(m.top().lines, "\n"), "running the backlog's passes here")
}

func backlogFile(t *testing.T) string { return t.TempDir() + "/backlog.json" }

func eventTexts(events []backlog.Event) string {
	var s []string
	for _, e := range events {
		s = append(s, e.Text)
	}
	return strings.Join(s, "\n")
}

// A long task must wrap onto further lines inside the dialog, not grow
// sideways past it: the whole prompt stays visible while it is typed.
func TestTaskInputWrapsLongText(t *testing.T) {
	m := newTUI(nil)
	m.task.SetValue(strings.Repeat("word ", 40))
	m.task.CursorEnd()
	lines := m.taskInputLines(30)
	if len(lines) < 5 {
		t.Fatalf("want the text wrapped over several lines, got %d: %q", len(lines), lines)
	}
	for _, l := range lines {
		if w := lipgloss.Width(l); w > 32 {
			t.Errorf("line %q is %d wide, want <= 32", l, w)
		}
	}
}
