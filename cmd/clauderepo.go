package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/cdalar/onctl/pkg/project"
	boxrun "github.com/cdalar/onctl/pkg/run"

	"github.com/spf13/cobra"
)

// onctl agent --repo owner/name: no project here. A box of the selected
// provider named claude-<name>, the repository's default branch cloned
// from GitHub onto a new branch of its own (onctl/<id>), and Claude
// started in it -- attached, or with --detach. The box is the project's
// box like any other: run with the same --repo again, onctl agent comes
// back to it (the clone isn't made again), and onctl pause/destroy apply.
//
// --repo can be given more than once (or comma-separated). The clones
// then sit side by side under boxrun.RepoWorkspace, Claude starts in
// that directory, and every repository gets the same new branch.
//
// --task and --issue start Claude on the repositories unattended
// (claudetask.go), and --pr works on an open pull request's branch
// (claudepr.go). Each of those runs gets a new box of its own.

// claudeRepos is --repo, as given.
var claudeRepos []string

// parseRepos checks every --repo value, dropping repeats. Two
// repositories with the same name (a/x, b/x) would be cloned to the same
// directory, so that is refused up front rather than halfway through
// cloning.
func parseRepos(specs []string) ([]string, error) {
	var repos []string
	names := map[string]string{} // name -> repo
	for _, spec := range specs {
		repo, err := boxrun.ParseRepo(spec)
		if err != nil {
			return nil, err
		}
		name := boxrun.RepoName(repo)
		if prev, ok := names[name]; ok {
			if prev == repo {
				continue
			}
			return nil, fmt.Errorf("--repo: %s and %s would both be cloned to a directory called %s", prev, repo, name)
		}
		names[name] = repo
		repos = append(repos, repo)
	}
	return repos, nil
}

// githubRepos is the repositories of repos on GitHub, not Azure DevOps.
func githubRepos(repos []string) []string {
	var gh []string
	for _, r := range repos {
		if !boxrun.IsAzureDevOps(r) {
			gh = append(gh, r)
		}
	}
	return gh
}

// checkAzureDevOps refuses what an Azure DevOps repository can't do yet:
// --issue talks to GitHub's API.
func checkAzureDevOps(repos []string) error {
	if claudeIssue != 0 && len(azureDevOpsRepos(repos)) > 0 {
		return errors.New("--issue works with GitHub repositories only, for now")
	}
	return nil
}

// repoConflicts names the claude flags that make no sense with --repo,
// --task, --issue or --pr: the ones about a project here, or a box that
// holds one.
func repoConflicts() []string {
	var conflicts []string
	for _, f := range []struct {
		flag string
		set  bool
	}{
		{"--workspace", claudeWorkspace != ""}, {"--own-box", claudeOwnBox},
		{"--handoff", claudeHandoff != ""}, {"--dir", claudeDir != ""},
	} {
		if f.set {
			conflicts = append(conflicts, f.flag)
		}
	}
	return conflicts
}

