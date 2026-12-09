package backlog

import (
	"strconv"

	"github.com/cdalar/onctl/pkg/run"
)

// PauseWhenDone is how long a finished run's box may go unused before the
// boxes server pauses it, so a box someone is looking into isn't paused
// under them. Nothing else would: the backlog deletes it only once the
// next run starts or the pull request is merged.
const PauseWhenDone = "10m"

// StartOptions is what pkg/run starts a's run with (run.StartUnattended),
// on top of o -- the CLI's part: the box's image, size and idle TTL, the
// agent's credentials (o.Env), the GitHub token stored on the box, what's
// said. The box is a.Box, new, with a.Repo cloned on it: on a new branch
// for a code run, on the pull request's own for a follow-up. Its labels
// tell the boxes server and the runs lists what runs there, for which
// item.
//
// overlay, unless "", is the project's notes repository (pkg/overlay),
// cloned beside a.Repo on a code run's new branch, so its pull request
// opens like the code's; the caller adds what the task is told about
// it. A follow-up on a pull request's branch gets none: it pushes to
// that one branch.
func StartOptions(a Action, o run.Options, overlay string) (run.Options, run.Task) {
	branch, follow := run.RepoBranch(), a.Run != Code && a.PR != 0
	if follow {
		branch = a.Branch
	}
	repos := []string{a.Repo}
	if overlay != "" && !follow {
		repos = append(repos, overlay)
	}
	o.Repos, o.DirSet, o.Box, o.Create = repos, true, a.Box, true
	o.Branch, o.BranchExists = branch, follow
	o.GitHub, o.Ephemeral, o.Detach = run.GitHubStore, false, true
	labels := run.RunLabels(string(a.Run), "claude", "", repos, branch)
	labels[run.LabelPauseWhenDone] = PauseWhenDone
	labels[run.LabelBacklog] = strconv.Itoa(a.Item)
	if follow {
		labels[run.LabelPR] = strconv.Itoa(a.PR)
	}
	o.Spec.Labels = labels

	t := run.Task{ID: a.Box, Env: o.Env, Args: o.Args}
	if a.Model != "" {
		t.Args = append(append([]string{}, t.Args...), "--model", a.Model)
	}
	dirs, _ := run.RepoDirs(repos)
	if follow {
		t.Prompt = run.FollowUpPrompt(a.Goal, a.Repo, a.PR, branch)
	} else {
		t.Prompt = run.TaskPrompt(a.Goal, repos, dirs, branch, run.TaskDir(t.ID))
	}
	return o, t
}
