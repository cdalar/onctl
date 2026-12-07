package cmd

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVersionCmd_CommandProperties(t *testing.T) {
	// Test that the command has the expected properties
	assert.Equal(t, "version", versionCmd.Use)
	assert.Equal(t, "Print the version number of onctl", versionCmd.Short)
	assert.NotNil(t, versionCmd.Run)
}

func TestVersion_Variable(t *testing.T) {
	// Test that Version variable is properly declared
	assert.Equal(t, "Not Set", Version)
}

func TestVersionCmd_RunFunction(t *testing.T) {
	// Test that the Run function is not nil and callable
	assert.NotNil(t, versionCmd.Run)
	assert.NotPanics(t, func() {
		versionCmd.Run(versionCmd, []string{})
	})
}

// The commit list is baked in at build time (the release script's git log
// output, base64'd so quotes in subjects survive -ldflags), so decoding must
// round-trip that exact format -- subjects with tabs and quotes included.
func TestBuildCommits_DecodesGitLogFormat(t *testing.T) {
	log := "88da263\t1764324000\tfeat: export 'StreamTar'\n77b03c6\t1763805600\tfix: a\tb\n"
	commits := buildCommits(base64.StdEncoding.EncodeToString([]byte(log)))
	require.Len(t, commits, 2)
	assert.Equal(t, "88da263", commits[0].SHA)
	assert.Equal(t, "feat: export 'StreamTar'", commits[0].Subject)
	assert.Equal(t, time.Unix(1764324000, 0), commits[0].When)
	assert.Equal(t, "fix: a\tb", commits[1].Subject)
}

// A plain `go build` has no commits; `onctl version` must then print only
// the version, not an empty heading or an error.
func TestBuildCommits_EmptyOrGarbage(t *testing.T) {
	assert.Empty(t, buildCommits(""))
	assert.Empty(t, buildCommits("not base64!"))
}

func TestHumanAgo(t *testing.T) {
	assert.Equal(t, "just now", humanAgo(30*time.Second))
	assert.Equal(t, "1 min ago", humanAgo(90*time.Second))
	assert.Equal(t, "15 mins ago", humanAgo(15*time.Minute))
	assert.Equal(t, "1 hour ago", humanAgo(time.Hour))
	assert.Equal(t, "5 hours ago", humanAgo(5*time.Hour+59*time.Minute))
	assert.Equal(t, "6 days ago", humanAgo(6*24*time.Hour))
	assert.Equal(t, "2 months ago", humanAgo(65*24*time.Hour))
	assert.Equal(t, "1 year ago", humanAgo(400*24*time.Hour))
}

// The installer prints `onctl version` right after installing, so a stale
// edge build shows its age there; a plain `go build` has no build time and
// must not print an empty or bogus "Built:" line.
func TestBuiltLine(t *testing.T) {
	now := time.Date(2026, 12, 6, 21, 0, 0, 0, time.UTC)
	assert.Equal(t, "Built: 2026-12-06T18:00:00Z (3 hours ago)", builtLine("2026-12-06T18:00:00Z", now))
	assert.Equal(t, "", builtLine("", now))
	// A format this code doesn't know is still shown, just without the age.
	assert.Equal(t, "Built: yesterday", builtLine("yesterday", now))
}

// `onctl version` prints the Built: line between the version and the commit
// list when the build stamped a time, and leaves it out when it didn't.
func TestVersionCmd_PrintsBuildTime(t *testing.T) {
	prevVersion, prevBuild, prevCommits := Version, BuildTime, Commits
	t.Cleanup(func() { Version, BuildTime, Commits = prevVersion, prevBuild, prevCommits })
	Version, Commits = "v1.2.3", ""

	BuildTime = "2026-12-06T18:00:00Z"
	out := captureStdout(t, func() { versionCmd.Run(versionCmd, nil) })
	assert.Contains(t, out, "Version: v1.2.3\nBuilt: 2026-12-06T18:00:00Z (")

	BuildTime = ""
	out = captureStdout(t, func() { versionCmd.Run(versionCmd, nil) })
	assert.Equal(t, "Version: v1.2.3\n", out)
}