// repoRun is the run --repo, --task, --issue and --pr describe: its
// options, and for an unattended run the task to start there (nil for
// an attended one). Everything that can fail without a box fails here.
func repoRun(cmd *cobra.Command, args []string) (boxrun.Options, *boxrun.Task, error) {
	var none boxrun.Options
	if err := checkTaskText(claudeTask); err != nil {
		return none, nil, err
	}
	if conflicts := repoConflicts(); len(conflicts) > 0 {
		return none, nil, fmt.Errorf("--repo, --task, --issue and --pr work on a repository cloned on a box, so they can't be combined with %s", strings.Join(conflicts, ", "))
	}
	repos, err := reposToUse()
	if err != nil {
		return none, nil, err
	}
	if err := checkAzureDevOps(repos); err != nil {
		return none, nil, err
	}
	if err := checkPRFlags(claudePR, repos, claudeIssue); err != nil {
		return none, nil, err
	}
	// task is what Claude is asked to do unattended; "" for an attended
	// run. slugText names the run's box and branch.
	task, slugText := claudeTask, claudeTask
	switch {
	case claudeIssue < 0:
		return none, nil, fmt.Errorf("--issue %d: use an issue number", claudeIssue)
	case claudeIssue != 0 && len(repos) != 1:
		return none, nil, errors.New("--issue is an issue of one repository: pass a single --repo")
	case claudeIssue != 0:
		task, slugText = issueTask(repos[0], claudeIssue, claudeTask), fmt.Sprintf("issue %d", claudeIssue)
	case claudePR != 0 && claudeTask == "":
		slugText = fmt.Sprintf("pr %d", claudePR)
	}
	if claudeBootstrap {
		switch {
		case claudeProject == "":
			return none, nil, errors.New("--bootstrap writes a project repository's notes for --repo's repositories: name it with --project owner/name-project")
		case claudeIssue != 0 || claudePR != 0:
			return none, nil, errors.New("--bootstrap is a run of its own: not with --issue or --pr")
		}
		// --task, if given, is guidance for the canned discovery task.
		task, slugText = strings.TrimSpace(project.BootstrapTask+"\n\n"+claudeTask), "bootstrap notes"
	}
	// cloned is every repository on the box: repos, then the
	// project's.
	cloned := repos
	if claudeProject != "" {
		if claudePR != 0 {
			return none, nil, errors.New("--project works on a new branch, not on a pull request's: leave it out with --pr")
		}
		ov, err := boxrun.ParseRepo(claudeProject)
		if err != nil {
			return none, nil, fmt.Errorf("--project: %w", err)
		}
		// Checked like --repo: it is cloned beside them.
		if cloned, err = parseRepos(append(append([]string{}, repos...), ov)); err != nil {
			return none, nil, err
		}
		if len(cloned) == len(repos) {
			return none, nil, fmt.Errorf("--project %s is also a --repo", ov)
		}
	}
	env, apiKey, err := claudeRunEnv()
	if err != nil {
		return none, nil, err
	}
	o := claudeOptions(cmd, env, apiKey, args)
	o.Repos = repos
	// An unattended run gets the pr-only harness unless --harness says
	// otherwise.
	h, err := useHarness(cmd.Context(), claudeHarnessArg, task != "", &o)
	if err != nil {
		return none, nil, err
	}
	if err := useRunModel(&o, h, task != ""); err != nil {
		return none, nil, err
	}
	if task == "" && claudePR == 0 {
		o.Branch, o.AttachHint = boxrun.RepoBranch(), repoAttachHint(repos, claudeBox)
		if claudeProject != "" {
			if err := projectSession(cmd.Context(), &o, repos, cloned); err != nil {
				return none, nil, err
			}
		}
		if err := azureDevOpsOnBox(&o, cloned, ""); err != nil {
			return none, nil, err
		}
		return o, nil, applyEgress(&o, cloned, "")
	}

	// The run pushes with nobody attached to lend a token (or, for --pr,
	// clones a branch before anyone is), so it has one of its own: in the
	// agent's environment, or stored on the box -- or, with --egress, the
	// proxy has it.
	if claudeEgress == "" && len(githubRepos(cloned)) > 0 && claudeGitHub != githubEnv && claudeGitHub != githubStore {
		return none, nil, fmt.Errorf("--task, --issue and --pr need a GitHub token on the box to push the branch and open the pull request, so they can't run with --github %s: leave --github out, and the agent gets ONCTL_GITHUB_TOKEN, gh's, or the token you're asked for", claudeGitHub)
	}
	if task != "" {
		if env == "" && claudeEgress == "" {
			return none, nil, errors.New("a task runs without you, so Claude can't log in on the box with /login: run onctl agent login once, or use --claude-auth api-key")
		}
		if claudePrompt != "" {
			return none, nil, errors.New("--prompt is an attended run's first message: give an unattended run its instructions with --task")
		}
	}
	// The run's own box, named for the repository (or the workspace of
	// several) and the task; --box names the box, not the branch.
	prefix := "workspace"
	if len(repos) == 1 {
		prefix = boxrun.RepoName(repos[0])
	}
	gen, err := newBoxName(cmd.Context(), prefix, slugText)
	if err != nil {
		return none, nil, err
	}
	name := gen.box()
	if claudeBox != "" {
		name = claudeBox
	}
	// Asked for here, not when the box is prepared, so a run with no
	// token fails before a box is made for it. Azure DevOps' PAT is
	// applyEgress's or azureDevOpsOnBox's, unless --pr needs it first.
	var token string
	if gh := githubRepos(cloned); len(gh) > 0 {
		if token, err = githubToken(name, strings.Join(gh, ", ")); err != nil {
			return none, nil, err
		}
	}
	branch := gen.branch()
	if claudePR != 0 {
		// The pull request's branch, not a new one.
		if token == "" {
			if token, err = azureDevOpsPAT(name, repos[0]); err != nil {
				return none, nil, err
			}
		}
		if branch, err = prBranch(cmd.Context(), repos[0], claudePR, token); err != nil {
			return none, nil, err
		}
	}
	kind := ""
	if task != "" {
		kind = unattendedRunKind()
	}
	// DirSet: the repositories are the project, whatever --box holds.
	o.Box, o.DirSet = name, true
	o.Branch, o.BranchExists = branch, claudePR != 0
	if claudeEgress != "" {
		// The token stays here, for the proxy; the box gets a placeholder
		// and opens its pull requests over REST (TaskRunner.REST).
		if err := applyEgress(&o, cloned, token); err != nil {
			return none, nil, err
		}
	} else {
		pat := token
		if len(githubRepos(cloned)) > 0 {
			// --github env or store, with the token asked for above: the
			// run needs one, so this isn't env's own lookup that goes on
			// without.
			o.GitHubSet = true
			o.GitHubToken = func(string, string) (string, error) { return token, nil }
			pat = "" // token is GitHub's
		}
		if err := azureDevOpsOnBox(&o, cloned, pat); err != nil {
			return none, nil, err
		}
	}
	o.Repos = cloned
	o.Spec.Labels = runLabels(kind, cloned, branch, claudeIssue, claudePR)
	if task == "" {
		o.AttachHint = repoAttachHint(repos, name)
		return o, nil, nil
	}
	o.Detach = true
	dirs, _ := boxrun.RepoDirs(cloned)
	prompt := boxrun.TaskPrompt(task, cloned, dirs, branch, boxrun.TaskDir(gen.id))
	if claudePR != 0 {
		prompt = boxrun.FollowUpPrompt(task, repos[0], claudePR, branch)
	}
	if len(cloned) > len(repos) {
		n := len(repos)
		add := projectPrompt
		if claudeBootstrap {
			add = projectBootstrapPrompt
		}
		src, err := projectSourceFor(cmd.Context(), cloned[n], token)
		if err != nil {
			return none, nil, err
		}
		more, err := add(cmd.Context(), src, cloned[n], dirs[n], repos, dirs[:n])
		if err != nil {
			return none, nil, err
		}
		prompt += more
	}
	if claudeEgress != "" {
		env = o.Env // the placeholders applyEgress put there
	}
	return o, &boxrun.Task{ID: gen.id, Prompt: prompt, Env: env, Args: o.Args}, nil
}

