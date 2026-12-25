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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const auditRepo = "https://ado.internal/c/p/_git/web"

// auditHost is an fc host with the audit log on and one running box, whose
// /root/.boxctl is <root>/boxctl and whose home is root.
func auditHost(t *testing.T, state string) (root string) {
	t.Helper()
	root = fakeBoxSSH(t)
	t.Setenv("ONCTL_AUDIT_FILE", filepath.Join(root, "log", "audit.jsonl"))
	t.Setenv("SUDO_USER", "ayse")
	withCloudProvider(t, "fc")
	p := &tuiFakeProvider{vms: []cloud.Vm{{Name: "web-fix", Status: state}}}
	if state == "paused" {
		p.vms, p.paused = nil, p.vms
	}
	withProvider(t, p)
	orig := openRunningBox
	t.Cleanup(func() { openRunningBox = orig })
	openRunningBox = func(context.Context, string) (*boxSSH, error) { return testBox(), nil }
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

// startAuditedSession records the start of a Board task's session on the
// host's box.
func startAuditedSession(t *testing.T) error {
	t.Helper()
	_, err := auditRunStart(boxrun.Options{Box: "web-fix", Branch: "onctl/fix", Repos: []string{auditRepo}, Prompt: "fix the login bug"})
	return err
}

// The whole story of a session is in the log on the host -- who started
// what where, with which first message, and what the agent ran -- and
// still is once the box, the only other place that has it, is gone.
func TestAuditSession(t *testing.T) {
	root := auditHost(t, "running")
	require.NoError(t, startAuditedSession(t))

	write(t, filepath.Join(root, ".claude", "projects", "p", "s.jsonl"), strings.Join([]string{
		`{"type":"assistant","session_id":"s","message":{"content":[{"type":"text","text":"hi"},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"go test ./...\necho done"}}]}}`,
		`{"type":"user","session_id":"s","message":{"content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":"boom"}]}}`,
		`{"type":"assistant","session_id":"s","message":{"content":[{"type":"tool_use","id":"t2","name":"Bash","input":{"command":"git push"}}]}}`,
	}, "\n"))
	require.NoError(t, boxClient().Destroy("web-fix"))

	e := auditLines(t)
	require.Len(t, e, 4)
	assert.Equal(t, "run.start", e[0]["event"])
	assert.Equal(t, "ayse", e[0]["sudo_user"], "the person, not root")
	assert.Equal(t, "fix the login bug", e[0]["task"])
	for _, l := range e {
		assert.Equal(t, e[0]["run_id"], l["run_id"])
		assert.Equal(t, "web-fix", l["box"])
		assert.Equal(t, []any{auditRepo}, l["repos"])
		assert.Equal(t, "onctl/fix", l["branch"])
	}
	assert.Equal(t, "go test ./...\necho done", e[1]["command"], "whole, not its first line")
	assert.Equal(t, true, e[1]["failed"])
	assert.Equal(t, "git push", e[2]["command"])
	assert.Nil(t, e[2]["failed"])
	assert.Equal(t, "run.end", e[3]["event"])
	assert.EqualValues(t, 2, e[3]["commands"])
}

// A run nobody could audit must not happen.
func TestAuditUnwritableStopsTheRun(t *testing.T) {
	root := auditHost(t, "running")
	write(t, filepath.Join(root, "file"), "")
	t.Setenv("ONCTL_AUDIT_FILE", filepath.Join(root, "file", "audit.jsonl"))
	assert.ErrorContains(t, startAuditedSession(t), "can't be recorded")
}

// A paused box can't be read without resuming it. The log says what is
// missing instead of staying silent.
func TestAuditPausedBox(t *testing.T) {
	auditHost(t, "paused")
	openRunningBox = func(context.Context, string) (*boxSSH, error) { t.Error("opened"); return nil, errors.New("no") }
	require.NoError(t, startAuditedSession(t))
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
	first, err := auditRunStart(o)
	require.NoError(t, err)
	again, err := auditRunStart(o)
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
	openRunningBox = func(context.Context, string) (*boxSSH, error) { t.Error("opened"); return nil, errors.New("no") }
	require.NoError(t, startAuditedSession(t))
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
