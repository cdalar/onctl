package cmd

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

// No test asks a real model: claude -p on the developer's machine would
// make the tests slow, and their titles different on every run.
func init() {
	titleModels = func() []func(context.Context, string) (string, error) { return nil }
}

// withTitleModel makes answer, or err, what the model says to a title prompt.
func withTitleModel(t *testing.T, answer string, err error) *string {
	t.Helper()
	var asked string
	old := titleModels
	titleModels = func() []func(context.Context, string) (string, error) {
		return []func(context.Context, string) (string, error){func(_ context.Context, prompt string) (string, error) {
			asked = prompt
			return answer, err
		}}
	}
	t.Cleanup(func() { titleModels = old })
	return &asked
}

// The Board shows a task's title, so a long description gets one from a
// model; a short one-line description already is a title, and no model is
// asked for it. A model's answer is made a title (no quotes, no full stop,
// one line), and with no model answering, the first sentence stands in:
// adding a task never fails for want of a title.
func TestTaskTitle(t *testing.T) {
	desc := "after entering the settings. inside the provider selection, pressing escape should return me to the main settings page not to the home page"

	asked := withTitleModel(t, "\"Fix Escape in provider selection.\"\nextra words", nil)
	assert.Equal(t, "add a README", taskTitle(t.Context(), "add a README"))
	assert.Empty(t, *asked, "a short description is its own title")
	assert.Equal(t, "Fix Escape in provider selection", taskTitle(t.Context(), desc))
	assert.Contains(t, *asked, desc, "the model sees the whole description")

	withTitleModel(t, "", errors.New("no claude here"))
	assert.Equal(t, "after entering the settings", taskTitle(t.Context(), desc))

	withTitleModel(t, "   \n", nil)
	assert.Equal(t, "after entering the settings", taskTitle(t.Context(), desc), "an empty answer is no title")

	withTitleModel(t, "", errors.New("down"))
	assert.Equal(t, "two lines", taskTitle(t.Context(), "two lines\nof description"))
}
