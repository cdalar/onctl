package board

import (
	"os"
	"path/filepath"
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
	require.NoError(t, Change(path, 1, func(t *Task) { t.State, t.Box = Doing, "a-box" }))
	assert.Error(t, Change(path, 99, func(*Task) {}), "a task that isn't there")

	f, err := Load(path)
	require.NoError(t, err)
	require.Len(t, f.Tasks, 3)
	assert.Equal(t, Task{ID: 1, Repo: "o/a", Task: "first\n\nmore", State: Doing, Box: "a-box", Created: now}, *f.Tasks[0])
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

// A file written before the task's state was called doing says working,
// which is the agent's word now: its tasks must still be on a box, not
// in a state nothing knows.
func TestLoadReadsWorkingAsDoing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "board.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"tasks":[{"id":1,"repo":"o/r","task":"x","state":"working","box":"b"}]}`), 0o600))
	f, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, Doing, f.Get(1).State)
}
