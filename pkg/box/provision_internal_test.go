package box

import (
	"testing"

	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/stretchr/testify/assert"
)

// fc and ch need KVM, which only Linux has: elsewhere they're refused
// before anything is made, and a Mac user is told what works there.
// boxes is a remote API and ac is Apple containers: neither needs KVM.
func TestLocalVMMCheck(t *testing.T) {
	for _, id := range []string{"fc", "ch"} {
		assert.NoError(t, LocalVMMCheck(id, "linux"))
		err := LocalVMMCheck(id, "darwin")
		if !assert.Error(t, err) {
			continue
		}
		assert.Contains(t, err.Error(), "Linux")
		assert.Contains(t, err.Error(), "-p ac", "a Mac user should be told what does work there")
		assert.Error(t, LocalVMMCheck(id, "windows"))
	}
	for _, id := range []string{"ac", "boxes"} {
		assert.NoError(t, LocalVMMCheck(id, "darwin"), id)
	}
}

// Every provider left takes an image, so CheckSetup lets one through.
func TestCheckSetup_Image(t *testing.T) {
	assert.NoError(t, Wrap("boxes", &cloud.ProviderBoxes{}).CheckSetup(cloud.Vm{Image: "debian-12"}, Setup{}))
}

// A failed upload or apply doesn't stop the steps after it: each is
// reported as it starts and ends, in Setup's order, and every failure
// comes back joined. (The VM here refuses connections, so each step
// fails.)
func TestProvision_ReportsEveryStepAndKeepsGoing(t *testing.T) {
	key := writeEncryptedKey(t) // never parsed: the missing upload fails first, and apply fails to dial
	conn, err := Wrap("fc", cloud.ProviderFC{}).Connect(cloud.Vm{Name: "web", IP: "127.0.0.1"}, ConnectOptions{KeyFile: key, Port: 1})
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	err = Wrap("fc", cloud.ProviderFC{}).Provision(conn, Setup{
		Uploads:    []Transfer{{Local: "/nonexistent/file", Remote: "file"}},
		ApplyFiles: []string{"setup.sh"},
		Progress: func(s Step) {
			state := "start"
			if s.Done {
				state = "fail"
				if s.Err == nil {
					state = "ok"
				}
			}
			seen = append(seen, string(s.Kind)+" "+s.Item+" "+state)
		},
	})
	assert.Equal(t, []string{
		"upload /nonexistent/file start", "upload /nonexistent/file fail",
		"apply setup.sh start", "apply setup.sh fail",
	}, seen)
	assert.ErrorContains(t, err, "upload /nonexistent/file")
	assert.ErrorContains(t, err, "apply setup.sh")
}
