// Package board is the Board's file, board.json: a list of tasks, each a
// repository and what to do there, and the box working on it. The Board
// shows what is in it and nothing else.
package board

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// State is where a task is.
type State string

const (
	Todo   State = "todo"   // no box yet
	Active State = "active" // a box is on it
	Done   State = "done"   // finished, kept for the record
)

// PRState is what became of a task's pull request.
type PRState string

const (
	PROpen   PRState = "open"
	PRMerged PRState = "merged"
	PRClosed PRState = "closed" // without being merged
)

// Anthropic is a task's LLM that is Anthropic's API, not a server of
// your own.
const Anthropic = "anthropic"

// doing and working are what Active was called in the file before: a
// file written then still says one of them.
const (
	doing   State = "doing"
	working State = "working"
)

// Task is one row of the Board.
type Task struct {
	ID    int    `json:"id"`
	Repo  string `json:"repo"`
	Task  string `json:"task"`
	State State  `json:"state"`
	Box   string `json:"box,omitempty"`
	PR    string `json:"pr,omitempty"` // the pull request's URL, once the agent opened one
	// PRState is how GitHub last had PR; "" when it wasn't asked.
	PRState PRState `json:"pr_state,omitempty"`
	Session string  `json:"title,omitempty"` // what the agent's session is about, as the agent titles it
	// Harness is the rules the task's agent gets, as --harness takes
	// them (a name, a directory, none); "" leaves it to Settings.
	Harness string `json:"harness,omitempty"`
	// Agent, LLM and Model are the task's own, picked when it was started
	// again (onctl board restart): the coding agent, its LLM server's URL
	// (Anthropic for Anthropic's API) and the model there. "" leaves each
	// to Settings.
	Agent   string    `json:"agent,omitempty"`
	LLM     string    `json:"llm,omitempty"`
	Model   string    `json:"model,omitempty"`
	Created time.Time `json:"created"`
	// Done is when the task got done; zero while it isn't. A done task's
	// box is deleted some time after (the tui's Board), so this is when
	// that time starts to run. Update clears it on a task opened again.
	Done time.Time `json:"done,omitzero"`
	// Reopened is when a done task was last taken up again on its box: a
	// pull request merged before then, or the agent's word from before
	// then, doesn't make it done again.
	Reopened time.Time `json:"reopened,omitzero"`
}

// Finish marks t done, at now.
func (t *Task) Finish(now time.Time) { t.State, t.Done = Done, now }

// Reopen makes a done t active again, at now.
func (t *Task) Reopen(now time.Time) { t.State, t.Done, t.Reopened = Active, time.Time{}, now }

// Title is the session's title once the agent gave one: what the work
// became. Until then, the task's first line.
func (t Task) Title() string {
	if t.Session != "" {
		return t.Session
	}
	first, _, _ := strings.Cut(strings.TrimSpace(t.Task), "\n")
	return strings.TrimSpace(first)
}

// File is board.json.
type File struct {
	Tasks []*Task `json:"tasks"`
}

// Get is the task with id, nil when there's none.
func (f *File) Get(id int) *Task {
	for _, t := range f.Tasks {
		if t.ID == id {
			return t
		}
	}
	return nil
}

// Add appends a todo task on repo and returns it.
func (f *File) Add(repo, task string, now time.Time) *Task {
	id := 1
	for _, t := range f.Tasks {
		if t.ID >= id {
			id = t.ID + 1
		}
	}
	t := &Task{ID: id, Repo: repo, Task: strings.TrimSpace(task), State: Todo, Created: now}
	f.Tasks = append(f.Tasks, t)
	return t
}

// Load reads the file at path; a missing one is an empty Board.
func Load(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &File{}, nil
	}
	if err != nil {
		return nil, err
	}
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	for _, t := range f.Tasks {
		if t.State == doing || t.State == working {
			t.State = Active
		}
	}
	return &f, nil
}

// lockStale is how old a lock file may be before it's taken as left
// behind by an onctl that died.
const lockStale = 30 * time.Second

// Update reads the file at path, lets fn change it, and writes it back,
// holding path.lock meanwhile so two onctls don't lose each other's
// change. fn's error writes nothing.
func Update(path string, fn func(f *File) error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	lock := path + ".lock"
	deadline := time.Now().Add(10 * time.Second)
	for {
		l, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = l.Close()
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		if st, serr := os.Stat(lock); serr == nil && time.Since(st.ModTime()) > lockStale {
			_ = os.Remove(lock)
			continue
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the Board is locked (%s); remove it if no onctl is running", lock)
		}
		time.Sleep(25 * time.Millisecond)
	}
	defer func() { _ = os.Remove(lock) }()
	f, err := Load(path)
	if err != nil {
		return err
	}
	if err := fn(f); err != nil {
		return err
	}
	for _, t := range f.Tasks {
		if t.State != Done {
			t.Done = time.Time{} // opened again: not done since anything
		}
		if t.PR == "" {
			t.PRState = "" // it went with its pull request
		}
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Change is Update on task id alone; a missing task is an error.
func Change(path string, id int, fn func(t *Task)) error {
	return Update(path, func(f *File) error {
		t := f.Get(id)
		if t == nil {
			return fmt.Errorf("no task #%d on the Board", id)
		}
		fn(t)
		return nil
	})
}
