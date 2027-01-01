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

// --repo also takes an Azure DevOps repository's URL, normalized: no user
// name (an origin often has one), no trailing slash, spaces escaped. Its
// clone URL is itself, and sandbox-proxy's rule names it by host and
// collection/project/repo.
func TestParseRepoAzureDevOps(t *testing.T) {
	for in, want := range map[string]string{
		"https://ado.internal/DefaultCollection/proj/_git/repo":     "https://ado.internal/DefaultCollection/proj/_git/repo",
		"https://org@dev.azure.com/org/proj/_git/repo/":             "https://dev.azure.com/org/proj/_git/repo",
		"https://tfs.internal:8443/tfs/Coll/My%20Project/_git/repo": "https://tfs.internal:8443/tfs/Coll/My%20Project/_git/repo",
	} {
		got, err := ParseRepo(in)
		if err != nil || got != want {
			t.Errorf("ParseRepo(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"http://ado.internal/Coll/proj/_git/repo",    // the proxy injects the PAT over HTTPS only
		"https://ado.internal/proj/_git/repo",        // no collection
		"https://ado.internal/Coll/proj/_git/repo/x", // not the repository
		"https://ado.internal/Coll//proj/_git/repo",  // empty segment
		"git@ssh.dev.azure.com:v3/org/proj/repo",     // ssh can't go through the proxy
	} {
		if got, err := ParseRepo(in); err == nil {
			t.Errorf("ParseRepo(%q) = %q, want an error", in, got)
		}
	}
	const repo = "https://tfs.internal:8443/tfs/Coll/My%20Project/_git/repo"
	if !IsAzureDevOps(repo) || IsAzureDevOps("o/n") {
		t.Error("IsAzureDevOps")
	}
	if RepoName(repo) != "repo" || RepoDir(repo) != "/root/repo" || RepoCloneURL(repo) != repo {
		t.Errorf("name %q, dir %q, clone URL %q", RepoName(repo), RepoDir(repo), RepoCloneURL(repo))
	}
	if host, p := AzureDevOpsRule(repo); host != "tfs.internal" || p != "tfs/Coll/My Project/repo" {
		t.Errorf("rule host %q, path %q", host, p)
	}
	if dirs, _ := RepoDirs([]string{"o/a", repo}); dirs[1] != "/root/workspace/repo" {
		t.Errorf("dirs %v", dirs)
	}
}

// The clone lands at /root/<name> and the box is named for it the way
// every Claude box is, so `onctl agent --repo a/x` and `b/x` share one.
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

// The first message ends every task's instructions, and the agent follows
// it over its rules: ending it at the pull request left pr-merge's agents
// with green pull requests they never merged.
func TestPRInstructionLeavesMergingToTheHarness(t *testing.T) {
	for _, repo := range []string{"acme/web", "https://ado.internal/DefaultCollection/proj/_git/web"} {
		if got := PRInstructionFor(repo); !strings.Contains(got, "opening it doesn't end the task") {
			t.Errorf("%s: the task ends at the pull request: %q", repo, got)
		}
	}
}

// A Board task ends in a pull request the agent opens itself. gh only
// knows GitHub, so on Azure DevOps the agent is told how to open it over
// that repository's REST API, and where the pull request will be.
func TestPRInstructionFor(t *testing.T) {
	if got := PRInstructionFor("acme/web"); got != PRInstruction {
		t.Errorf("GitHub: %q", got)
	}
	const repo = "https://ado.internal/DefaultCollection/proj/_git/web"
	got := PRInstructionFor(repo)
	for _, want := range []string{
		"https://ado.internal/DefaultCollection/proj/_apis/git/repositories/web/pullrequests?api-version=7.0",
		"sourceRefName", "targetRefName", repo + "/pullrequest/",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Azure DevOps: no %q in %q", want, got)
		}
	}
	if strings.Contains(got, "gh pr create") {
		t.Errorf("Azure DevOps has no gh: %q", got)
	}
}