// projectSession makes o, an attended run on repos, one on --project:
// cloned is repos and the project repository, and Claude is told about its
// notes. The box is the project's own, claude-<name>-project, unless
// --box names one: several repositories' default, claude-workspace, would
// be every project's.
func projectSession(ctx context.Context, o *boxrun.Options, repos, cloned []string) error {
	n := len(repos)
	src, err := projectSourceFor(ctx, cloned[n], "")
	if err != nil {
		return err
	}
	dirs, _ := boxrun.RepoDirs(cloned)
	sayCheckingNotes(cloned[n])
	ts, err := projectTargets(ctx, src, cloned[n], repos, dirs[:n])
	if err != nil {
		return err
	}
	if o.Box == "" {
		o.Box = projectBox(cloned[n])
	}
	// DirSet: a box holding something else is refused, not worked on.
	o.Repos, o.DirSet = cloned, true
	o.AttachHint = projectAttachHint(repos, claudeBox)
	instruct(o, project.SessionPrompt(cloned[n], dirs[n], ts))
	return nil
}

// projectBox is the name of project repository repo's own box. BoxName
// cuts a long name short, and two projects cut to the same one would be
// worked on together on one box: such a name gets some of repo's hash.
func projectBox(repo string) string {
	box := boxrun.BoxName(boxrun.RepoDir(repo))
	if strings.TrimPrefix(box, "claude-") == strings.ToLower(boxrun.RepoName(repo)) {
		return box
	}
	sum := sha256.Sum256([]byte(strings.ToLower(repo)))
	return box + "-" + hex.EncodeToString(sum[:2])
}

// runRepo is onctl agent --repo, --project, --task, --issue or --pr: runClaude's
// shape, with a clone from GitHub on the box in place of a copy from
// here -- or, for a task, an unattended start in place of the attach.
func runRepo(cmd *cobra.Command, args []string) error {
	o, task, err := repoRun(cmd, args)
	if err != nil {
		return err
	}
	if task != nil {
		return runTask(cmd, o, *task)
	}
	s, err := openSession(cmd.Context(), o)
	if err != nil {
		return err
	}
	defer s.End()
	o.Box = s.Name
	if _, err := auditRunStart(o, ""); err != nil {
		return err
	}
	return prepareAndStart(cmd.Context(), s)
}

// repoAttachHint is the command that comes back to a --repo box: the
// same --repo (--box from a directory here would be another project),
// with the same --box when the box was named (the tui names a new one
// each time; --repo alone would go to claude-<name>), naming the
// provider when it isn't the default.
func repoAttachHint(repos []string, box string) string {
	hint := "onctl agent --repo " + strings.Join(repos, ",")
	if box != "" {
		hint += " --box " + box
	}
	if onBoxes() {
		return hint
	}
	return "onctl -p " + cloudProvider + " " + strings.TrimPrefix(hint, "onctl ")
}

func init() {
	claudeCmd.Flags().StringSliceVarP(&claudeRepos, "repo", "R", nil, "GitHub repository (owner/name), or Azure DevOps one (https://host/collection/project/_git/repo), to clone on a box of its own (claude-<name>), on a new onctl/... branch, instead of copying a project from here; repeat or comma-separate for several, cloned side by side (with --task, --issue or --pr the default is this directory's origin)")
}
