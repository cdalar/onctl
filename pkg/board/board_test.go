package board

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A Board that was never written is empty, not an error: the first
// `onctl board` on a machine has nothing to read.
func TestLoadMissing(t *testing.T) {
	f, err := Load(filepath.Join(t.TempDir(), "board.json"))
	require.NoError(t, err)
	assert.Empty(t, f.Tasks)
}

// Tasks get the next id after the highest, so an id never names two
// tasks, even after the file was edited by hand.
func TestAddAndChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "board.json")
	now := time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)
	require.NoError(t, Update(path, func(f *File) error {
		f.Add("o/a", "  first\n\nmore  ", now)
		f.Tasks = append(f.Tasks, &Task{ID: 7, Repo: "o/b", Task: "by hand", State: Todo})
		assert.Equal(t, 8, f.Add("o/c", "third", now).ID)
		return nil
	}))
	require.NoError(t, Change(path, 1, func(t *Task) { t.State, t.Box = Active, "a-box" }))
	assert.Error(t, Change(path, 99, func(*Task) {}), "a task that isn't there")

	f, err := Load(path)
	require.NoError(t, err)
	require.Len(t, f.Tasks, 3)
	assert.Equal(t, Task{ID: 1, Repo: "o/a", Task: "first\n\nmore", State: Active, Box: "a-box", Created: now}, *f.Tasks[0])
	assert.Equal(t, "first", f.Tasks[0].Title())
	_, err = os.Stat(path + ".lock")
	assert.True(t, os.IsNotExist(err), "the lock goes with the write")
}

// Two onctls adding at once both land: the lock keeps one from writing
// over the other.
func TestUpdateConcurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "board.json")
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			assert.NoError(t, Update(path, func(f *File) error { f.Add("o/r", "t", time.Now()); return nil }))
		})
	}
	wg.Wait()
	f, err := Load(path)
	require.NoError(t, err)
	assert.Len(t, f.Tasks, 10)
}

// A file written before the task's state was called active says doing,
// or before that working: its tasks must still be on a box, not in a
// state nothing knows. The next write saves active.
func TestLoadReadsOldNamesAsActive(t *testing.T) {
	for _, old := range []string{"doing", "working"} {
		path := filepath.Join(t.TempDir(), "board.json")
		require.NoError(t, os.WriteFile(path, []byte(`{"tasks":[{"id":1,"repo":"o/r","task":"x","state":"`+old+`","box":"b"}]}`), 0o600))
		f, err := Load(path)
		require.NoError(t, err)
		assert.Equal(t, Active, f.Get(1).State, old)

		require.NoError(t, Change(path, 1, func(*Task) {}))
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Contains(t, string(data), `"state": "active"`, old)
	}
}

// A task is done since a time, which is when its box's days are counted
// from: Finish writes it, and the file keeps it. A done task opened
// again (its agent asked for more, a restart) isn't done since anything,
// so the write clears it, whichever way the state was changed.
func TestDoneSince(t *testing.T) {
	path := filepath.Join(t.TempDir(), "board.json")
	now := time.Date(2026, 12, 30, 18, 0, 0, 0, time.UTC)
	require.NoError(t, Update(path, func(f *File) error {
		f.Add("o/a", "a", now).Finish(now)
		f.Add("o/b", "b", now)
		return nil
	}))
	f, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, Done, f.Get(1).State)
	assert.True(t, f.Get(1).Done.Equal(now), "done since Finish's time")
	assert.True(t, f.Get(2).Done.IsZero())
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(data), `"done":`), "a task that isn't done has no done time in the file")

	require.NoError(t, Change(path, 1, func(t *Task) { t.State = Active }))
	f, err = Load(path)
	require.NoError(t, err)
	assert.True(t, f.Get(1).Done.IsZero(), "opened again: the time is cleared")
}
