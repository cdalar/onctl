package run

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/cdalar/onctl/internal/providerboxes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeBoxesAPI is the boxes API's list and resume, over boxes in the
// given states; resuming makes one running and ready.
func fakeBoxesAPI(t *testing.T, vms ...providerboxes.VM) (*ServiceBoxes, *[]string) {
	var mu sync.Mutex
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/vms":
			_ = json.NewEncoder(w).Encode(vms)
		case r.Method == http.MethodPost && r.URL.Path == "/api/vms/"+vms[0].Name+"/resume":
			calls = append(calls, "resume "+vms[0].Name)
			vms[0].State, vms[0].Ready = "running", true
			_ = json.NewEncoder(w).Encode(vms[0])
		default:
			calls = append(calls, r.Method+" "+r.URL.Path)
			http.Error(w, "unexpected", http.StatusTeapot)
		}
	}))
	t.Cleanup(srv.Close)
	return &ServiceBoxes{Client: providerboxes.New(srv.URL, "tok"), ReadyTimeout: 5 * time.Second}, &calls
}

// A paused box is resumed, and nothing else is asked of the service: no
// create beside it.
func TestServiceBoxesResumesAPausedBox(t *testing.T) {
	s, calls := fakeBoxesAPI(t, providerboxes.VM{Name: "claude-onctl", State: "paused"})
	created, err := s.ensure(context.Background(), "claude-onctl", BoxSpec{}, false)
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, []string{"resume claude-onctl"}, *calls)
}

// Without create, a box that isn't there is ErrNoBox, and none is made.
func TestServiceBoxesMissingIsErrNoBox(t *testing.T) {
	s, calls := fakeBoxesAPI(t, providerboxes.VM{Name: "other", State: "running", Ready: true})
	_, err := s.ensure(context.Background(), "claude-onctl", BoxSpec{}, false)
	assert.ErrorIs(t, err, ErrNoBox)
	assert.Empty(t, *calls)
}

// A box in a state a run can't use (stopping, failed) is an error naming
// it, not a wait.
func TestServiceBoxesRefusesABoxInAnotherState(t *testing.T) {
	s, _ := fakeBoxesAPI(t, providerboxes.VM{Name: "claude-onctl", State: "failed"})
	_, err := s.ensure(context.Background(), "claude-onctl", BoxSpec{}, false)
	assert.EqualError(t, err, "claude-onctl is failed")
}
