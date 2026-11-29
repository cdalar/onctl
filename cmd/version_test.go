package cmd

import (
	"net/http"
	"net/http/httptest"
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

	// Point at a fake GitHub so the test never needs the network.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	orig := mainCommitsURL
	mainCommitsURL = srv.URL
	defer func() { mainCommitsURL = orig }()

	// We can test that the function doesn't panic when called
	assert.NotPanics(t, func() {
		versionCmd.Run(versionCmd, []string{})
	})
}

// The commit list must come from main's newest commits, newest first, with a
// short SHA and only the subject line, so `onctl version` stays one line each.
func TestLatestMainCommits_ParsesGitHubResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[
		 {"sha":"88da263aaaaaaaaa","commit":{"message":"feat: export StreamTar\n\nbody text","committer":{"date":"2026-11-28T10:00:00Z"}}},
		 {"sha":"77b03c6bbbbbbbbb","commit":{"message":"fix: herdr launch","committer":{"date":"2026-11-22T10:00:00Z"}}}
		]`))
	}))
	defer srv.Close()

	commits, err := latestMainCommits(srv.URL)
	require.NoError(t, err)
	require.Len(t, commits, 2)
	assert.Equal(t, "88da263", commits[0].SHA)
	assert.Equal(t, "feat: export StreamTar", commits[0].Subject)
	assert.Equal(t, time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC), commits[0].When)
}

// A GitHub error (rate limit, outage) must surface as an error, not an empty list
// that reads as "main has no commits".
func TestLatestMainCommits_NonOKIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "rate limited", http.StatusForbidden)
	}))
	defer srv.Close()

	_, err := latestMainCommits(srv.URL)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "403")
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
