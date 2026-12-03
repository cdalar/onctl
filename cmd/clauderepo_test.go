package cmd

import (
	"strings"
	"testing"
)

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
