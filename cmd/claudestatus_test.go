package cmd

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/controlplane"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runsFunc is a poll of the agents' boxes that finds what the function
// says at that moment.
type runsFunc func() []boxrun.Run

func (f runsFunc) List(context.Context) ([]boxrun.Run, error) { return f(), nil }

// withChangingRuns makes the poll find what list returns each time.
func withChangingRuns(t *testing.T, list func() []boxrun.Run) {
	t.Helper()
	prev, prevPoll := runsSource, claudeStatusPoll
	t.Cleanup(func() { runsSource, claudeStatusPoll = prev, prevPoll })
	runsSource = func() controlplane.Runs { return runsFunc(list) }
	claudeStatusPoll = 10 * time.Millisecond
}

// runClaudeStatus runs `onctl agent status <box>` and returns what it
// printed.
func runClaudeStatus(t *testing.T, name string, wait bool) (string, error) {
	t.Helper()
	orig := claudeStatusWait
	t.Cleanup(func() { claudeStatusWait = orig })
	claudeStatusWait = wait
	claudeStatusCmd.SetContext(context.Background())
	var err error
	out := captureStdout(t, func() { err = claudeStatusCmd.RunE(claudeStatusCmd, []string{name}) })
	return out, err
}

// agent status is one session as agent ls and the Board have it: there is
// one status, the agent's own, wherever it is read.
func TestAgentStatus(t *testing.T) {
	withRuns(t, boxrun.Run{Box: "web-fix", Repo: "acme/web", Branch: "onctl/fix", Status: "blocked"},
		boxrun.Run{Box: "other", Status: "working"})
	out, err := runClaudeStatus(t, "web-fix", false)
	require.NoError(t, err, "without --wait the status is only reported")
	assert.Equal(t, "Box:     web-fix\nRepo:    acme/web\nStatus:  blocked\nBranch:  onctl/fix\nPR:      -\n", out)

	_, err = runClaudeStatus(t, "missing", false)
	assert.ErrorContains(t, err, "no session on a box called missing")
}

// A script waiting on a Board task must learn how it ended: --wait
// returns once the agent has stopped working, 0 with a pull request and
// an error without one -- and nothing is printed before.
func TestAgentStatusWait(t *testing.T) {
	var calls atomic.Int32
	withChangingRuns(t, func() []boxrun.Run {
		r := boxrun.Run{Box: "web-fix", Repo: "acme/web", Status: "working"}
		if calls.Add(1) >= 3 {
			r.Status, r.PR = "done", "https://github.com/acme/web/pull/7"
		}
		return []boxrun.Run{r}
	})
	out, err := runClaudeStatus(t, "web-fix", true)
	require.NoError(t, err)
	assert.Contains(t, out, "Status:  done\n")
	assert.Contains(t, out, "PR:      https://github.com/acme/web/pull/7\n")
	assert.NotContains(t, out, "working", "nothing is printed until the agent has stopped")
	assert.EqualValues(t, 3, calls.Load())
}

// A session just started has not read its first message yet: --wait
// right after onctl board start must not take that for the end.
func TestAgentStatusWaitsForAnAgentNotYetAsked(t *testing.T) {
	var calls atomic.Int32
	withChangingRuns(t, func() []boxrun.Run {
		status := []string{boxrun.NotStarted, "idle", "working", "blocked"}[min(int(calls.Add(1))-1, 3)]
		return []boxrun.Run{{Box: "web-fix", Status: status}}
	})
	out, err := runClaudeStatus(t, "web-fix", true)
	assert.ErrorContains(t, err, "web-fix's agent is blocked, with no pull request", "a question for you: nothing more will happen")
	assert.Contains(t, out, "Status:  blocked\n")
	assert.EqualValues(t, 4, calls.Load())
}

// A paused or dead box finishes nothing, and one that can't be asked
// says why: waiting on either ends, instead of a script hanging.
func TestAgentStatusWaitStopsWhenTheBoxDoes(t *testing.T) {
	withRuns(t, boxrun.Run{Box: "web-fix", Status: boxrun.Paused})
	_, err := runClaudeStatus(t, "web-fix", true)
	assert.ErrorContains(t, err, "web-fix's agent is paused, with no pull request")

	withRuns(t, boxrun.Run{Box: "web-fix", Status: "working", Err: "ssh: no route"})
	_, err = runClaudeStatus(t, "web-fix", true)
	assert.ErrorContains(t, err, "web-fix: ssh: no route")
}

// agent status is about one box: the others on the host aren't asked, as
// one that doesn't answer would hold the answer up for a minute.
func TestAgentStatusAsksOnlyItsBox(t *testing.T) {
	prev := runsSource
	t.Cleanup(func() { runsSource = prev })
	var asked []string
	runsSource = func() controlplane.Runs {
		return &controlplane.Polled{
			Boxes: func(context.Context) ([]boxrun.BoxInfo, error) {
				return []boxrun.BoxInfo{{Name: "web-fix", State: "running"}, {Name: "slow", State: "running"}}, nil
			},
			Ours: func(string) (string, bool) { return "acme/web", true },
			Connect: func(_ context.Context, name string) *boxSSH {
				asked = append(asked, name)
				return nil
			},
		}
	}
	_, err := pollRun(t.Context(), "web-fix")
	require.NoError(t, err)
	assert.Equal(t, []string{"web-fix"}, asked)
}
