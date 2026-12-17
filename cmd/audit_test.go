package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cdalar/onctl/pkg/cloud"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const auditRepo = "https://ado.internal/c/p/_git/web"

// auditHost is an fc host with the audit log on and one running box, whose
// /root/.boxctl is <root>/boxctl and whose home is root.
func auditHost(t *testing.T, state string) (root string) {
	t.Helper()
	root = taskFakeSSH(t)
	t.Setenv("ONCTL_AUDIT_FILE", filepath.Join(root, "log", "audit.jsonl"))
	t.Setenv("SUDO_USER", "ayse")
	withCloudProvider(t, "fc")
	p := &tuiFakeProvider{vms: []cloud.Vm{{Name: "web-fix", Status: state}}}
	if state == "paused" {
		p.vms, p.paused = nil, p.vms
	}
	withProvider(t, p)
	orig, origStart := claudeLogsOpenBox, startTask
	t.Cleanup(func() { claudeLogsOpenBox, startTask = orig, origStart })
	claudeLogsOpenBox = func(context.Context, string) (*boxSSH, error) { return taskTestBox(), nil }
	startTask = func(context.Context, boxrun.Options, boxrun.Task) error { return nil }
	return root
}

func auditLines(t *testing.T) (events []map[string]any) {
	t.Helper()
	raw, err := os.ReadFile(auditFile())
	require.NoError(t, err)
	for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var e map[string]any
		require.NoError(t, json.Unmarshal([]byte(l), &e), l)
		events = append(events, e)
	}
	return events
}

func startAuditedTask(t *testing.T) error {
	t.Helper()
	origTask := claudeTask
	t.Cleanup(func() { claudeTask = origTask })
	claudeTask = "fix the login bug"
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	var err error
	_ = captureStdout(t, func() {
		err = runTask(cmd, boxrun.Options{Box: "web-fix", Branch: "onctl/fix", Repos: []string{auditRepo}}, boxrun.Task{ID: "a1b2"})
	})
	return err
}

// The whole story of a run is in the log on the host -- who started what
// where, what the agent ran, its pull request -- and still is once the box,
// the only other place that has it, is gone.
func TestAuditTask(t *testing.T) {
	root := auditHost(t, "running")
	require.NoError(t, startAuditedTask(t))

	dir := filepath.Join(root, "boxctl", "goals", "a1b2")
	write(t, filepath.Join(dir, "status.json"), `{"status":"done","pr_url":"`+auditRepo+`/pullrequest/7","pr_urls":["`+auditRepo+`/pullrequest/7","https://evil.example/pullrequest/1"],"updated":"2026-12-17T10:00:00Z"}`)
	write(t, filepath.Join(dir, "claude.log"), strings.Join([]string{
		`{"type":"assistant","session_id":"s","message":{"content":[{"type":"text","text":"hi"},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"go test ./...\necho done"}}]}}`,
		`{"type":"user","session_id":"s","message":{"content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":"boom"}]}}`,
		`{"type":"tool_use","sessionID":"o","part":{"tool":"bash","state":{"status":"completed","input":{"command":"git push"}}}}`,
	}, "\n"))
	require.NoError(t, boxClient().Destroy("web-fix"))

	e := auditLines(t)
	require.Len(t, e, 4)
	assert.Equal(t, "run.start", e[0]["event"])
	assert.Equal(t, "ayse", e[0]["sudo_user"], "the person, not root")
	assert.Equal(t, "fix the login bug", e[0]["task"])
	for _, l := range e {
		assert.Equal(t, "a1b2", l["run_id"])
		assert.Equal(t, "web-fix", l["box"])
		assert.Equal(t, []any{auditRepo}, l["repos"])
		assert.Equal(t, "onctl/fix", l["branch"])
	}
	assert.Equal(t, "go test ./...\necho done", e[1]["command"], "whole, not its first line")
	assert.Equal(t, true, e[1]["failed"])
	assert.Equal(t, "git push", e[2]["command"])
	assert.Nil(t, e[2]["failed"])
	assert.Equal(t, "run.end", e[3]["event"])
	assert.Equal(t, "done", e[3]["status"])
	assert.Equal(t, "2026-12-17T10:00:00Z", e[3]["finished"])
	assert.Equal(t, []any{auditRepo + "/pullrequest/7"}, e[3]["pr_urls"], "only what can be its repository's")
	assert.EqualValues(t, 2, e[3]["commands"])
}

