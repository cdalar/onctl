package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A run's model and effort each come from the first source that sets
// one: the flag, what's passed through to claude, then the sources below
// in their order. One source can give the model and another the effort.
func TestResolveModelPrecedence(t *testing.T) {
	flag := ModelSource{ModelFrom: "--model", EffortFrom: "--effort", Model: "flag-model", Effort: "medium"}
	harness := ModelSource{ModelFrom: "harness h", EffortFrom: "harness h", Model: "harness-model", Effort: "low"}
	env := ModelSource{ModelFrom: "ENV_MODEL", EffortFrom: "ENV_EFFORT", Model: "env-model", Effort: "high"}
	config := ModelSource{ModelFrom: "config", EffortFrom: "config", Model: "config-model", Effort: "max"}
	tests := []struct {
		name          string
		flag          ModelSource
		args          []string
		rest          []ModelSource
		model, effort string
		modelFrom     string
		claudeArgs    []string // Args, then what's left of args
	}{
		{name: "nothing chosen passes nothing", rest: []ModelSource{{ModelFrom: "ENV_MODEL"}, {ModelFrom: "config"}}},
		{name: "the flag beats everything", flag: flag, args: []string{"--model", "passed"}, rest: []ModelSource{harness, env, config},
			model: "flag-model", effort: "medium", modelFrom: "--model", claudeArgs: []string{"--model", "flag-model", "--effort", "medium"}},
		{name: "passed through beats the harness", args: []string{"--model", "passed", "--verbose"}, rest: []ModelSource{harness, env, config},
			model: "passed", effort: "low", modelFrom: "-- --model", claudeArgs: []string{"--effort", "low", "--model", "passed", "--verbose"}},
		{name: "passed through as --effort=", args: []string{"--effort=low"}, rest: []ModelSource{env},
			model: "env-model", effort: "low", modelFrom: "ENV_MODEL", claudeArgs: []string{"--model", "env-model", "--effort=low"}},
		{name: "the harness beats the variable", rest: []ModelSource{harness, env, config},
			model: "harness-model", effort: "low", modelFrom: "harness h", claudeArgs: []string{"--model", "harness-model", "--effort", "low"}},
		{name: "the variable beats the config", rest: []ModelSource{env, config},
			model: "env-model", effort: "high", modelFrom: "ENV_MODEL", claudeArgs: []string{"--model", "env-model", "--effort", "high"}},
		{name: "the variable's model, the config's effort", rest: []ModelSource{{ModelFrom: "ENV_MODEL", Model: "env-model"}, config},
			model: "env-model", effort: "max", modelFrom: "ENV_MODEL", claudeArgs: []string{"--model", "env-model", "--effort", "max"}},
		{name: "an effort in any case", flag: ModelSource{EffortFrom: "--effort", Effort: "XHigh"},
			effort: "xhigh", claudeArgs: []string{"--effort", "xhigh"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, args, err := ResolveModel(tt.flag, tt.args, tt.rest)
			require.NoError(t, err)
			assert.Equal(t, tt.model, c.Model)
			assert.Equal(t, tt.effort, c.Effort)
			assert.Equal(t, tt.modelFrom, c.ModelFrom)
			assert.Equal(t, tt.claudeArgs, append(c.Args(), args...), "claude gets each of --model and --effort once at most")
		})
	}
}

// An effort claude doesn't take is refused here, with the ones it does,
// so the run fails before a box is made for it. What's passed through is
// claude's own to check.
func TestResolveModelRefusesUnknownEffort(t *testing.T) {
	_, _, err := ResolveModel(ModelSource{EffortFrom: "--effort", Effort: "extreme"}, nil, nil)
	require.Error(t, err)
	assert.ErrorContains(t, err, `effort "extreme" (from --effort)`)
	assert.ErrorContains(t, err, "low, medium, high, xhigh, max")

	_, _, err = ResolveModel(ModelSource{}, nil, []ModelSource{{EffortFrom: "ENV_EFFORT", Effort: "turbo"}})
	assert.ErrorContains(t, err, "ENV_EFFORT")

	_, _, err = ResolveModel(ModelSource{}, []string{"--effort", "whatever"}, nil)
	assert.NoError(t, err)
}

