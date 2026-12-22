package controlplane

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"

	"github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// boxAnswering puts an ssh on PATH that answers StatusScript as a box
// whose project is dir would, Claude blocked in herdr.
func boxAnswering(t *testing.T, dir string) {
	bin := t.TempDir()
	script := "#!/bin/sh\n[ \"$1\" = -O ] && exit 0\nprintf 'dir=" + dir + "\\nmux=herdr\\norigin=https://github.com/acme/api.git\\nbranch=\\npr=\\nherdr={\"result\":{\"workspaces\":[{\"label\":\"claude\",\"agent_status\":\"blocked\"}]}}\\n'\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o755))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())
}

// connecting records the boxes connected to, and connects to all but
// those named in down.
func connecting(down ...string) (Connect, func() []string) {
	var mu sync.Mutex
	var names []string
	return func(_ context.Context, name string) *run.SSH {
			mu.Lock()
			names = append(names, name)
			mu.Unlock()
			for _, d := range down {
				if d == name {
					return nil
				}
			}
			return run.NewSSH(name, "root@"+name)
		}, func() []string {
			mu.Lock()
			defer mu.Unlock()
			sort.Strings(names)
			return append([]string(nil), names...)
		}
}

// On a boxes server the runs are the boxes labelled with one, and what
// they're doing is what the server knows -- an unattended run's reported
// status, or a paused box's state -- without connecting to them: a
// paused box's run shows, and isn't resumed to ask. Only a running box
// that reports nothing (an attended run, in herdr) is asked over ssh,
// and its labels fill in what it didn't say. A box no run is on isn't
// listed or touched.
func TestServerRuns(t *testing.T) {
	boxAnswering(t, "/w/app")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]boxesapi.VM{
			{Name: "goal-api-x", State: "running", Labels: map[string]string{run.LabelRun: "code", run.LabelRepo: "acme/api", run.LabelBranch: "boxctl/x"},
				RunStatus: json.RawMessage(`{"status":"done","pr_url":"https://github.com/acme/api/pull/7"}`)},
			{Name: "claude-old", State: "paused", Labels: map[string]string{run.LabelRun: run.RunBox, run.LabelProject: "/w/old"}},
			{Name: "claude-app", State: "running", Labels: map[string]string{run.LabelRun: run.RunBox, run.LabelProject: "/w/app", run.LabelBranch: "onctl/abc"}},
			{Name: "claude-down", State: "running", Labels: map[string]string{run.LabelRun: run.RunSession}},
			{Name: "junk", State: "running", Labels: map[string]string{run.LabelRun: "code"}, RunStatus: json.RawMessage(`"not a status"`)},
			{Name: "plain", State: "running"},
		})
	}))
	t.Cleanup(srv.Close)
	connect, connected := connecting("claude-down")

	runs, err := (&Server{Client: boxesapi.New(srv.URL, "t"), Connect: connect}).List(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"claude-app", "claude-down"}, connected(), "only running boxes that report nothing are asked")
	byBox := map[string]run.Run{}
	for _, r := range runs {
		byBox[r.Box] = r
	}
	assert.NotContains(t, byBox, "plain", "a box no run is on")
	assert.NotContains(t, byBox, "claude-down", "a box that can't be reached")
	assert.Equal(t, run.Run{Box: "goal-api-x", Repo: "acme/api", Dir: "/root/api", Branch: "boxctl/x", Status: "done", PR: "https://github.com/acme/api/pull/7"}, byBox["goal-api-x"])
	assert.Equal(t, run.Run{Box: "claude-old", Dir: "/w/old", Status: "paused"}, byBox["claude-old"])
	assert.Equal(t, run.Run{Box: "claude-app", Repo: "acme/api", Dir: "/w/app", Branch: "onctl/abc", Mux: "herdr", Status: "blocked"}, byBox["claude-app"],
		"herdr's status from the box, the branch from its labels")
	assert.Contains(t, byBox["junk"].Err, "its reported status", "a status that can't be read says so")
}

// Locally only the running boxes this CLI started runs on are connected
// to: connecting gives root ssh on a VM, which isn't for VMs it never
// touched. One that can't be asked is listed with the error and the
// repository it was started for.
func TestPolledRuns(t *testing.T) {
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\n[ \"$1\" = -O ] && exit 0\nexit 255\n"), 0o755))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())
	connect, connected := connecting()
	p := &Polled{
		Boxes: func(context.Context) ([]run.BoxInfo, error) {
			return []run.BoxInfo{{Name: "web", State: "running"}, {Name: "db", State: "running"}, {Name: "old", State: "paused"}}, nil
		},
		Ours: func(name string) (string, bool) {
			return map[string]string{"web": "acme/web", "old": "acme/old"}[name], name != "db"
		},
		Connect: connect,
	}
	runs, err := p.List(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"web"}, connected(), "db isn't ours, old is paused")
	if assert.Len(t, runs, 2) {
		assert.Equal(t, run.Run{Box: "old", Repo: "acme/old", Status: run.Paused}, runs[0], "listed, so it can be continued")
		assert.Equal(t, "acme/web", runs[1].Repo)
		assert.NotEmpty(t, runs[1].Err)
	}
}
