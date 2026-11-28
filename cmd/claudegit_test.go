package cmd

import (
	"os"
	"path/filepath"
	"testing"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

func TestBoxRemoteURL(t *testing.T) {
	if got := boxrun.BoxRemoteURL("claude-web", "/Users/me/web"); got != "root@claude-web.box:/Users/me/web" {
		t.Fatal(got)
	}
	if sshProxyHost("claude-web.box") != "claude-web" {
		t.Fatal("ssh-proxy must strip the .box the remote URL adds")
	}
}

func TestClaudeSubcommands(t *testing.T) {
	for _, name := range []string{"fetch", "push"} {
		c, _, err := rootCmd.Find([]string{"claude", name})
		if err != nil || c.Name() != name {
			t.Errorf("onctl claude %s: %v %v", name, c, err)
		}
	}
}

func TestProjectDirFlag(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	repo := t.TempDir()
	run(t, repo, "git", "init", "-q")
	sub := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	prev := claudeProject
	t.Cleanup(func() { claudeProject = prev })

	claudeProject = sub
	got, err := projectDir()
	want, _ := filepath.EvalSymlinks(repo)
	if gotReal, _ := filepath.EvalSymlinks(got); err != nil || gotReal != want {
		t.Fatalf("--project in a subdirectory: got %q, %v; want the repository, %q", got, err, want)
	}
	plain := t.TempDir()
	claudeProject = plain
	if got, err := projectDir(); err != nil || got != plain {
		t.Fatalf("outside git: got %q, %v", got, err)
	}
	claudeProject = filepath.Join(plain, "missing")
	if _, err := projectDir(); err == nil {
		t.Fatal("a missing --project was accepted")
	}
}