// --model "" after the separator is no model: the next source decides,
// and claude doesn't get the empty flag, which it would take over the
// one added for that source.
func TestResolveModelDropsAnEmptyPassedFlag(t *testing.T) {
	env := []ModelSource{{ModelFrom: "ENV_MODEL", Model: "sonnet"}}
	for _, args := range [][]string{{"--model", ""}, {"--model="}, {"--model", " ", "--verbose"}} {
		c, rest, err := ResolveModel(ModelSource{}, args, env)
		require.NoError(t, err)
		assert.Equal(t, "sonnet", c.Model, "%q", args)
		got := append(c.Args(), rest...)
		assert.Equal(t, []string{"--model", "sonnet"}, got[:2], "%q", args)
		assert.NotContains(t, strings.Join(got[2:], " "), "--model", "%q", args)
	}
	_, rest, err := ResolveModel(ModelSource{}, []string{"--model", "opus", "x"}, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"--model", "opus", "x"}, rest, "a real value stays where it was")
}

// The model and effort become labels of the box, and the server refuses
// a label with a control character in it -- after the box is asked for.
func TestResolveModelRefusesControlCharacters(t *testing.T) {
	for _, m := range []string{"son\nnet", "a\x1bb"} {
		_, _, err := ResolveModel(ModelSource{}, nil, []ModelSource{{ModelFrom: "ENV_MODEL", Model: m}})
		assert.ErrorContains(t, err, "control character", "%q", m)
		_, _, err = ResolveModel(ModelSource{}, []string{"--model", m}, nil)
		assert.Error(t, err, "passed %q", m)
	}
}

// Lists and claude status show a run's model from its box's labels. A
// run that chose nothing adds none, so they show a dash instead of a
// model the run doesn't use.
func TestModelLabels(t *testing.T) {
	assert.Equal(t, map[string]string{LabelModel: "sonnet", LabelEffort: "medium"}, ModelChoice{Model: "sonnet", Effort: "medium"}.Labels())
	assert.Equal(t, map[string]string{LabelEffort: "high"}, ModelChoice{Effort: "high"}.Labels())
	assert.Empty(t, ModelChoice{}.Labels())
	assert.NotContains(t, ModelChoice{Model: strings.Repeat("m", maxLabel+1)}.Labels(), LabelModel, "too long for the server to keep")
}

// A box made for a run is created with the run's own labels and the
// model's on top; without any, the run's labels are as they were.
func TestOpenAddsTheModelLabels(t *testing.T) {
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\necho copy\n"), 0o755))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	open := func(o Options) map[string]string {
		t.Helper()
		b := &specBoxes{}
		o.Mux, o.Agent, o.Repos, o.Create = Tmux{}, Claude, []string{"acme/api"}, true
		_, err := Open(t.Context(), b, o)
		require.NoError(t, err)
		return b.spec.Labels
	}
	got := open(Options{ExtraLabels: ModelChoice{Model: "sonnet", Effort: "high"}.Labels()})
	assert.Equal(t, map[string]string{LabelRun: RunRepo, LabelAgent: "claude", LabelRepo: "acme/api", LabelModel: "sonnet", LabelEffort: "high"}, got)

	given := map[string]string{LabelRun: "code"}
	got = open(Options{Spec: BoxSpec{Labels: given}, ExtraLabels: map[string]string{LabelModel: "opus"}})
	assert.Equal(t, map[string]string{LabelRun: "code", LabelModel: "opus"}, got)
	assert.Equal(t, map[string]string{LabelRun: "code"}, given, "the caller's labels aren't written to")

	got = open(Options{})
	assert.NotContains(t, got, LabelModel)
	assert.NotContains(t, got, LabelEffort)
}

// What a new session is told it runs on: the choice and where it came
// from, else what the settings files on the box say, else Claude Code's
// own default.
func TestModelDescribe(t *testing.T) {
	settings := []ModelSetting{{From: "harness h's managed-settings.json", Model: "haiku"}, {From: "your Claude settings", Model: "fable", Effort: "high"}}
	assert.Equal(t, "Model: haiku (harness h's managed-settings.json); effort: high (your Claude settings)", ModelChoice{}.Describe(settings))
	assert.Equal(t, "Model: sonnet (--model); effort: high (your Claude settings)", ModelChoice{Model: "sonnet", ModelFrom: "--model"}.Describe(settings))
	assert.Equal(t, "Model: Claude Code's default; effort: Claude Code's default", ModelChoice{}.Describe(nil))
}
