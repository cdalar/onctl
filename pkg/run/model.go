package run

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// Which model Claude runs on the box, and with what effort. Both are
// passed to claude there as its own --model and --effort flags, which
// beat the model and effortLevel of the settings.json copied to the box
// -- so the copied settings stay the fallback without being rewritten.
// The model's name is passed as given: an alias (opus, sonnet) is
// resolved by the Claude Code on the box.

// Efforts are the effort levels claude --effort takes.
var Efforts = []string{"low", "medium", "high", "xhigh", "max"}

// What a ModelChoice's ModelFrom and EffortFrom say for a value found in
// the arguments passed through to claude.
const (
	passedModelFrom  = "-- --model"
	passedEffortFrom = "-- --effort"
)

// ModelSource is one place a run's model and effort can come from, "" for
// one it doesn't set. ModelFrom and EffortFrom name it in what's said.
type ModelSource struct{ ModelFrom, EffortFrom, Model, Effort string }

// ModelChoice is the model and effort a run uses, and where each came
// from; "" for nothing chosen (the copied settings, or Claude's default).
type ModelChoice struct {
	Model, Effort         string
	ModelFrom, EffortFrom string
	// passedModel, passedEffort: the value is in the passed-through
	// arguments already, so Args adds nothing for it.
	passedModel, passedEffort bool
}

// ResolveModel picks a run's model and effort, each from the first that
// sets one: flag, then args (a --model or --effort among what's passed
// through to claude), then rest in its order. args comes back with at
// most the --model and --effort that were chosen: an empty one, or one
// flag overrides, is taken out, because claude would take it over the one
// Args adds. An effort level claude doesn't take is refused -- before any
// box exists -- except a passed-through one, which is claude's to check.
func ResolveModel(flag ModelSource, args []string, rest []ModelSource) (ModelChoice, []string, error) {
	var c ModelChoice
	take := func(s ModelSource) {
		if m := strings.TrimSpace(s.Model); c.Model == "" && m != "" {
			c.Model, c.ModelFrom = m, s.ModelFrom
		}
		if e := strings.TrimSpace(s.Effort); c.Effort == "" && e != "" {
			c.Effort, c.EffortFrom = strings.ToLower(e), s.EffortFrom
		}
	}
	take(flag)
	args = dropFlag(dropFlag(args, "--model", c.Model != ""), "--effort", c.Effort != "")
	if v, ok := passedFlag(args, "--model"); ok {
		c.Model, c.ModelFrom, c.passedModel = v, passedModelFrom, true
	}
	if v, ok := passedFlag(args, "--effort"); ok {
		c.Effort, c.EffortFrom, c.passedEffort = v, passedEffortFrom, true
	}
	for _, s := range rest {
		take(s)
	}
	// Both end up in the box's labels, which the server refuses with a
	// control character in them -- after the box is asked for.
	if strings.ContainsFunc(c.Model, unicode.IsControl) {
		return ModelChoice{}, args, fmt.Errorf("model %q (from %s) has a control character in it", c.Model, c.ModelFrom)
	}
	if strings.ContainsFunc(c.Effort, unicode.IsControl) {
		return ModelChoice{}, args, fmt.Errorf("effort %q (from %s) has a control character in it", c.Effort, c.EffortFrom)
	}
	if c.Effort != "" && !c.passedEffort && !slices.Contains(Efforts, c.Effort) {
		return ModelChoice{}, args, fmt.Errorf("effort %q (from %s): use one of %s", c.Effort, c.EffortFrom, strings.Join(Efforts, ", "))
	}
	return c, args, nil
}

// dropFlag removes flag from args where its value is blank (`flag ""`,
// `flag=`), or wherever it is when all is set.
func dropFlag(args []string, flag string, all bool) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == flag && i+1 < len(args) && (all || strings.TrimSpace(args[i+1]) == "") {
			i++
			continue
		}
		if v, ok := strings.CutPrefix(a, flag+"="); ok && (all || strings.TrimSpace(v) == "") {
			continue
		}
		out = append(out, a)
	}
	return out
}

// passedFlag finds flag's value in args: "flag value" or "flag=value".
func passedFlag(args []string, flag string) (string, bool) {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1], true
		}
		if v, ok := strings.CutPrefix(a, flag+"="); ok {
			return v, true
		}
	}
	return "", false
}

// Args are what claude gets for the choice, besides what's passed through.
func (c ModelChoice) Args() []string {
	var a []string
	if c.Model != "" && !c.passedModel {
		a = append(a, "--model", c.Model)
	}
	if c.Effort != "" && !c.passedEffort {
		a = append(a, "--effort", c.Effort)
	}
	return a
}

// Labels record the choice on the run's box (LabelModel, LabelEffort),
// for the lists and claude status to show. Nothing chosen is no label,
// and so is a model too long for the server to keep.
func (c ModelChoice) Labels() map[string]string {
	l := map[string]string{}
	if c.Model != "" && len(c.Model) <= maxLabel {
		l[LabelModel] = c.Model
	}
	if c.Effort != "" && len(c.Effort) <= maxLabel {
		l[LabelEffort] = c.Effort
	}
	return l
}

// ModelSetting is what a settings file on the box says the model and
// effort are; From names it in Describe.
type ModelSetting struct{ From, Model, Effort string }

// Describe is the line saying what the run uses. settings are what the
// settings files on the box say, highest precedence first, which apply
// where nothing is chosen.
func (c ModelChoice) Describe(settings []ModelSetting) string {
	part := func(v, from string, setting func(ModelSetting) string) string {
		if v != "" {
			return v + " (" + from + ")"
		}
		for _, s := range settings {
			if v := setting(s); v != "" {
				return v + " (" + s.From + ")"
			}
		}
		return "Claude Code's default"
	}
	return "Model: " + part(c.Model, c.ModelFrom, func(s ModelSetting) string { return s.Model }) +
		"; effort: " + part(c.Effort, c.EffortFrom, func(s ModelSetting) string { return s.Effort })
}
