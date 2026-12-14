package cmd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/cdalar/onctl/pkg/cloud"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// statusService makes the boxes service a fake whose box list is
// whatever list returns at that moment.
func statusService(t *testing.T, list func() []boxesapi.VM) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/vms" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(list())
	}))
	t.Cleanup(srv.Close)
	withProvider(t, &cloud.ProviderBoxes{Client: boxesapi.New(srv.URL, "tok")})
}

// taskVM is a box holding an unattended run that reported status.
func taskVM(name, state, status string) boxesapi.VM {
	vm := boxesapi.VM{Name: name, State: state, Labels: map[string]string{boxrun.LabelRun: "code", boxrun.LabelAgent: "claude", boxrun.LabelBranch: "onctl/fix"}}
	if status != "" {
		vm.RunStatus = json.RawMessage(status)
	}
	return vm
}

// runClaudeStatus runs `onctl claude status <box>` and returns what it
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

// The status comes from what the service stores, so a paused box whose
// run is over still answers, with its branch and pull request.
func TestClaudeStatusDone(t *testing.T) {
	statusService(t, func() []boxesapi.VM {
		return []boxesapi.VM{
			taskVM("other", "running", `{"status":"running"}`),
			taskVM("goal-web", "paused", `{"status":"done","branch":"onctl/fix-login","pr_url":"https://github.com/acme/web/pull/7"}`),
		}
	})
	out, err := runClaudeStatus(t, "goal-web", false)
	require.NoError(t, err)
	assert.Equal(t, "Box:     goal-web (paused)\nRun:     claude code\nStatus:  done\nModel:   -\nBranch:  onctl/fix-login\nPR:      https://github.com/acme/web/pull/7\n", out)
}

// A script waiting on a run must learn that it failed, and why: --wait
// turns a failed run into an error carrying the run's own error. Without
// --wait the status is only reported.
func TestClaudeStatusFailed(t *testing.T) {
	statusService(t, func() []boxesapi.VM {
		return []boxesapi.VM{taskVM("goal-web", "running", `{"status":"failed","error":"tests never passed"}`)}
	})
	out, err := runClaudeStatus(t, "goal-web", true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "goal-web's task failed: tests never passed")
	assert.Contains(t, out, "Status:  failed\n")
	assert.Contains(t, out, "Error:   tests never passed\n")

	_, err = runClaudeStatus(t, "goal-web", false)
	assert.NoError(t, err)
}

// A box that holds no unattended run has no status to show; saying so
// beats printing an empty report.
func TestClaudeStatusNotATask(t *testing.T) {
	statusService(t, func() []boxesapi.VM {
		return []boxesapi.VM{
			{Name: "plain", State: "running"},
			{Name: "attended", State: "running", Labels: map[string]string{boxrun.LabelRun: boxrun.RunBox}},
		}
	})
	for _, name := range []string{"plain", "attended"} {
		_, err := runClaudeStatus(t, name, false)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), name+" isn't running a task")
	}
	_, err := runClaudeStatus(t, "missing", false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no box missing")
}

// --wait keeps asking the service until the run has finished.
func TestClaudeStatusWait(t *testing.T) {
	orig := claudeStatusPoll
	t.Cleanup(func() { claudeStatusPoll = orig })
	claudeStatusPoll = 10 * time.Millisecond
	var calls atomic.Int32
	statusService(t, func() []boxesapi.VM {
		if calls.Add(1) < 3 {
			return []boxesapi.VM{taskVM("goal-web", "running", `{"status":"running"}`)}
		}
		return []boxesapi.VM{taskVM("goal-web", "running", `{"status":"done"}`)}
	})
	out, err := runClaudeStatus(t, "goal-web", true)
	require.NoError(t, err)
	assert.Contains(t, out, "Status:  done\n")
	assert.NotContains(t, out, "running\n", "nothing is printed until the run has finished")
	assert.EqualValues(t, 3, calls.Load())
}

// A paused or stopped box finishes nothing: waiting on it says so
// instead of polling forever while a script hangs.
func TestClaudeStatusWaitStopsWhenTheBoxDoes(t *testing.T) {
	orig := claudeStatusPoll
	t.Cleanup(func() { claudeStatusPoll = orig })
	claudeStatusPoll = 10 * time.Millisecond
	var calls atomic.Int32
	statusService(t, func() []boxesapi.VM {
		if calls.Add(1) < 2 {
			return []boxesapi.VM{taskVM("goal-web", "running", `{"status":"running"}`)}
		}
		return []boxesapi.VM{taskVM("goal-web", "paused", `{"status":"running"}`)}
	})
	out, err := runClaudeStatus(t, "goal-web", true)
	require.ErrorContains(t, err, "goal-web is paused with its task unfinished")
	assert.Contains(t, out, "Status:  running\n")
	assert.EqualValues(t, 2, calls.Load())
}

// On another provider nothing reports a run's status, so it's read from
// the VM: the run's own file, with its Azure DevOps pull request shown
// only if it's on the repository the run was started for -- the box wrote
// it. A paused VM isn't resumed just to ask.
func TestClaudeStatusOnAVM(t *testing.T) {
	const repo = "https://ado.internal/c/p/_git/web"
	root := taskFakeSSH(t)
	withCloudProvider(t, "fc")
	withProvider(t, &tuiFakeProvider{
		vms:    []cloud.Vm{{Name: "web-fix", Status: "running"}},
		paused: []cloud.Vm{{Name: "old", Status: "paused"}},
	})
	orig, opened := claudeLogsOpenBox, 0
	t.Cleanup(func() { claudeLogsOpenBox = orig })
	claudeLogsOpenBox = func(context.Context, string) (*boxSSH, error) { opened++; return taskTestBox(), nil }
	require.NoError(t, boxrun.AddToRegistry("web-fix", repo))
	status := filepath.Join(root, "boxctl", "goals", "latest", "status.json")

	_, err := runClaudeStatus(t, "web-fix", false)
	assert.ErrorContains(t, err, "web-fix isn't running a task")

	write(t, status, `{"status":"done","branch":"onctl/fix","pr_url":"`+repo+`/pullrequest/7"}`+"\n")
	out, err := runClaudeStatus(t, "web-fix", true)
	require.NoError(t, err)
	assert.Contains(t, out, "Box:     web-fix (running)\n")
	assert.Contains(t, out, "Status:  done\n")
	assert.Contains(t, out, "PR:      "+repo+"/pullrequest/7\n")

	write(t, status, `{"status":"failed","error":"interrupted","pr_url":"https://evil.example/_git/web/pullrequest/7"}`)
	out, err = runClaudeStatus(t, "web-fix", true)
	assert.ErrorContains(t, err, "web-fix's task failed: interrupted")
	assert.NotContains(t, out, "evil")

	opened = 0
	_, err = runClaudeStatus(t, "old", false)
	assert.ErrorContains(t, err, "old is paused")
	assert.Zero(t, opened, "opening a paused VM resumes it")
	_, err = runClaudeStatus(t, "missing", false)
	assert.ErrorContains(t, err, "no box missing")
}
