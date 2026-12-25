package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/cdalar/onctl/pkg/harness"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// Which model Claude runs on the box, and with what effort: --model and
// --effort (boxrun.ResolveModel). Highest first: the flag, a --model or
// --effort passed through to claude after --, the harness's model.json,
// ONCTL_CLAUDE_MODEL/ONCTL_CLAUDE_EFFORT, claude.model/claude.effort in
// onctl.yaml, and last whatever the ~/.claude/settings.json copied to
// the box says -- for which onctl passes nothing.

const (
	envClaudeModel  = "ONCTL_CLAUDE_MODEL"
	envClaudeEffort = "ONCTL_CLAUDE_EFFORT"
)

var claudeModelFlag, claudeEffortFlag string

// claudeModelFlags are --model and --effort, as a run's first source.
func claudeModelFlags() boxrun.ModelSource {
	return boxrun.ModelSource{ModelFrom: "--model", EffortFrom: "--effort", Model: claudeModelFlag, Effort: claudeEffortFlag}
}

// harnessModel is a harness's model.json: {"model": "...", "effort":
// "..."}, either optional.
type harnessModel struct {
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

// modelSources are where a run's model and effort come from below the
// flag and the passed-through arguments, highest first: h's model.json,
// the variables, onctl.yaml.
func modelSources(h *harness.Harness) ([]boxrun.ModelSource, error) {
	var srcs []boxrun.ModelSource
	if h != nil && h.Model != "" {
		data, err := os.ReadFile(h.Model)
		if err != nil {
			return nil, err
		}
		var m harnessModel
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&m); err != nil {
			return nil, fmt.Errorf("%s: %w", h.Model, err)
		}
		from := "harness " + h.Label
		if h.ModelFrom != "" {
			from = "harness " + h.ModelFrom
		}
		srcs = append(srcs, boxrun.ModelSource{ModelFrom: from, EffortFrom: from, Model: m.Model, Effort: m.Effort})
	}
	return append(srcs,
		boxrun.ModelSource{ModelFrom: envClaudeModel, EffortFrom: envClaudeEffort, Model: os.Getenv(envClaudeModel), Effort: os.Getenv(envClaudeEffort)},
		boxrun.ModelSource{ModelFrom: "claude.model in onctl.yaml", EffortFrom: "claude.effort in onctl.yaml", Model: viper.GetString("claude.model"), Effort: viper.GetString("claude.effort")},
	), nil
}

// useModel resolves the model and effort of o's run -- flag first, then
// o.Args, then h's and your settings -- and has the run use them: the
// labels of a box made for it, and claude's arguments. An unattended run
// gets them in o.Args, and what they are is said now; an attended one
// when a new session starts, since one already running keeps its own
// model. Everything is checked here, before any box is created.
func useModel(o *boxrun.Options, h *harness.Harness, flag boxrun.ModelSource, unattended bool) error {
	srcs, err := modelSources(h)
	if err != nil {
		return err
	}
	c, args, err := boxrun.ResolveModel(flag, o.Args, srcs)
	if err != nil {
		return err
	}
	o.Args, o.ExtraLabels = args, c.Labels()
	progress := o.Progress
	announce := func() {
		if progress != nil {
			_, _ = fmt.Fprintln(progress, c.Describe(boxModelSettings(h)))
		}
	}
	if unattended {
		announce()
		o.Args = append(c.Args(), o.Args...)
		return nil
	}
	o.NewSession = func(context.Context) ([]string, error) {
		announce()
		return c.Args(), nil
	}
	return nil
}

// boxModelSettings are the settings files that decide the model and
// effort on the box when nothing is chosen: the harness's
// managed-settings.json (/etc/claude-code, which beats user settings),
// then your copied ~/.claude/settings.json.
func boxModelSettings(h *harness.Harness) []boxrun.ModelSetting {
	var out []boxrun.ModelSetting
	if h != nil && slices.Contains(h.Managed, "managed-settings.json") {
		if m, ok := settingsModel(filepath.Join(h.Dir, "managed-settings.json")); ok {
			m.From = "harness " + h.Label + "'s managed-settings.json"
			out = append(out, m)
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		if m, ok := settingsModel(filepath.Join(home, ".claude", "settings.json")); ok {
			m.From = "your Claude settings"
			out = append(out, m)
		}
	}
	return out
}

// settingsModel is the model and effortLevel of a Claude settings file.
func settingsModel(path string) (boxrun.ModelSetting, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return boxrun.ModelSetting{}, false
	}
	var s struct {
		Model       string `json:"model"`
		EffortLevel string `json:"effortLevel"`
	}
	if json.Unmarshal(data, &s) != nil {
		return boxrun.ModelSetting{}, false
	}
	return boxrun.ModelSetting{Model: s.Model, Effort: s.EffortLevel}, true
}

// relabelModel brings the model labels of a boxes box that was already
// there up to want, the run's (a new box got them when it was made):
// without one of them, the box's is taken off. Best effort: the run goes
// on without it.
func relabelModel(ctx context.Context, name string, want map[string]string) {
	c := newClient()
	vms, err := c.List(ctx)
	if err != nil {
		return
	}
	i := slices.IndexFunc(vms, func(vm boxesapi.VM) bool { return vm.Name == name })
	if i < 0 {
		return
	}
	have := vms[i].Labels
	if have[boxrun.LabelModel] == want[boxrun.LabelModel] && have[boxrun.LabelEffort] == want[boxrun.LabelEffort] {
		return
	}
	labels := maps.Clone(have)
	delete(labels, boxrun.LabelModel)
	delete(labels, boxrun.LabelEffort)
	if labels == nil {
		labels = map[string]string{}
	}
	maps.Copy(labels, want)
	if _, err := c.SetLabels(ctx, name, labels); err != nil {
		fmt.Fprintf(os.Stderr, "warning: couldn't record the model on %s: %v\n", name, err)
	}
}

// modelText is a box's model as its labels give it, with the effort
// after it; "-" with neither.
func modelText(labels map[string]string) string {
	m, e := labels[boxrun.LabelModel], labels[boxrun.LabelEffort]
	switch {
	case m == "" && e == "":
		return "-"
	case e == "":
		return m
	case m == "":
		return "- (" + e + ")"
	}
	return m + " (" + e + ")"
}

func init() {
	claudeCmd.Flags().StringVar(&claudeModelFlag, "model", "", "model for the agent on the box, passed to claude --model as given (an alias like sonnet, or a full name); default: a harness's "+harness.ModelFile+", "+envClaudeModel+", claude.model in onctl.yaml, else your Claude settings")
	claudeCmd.Flags().StringVar(&claudeEffortFlag, "effort", "", "effort level for the agent on the box ("+strings.Join(boxrun.Efforts, ", ")+"); default: a harness's "+harness.ModelFile+", "+envClaudeEffort+", claude.effort in onctl.yaml, else your Claude settings")
	_ = claudeCmd.RegisterFlagCompletionFunc("effort", cobra.FixedCompletions(boxrun.Efforts, cobra.ShellCompDirectiveNoFileComp))
}