// Seen finished by agent status, a run is recorded then, and only once:
// destroying its box afterwards adds nothing. One still going isn't ended.
func TestAuditStatusThenDestroy(t *testing.T) {
	root := auditHost(t, "running")
	require.NoError(t, startAuditedTask(t))
	goals := filepath.Join(root, "boxctl", "goals")
	require.NoError(t, os.MkdirAll(filepath.Join(goals, "a1b2"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(goals, "a1b2"), filepath.Join(goals, "latest")))
	write(t, filepath.Join(goals, "a1b2", "claude.log"), "")
	write(t, filepath.Join(goals, "a1b2", "status.json"), `{"status":"running"}`)
	_, err := runClaudeStatus(t, "web-fix", false)
	require.NoError(t, err)
	assert.Len(t, auditLines(t), 1)

	// Rotated meanwhile: the end must still come.
	require.NoError(t, os.Remove(auditFile()))
	write(t, filepath.Join(goals, "a1b2", "status.json"), `{"status":"failed","error":"tests"}`)
	_, _ = runClaudeStatus(t, "web-fix", false)
	require.NoError(t, boxClient().Destroy("web-fix"))
	e := auditLines(t)
	require.Len(t, e, 1)
	assert.Equal(t, "failed", e[0]["status"])
	assert.Equal(t, "tests", e[0]["error"])
}

// A run nobody could audit must not happen.
func TestAuditUnwritableStopsTheRun(t *testing.T) {
	root := auditHost(t, "running")
	write(t, filepath.Join(root, "file"), "")
	t.Setenv("ONCTL_AUDIT_FILE", filepath.Join(root, "file", "audit.jsonl"))
	startTask = func(context.Context, boxrun.Options, boxrun.Task) error { t.Error("started"); return nil }
	assert.ErrorContains(t, startAuditedTask(t), "can't be recorded")
}

// A run that fails to start ends in the log, with the reason.
func TestAuditFailedStart(t *testing.T) {
	auditHost(t, "running")
	startTask = func(context.Context, boxrun.Options, boxrun.Task) error {
		_ = boxClient().Destroy("web-fix") // as StartUnattended does
		return errors.New("no disk")
	}
	require.Error(t, startAuditedTask(t))
	e := auditLines(t)
	require.Len(t, e, 2)
	assert.Equal(t, "failed", e[1]["status"])
	assert.Contains(t, e[1]["error"], "no disk")
}

// A paused box can't be read without resuming it. The log says what is
// missing instead of staying silent.
func TestAuditPausedBox(t *testing.T) {
	auditHost(t, "paused")
	claudeLogsOpenBox = func(context.Context, string) (*boxSSH, error) { t.Error("opened"); return nil, errors.New("no") }
	require.NoError(t, startAuditedTask(t))
	_ = boxClient().Destroy("web-fix")
	e := auditLines(t)
	require.Len(t, e, 2)
	assert.Contains(t, e[1]["error"], "the box is paused")
}

// An attended session's commands come from Claude's transcripts. Coming
// back to the box is the same run.
func TestAuditAttended(t *testing.T) {
	root := auditHost(t, "running")
	o := boxrun.Options{Box: "web-fix", Repos: []string{auditRepo}}
	first, err := auditRunStart(o, "")
	require.NoError(t, err)
	again, err := auditRunStart(o, "")
	require.NoError(t, err)
	assert.Equal(t, first.RunID, again.RunID)

	line := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Edit","input":{"file_path":"/root/a.go","new_string":"x"}}]}}` + "\n"
	write(t, filepath.Join(root, ".claude", "projects", "p", "s.jsonl"), line)
	write(t, filepath.Join(root, ".claude", "projects", "p", "resumed.jsonl"), line)
	require.NoError(t, boxClient().Destroy("web-fix"))
	e := auditLines(t)
	require.Len(t, e, 4)
	assert.Equal(t, "/root/a.go", e[2]["command"])
	assert.Equal(t, "run.end", e[3]["event"])
	assert.EqualValues(t, 1, e[3]["commands"], "a resumed session's transcript repeats the first's")
}

// Off by default: nothing is written, and nothing asked of a box.
func TestAuditOff(t *testing.T) {
	root := auditHost(t, "running")
	t.Setenv("ONCTL_AUDIT_FILE", "")
	claudeLogsOpenBox = func(context.Context, string) (*boxSSH, error) { t.Error("opened"); return nil, errors.New("no") }
	require.NoError(t, startAuditedTask(t))
	require.NoError(t, boxClient().Destroy("web-fix"))
	_, err := os.Stat(filepath.Join(root, "log"))
	assert.True(t, os.IsNotExist(err))
}

// The box decides what it sends, so what is kept of it is bounded, and
// what was left out is said.
func TestCommandReaderBounds(t *testing.T) {
	c := &commandReader{byID: map[string]int{}}
	for range 3 { // one line over the limit, in pieces
		_, _ = c.Write([]byte(strings.Repeat("x", auditMaxLine/2)))
	}
	assert.LessOrEqual(t, len(c.buf), auditMaxLine)
	_, _ = c.Write([]byte("\n"))
	for i := range auditMaxCommands + 2 {
		_, _ = fmt.Fprintf(c, `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"%d","name":"Bash","input":{"command":%q}}]}}`+"\n", i, strings.Repeat("y", auditMaxText+9))
	}
	assert.Len(t, c.events, auditMaxCommands)
	assert.Equal(t, 3, c.dropped)
	assert.Len(t, []rune(c.events[0].Command), auditMaxText)
}
