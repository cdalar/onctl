package cmd

import (
	"time"

	"github.com/cdalar/onctl/pkg/board"
	"github.com/cdalar/onctl/pkg/cloud"
)

// The idle watch also deletes the boxes of done tasks, where it runs: a
// box on this host holds its memory and disk until it is deleted,
// whether the tui is open or not, and enough of them fill both. The
// rule is the Board's (tuiboarddone.go): a box with nothing to lose goes
// at once, another doneBoxKeep after its task got done, and neither
// while its agent is at work. Where the watch does
// it, the tui doesn't.

// watches reports whether the idle watch runs for provider: on this
// host's own microVMs, on a system it can run on.
func watches(provider string) bool {
	caps, err := cloud.CapabilitiesOf(provider)
	return err == nil && caps.Local() && canWatch
}

// deleteDone deletes the box of each done task, by the Board's rule. It is true while a task on the Board has a box here: one
// that gets done later is the watch's to delete too.
func (w *idleWatcher) deleteDone() (more bool) {
	if w.tasks == nil {
		return false
	}
	tasks, err := w.tasks()
	if err != nil {
		w.say("reading the Board: %v", err)
		return true
	}
	if !hasBox(tasks) {
		return false
	}
	boxes, err := w.boxes()
	if err != nil {
		w.say("listing the boxes: %v", err)
		return true
	}
	here := map[string]bool{}
	for _, b := range boxes {
		here[b.name] = w.mine(b.name)
	}
	now := w.now()
	var due []*board.Task
	for _, t := range tasks {
		if !here[t.Box] || w.failed[t.Box] {
			continue
		}
		more = true
		switch {
		case t.State != board.Done:
		case t.Done.IsZero():
			// Done before the time was kept: done from now.
			if err := w.doneNow(t.ID, now); err != nil {
				w.say("writing when #%d got done on the Board: %v", t.ID, err)
			}
		default:
			due = append(due, t) // or not yet: its box says
		}
	}
	if len(due) == 0 {
		return more
	}
	runs, err := w.runs()
	if err != nil {
		w.say("asking the sessions: %v", err)
		return true
	}
	for _, t := range due {
		// Its turn would be cut off and lost.
		r := findRun(runs, t.Box)
		if r != nil && r.Status == "working" {
			continue
		}
		why := "has been done for " + now.Sub(t.Done).Round(time.Minute).String()
		if now.Sub(t.Done) < doneBoxKeep {
			if !nothingToLose(r) {
				continue
			}
			why = "is done and all its work is pushed"
		}
		if err := w.destroy(t.Box); err != nil {
			// Left alone until the watch is started again.
			w.say("deleting %s: %v", t.Box, err)
			if w.failed == nil {
				w.failed = map[string]bool{}
			}
			w.failed[t.Box] = true
			continue
		}
		w.say("deleted %s: #%d %s", t.Box, t.ID, why)
	}
	return true
}

func hasBox(tasks []*board.Task) bool {
	for _, t := range tasks {
		if t.Box != "" {
			return true
		}
	}
	return false
}
