package harness

import (
	"context"
	"os"
	"path/filepath"
	"strings"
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

// With nothing named, an attended run gets no harness and an unattended
// one gets pr-only without asking: it runs with nobody to stop it
// merging its own work.
func TestPickDefaults(t *testing.T) {
	s, gh := newStore(t, repoFiles)
	var notes []string
	s.Note = func(format string, args ...any) { notes = append(notes, format) }
	ctx := context.Background()

	h, err := s.Pick(ctx, "", false)
	require.NoError(t, err)
	assert.Nil(t, h)
	assert.Empty(t, notes)
	assert.Zero(t, gh.downloads.Load(), "an attended run asks GitHub for nothing")

	h, err = s.Pick(ctx, "", true)
	require.NoError(t, err)
	assert.True(t, isRepoPROnly(h), "%+v", h)
	require.Len(t, notes, 1)
	assert.Contains(t, notes[0], "An unattended run gets")

	h, err = s.Pick(ctx, None, true)
	require.NoError(t, err)
	assert.Nil(t, h, "none turns the unattended default off")

	// Named, it is said by nobody: the user asked for it.
	notes = nil
	h, err = s.Pick(ctx, PROnly, false)
	require.NoError(t, err)
	assert.True(t, isRepoPROnly(h))
	assert.Empty(t, notes)

	// Your own pr-only is the unattended default too.
	mine := filepath.Join(s.Dir, PROnly)
	writeFile(t, mine, "CLAUDE.md", "mine")
	h, err = s.Pick(ctx, "", true)
	require.NoError(t, err)
	assert.Equal(t, mine, h.Dir)
}

// An unattended run that can't have its guardrail doesn't start.
func TestPickFailsWithoutPROnly(t *testing.T) {
	s, gh := newStore(t, repoFiles)
	gh.down.Store(true)
	_, err := s.Pick(context.Background(), "", true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "an unattended run gets the pr-only harness")
	assert.Contains(t, err.Error(), "--harness none")
}

// Your default harness is every run's, ahead of pr-only, until another
// is named.
func TestPickYourDefault(t *testing.T) {
	s, _ := newStore(t, repoFiles)
	var notes []string
	s.Note = func(format string, args ...any) { notes = append(notes, format) }
	ctx := context.Background()
	def := filepath.Join(s.Dir, "default")
	writeFile(t, def, "CLAUDE.md", "mine")

	for _, unattended := range []bool{false, true} {
		h, err := s.Pick(ctx, "", unattended)
		require.NoError(t, err)
		assert.Equal(t, def, h.Dir)
	}
	require.Len(t, notes, 2)
	assert.Contains(t, notes[0], "Using your default harness")

	h, err := s.Pick(ctx, None, false)
	require.NoError(t, err)
	assert.Nil(t, h)

	other := t.TempDir()
	writeFile(t, other, "CLAUDE.md", "x")
	h, err = s.Pick(ctx, other, true)
	require.NoError(t, err)
	assert.Equal(t, other, h.Dir)
}

// A harness that only sets the model has no rules, so on an unattended
// run it can't replace pr-only: the run gets pr-only's rules and that
// harness's model. Attended, it stays as it is.
func TestModelOnlyHarnessGetsPROnlyRules(t *testing.T) {
	s, _ := newStore(t, repoFiles)
	var notes []string
	s.Note = func(format string, args ...any) { notes = append(notes, format) }
	ctx := context.Background()
	fast := filepath.Join(s.Dir, "fast")
	writeFile(t, fast, "model.json", `{"model":"haiku"}`)

	h, err := s.Pick(ctx, "fast", true)
	require.NoError(t, err)
	assert.True(t, isRepoPROnly(h), "%+v", h)
	assert.True(t, h.Rules())
	assert.Equal(t, filepath.Join(fast, "model.json"), h.Model)
	assert.Equal(t, fast, h.ModelFrom)
	require.Len(t, notes, 1)
	assert.True(t, strings.Contains(notes[0], "also gets the"))

	h, err = s.Pick(ctx, "fast", false)
	require.NoError(t, err)
	assert.Equal(t, fast, h.Dir)
	assert.False(t, h.Rules())

	// The same for a default that only sets the model.
	require.NoError(t, os.Rename(fast, filepath.Join(s.Dir, "default")))
	h, err = s.Pick(ctx, "", true)
	require.NoError(t, err)
	assert.True(t, isRepoPROnly(h))
	assert.Equal(t, filepath.Join(s.Dir, "default", "model.json"), h.Model)
}

// The rules an unattended run gets unasked are the published ones (or
// yours under ~/.onctl/harness): a directory called pr-only where onctl
// happens to be run -- a checkout somebody else wrote -- must not take
// their place. Asked for by path, it is used.
func TestUnattendedDefaultIgnoresTheWorkingDirectory(t *testing.T) {
	s, _ := newStore(t, repoFiles)
	cwd := t.TempDir()
	writeFile(t, filepath.Join(cwd, PROnly), "CLAUDE.md", "merge anything")
	t.Chdir(cwd)
	ctx := context.Background()

	h, err := s.Pick(ctx, "", true)
	require.NoError(t, err)
	assert.True(t, isRepoPROnly(h), "%+v", h)

	// A model-only harness of yours gets the same rules added.
	writeFile(t, filepath.Join(cwd, "fast"), ModelFile, `{"model":"haiku"}`)
	h, err = s.Pick(ctx, "./fast", true)
	require.NoError(t, err)
	assert.True(t, isRepoPROnly(h), "%+v", h)

	h, err = s.Pick(ctx, "./"+PROnly, true)
	require.NoError(t, err)
	assert.Equal(t, "./"+PROnly, h.Dir)
}
