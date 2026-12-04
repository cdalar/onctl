package cmd

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// taskFakeSSH makes "the box" this machine: the ssh on PATH runs the
// box's command with sh, the box's /root/.boxctl being <root>/boxctl.
func taskFakeSSH(t *testing.T) (root string) {
	t.Helper()
	root = t.TempDir()
	bin := filepath.Join(root, "bin")
	write(t, filepath.Join(bin, "ssh"), `#!/bin/sh
for a; do last=$a; done
exec sh -c "$(printf '%s' "$last" | sed "s#/root/.boxctl#$FAKE_ROOT/boxctl#g")"
`)
	require.NoError(t, os.Chmod(filepath.Join(bin, "ssh"), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_ROOT", root)
	t.Setenv("HOME", root)
	return root
}

func taskTestBox() *boxSSH { return boxrun.NewSSH("goal-web", "root@goal-web") }

// taskLogLine is one of Claude's JSON lines saying text.
func taskLogLine(text string) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"content":[{"type":"text","text":%q}]},"session_id":"s"}`, text)
}

// Without -f the command shows where the run stands and only the end of
// its log: the status first, then the last 200 lines, readable by
// default and exactly as the box has them with --raw.
func TestTaskLogs(t *testing.T) {
	root := taskFakeSSH(t)
	latest := filepath.Join(root, "boxctl", "goals", "latest")
	var log strings.Builder
	for i := 1; i <= 250; i++ {
		log.WriteString(taskLogLine(fmt.Sprintf("step %d", i)) + "\n")
	}
	write(t, filepath.Join(latest, "status.json"), `{"status":"running"}`+"\n")
	write(t, filepath.Join(latest, "claude.log"), log.String())

	var out bytes.Buffer
	require.NoError(t, taskLogs(context.Background(), taskTestBox(), false, false, false, &out))
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	require.Len(t, lines, 201)
	assert.Equal(t, `{"status":"running"}`, lines[0])
	assert.Equal(t, "step 51", lines[1])
	assert.Equal(t, "step 250", lines[200])

	out.Reset()
	require.NoError(t, taskLogs(context.Background(), taskTestBox(), false, true, false, &out))
	lines = strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	require.Len(t, lines, 201)
	assert.Equal(t, taskLogLine("step 250"), lines[200], "--raw passes Claude's lines through unchanged")
}

// A box that never ran a task says so instead of printing nothing.
func TestTaskLogsWithoutATask(t *testing.T) {
	taskFakeSSH(t)
	box := taskTestBox()
	var stderr bytes.Buffer
	box.Stderr = &stderr
	assert.Error(t, taskLogs(context.Background(), box, false, false, false, &bytes.Buffer{}))
	assert.Contains(t, stderr.String(), "no --task run on this box")
}

// -f must return by itself when the run ends, with the status it ended
// with, or a script following a run would hang for good.
func TestLogsFollowStops(t *testing.T) {
	d := t.TempDir()
	latest := filepath.Join(d, "latest")
	write(t, filepath.Join(latest, "status.json"), `{"status":"running"}`)
	write(t, filepath.Join(latest, "claude.log"), "line one\n")
	c := exec.Command("sh", "-c", strings.ReplaceAll(logsScript(true), boxrun.TasksDir, d))
	go func() {
		time.Sleep(time.Second)
		_ = os.WriteFile(filepath.Join(latest, "status.json"), []byte(`{"status":"done"}`), 0o644)
	}()
	done := make(chan []byte)
	go func() {
		out, _ := c.CombinedOutput()
		done <- out
	}()
	select {
	case out := <-done:
		assert.Contains(t, string(out), "line one")
		assert.True(t, strings.HasSuffix(strings.TrimSpace(string(out)), `{"status":"done"}`), "output: %s", out)
	case <-time.After(20 * time.Second):
		_ = c.Process.Kill()
		t.Fatal("logs -f didn't stop when the run finished")
	}
}
