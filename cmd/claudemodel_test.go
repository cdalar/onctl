package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/cdalar/onctl/pkg/harness"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setModelFlags sets --model and --effort for a test, and clears them
// and the variables after.
func setModelFlags(t *testing.T, model, effort string) {
	t.Helper()
	t.Setenv(envClaudeModel, "")
	t.Setenv(envClaudeEffort, "")
	claudeModelFlag, claudeEffortFlag = model, effort
	t.Cleanup(func() { claudeModelFlag, claudeEffortFlag = "", "" })
}

// sessionModel is the session onctl agent --repo makes with args after
// the separator, and the arguments its new agent is started with: the
// model chosen for it, then args.
func sessionModel(t *testing.T, args ...string) (boxrun.Options, []string) {
	t.Helper()
	o, err := repoRun(claudeCmd, args)
	require.NoError(t, err)
	require.NotNil(t, o.NewSession)
	chosen, err := o.NewSession(context.Background())
	require.NoError(t, err)
	return o, append(chosen, o.Args...)
}

// A run's model is the one asked for on the command line, whatever a
// harness, the environment and onctl.yaml say; below the flag the
// harness's model.json decides, then the variable, then onctl.yaml. The
// effort is picked the same way, on its own.
func TestRunModelPrecedence(t *testing.T) {
	withRepoRun(t)
	setModelFlags(t, "", "")
	claudeRepos = []string{"acme/web"}

	withViper(t, "claude.model", "yaml-model")
	withViper(t, "claude.effort", "max")
	o, got := sessionModel(t)
	assert.Equal(t, []string{"--model", "yaml-model", "--effort", "max"}, got)
	assert.Equal(t, map[string]string{boxrun.LabelModel: "yaml-model", boxrun.LabelEffort: "max"}, o.ExtraLabels)

	t.Setenv(envClaudeModel, "env-model")
	_, got = sessionModel(t)
	assert.Equal(t, []string{"--model", "env-model", "--effort", "max"}, got, "the variable beats onctl.yaml")

	yourHarness(t, "default", harness.ModelFile, `{"model":"harness-model","effort":"low"}`)
	o, got = sessionModel(t)
	assert.Equal(t, []string{"--model", "harness-model", "--effort", "low"}, got, "the harness beats the variable")

	claudeModelFlag = "opus"
	o, got = sessionModel(t)
	assert.Equal(t, []string{"--model", "opus", "--effort", "low"}, got, "--model beats them all")
	assert.Equal(t, map[string]string{boxrun.LabelModel: "opus", boxrun.LabelEffort: "low"}, o.ExtraLabels)
}

// onctl agent -- --model opus worked before there was a flag, and still
// chooses the model: nothing below it adds a second --model, and the box
// is labelled with it.
func TestModelPassedAfterTheSeparator(t *testing.T) {
	withRepoRun(t)
	setModelFlags(t, "", "")
	t.Setenv(envClaudeModel, "env-model")
	claudeRepos = []string{"acme/web"}

	o, got := sessionModel(t, "--model", "opus", "--verbose")
	assert.Equal(t, []string{"--model", "opus", "--verbose"}, got)
	assert.Equal(t, map[string]string{boxrun.LabelModel: "opus"}, o.ExtraLabels)

	claudeModelFlag = "sonnet"
	_, got = sessionModel(t, "--model", "opus", "--verbose")
	assert.Equal(t, []string{"--model", "sonnet", "--verbose"}, got, "onctl's own flag wins, and claude gets one --model")
}

// With nothing chosen claude gets no --model, so your own Claude
// settings, copied to the box, decide; and the box gets no model label.
// boxctl's variable is not onctl's.
func TestNoModelChosen(t *testing.T) {
	withRepoRun(t)
	setModelFlags(t, "", "")
	t.Setenv("BOXCTL_CLAUDE_MODEL", "fable")
	t.Setenv("BOXCTL_CLAUDE_EFFORT", "max")
	claudeRepos = []string{"acme/web"}

	o, got := sessionModel(t)
	assert.Empty(t, got)
	assert.Empty(t, o.ExtraLabels)
}

// A mistyped effort stops the run before a box is made for it, and says
// which efforts there are.
func TestUnknownEffortIsRefused(t *testing.T) {
	withRepoRun(t)
	setModelFlags(t, "", "extreme")
	claudeRepos = []string{"acme/web"}

	_, err := repoRun(claudeCmd, nil)
	require.Error(t, err)
	assert.ErrorContains(t, err, `effort "extreme" (from --effort)`)
	assert.ErrorContains(t, err, "low, medium, high, xhigh, max")

	claudeEffortFlag = ""
	t.Setenv(envClaudeEffort, "turbo")
	_, err = repoRun(claudeCmd, nil)
	assert.ErrorContains(t, err, envClaudeEffort)
}

