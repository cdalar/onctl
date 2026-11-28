package cmd

import (
	"testing"
)

// TestEphemeralRun: a run gets a box of its own unless something says the
// box is meant to last -- --keep, a named box, a detached start (nobody
// is there when Claude exits) or a workspace (a worktree on the project's box).
func TestEphemeralRun(t *testing.T) {
	saved := []*bool{&claudeKeep, &claudeDetach}
	savedStr := []*string{&claudeBox, &claudeWorkspace}
	t.Cleanup(func() {
		for _, b := range saved {
			*b = false
		}
		for _, s := range savedStr {
			*s = ""
		}
	})
	for name, set := range map[string]func(){
		"default":     func() {},
		"--keep":      func() { claudeKeep = true },
		"--box":       func() { claudeBox = "claude-x" },
		"--detach":    func() { claudeDetach = true },
		"--workspace": func() { claudeWorkspace = "auth" },
	} {
		claudeKeep, claudeDetach, claudeBox, claudeWorkspace = false, false, "", ""
		set()
		if got := ephemeralRun(); got != (name == "default") {
			t.Errorf("%s: ephemeralRun() = %v", name, got)
		}
	}
}

// TestSaveBoxWorkWithNothingToSave: a box the project never reached, or a
// project that isn't a repository, has nothing to fetch -- the box can go
// without a connection to it (box is nil here and must not be touched).
func TestSaveBoxWorkWithNothingToSave(t *testing.T) {
	if !saveBoxWork(t.Context(), &claudeTarget{dir: t.TempDir(), name: "x", needsCopy: true}) {
		t.Error("a box without the project must go")
	}
	if !saveBoxWork(t.Context(), &claudeTarget{dir: t.TempDir(), name: "x"}) {
		t.Error("a box with a non-git project must go")
	}
}
