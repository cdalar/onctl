package harness

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeFile(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "CLAUDE.md", "never merge")
	writeFile(t, dir, "managed-settings.json", `{"permissions":{"deny":["Bash(gh pr merge:*)"]}}`)
	writeFile(t, dir, "commands/open-pr.md", "open a PR")
	writeFile(t, dir, "skills/x/node_modules/junk.js", "skipped")
	writeFile(t, dir, "README.txt", "not part of a harness")

	h, err := Load(dir)
	require.NoError(t, err)
	assert.Equal(t, []string{"CLAUDE.md", "managed-settings.json"}, h.Managed)
	assert.Equal(t, []string{"commands/open-pr.md"}, h.Config)
	assert.True(t, h.Rules())
	assert.Empty(t, h.Model)
}

// What can't work on the box is refused here, before a box exists.
func TestLoadRejects(t *testing.T) {
	_, err := Load(t.TempDir())
	assert.ErrorContains(t, err, "has none of")

	bad := t.TempDir()
	writeFile(t, bad, "managed-settings.json", `{not json`)
	_, err = Load(bad)
	assert.ErrorContains(t, err, "managed-settings.json")
}

// The managed files go to /etc/claude-code and the agents, skills and
// commands to ~/.claude; model.json and harness.json are read on this
// machine and never leave it.
func TestCopySteps(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "CLAUDE.md", "never merge")
	writeFile(t, dir, "managed-settings.json", `{}`)
	writeFile(t, dir, "agents/reviewer.md", "a")
	writeFile(t, dir, "skills/pr/SKILL.md", "s")
	writeFile(t, dir, "commands/open-pr.md", "c")
	writeFile(t, dir, "model.json", `{"model":"opus"}`)
	writeFile(t, dir, "harness.json", `{"description":"d"}`)

	h, err := Load(dir)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "model.json"), h.Model)
	steps := h.copySteps()
	require.Len(t, steps, 2)
	assert.Contains(t, steps[0].remote, "tar -xzf - -C /etc/claude-code")
	assert.Equal(t, []string{"CLAUDE.md", "managed-settings.json"}, steps[0].files)
	assert.Contains(t, steps[1].remote, "tar -xzf - -C ~/.claude")
	assert.Equal(t, []string{"agents/reviewer.md", "skills/pr/SKILL.md", "commands/open-pr.md"}, steps[1].files)
}

// A harness with only a model.json has nothing for the box.
func TestModelOnlyHarnessCopiesNothing(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "model.json", `{"model":"opus"}`)
	h, err := Load(dir)
	require.NoError(t, err)
	assert.False(t, h.Rules())
	assert.Empty(t, h.copySteps())
	assert.NoError(t, h.Apply(context.Background(), nil, nil, nil), "no box is reached for it")
}

func isRepoPROnly(h *Harness) bool {
	return h != nil && h.Label == "pr-only (o/h@main 0123456)"
}

// With nothing named a run gets no harness, and GitHub is asked for
// nothing; a named one is said by nobody, since the user asked for it.
func TestPickDefaults(t *testing.T) {
	s, gh := newStore(t, repoFiles)
	var notes []string
	s.Note = func(format string, args ...any) { notes = append(notes, format) }
	ctx := context.Background()

	h, err := s.Pick(ctx, "")
	require.NoError(t, err)
	assert.Nil(t, h)
	assert.Empty(t, notes)
	assert.Zero(t, gh.downloads.Load(), "a run with no harness asks GitHub for nothing")

	h, err = s.Pick(ctx, PROnly)
	require.NoError(t, err)
	assert.True(t, isRepoPROnly(h))
	assert.Empty(t, notes)
}

// Your default harness is every run's, and said, until another is named.
func TestPickYourDefault(t *testing.T) {
	s, _ := newStore(t, repoFiles)
	var notes []string
	s.Note = func(format string, args ...any) { notes = append(notes, format) }
	ctx := context.Background()
	def := filepath.Join(s.Dir, "default")
	writeFile(t, def, "CLAUDE.md", "mine")

	h, err := s.Pick(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, def, h.Dir)
	require.Len(t, notes, 1)
	assert.Contains(t, notes[0], "Using your default harness")

	h, err = s.Pick(ctx, None)
	require.NoError(t, err)
	assert.Nil(t, h)

	other := t.TempDir()
	writeFile(t, other, "CLAUDE.md", "x")
	h, err = s.Pick(ctx, other)
	require.NoError(t, err)
	assert.Equal(t, other, h.Dir)
}

// A harness that only sets the model is used as it is: it has no rules,
// and none are added.
func TestModelOnlyHarness(t *testing.T) {
	s, _ := newStore(t, repoFiles)
	fast := filepath.Join(s.Dir, "fast")
	writeFile(t, fast, "model.json", `{"model":"haiku"}`)

	h, err := s.Pick(context.Background(), "fast")
	require.NoError(t, err)
	assert.Equal(t, fast, h.Dir)
	assert.False(t, h.Rules())
}
