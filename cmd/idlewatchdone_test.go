package cmd

import (
	"errors"
	"io"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/board"
	boxrun "github.com/cdalar/onctl/pkg/run"

	"github.com/stretchr/testify/assert"
)

// doneWatch is an idle watch on a provider that doesn't pause (ac), over
// the Board's tasks and the boxes named, all running and onctl's.
type doneWatch struct {
	*idleWatcher
	clock   time.Time
	tasks   []*board.Task
	boxes   []string
	runs    []boxrun.Run
	deleted []string
	err     error
}

func watchDone(boxes []string, tasks ...*board.Task) *doneWatch {
	w := &doneWatch{clock: time.Unix(1e9, 0), tasks: tasks, boxes: boxes}
	w.idleWatcher = &idleWatcher{
		boxes: func() ([]claudeVM, error) {
			var out []claudeVM
			for _, b := range w.boxes {
				out = append(out, claudeVM{name: b, state: "running"})
			}
			return out, nil
		},
		runs:  func() ([]boxrun.Run, error) { return w.runs, nil },
		mine:  func(name string) bool { return name != "someone-elses" },
		now:   func() time.Time { return w.clock },
		log:   io.Discard,
		tasks: func() ([]*board.Task, error) { return w.tasks, nil },
		doneNow: func(id int, now time.Time) error {
			for _, t := range w.tasks {
				if t.ID == id {
					t.Done = now
				}
			}
			return nil
		},
		destroy: func(name string) error {
			if w.err != nil {
				return w.err
			}
			w.deleted = append(w.deleted, name)
			for i, b := range w.boxes {
				if b == name {
					w.boxes = append(w.boxes[:i], w.boxes[i+1:]...)
					break
				}
			}
			return nil
		},
	}
	return w
}

// Six boxes of done tasks held 40 GB of a 32 GB Mac's memory overnight,
// as only the tui deleted them and it was closed. The watch deletes a
// done task's box after the same 30 minutes, with no tui: not before,
// not while its agent is at work, and not a box onctl didn't make.
func TestIdleWatchDeletesDoneTasksBoxes(t *testing.T) {
	now := time.Unix(1e9, 0)
	w := watchDone([]string{"old", "fresh", "busy", "someone-elses", "doing"},
		&board.Task{ID: 1, State: board.Done, Box: "old", Done: now.Add(-31 * time.Minute)},
		&board.Task{ID: 2, State: board.Done, Box: "fresh", Done: now.Add(-5 * time.Minute)},
		&board.Task{ID: 3, State: board.Done, Box: "busy", Done: now.Add(-31 * time.Minute)},
		&board.Task{ID: 4, State: board.Done, Box: "someone-elses", Done: now.Add(-31 * time.Minute)},
		&board.Task{ID: 5, State: board.Active, Box: "doing"},
		&board.Task{ID: 6, State: board.Done, Box: "gone", Done: now.Add(-31 * time.Minute)},
	)
	w.runs = []boxrun.Run{{Box: "old", Status: "done"}, {Box: "busy", Status: "working"}}

	assert.True(t, w.check(), "tasks still have boxes here")
	assert.Equal(t, []string{"old"}, w.deleted)

	w.clock = w.clock.Add(25 * time.Minute)
	w.runs = []boxrun.Run{{Box: "busy", Status: "done"}}
	assert.True(t, w.check())
	assert.Equal(t, []string{"old", "fresh", "busy"}, w.deleted, "the 30 minutes of one are up, and the agent of the other stopped")
}

// The 30 minutes are for work that is only on the box. A box with
// nothing to lose -- all pushed, no terminal on it -- holds memory for
// nothing meanwhile, so it goes as soon as its task is done; one with
// unpushed work, an open terminal, or that didn't answer keeps its time.
func TestIdleWatchDeletesAPushedDoneBoxAtOnce(t *testing.T) {
	now := time.Unix(1e9, 0)
	just := now.Add(-time.Minute)
	w := watchDone([]string{"pushed", "dirty", "attached", "busy", "silent", "unreachable"},
		&board.Task{ID: 1, State: board.Done, Box: "pushed", Done: just},
		&board.Task{ID: 2, State: board.Done, Box: "dirty", Done: just},
		&board.Task{ID: 3, State: board.Done, Box: "attached", Done: just},
		&board.Task{ID: 4, State: board.Done, Box: "busy", Done: just},
		&board.Task{ID: 5, State: board.Done, Box: "silent", Done: just},
		&board.Task{ID: 6, State: board.Done, Box: "unreachable", Done: just},
	)
	w.runs = []boxrun.Run{
		{Box: "pushed", Status: "done", Pushed: true},
		{Box: "dirty", Status: "done"},
		{Box: "attached", Status: "done", Pushed: true, Attached: true},
		{Box: "busy", Status: "working", Pushed: true},
		{Box: "unreachable", Pushed: true, Err: "ssh: no route"},
	}
	assert.True(t, w.check())
	assert.Equal(t, []string{"pushed"}, w.deleted)

	// The others still go when their 30 minutes are up.
	w.clock = w.clock.Add(doneBoxKeep)
	w.runs = []boxrun.Run{{Box: "dirty", Status: "done"}}
	w.check()
	assert.Contains(t, w.deleted, "dirty")
}

// A task that gets done later is the watch's too, so it goes on while a
// task has a box here, done or not -- and ends when none has.
func TestIdleWatchGoesOnWhileATaskHasABox(t *testing.T) {
	task := &board.Task{ID: 1, State: board.Active, Box: "b"}
	w := watchDone([]string{"b"}, task)
	assert.True(t, w.check(), "nothing is done yet, but it may get done")
	assert.Empty(t, w.deleted)

	task.Finish(w.clock)
	w.clock = w.clock.Add(doneBoxKeep)
	assert.True(t, w.check())
	assert.Equal(t, []string{"b"}, w.deleted)
	assert.False(t, w.check(), "no task has a box here any more")

	assert.False(t, watchDone([]string{"b"}, &board.Task{ID: 1, State: board.Todo}).check(), "no task has a box at all")
}

// A task done before its time was kept is done from when the watch sees
// it: its box gets its 30 minutes, it doesn't go at once.
func TestIdleWatchDoneWithNoTimeIsDoneFromNow(t *testing.T) {
	task := &board.Task{ID: 1, State: board.Done, Box: "b"}
	w := watchDone([]string{"b"}, task)
	assert.True(t, w.check())
	assert.Empty(t, w.deleted)
	assert.Equal(t, w.clock, task.Done)

	w.clock = w.clock.Add(doneBoxKeep)
	w.check()
	assert.Equal(t, []string{"b"}, w.deleted)
}

// A box that can't be deleted isn't tried every minute.
func TestIdleWatchDeleteFailsOnce(t *testing.T) {
	w := watchDone([]string{"b"}, &board.Task{ID: 1, State: board.Done, Box: "b", Done: time.Unix(1e9, 0).Add(-time.Hour)})
	w.err = errors.New("container: no")
	w.check()
	w.err = nil
	assert.False(t, w.check(), "left alone until the watch starts again")
	assert.Empty(t, w.deleted)
}

// The watch runs where boxes take this host's memory, so there the tui
// leaves done boxes to it; in a cloud the tui still deletes them.
func TestWatchesThisHostsBoxes(t *testing.T) {
	for _, p := range []string{"ac", "fc", "ch"} {
		assert.True(t, watches(p), p)
	}
	for _, p := range []string{"aws", "hetzner", "boxes", ""} {
		assert.False(t, watches(p), p)
	}
}
