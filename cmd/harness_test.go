package cmd

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cdalar/onctl/pkg/forge"
	"github.com/cdalar/onctl/pkg/harness"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const harnessTestSHA = "0123456789abcdef0123456789abcdef01234567"

// harnessGitHub is GitHub for the harness repository in a test: which
// repositories it was asked about, and down, which fails every request.
type harnessGitHub struct {
	asked atomic.Value // the last repository asked for a commit
	down  atomic.Bool
}

// withHarnessRepo stands in for GitHub with a harness repository holding
// pr-only and docs, whatever its name, and gives the test a home
// directory of its own with no GitHub token. ONCTL_HARNESS_REPO is o/h.
func withHarnessRepo(t *testing.T) *harnessGitHub {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range map[string]string{
		"pr-only/CLAUDE.md":             "never merge",
		"pr-only/managed-settings.json": `{"permissions":{"deny":["Bash(gh pr merge:*)"]}}`,
		"docs/CLAUDE.md":                "# Docs only",
	} {
		require.NoError(t, tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "r-0123456/" + name, Mode: 0o644, Size: int64(len(body))}))
		_, err := tw.Write([]byte(body))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())

	gh := &harnessGitHub{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gh.down.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		switch {
		case len(parts) == 5 && parts[0] == "repos" && parts[3] == "commits" && parts[4] == "main":
			gh.asked.Store(parts[1] + "/" + parts[2])
			_, _ = w.Write([]byte(harnessTestSHA))
			return
		case len(parts) == 4 && parts[2] == "tar.gz" && parts[3] == harnessTestSHA:
			_, _ = w.Write(buf.Bytes())
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	t.Setenv("HOME", t.TempDir())
	t.Setenv(envHarnessRepo, "o/h")
	oldAPI, oldDownload, oldToken := harnessAPI, harnessDownload, forge.GitHubToken
	harnessAPI, harnessDownload = srv.URL, srv.URL
	forge.GitHubToken = func(context.Context, string) (string, error) { return "", nil }
	t.Cleanup(func() { harnessAPI, harnessDownload, forge.GitHubToken = oldAPI, oldDownload, oldToken })
	return gh
}

// yourHarness writes one of your own harnesses, under the test's home.
func yourHarness(t *testing.T, name, file, body string) string {
	t.Helper()
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	dir := filepath.Join(home, ".onctl", "harness", name)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte(body), 0o644))
	return dir
}

func runHarnessLsJSON(t *testing.T) ([]harness.Entry, error) {
	t.Helper()
	require.NoError(t, harnessLsCmd.Flags().Set("output", "json"))
	t.Cleanup(func() { _ = harnessLsCmd.Flags().Set("output", "table") })
	harnessLsCmd.SetContext(context.Background())
	var runErr error
	out := captureStdout(t, func() { runErr = runHarnessLs(harnessLsCmd, nil) })
	var hs []harness.Entry
	if runErr == nil {
		require.NoError(t, json.Unmarshal([]byte(out), &hs), out)
	}
	return hs, runErr
}

// Yours are listed first, your default marked, then the repository's.
func TestHarnessLs(t *testing.T) {
	withHarnessRepo(t)
	t.Chdir(t.TempDir())
	yourHarness(t, "default", "CLAUDE.md", "# My rules")
	harnessCmd.SetContext(context.Background())
	out := captureStdout(t, func() { require.NoError(t, runHarnessLs(harnessCmd, nil)) })
	assert.Regexp(t, `(?m)^NAME +SOURCE +FILES +DESCRIPTION$`, out)
	assert.Regexp(t, `(?m)^default \(default\) +yours +CLAUDE.md +My rules$`, out)
	assert.Regexp(t, `(?m)^pr-only +o/h +CLAUDE.md,managed-settings.json +never merge$`, out)

	hs, err := runHarnessLsJSON(t)
	require.NoError(t, err)
	var names []string
	for _, h := range hs {
		names = append(names, h.Name)
	}
	assert.Equal(t, []string{"default", "docs", "pr-only"}, names)
	assert.True(t, hs[0].Default)
	assert.Equal(t, "yours", hs[0].Source)
}

// GitHub out of reach doesn't hide your own harnesses: they need nothing
// from it. With none of your own there is nothing to list, and it says
// why.
func TestHarnessLsWithoutTheRepository(t *testing.T) {
	gh := withHarnessRepo(t)
	t.Chdir(t.TempDir())
	gh.down.Store(true)
	_, err := runHarnessLsJSON(t)
	assert.ErrorContains(t, err, "harnesses from o/h@main")

	yourHarness(t, "mine", "CLAUDE.md", "x")
	hs, err := runHarnessLsJSON(t)
	require.NoError(t, err)
	require.Len(t, hs, 1)
	assert.Equal(t, "mine", hs[0].Name)
}