// A model.json with a misspelled key would silently choose nothing, so
// it's refused -- before a box is made.
func TestHarnessModelFileIsChecked(t *testing.T) {
	withRepoRun(t)
	setModelFlags(t, "", "")
	claudeRepos = []string{"acme/web"}
	yourHarness(t, "default", harness.ModelFile, `{"modle":"sonnet"}`)

	_, err := repoRun(claudeCmd, nil)
	assert.ErrorContains(t, err, harness.ModelFile)
}

// An attended run's model goes to a new session only: one already
// running on the box keeps its own, so the choice is handed over, and
// said, when the session starts rather than added to every attach.
func TestAttendedRunGetsTheModelWithItsNewSession(t *testing.T) {
	withRepoRun(t)
	setModelFlags(t, "sonnet", "High")
	claudeRepos = []string{"acme/web"}
	o, err := repoRun(claudeCmd, []string{"--verbose"})
	require.NoError(t, err)
	assert.Equal(t, []string{"--verbose"}, o.Args)
	require.NotNil(t, o.NewSession)
	args, err := o.NewSession(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{"--model", "sonnet", "--effort", "high"}, args)
	assert.Equal(t, map[string]string{boxrun.LabelModel: "sonnet", boxrun.LabelEffort: "high"}, o.ExtraLabels)
}

// What a new session runs on is said with where it comes from. With
// nothing chosen that is what the settings files on the box will say:
// the harness's managed settings, which Claude Code puts above your own.
func TestModelIsAnnounced(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	setModelFlags(t, "", "")
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".claude"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(`{"model":"fable","effortLevel":"high"}`), 0o644))
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "managed-settings.json"), []byte(`{"model":"haiku"}`), 0o644))
	h, err := harness.Load(dir)
	require.NoError(t, err)

	var said bytes.Buffer
	o := boxrun.Options{Progress: &said}
	require.NoError(t, useModel(&o, h, claudeModelFlags()))
	assert.Empty(t, said.String(), "said when a new session starts, not on every attach")
	_, err = o.NewSession(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "Model: haiku (harness "+h.Label+"'s managed-settings.json); effort: high (your Claude settings)\n", said.String())

	said.Reset()
	claudeModelFlag = "sonnet"
	o = boxrun.Options{Progress: &said}
	require.NoError(t, useModel(&o, nil, claudeModelFlags()))
	_, err = o.NewSession(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "Model: sonnet (--model); effort: high (your Claude settings)\n", said.String())
}

// A box that was already there shows the model of the session started
// on it last: its labels are brought up to the run's, the others kept,
// and a run that chose nothing takes the old model off.
func TestRelabelModel(t *testing.T) {
	have := map[string]string{boxrun.LabelRun: "box", boxrun.LabelModel: "opus", boxrun.LabelEffort: "high"}
	var put []map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/vms":
			_ = json.NewEncoder(w).Encode([]boxesapi.VM{{Name: "claude-web", Labels: have}})
		case r.Method == http.MethodPut && r.URL.Path == "/api/vms/claude-web/labels":
			var body struct {
				Labels map[string]string `json:"labels"`
			}
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			put = append(put, body.Labels)
			_ = json.NewEncoder(w).Encode(boxesapi.VM{Name: "claude-web"})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)
	withProvider(t, &cloud.ProviderBoxes{Client: boxesapi.New(srv.URL, "tok")})

	relabelModel(context.Background(), "claude-web", map[string]string{boxrun.LabelModel: "opus", boxrun.LabelEffort: "high"})
	assert.Empty(t, put, "the labels already say so")

	relabelModel(context.Background(), "claude-web", map[string]string{boxrun.LabelModel: "sonnet"})
	relabelModel(context.Background(), "claude-web", nil)
	assert.Equal(t, []map[string]string{
		{boxrun.LabelRun: "box", boxrun.LabelModel: "sonnet"},
		{boxrun.LabelRun: "box"},
	}, put)
}

// claude status shows the model the run chose, from the box's labels,
// and a dash for a run that left it to the settings.
func TestClaudeStatusShowsTheModel(t *testing.T) {
	vm := taskVM("web-fix-1a2b", "running", `{"status":"running"}`)
	out := captureStdout(t, func() { printTaskStatus(vm, nil) })
	assert.Contains(t, out, "Model:   -\n")

	vm.Labels[boxrun.LabelModel], vm.Labels[boxrun.LabelEffort] = "claude-sonnet-5-5", "medium"
	out = captureStdout(t, func() { printTaskStatus(vm, nil) })
	assert.Contains(t, out, "Model:   claude-sonnet-5-5 (medium)\n")

	assert.Equal(t, "sonnet", modelText(map[string]string{boxrun.LabelModel: "sonnet"}))
	assert.Equal(t, "- (high)", modelText(map[string]string{boxrun.LabelEffort: "high"}))
}
