package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeExecService is a boxes service that records the calls `onctl exec`
// makes, in order, and answers exec with result (or a 500 when execFails).
type fakeExecService struct {
	mu        sync.Mutex
	calls     []string
	boxName   string
	result    boxesapi.ExecResult
	execFails bool
}

func (f *fakeExecService) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakeExecService) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeExecService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/api/vms":
		var body struct{ Name string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.boxName = body.Name
		f.mu.Unlock()
		f.record("create")
		_ = json.NewEncoder(w).Encode(boxesapi.VM{Name: body.Name})
	case r.Method == http.MethodGet && r.URL.Path == "/api/vms":
		f.mu.Lock()
		name := f.boxName
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode([]boxesapi.VM{{Name: name, Ready: true}})
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/exec"):
		f.record("exec")
		if f.execFails {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(f.result)
	case r.Method == http.MethodDelete:
		f.record("destroy")
	default:
		http.NotFound(w, r)
	}
}

// runExecCmd runs `onctl exec command` against f, returning what it
// printed on stdout and the exit code it asked for (-1: it did not exit).
func runExecCmd(t *testing.T, f *fakeExecService, timeout time.Duration, command string) (string, int, error) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	withProvider(t, &cloud.ProviderBoxes{Client: boxesapi.New(srv.URL, "t")})

	savedTimeout, savedExit := execTimeout, execExit
	t.Cleanup(func() { execTimeout, execExit = savedTimeout, savedExit })
	execTimeout = timeout
	code := -1
	execExit = func(c int) { code = c }
	execCmd.SetContext(t.Context())
	t.Cleanup(func() { execCmd.SetContext(nil) })

	var err error
	out := captureStdout(t, func() { err = execCmd.RunE(execCmd, []string{command}) })
	return out, code, err
}

// A script reads stdout as one JSON object and $? as the command's exit
// code, and the box must be gone either way.
func TestExecPrintsResultAndDestroysBox(t *testing.T) {
	f := &fakeExecService{result: boxesapi.ExecResult{ExitCode: 0, Stdout: "hi"}}
	out, code, err := runExecCmd(t, f, 30*time.Second, "echo hi")
	require.NoError(t, err)

	var got boxesapi.ExecResult
	require.NoError(t, json.Unmarshal([]byte(out), &got), "stdout must be exactly one JSON object: %q", out)
	assert.Equal(t, "hi", got.Stdout)
	assert.Equal(t, 0, got.ExitCode)
	assert.Equal(t, 0, code)
	assert.Equal(t, []string{"create", "exec", "destroy"}, f.seen())
	assert.Regexp(t, `^agent-exec-[0-9a-f]{8}$`, f.boxName)
}

// A command's own failure is its exit code, not an error of onctl's, and
// still leaves no box behind.
func TestExecPassesCommandExitCodeThrough(t *testing.T) {
	f := &fakeExecService{result: boxesapi.ExecResult{ExitCode: 3, Stderr: "nope"}}
	out, code, err := runExecCmd(t, f, 30*time.Second, "exit 3")
	require.NoError(t, err)

	var got boxesapi.ExecResult
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	assert.Equal(t, 3, got.ExitCode)
	assert.Empty(t, got.Error)
	assert.Equal(t, 3, code)
	assert.Equal(t, "destroy", f.seen()[len(f.seen())-1])
}

// The server runs at most 5 minutes; a longer ask is refused up front
// rather than silently shortened, and costs no box.
func TestExecRefusesTooLongTimeoutBeforeAnyRequest(t *testing.T) {
	f := &fakeExecService{}
	out, code, err := runExecCmd(t, f, 6*time.Minute, "sleep 360")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timeout")
	assert.Empty(t, out)
	assert.Equal(t, -1, code)
	assert.Empty(t, f.seen())
}

// When the exec call itself fails the caller still gets one JSON object
// naming the failure, exit code 1, and the box is destroyed.
func TestExecTransportFailureReportsErrorAndDestroysBox(t *testing.T) {
	f := &fakeExecService{execFails: true}
	out, code, err := runExecCmd(t, f, 30*time.Second, "true")
	require.NoError(t, err)

	var got boxesapi.ExecResult
	require.NoError(t, json.Unmarshal([]byte(out), &got), "stdout: %q", out)
	assert.NotEmpty(t, got.Error)
	assert.Equal(t, 1, code)
	assert.Equal(t, []string{"create", "exec", "destroy"}, f.seen())
}

// Only the boxes service can run it; another provider is told so and
// nothing is sent.
func TestExecNeedsBoxesProvider(t *testing.T) {
	f := &fakeExecService{}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	withProvider(t, &cloud.ProviderHetzner{})
	saved := cloudProvider
	t.Cleanup(func() { cloudProvider = saved })
	cloudProvider = "hetzner"

	err := execCmd.RunE(execCmd, []string{"true"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "-p boxes")
	assert.Empty(t, f.seen())
}