// Listing harnesses reads this machine's directories and a public
// repository: it needs no provider and no login. onctl.yaml isn't read
// for it by the provider setup, so it reads the file itself to find
// which repository to ask.
func TestHarnessLsNeedsNoProvider(t *testing.T) {
	gh := withHarnessRepo(t)
	t.Setenv(envHarnessRepo, "")
	t.Setenv("ONCTL_CLOUD", "")
	dir := t.TempDir()
	t.Chdir(dir)
	for _, c := range []string{"harness", "ls"} {
		cmd, _, err := rootCmd.Find([]string{"harness", c})
		require.NoError(t, err)
		assert.NoError(t, rootCmd.PersistentPreRunE(cmd, nil), c)
	}

	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".onctl"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".onctl", "onctl.yaml"), []byte("claude:\n  harnessRepo: acme/rules\n"), 0o644))
	// The file's setting must not outlive the test in viper.
	t.Cleanup(func() {
		_ = viper.MergeConfigMap(map[string]any{"claude": map[string]any{"harnessRepo": ""}})
	})
	hs, err := runHarnessLsJSON(t)
	require.NoError(t, err)
	assert.Equal(t, "acme/rules", gh.asked.Load())
	require.NotEmpty(t, hs)
	assert.Equal(t, "acme/rules", hs[0].Source)
}

// A mistyped format fails before anything is asked of GitHub.
func TestHarnessLsChecksTheFormatFirst(t *testing.T) {
	gh := withHarnessRepo(t)
	require.NoError(t, harnessLsCmd.Flags().Set("output", "yaml"))
	t.Cleanup(func() { _ = harnessLsCmd.Flags().Set("output", "table") })
	assert.ErrorContains(t, runHarnessLs(harnessLsCmd, nil), "unknown output format")
	assert.Nil(t, gh.asked.Load())
}

// The harness repository is the variable's, else onctl.yaml's, else the
// default (""), and never a BOXCTL_ variable's.
func TestHarnessRepoSetting(t *testing.T) {
	t.Setenv(envHarnessRepo, "")
	t.Setenv("BOXCTL_HARNESS_REPO", "old/rules")
	withViper(t, "claude.harnessRepo", "")
	assert.Equal(t, "", harnessRepo())
	withViper(t, "claude.harnessRepo", "me/rules")
	assert.Equal(t, "me/rules", harnessRepo())
	t.Setenv(envHarnessRepo, "env/rules")
	assert.Equal(t, "env/rules", harnessRepo())
}

// The harnesses are onctl's own on this machine: under ~/.onctl.
func TestHarnessStoreIsUnderOnctlsDirectory(t *testing.T) {
	withHarnessRepo(t)
	home, _ := os.UserHomeDir()
	s, err := harnessStore(nil)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(home, ".onctl", "harness"), s.Dir)
	assert.Equal(t, filepath.Join(home, ".onctl", "harness-cache"), s.Cache)
	assert.Equal(t, "o/h", s.Repo)
}

// useHarness picks as the flag says and hands the run the step that
// puts the harness on the box; with no harness there is no such step.
func TestUseHarness(t *testing.T) {
	withHarnessRepo(t)
	ctx := context.Background()
	var said bytes.Buffer

	o := boxrun.Options{Progress: &said}
	h, err := useHarness(ctx, "", false, &o)
	require.NoError(t, err)
	assert.Nil(t, h)
	assert.Nil(t, o.Configure, "an attended run with nothing named gets no harness")

	h, err = useHarness(ctx, "", true, &o)
	require.NoError(t, err)
	require.NotNil(t, h)
	assert.Equal(t, "pr-only (o/h@main 0123456)", h.Label)
	assert.NotNil(t, o.Configure)
	assert.Contains(t, said.String(), "An unattended run gets the pr-only (o/h@main 0123456) harness")

	o = boxrun.Options{}
	_, err = useHarness(ctx, "nope", false, &o)
	assert.ErrorContains(t, err, "--harness nope")
	assert.Nil(t, o.Configure)
}

// onctl claude --task runs with nobody to stop it merging its own work,
// so it gets pr-only's rules unless told otherwise; --harness none is
// how to say so. An attended run gets a harness only when one is named
// or is your default.
func TestClaudeHarnessFlag(t *testing.T) {
	started := withTaskRun(t)
	t.Cleanup(func() { claudeHarnessArg = "" })
	claudeRepos, claudeTask = []string{"acme/web"}, "fix the login bug"
	run := func() boxrun.Options {
		t.Helper()
		var err error
		captureStdout(t, func() { err = claudeCmd.RunE(claudeCmd, nil) })
		require.NoError(t, err)
		return started.o
	}

	assert.NotNil(t, run().Configure, "an unattended run gets pr-only")
	claudeHarnessArg = harness.None
	assert.Nil(t, run().Configure, "--harness none")

	claudeHarnessArg = "nope"
	n := started.count
	assert.ErrorContains(t, claudeCmd.RunE(claudeCmd, nil), "--harness nope")
	assert.Equal(t, n, started.count, "a harness that can't be found stops the run before a box is made")

	claudeTask, claudeHarnessArg = "", ""
	o, task, err := repoRun(claudeCmd, nil)
	require.NoError(t, err)
	assert.Nil(t, task)
	assert.Nil(t, o.Configure, "an attended run gets none")
	claudeHarnessArg = "docs"
	o, _, err = repoRun(claudeCmd, nil)
	require.NoError(t, err)
	assert.NotNil(t, o.Configure, "--harness docs")
	claudeHarnessArg = ""
	yourHarness(t, "default", "CLAUDE.md", "mine")
	o, _, err = repoRun(claudeCmd, nil)
	require.NoError(t, err)
	assert.NotNil(t, o.Configure, "your default harness")
}
