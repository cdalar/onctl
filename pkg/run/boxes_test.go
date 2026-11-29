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
	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeVMProvider is a provider with the VMs it lists, recording what's
// done to them; what VMBoxes doesn't call panics (the nil interface).
type fakeVMProvider struct {
	cloud.CloudProviderInterface
	vms   []cloud.Vm
	calls []string
}

func (f *fakeVMProvider) List() (cloud.VmList, error)       { return cloud.VmList{List: f.vms}, nil }
func (f *fakeVMProvider) ListPaused() (cloud.VmList, error) { return cloud.VmList{}, nil }
func (f *fakeVMProvider) CreateSSHKey(string) (string, error) {
	f.calls = append(f.calls, "sshkey")
	return "key-1", nil
}
func (f *fakeVMProvider) Deploy(v cloud.Vm) (cloud.Vm, error) {
	f.calls = append(f.calls, "deploy "+v.Name)
	return v, nil
}
func (f *fakeVMProvider) Resume(v cloud.Vm) (cloud.Vm, error) {
	f.calls = append(f.calls, "resume "+v.Name+" key="+v.SSHKeyID)
	return cloud.Vm{Name: v.Name, IP: "10.0.0.9"}, nil
}

func vmBoxes(id string, vms ...cloud.Vm) (*VMBoxes, *fakeVMProvider) {
	fake := &fakeVMProvider{vms: vms}
	return &VMBoxes{Client: box.Wrap(id, fake), PublicKey: "/dev/null"}, fake
}

// A stopped VM that List returns (ac, aws) has no address: Open must
// resume it, not hand it back as is and fail to ssh (seen with a paused
// ac box: "claude-onctl has no address to ssh to").
func TestVMBoxesResumesAStoppedVMFromList(t *testing.T) {
	v, fake := vmBoxes("ac", cloud.Vm{Name: "claude-onctl", Status: "stopped", Provider: "ac"})
	vm, created, err := v.ensure("claude-onctl", BoxSpec{}, false)
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, "10.0.0.9", vm.IP, "the resumed VM's address, not the stopped record's")
	assert.Equal(t, []string{"sshkey", "resume claude-onctl key=key-1"}, fake.calls)
}

func TestVMBoxesUsesARunningVMAsIs(t *testing.T) {
	v, fake := vmBoxes("ac", cloud.Vm{Name: "claude-onctl", Status: "running", IP: "192.168.65.4", Provider: "ac"})
	vm, created, err := v.ensure("claude-onctl", BoxSpec{}, false)
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, "192.168.65.4", vm.IP)
	assert.Empty(t, fake.calls, "a running VM is used as is")
}

// A dead fc microVM (its firecracker process gone, e.g. after a host
// reboot) can't be used or resumed: a new one is made in its place, as
// onctl create does, rather than the name being refused as taken.
func TestVMBoxesRecreatesADeadMicroVM(t *testing.T) {
	v, fake := vmBoxes("fc", cloud.Vm{Name: "claude-onctl", Status: "dead", Provider: "fc"})
	_, created, err := v.ensure("claude-onctl", BoxSpec{}, true)
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, []string{"sshkey", "deploy claude-onctl"}, fake.calls)
}

// A VM that isn't there is ErrNoBox without create, so the CLI can say
// how to start one; nothing is made.
func TestVMBoxesMissingIsErrNoBox(t *testing.T) {
	v, fake := vmBoxes("hetzner")
	_, _, err := v.ensure("claude-onctl", BoxSpec{}, false)
	assert.ErrorIs(t, err, ErrNoBox)
	assert.Equal(t, []string{"sshkey"}, fake.calls)
}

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
