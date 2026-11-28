package cmd

import (
	"strings"
	"testing"
)

// --repo takes owner/name and nothing else: a URL or a bare name would
// be cloned from the wrong place, or nowhere.
func TestParseRepo(t *testing.T) {
	for in, want := range map[string]string{
		"cdalar/onctl":      "cdalar/onctl",
		" cdalar/onctl.git": "cdalar/onctl",
		"my-org/my.repo_1":  "my-org/my.repo_1",
	} {
		if got, err := parseRepo(in); err != nil || got != want {
			t.Errorf("parseRepo(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "onctl", "https://github.com/cdalar/onctl", "a/b/c", "a b/c"} {
		if got, err := parseRepo(in); err == nil {
			t.Errorf("parseRepo(%q) = %q, want an error", in, got)
		}
	}
}

// The clone lands at /root/<name> and the box is named for it the way
// every Claude box is, so `onctl claude --repo a/x` and `b/x` share one.
func TestRepoDirAndBox(t *testing.T) {
	if got := repoDir("cdalar/onctl"); got != "/root/onctl" {
		t.Errorf("repoDir = %q", got)
	}
	if got := claudeBoxName(repoDir("cdalar/My.Repo")); got != "claude-my-repo" {
		t.Errorf("box = %q", got)
	}
	b := repoBranch()
	if !strings.HasPrefix(b, "onctl/") || len(b) != len("onctl/")+6 || b == repoBranch() {
		t.Errorf("branch = %q, want onctl/<6 hex>, new each time", b)
	}
}

// --repo is a project of its own on the box, so the flags about a
// project here are refused up front rather than half-applied.
func TestRepoConflicts(t *testing.T) {
	defer func() { claudeWorkspace, claudeOwnBox, claudeHandoff, claudeProject = "", false, "", "" }()
	if got := repoConflicts(); len(got) != 0 {
		t.Errorf("nothing set: %v", got)
	}
	claudeWorkspace, claudeHandoff = "auth", "abc"
	if got := strings.Join(repoConflicts(), " "); got != "--workspace --handoff" {
		t.Errorf("conflicts = %q", got)
	}
}

// The way back to a --repo box is the same --repo (a --box from a
// directory here would be another project), on the same provider --
// and the same --box when one was named, since --repo alone goes to
// claude-<name>.
func TestRepoAttachHint(t *testing.T) {
	withCloudProvider(t, "hetzner")
	if got := repoAttachHint("cdalar/onctl"); got != "onctl -p hetzner claude --repo cdalar/onctl" {
		t.Errorf("hint = %q", got)
	}
	claudeBox = "onctl-quiet-otter-1a2b"
	t.Cleanup(func() { claudeBox = "" })
	if got := repoAttachHint("cdalar/onctl"); got != "onctl -p hetzner claude --repo cdalar/onctl --box onctl-quiet-otter-1a2b" {
		t.Errorf("hint = %q", got)
	}
}
