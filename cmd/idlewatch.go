package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cdalar/onctl/pkg/board"
	"github.com/cdalar/onctl/pkg/cloud"
	boxrun "github.com/cdalar/onctl/pkg/run"

	"github.com/spf13/cobra"
)

// The idle watch: a process of its own, `onctl agent idle-watch`, that
// pauses the boxes of AI sessions nobody and nothing is working in, so
// they stop taking CPU and memory. Pausing keeps the session, agent and
// all; opening it resumes the box (howToOpen). onctl starts one when a
// session opens and with the tui; it ends when it has nothing to watch.
// See docs/plans/idle-sessions.md. It deletes the boxes of done tasks
// too (idlewatchdone.go).

const (
	// idlePauseKey is the setting, under agent: in onctl.yaml: how long a
	// session is idle before its box is paused, or off.
	idlePauseKey     = "idlePause"
	idlePauseOff     = "off"
	idlePauseDefault = 10 * time.Minute
	idlePauseMin     = time.Minute
	idleWatchEvery   = time.Minute
)

var idleWatchCmd = &cobra.Command{
	Use:    "idle-watch",
	Short:  "Pause the boxes of idle AI sessions (onctl starts it by itself)",
	Hidden: true,
	Args:   cobra.NoArgs,
	RunE:   func(cmd *cobra.Command, _ []string) error { return idleWatch(cmd.Context()) },
}

func init() {
	claudeCmd.AddCommand(idleWatchCmd)
	startIdleWatch = spawnIdleWatch // here, as it reads rootCmd's flags, which lead back to it
}

// idlePauses reports whether sessions on provider are paused when idle:
// on this host's own microVMs, where a pause keeps the memory and so the
// agent.
func idlePauses(provider string) bool {
	caps, err := cloud.CapabilitiesOf(provider)
	return err == nil && caps.Local() && caps.Pause.Value == cloud.PauseSnapshotMemory
}

// parseIdlePause reads the setting: 0 for off, the default for "".
func parseIdlePause(s string) (time.Duration, error) {
	switch s = strings.TrimSpace(s); s {
	case "":
		return idlePauseDefault, nil
	case idlePauseOff:
		return 0, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < idlePauseMin {
		return 0, fmt.Errorf("%s %q: a time of at least 1m, like 10m or 2h, or off", idlePauseKey, s)
	}
	return d, nil
}

// idlePause is the setting as onctl.yaml has it now. One that can't be
// read pauses nothing.
func idlePause() (time.Duration, error) { return parseIdlePause(agentFileSettings()[idlePauseKey]) }

// startIdleWatch starts the idle watch for the provider, where there is
// something for it to do; one that's running already stays the only one. A
// variable for tests.
var startIdleWatch func()

func spawnIdleWatch() {
	if !watches(cloudProvider) {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	_ = startDetached(exe, tuiChildArgs("agent", idleWatchCmd.Name())...)
}

// idleWatchFile is one of the watch's files for the provider: its lock,
// its log.
func idleWatchFile(ext string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, boxrun.CLI.Dir)
	return filepath.Join(dir, "idle-watch-"+cloudProvider+ext), os.MkdirAll(dir, 0o700)
}

func idleWatch(ctx context.Context) error {
	if !watches(cloudProvider) {
		return fmt.Errorf("%s makes no boxes on this machine to watch", cloudProvider)
	}
	path, err := idleWatchFile(".lock")
	if err != nil {
		return err
	}
	unlock, ok, err := lockFile(path)
	if err != nil || !ok {
		return err // one is watching already
	}
	defer unlock()
	if path, err = idleWatchFile(".log"); err != nil {
		return err
	}
	log, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()
	c := boxClient()
	w := &idleWatcher{
		boxes: func() ([]claudeVM, error) { return listClaudeVMs(ctx) },
		runs:  pollRuns,
		mine:  func(name string) bool { return boxrun.MadeForAgent()[name] == cloudProvider },
		limit: idlePause,
		now:   time.Now,
		log:   log,
		tasks: func() ([]*board.Task, error) {
			f, err := board.Load(boardPath())
			if err != nil {
				return nil, err
			}
			return f.Tasks, nil
		},
		doneNow: func(id int, now time.Time) error {
			return board.Change(boardPath(), id, func(t *board.Task) {
				if t.State == board.Done && t.Done.IsZero() {
					t.Done = now
				}
			})
		},
		destroy: c.Destroy,
	}
	if idlePauses(cloudProvider) {
		w.pause = func(name string) error { return c.Pause(name, false) }
	}
	exe, _ := os.Executable()
	started, _ := os.Stat(exe)
	for w.check() {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(idleWatchEvery):
		}
		// onctl was updated: go on as the new one.
		if now, err := os.Stat(exe); err == nil && started != nil && (!now.ModTime().Equal(started.ModTime()) || now.Size() != started.Size()) {
			if err := replaceProcess(exe, os.Args); err != nil {
				w.say("going on as the updated onctl: %v", err)
			}
		}
	}
	return nil
}

