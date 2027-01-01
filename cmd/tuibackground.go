package cmd

import (
	"io"
	"os/exec"
	"regexp"
	"strings"
	"sync"

	tea "github.com/charmbracelet/bubbletea"
)

// tuiChildLineMsg is the latest line a background child wrote to its
// stderr: a start's progress, shown on the crumbs line. next reads the
// line after it, or the child's end.
type tuiChildLineMsg struct {
	name string
	line string
	next tea.Cmd
}

// childInBackground runs c without leaving the screen, for a child that
// never needs the terminal (`onctl agent --detach`). Its stderr still goes
// to c.Stderr; the latest full line of it also arrives as a
// tuiChildLineMsg as it is written, lines that came faster than they could
// be shown collapsed into the last of them, and done's message follows
// once it exits. Nothing runs until the command does.
func childInBackground(c *exec.Cmd, name string, done func(err error) tea.Msg) tea.Cmd {
	w := &latestLine{changed: make(chan struct{}, 1)}
	if c.Stderr == nil {
		c.Stderr = w
	} else {
		c.Stderr = io.MultiWriter(c.Stderr, w)
	}
	var read tea.Cmd
	read = func() tea.Msg {
		for {
			line, fresh, exit, finished := w.take()
			if fresh {
				return tuiChildLineMsg{name: name, line: line, next: read}
			}
			if finished {
				return done(exit)
			}
			<-w.changed
		}
	}
	return func() tea.Msg {
		go w.finish(c.Run())
		return read()
	}
}

// ansiEscape is a terminal control sequence in a line: the clear-to-end a
// download's redrawn line starts with, or a colour.
var ansiEscape = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// latestLine keeps the last full line written to it -- a line ends at a
// newline or, a redrawn line's, a carriage return -- and says on changed
// when there is a new one, or the writer is finished.
type latestLine struct {
	mu       sync.Mutex
	partial  []byte
	line     string
	fresh    bool // line hasn't been taken yet
	finished bool
	exit     error
	changed  chan struct{}
}

func (w *latestLine) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.partial = append(w.partial, p...)
	for {
		i := strings.IndexAny(string(w.partial), "\r\n")
		if i < 0 {
			break
		}
		w.set(string(w.partial[:i]))
		w.partial = w.partial[i+1:]
	}
	return len(p), nil
}

// set makes s the latest line, unless there is nothing to it.
func (w *latestLine) set(s string) {
	s = strings.TrimSpace(withoutLogTime(ansiEscape.ReplaceAllString(s, "")))
	if s == "" {
		return
	}
	w.line, w.fresh = s, true
	w.signal()
}

// finish is the writer's end: a last line with no newline counts, and
// exit is how the writer ended.
func (w *latestLine) finish(exit error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.set(string(w.partial))
	w.partial = nil
	w.exit, w.finished = exit, true
	w.signal()
}

func (w *latestLine) signal() {
	select {
	case w.changed <- struct{}{}:
	default:
	}
}

// take is the latest line, fresh when it hasn't been taken before, and
// whether the writer is finished, with what it exited with.
func (w *latestLine) take() (line string, fresh bool, exit error, finished bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	line, fresh = w.line, w.fresh
	w.fresh = false
	return line, fresh, w.exit, w.finished
}
