package boxesapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// execAnswering answers exec with each of codes in turn, then the last.
func execAnswering(t *testing.T, codes ...int) (*Client, *atomic.Int32) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(calls.Add(1)) - 1
		_ = json.NewEncoder(w).Encode(ExecResult{ExitCode: codes[min(i, len(codes)-1)]})
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, "t"), &calls
}

// A box the server calls ready can still be starting its sshd, and the
// server's exec goes over ssh: the first runs exit 255 -- which failed
// every key authorization on a box just made. They're run again until
// the box answers; the command's own failure (any other code) isn't,
// and neither is 255 once wait is over.
func TestExecWhenUp(t *testing.T) {
	saved := execRetryDelay
	t.Cleanup(func() { execRetryDelay = saved })
	execRetryDelay = time.Millisecond

	c, calls := execAnswering(t, 255, 255, 0)
	res, err := c.ExecWhenUp(t.Context(), "b", "true", time.Second, 5*time.Second)
	if err != nil || res.ExitCode != 0 || calls.Load() != 3 {
		t.Errorf("once sshd answers: %+v, %v after %d execs", res, err, calls.Load())
	}

	c, calls = execAnswering(t, 1)
	if res, _ := c.ExecWhenUp(t.Context(), "b", "false", time.Second, 5*time.Second); res.ExitCode != 1 || calls.Load() != 1 {
		t.Errorf("a failing command was run again: exit %d after %d execs", res.ExitCode, calls.Load())
	}

	c, _ = execAnswering(t, 255)
	if res, _ := c.ExecWhenUp(t.Context(), "b", "true", time.Second, 20*time.Millisecond); res.ExitCode != 255 {
		t.Errorf("sshd never answering: exit %d", res.ExitCode)
	}
}