// idleWatcher is the watch's state from one check to the next.
type idleWatcher struct {
	boxes func() ([]claudeVM, error)
	runs  func() ([]boxrun.Run, error)
	mine  func(name string) bool  // a box onctl made for an agent
	pause func(name string) error // nil where idle sessions aren't paused
	limit func() (time.Duration, error)
	now   func() time.Time
	log   io.Writer

	// The Board's tasks, and what deleteDone does with them; nil tasks
	// for none.
	tasks   func() ([]*board.Task, error)
	doneNow func(id int, now time.Time) error
	destroy func(name string) error
	failed  map[string]bool // boxes whose deletion failed

	idle map[string]idleSpell
	last time.Time // the last check
}

// idleSpell is how long a box has been idle, as the watch saw it.
type idleSpell struct {
	since time.Time
	said  string // when the agent last said what it's doing: another time is work in between
}

func (w *idleWatcher) say(format string, args ...any) {
	_, _ = fmt.Fprintf(w.log, w.now().Format(time.DateTime)+" "+format+"\n", args...)
}

// isIdle reports whether nothing and nobody is at work in r. Anything it
// can't tell is not idle, and neither is an agent waiting for an answer:
// its question stays on the screen.
func isIdle(r boxrun.Run) bool {
	if r.Attached || r.OthersBusy {
		return false
	}
	return slices.Contains([]string{"done", "idle", "failed", boxrun.Stopped}, r.Status)
}

// check does the watch's work once. It is false when there's nothing
// left to watch.
func (w *idleWatcher) check() bool {
	more := w.deleteDone()
	if w.pause != nil && w.pauseIdle() {
		more = true
	}
	return more
}

// pauseIdle looks at every box once and pauses those idle for the limit.
// It is false when there's no box left to pause.
func (w *idleWatcher) pauseIdle() bool {
	limit, err := w.limit()
	if err != nil {
		w.say("%v", err)
		return false
	}
	if limit == 0 {
		return false
	}
	now := w.now()
	if now.Sub(w.last) > 5*idleWatchEvery {
		w.idle = map[string]idleSpell{} // the first check, or the host slept: nobody saw them idle
	}
	w.last = now

	boxes, err := w.boxes()
	if err != nil {
		w.say("listing the boxes: %v", err)
		return true
	}
	running := map[string]bool{}
	for _, b := range boxes {
		if b.state == "running" && w.mine(b.name) {
			running[b.name] = true
		}
	}
	if len(running) == 0 {
		return false
	}
	runs, err := w.runs()
	if err != nil {
		w.say("asking the sessions: %v", err)
		return true
	}
	seen := map[string]idleSpell{}
	var due []string
	for _, r := range runs {
		if !running[r.Box] || r.Err != "" && r.Status != "failed" || !isIdle(r) {
			continue
		}
		s, ok := w.idle[r.Box]
		if !ok || s.said != r.Said {
			s = idleSpell{since: now, said: r.Said}
		}
		seen[r.Box] = s
		if now.Sub(s.since) >= limit {
			due = append(due, r.Box)
		}
	}
	w.idle = seen
	if len(due) == 0 {
		return true
	}
	// Asked again right before: someone may just have come back to one.
	if runs, err = w.runs(); err != nil {
		return true
	}
	for _, name := range due {
		r := findRun(runs, name)
		if r == nil || !isIdle(*r) || r.Said != seen[name].said {
			delete(w.idle, name)
			continue
		}
		if err := w.pause(name); err != nil {
			w.say("pausing %s: %v", name, err)
			continue
		}
		w.say("paused %s: idle for %s", name, now.Sub(seen[name].since).Round(time.Second))
		delete(w.idle, name)
	}
	return true
}
