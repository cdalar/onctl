package run

import (
	"regexp"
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
		if got, err := ParseRepo(in); err != nil || got != want {
			t.Errorf("parseRepo(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "onctl", "https://github.com/cdalar/onctl", "a/b/c", "a b/c"} {
		if got, err := ParseRepo(in); err == nil {
			t.Errorf("parseRepo(%q) = %q, want an error", in, got)
		}
	}
}

// The clone lands at /root/<name> and the box is named for it the way
// every Claude box is, so `onctl claude --repo a/x` and `b/x` share one.
func TestRepoDirAndBox(t *testing.T) {
	if got := RepoDir("cdalar/onctl"); got != "/root/onctl" {
		t.Errorf("repoDir = %q", got)
	}
	if got := BoxName(RepoDir("cdalar/My.Repo")); got != "claude-my-repo" {
		t.Errorf("box = %q", got)
	}
	b := RepoBranch()
	if !strings.HasPrefix(b, "onctl/") || len(b) != len("onctl/")+6 || b == RepoBranch() {
		t.Errorf("branch = %q, want onctl/<6 hex>, new each time", b)
	}
}

// TestRepoBranch: every clone gets a branch of its own, so two runs on
// one box can't collide.
func TestRepoBranch(t *testing.T) {
	re := regexp.MustCompile(`^onctl/[0-9a-f]{6}$`)
	seen := map[string]bool{}
	for i := 0; i < 20; i++ {
		b := RepoBranch()
		if !re.MatchString(b) {
			t.Fatalf("repoBranch() = %q, want onctl/<6 hex>", b)
		}
		seen[b] = true
	}
	if len(seen) < 2 {
		t.Errorf("repoBranch returned the same branch %d times", 20)
	}
}
