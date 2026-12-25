package run

import (
	"context"
	"fmt"
	"path"
	"strconv"
	"strings"
)

// An unattended run: the agent is given a task, works on it with nobody
// attached, and the run ends in a pull request. The agent runs detached
// in the box's multiplexer under a runner script (TaskRunner), which
// opens nothing itself until the agent has finished: then it opens the
// pull request the agent wrote down (TaskPrompt), and records how the
// run went in <TaskDir>/status.json -- which the box also reports to its
// host over vsock (boxctl-status), and the boxes server keeps as the
// box's run_status (ReportedStatus).
//
// The run outlives the CLI that started it, so the runner has a GitHub
// token of its own to push and open the pull request: in its environment
// (GitHubEnv), or stored on the box (GitHubStore).

// TasksDir holds a box's unattended runs, one directory each, and
// TasksDir/latest links the newest.
const TasksDir = "/root/.boxctl/goals"

// TaskDir is where the run id keeps its prompt, runner, log and status.
func TaskDir(id string) string { return TasksDir + "/" + id }

// TaskPrompt is what the agent is told: the task, then how the run ends.
// dirs are the clones of repos (parallel slices); with more than one, the
// agent is in the directory above them. The agent pushes and writes each
// pull request to a file (PRFiles) and the runner opens it, so the
// agent's instructions don't depend on the forge or its CLI.
func TaskPrompt(task string, repos, dirs []string, branch, taskDir string) string {
	files := PRFiles(taskDir, dirs)
	if len(repos) == 1 {
		return task + `

---
You're running unattended on a box, in a clone of ` + repos[0] + ` on the new branch ` + branch + `; nobody can answer questions, so make reasonable decisions and say what you assumed. When the task is done: commit your work, push the branch (git push -u origin ` + branch + `), and write the pull request to ` + files[0] + `: its title on the first line, a blank line, then its body. The body must contain the task above, word for word, under "## Task", and a summary of what you changed and anything left undone under "## Summary". Don't open the pull request yourself: it's opened from that file once you finish. If you can't get anywhere, don't push or write the file: say why in your final answer.`
	}
	var list []string
	for i, r := range repos {
		list = append(list, "- "+r+", in "+dirs[i]+"; its pull request goes in "+files[i])
	}
	return task + `

---
You're running unattended on a box, in a directory that holds a clone of each of these repositories, every one on the new branch ` + branch + `:
` + strings.Join(list, "\n") + `

Nobody can answer questions, so make reasonable decisions and say what you assumed. Change only the repositories the task needs. When the task is done, for each repository you changed: commit your work, push the branch (git -C <its directory> push -u origin ` + branch + `), and write its pull request to the file listed with it: the title on the first line, a blank line, then the body. Each body must contain the task above, word for word, under "## Task", and under "## Summary" what you changed in that repository and anything left undone; when the change spans repositories, also say which others it changes. Don't open the pull requests yourself: they're opened from those files once you finish. Leave a repository you didn't change alone: no commit, no push, no file. If you can't get anywhere, don't push or write any file: say why in your final answer.`
}

// FollowUpPrompt is TaskPrompt for a run on an open pull request's
// branch (number n of repo): the same task, ending in a push to that
// branch rather than a new pull request.
func FollowUpPrompt(task, repo string, n int, branch string) string {
	num := strconv.Itoa(n)
	see, comment := "gh pr view "+num, "gh pr comment "+num
	if IsAzureDevOps(repo) { // no gh there
		pr := AzureDevOpsAPI(repo) + "/pullRequests/" + num
		see = "curl -s '" + pr + "?api-version=7.0', and its review comments with curl -s '" + pr + "/threads?api-version=7.0'"
		comment = `curl -s -X POST -H 'Content-Type: application/json' -d '{"comments":[{"content":"..."}]}' '` + pr + `/threads?api-version=7.0'`
	}
	return task + `

---
You're running unattended on a box, in a clone of ` + repo + ` on the branch ` + branch + ` of its open pull request #` + num + ` (see it with ` + see + `; every other branch is fetched too, as origin/<name>). Nobody can answer questions, so make reasonable decisions and say what you assumed. Work on this branch: commit, then push it with a plain git push -- never force-push, never rebase what's already pushed, and don't open a new pull request. If you merge another branch in to resolve a conflict, merge (git merge origin/<branch>), don't rebase. When you're done, add a comment to the pull request (` + comment + `) saying what you changed and anything you assumed. If you can't get anywhere, push nothing: say why in your final answer.`
}

// PRFiles is where the agent writes the pull request for each of dirs:
// pr.md in taskDir for one repository, pr-<its directory's name>.md for
// several.
func PRFiles(taskDir string, dirs []string) []string {
	if len(dirs) <= 1 {
		return []string{taskDir + "/pr.md"}
	}
	files := make([]string, len(dirs))
	for i, d := range dirs {
		files[i] = taskDir + "/pr-" + path.Base(d) + ".md"
	}
	return files
}

// TaskRunner is one unattended run's runner script.
type TaskRunner struct {
	Dir, Branch string
	RepoDirs    []string // the clones to look for pull requests in; Dir itself if empty
	TaskDir     string   // where its prompt, log and status live
	EnvFile     string   // secrets to source and delete first
	Agent       *Agent   // what runs; nil for Claude
	Args        []string // extra arguments for it
	GH          string   // gh to ask about the pull request; "" for the box's
	// REST finds and opens the pull request with gh api (GitHub's REST
	// API) rather than gh pr, which uses GraphQL: an --egress proxy box
	// reaches GitHub through sandbox-proxy, which refuses GraphQL. It is
	// also the only way to open one on Azure DevOps.
	REST bool
	// FollowUp is a run on a pull request that's there already, so finding
	// one says nothing about this run: it has to have pushed to the branch.
	FollowUp bool
	// DetachKeys leaves the run's screen with it still going, told there:
	// the output is in the log, so the screen would be empty, and Ctrl-C on
	// it ends the run. "" to say nothing.
	DetachKeys string
}

// Script is the shell script the session runs: pick up the credentials,
// run the agent to the end (Agent.Task), then find the pull request on the branch in
// each repository -- opening it from the file the agent wrote (PRFiles)
// if it pushed the branch and there's none yet -- and write down how it
// went. status.json's pr_url is the first pull request, pr_urls all of
// them.
func (g TaskRunner) Script() string {
	gh := `gh=/usr/bin/gh; [ -x "$gh" ] || gh=gh`
	if g.GH != "" {
		gh = "gh=" + ShellQuote(g.GH)
	}
	repoDirs := g.RepoDirs
	if len(repoDirs) == 0 {
		repoDirs = []string{g.Dir}
	}
	var calls []string
	for i, f := range PRFiles(g.TaskDir, repoDirs) {
		calls = append(calls, "pr_for "+ShellQuote(repoDirs[i])+" "+ShellQuote(f))
	}
	prFor := `pr_for() {
  u=$(cd "$1" 2>/dev/null && "$gh" pr list --head ` + ShellQuote(g.Branch) + ` --state all --json url --jq '.[0].url' 2>/dev/null)
  if [ -z "$u" ] && [ "$rc" -eq 0 ] && git -C "$1" ls-remote --exit-code --heads origin ` + ShellQuote(g.Branch) + ` >/dev/null 2>&1; then
    if [ -s "$2" ]; then
      tail -n +3 "$2" >"$2.body"
      u=$(cd "$1" && "$gh" pr create --head ` + ShellQuote(g.Branch) + ` --title "$(head -n 1 "$2")" --body-file "$2.body" 2>>"$d/pr.log" | tail -n 1)
    else
      u=$(cd "$1" && "$gh" pr create --head ` + ShellQuote(g.Branch) + ` --fill 2>>"$d/pr.log" | tail -n 1)
    fi
  fi
  if [ -n "$u" ]; then [ -n "$first" ] || first=$u; urls="$urls${urls:+,}\"$u\""; fi
}`
	if g.REST {
		// The same over REST: owner/name from origin's URL, the base is
		// the repository's default branch, and with no file the title and
		// body come from the last commit (gh pr create --fill's, for one).
		//
		// An Azure DevOps origin (.../_git/repo) goes to its REST API with
		// curl instead; the proxy adds the PAT, or the box's .netrc has it
		// (StoreAzureDevOpsLogin). A pull request's description
		// is at most 4000 characters there.
		prFor = `pr_for() {
  case "$(git -C "$1" config --get remote.origin.url)" in
  */_git/*) ado_pr_for "$1" "$2" ;;
  *) gh_pr_for "$1" "$2" ;;
  esac
  if [ -n "$u" ]; then [ -n "$first" ] || first=$u; urls="$urls${urls:+,}\"$u\""; fi
}
pr_text() { # dir file: the title, and the body in file.body
  if [ -s "$2" ]; then
    title=$(head -n 1 "$2"); tail -n +3 "$2" >"$2.body"
  else
    title=$(git -C "$1" log -1 --format=%s); git -C "$1" log -1 --format=%b >"$2.body"
  fi
}
ado_pr_for() {
  o=$(git -C "$1" config --get remote.origin.url)
  api="${o%%/_git/*}/_apis/git/repositories/${o##*/_git/}"
  src=refs/heads/` + ShellQuote(g.Branch) + `
  n=$(curl -fsS "$api/pullrequests?api-version=7.0&searchCriteria.status=all&searchCriteria.sourceRefName=$src" 2>/dev/null | jq -r '.value[0].pullRequestId // empty')
  u=""; [ -z "$n" ] || u="$o/pullrequest/$n"
  if [ -z "$u" ] && [ "$rc" -eq 0 ] && git -C "$1" ls-remote --exit-code --heads origin ` + ShellQuote(g.Branch) + ` >/dev/null 2>&1; then
    pr_text "$1" "$2"
    base=$(curl -fsS "$api?api-version=7.0" 2>>"$d/pr.log" | jq -r '.defaultBranch // empty') && [ -n "$base" ] &&
      n=$(jq -n --arg s "$src" --arg t "$base" --arg title "$title" --rawfile body "$2.body" \
          '{sourceRefName: $s, targetRefName: $t, title: $title, description: $body[0:4000]}' |
        curl -fsS -X POST -H 'Content-Type: application/json' --data-binary @- "$api/pullrequests?api-version=7.0" 2>>"$d/pr.log" |
        jq -r '.pullRequestId // empty') && [ -n "$n" ] && u="$o/pullrequest/$n"
  fi
}
gh_pr_for() {
  r=$(git -C "$1" config --get remote.origin.url | sed -E 's#^.*github\.com[:/]##; s#\.git$##')
  u=$("$gh" api "repos/$r/pulls?state=all&head=${r%%/*}:"` + ShellQuote(g.Branch) + ` --jq '.[0].html_url // empty' 2>/dev/null)
  if [ -z "$u" ] && [ "$rc" -eq 0 ] && git -C "$1" ls-remote --exit-code --heads origin ` + ShellQuote(g.Branch) + ` >/dev/null 2>&1; then
    pr_text "$1" "$2"
    base=$("$gh" api "repos/$r" --jq .default_branch 2>>"$d/pr.log") &&
      u=$("$gh" api "repos/$r/pulls" -f head=` + ShellQuote(g.Branch) + ` -f base="$base" -f title="$title" -F body=@"$2.body" --jq .html_url 2>>"$d/pr.log")
  fi
}`
	}
	a := g.Agent
	if a == nil {
		a = Claude
	}
	start, pushedNothing := "", ""
	if g.FollowUp {
		start = "start=$(git rev-parse HEAD 2>/dev/null)\n"
		pushedNothing = `
elif [ -n "$start" ] && [ "$(git ls-remote origin ` + ShellQuote("refs/heads/"+g.Branch) + ` 2>/dev/null | cut -f1)" = "$start" ]; then status failed "` + a.Bin + ` finished without pushing anything to the pull request: see its answer in the log"`
	}
	var extra []string
	for _, arg := range g.Args {
		extra = append(extra, ShellQuote(arg))
	}
	screen := ""
	if g.DetachKeys != "" {
		screen = "echo " + ShellQuote(a.Title+" is working on its task here, unattended. Leave with "+g.DetachKeys+": Ctrl-C ends the run.") +
			"\necho " + ShellQuote("Its output: "+g.TaskDir+"/claude.log") + "\n"
	}
	return `#!/bin/sh
f=` + ShellQuote(g.EnvFile) + `
if [ -f "$f" ]; then . "$f"; rm -f "$f"; fi
` + a.path() + `; export PATH
# Claude refuses --dangerously-skip-permissions as root unless it's told it's in a sandbox -- which a box is.
IS_SANDBOX=1; export IS_SANDBOX
d=` + ShellQuote(g.TaskDir) + `
` + gh + `
first=""; urls=""
status() { # status error
  printf '{"status":"%s","branch":"%s","pr_url":"%s","pr_urls":[%s],"error":"%s","updated":"%s"}\n' "$1" ` + ShellQuote(g.Branch) + ` "$first" "$urls" "$2" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >"$d/status.json.tmp" && mv "$d/status.json.tmp" "$d/status.json"
  # And to the control plane, over the box's vsock device, if the image
  # can (boxctl-vms's images/claude-agent/boxctl-status): best effort, in
  # the background, waited for at the end. It re-reads the file under a
  # lock, so the last report through is the newest.
  if command -v boxctl-status >/dev/null; then setsid boxctl-status "$d/status.json" >>"$d/status-report.log" 2>&1 </dev/null & fi
}
cd ` + ShellQuote(g.Dir) + ` || { status failed "no project directory"; exit 1; }
# Ctrl-C on the run's screen, or the screen closed: say so, rather than
# leave the status at running for good.
trap 'trap - INT TERM HUP; status failed "interrupted before it finished"; wait; exit 130' INT TERM HUP
status running ""
` + screen + start + `# The log is claude.log whichever agent runs: onctl agent logs reads it.
` + a.Task(strings.Join(extra, " ")) + ` >>"$d/claude.log" 2>&1
rc=$?
# pr_for dir file: the pull request on the branch in dir, opened from file
# (or from the commits, with no file) when the run went well, the branch
# is pushed and it has none yet. A follow-up's is there already.
` + prFor + `
` + strings.Join(calls, "\n") + `
if [ "$rc" -ne 0 ]; then status failed "` + a.Bin + ` exited with status $rc"
elif [ -z "$first" ]; then status failed "` + a.Bin + ` finished without a pull request: it pushed nothing, or opening one failed ($d/pr.log)"` + pushedNothing + `
else status done ""
fi
trap - INT TERM HUP
# Let the reports finish before the session ends: the multiplexer hangs up on the
# session's process group when this exits, which can catch the last
# boxctl-status before setsid has moved it out -- the final report was
# lost that way. Seconds usually; the sender gives up after two minutes.
wait
`
}

// Task is an unattended run to start on a session's box.
type Task struct {
	// ID names the run's directory (TaskDir) and its session.
	ID string
	// Prompt is what the agent is told: TaskPrompt's, or FollowUpPrompt's.
	Prompt string
	// Env is the agent's credentials, staged for the runner to pick up
	// and delete (StageEnv), with GitHubEnv's token.
	Env string
	// Args are extra arguments for the agent.
	Args []string
}

// StartTask starts t on the box s has prepared, detached, in the
// project's directory and on its branch; it returns once the runner is
// running.
func (s *Session) StartTask(ctx context.Context, t Task) error {
	w := NewWorkspace(s.Dir, "")
	w.Session = s.o.agent().Name + "-goal-" + t.ID
	g := TaskRunner{Dir: s.Dir, RepoDirs: s.RepoDirs, Branch: s.o.Branch, Agent: s.o.agent(), TaskDir: TaskDir(t.ID), EnvFile: w.EnvFile(), Args: t.Args, REST: s.o.Spec.EgressProxy || s.o.AzureDevOps != nil, FollowUp: s.o.BranchExists, DetachKeys: s.Mux.DetachKeys()}
	if err := StageEnv(ctx, s.Box, w, t.Env+s.githubEnv); err != nil {
		return fmt.Errorf("passing %s its credentials: %w", s.o.agent().Title, err)
	}
	if err := s.Box.Run(ctx, "umask 077 && mkdir -p "+ShellQuote(g.TaskDir)+" && cat >"+ShellQuote(g.TaskDir+"/prompt.txt"), strings.NewReader(t.Prompt)); err != nil {
		return fmt.Errorf("writing the task on %s: %w", s.Name, err)
	}
	if err := s.Box.Run(ctx, "cat >"+ShellQuote(g.TaskDir+"/run.sh")+" && ln -sfn "+ShellQuote(g.TaskDir)+" "+TasksDir+"/latest", strings.NewReader(g.Script())); err != nil {
		return fmt.Errorf("writing the runner on %s: %w", s.Name, err)
	}
	if err := s.Box.Run(ctx, s.Mux.Start(w, "sh "+ShellQuote(g.TaskDir+"/run.sh"), true), nil); err != nil {
		return fmt.Errorf("starting %s on %s: %w", s.o.agent().Title, s.Name, err)
	}
	return nil
}

// StartUnattended opens o's box (o.Box, the run's own), prepares it and
// starts t there, returning once the runner is running. A box it made is
// deleted if that fails before the runner starts: with no run on it, it
// would never report the status anything waits for.
func StartUnattended(ctx context.Context, b Boxes, o Options, t Task) error {
	if o.Box == "" {
		return fmt.Errorf("an unattended run needs a box of its own to be named")
	}
	s, err := Open(ctx, b, o)
	if err != nil {
		(&Session{o: o, boxes: b, Name: o.Box}).discardIfMade()
		return err
	}
	started := false
	defer func() {
		s.Box.Close()
		if !started && s.Created {
			s.discard()
		}
	}()
	if err := s.Prepare(ctx); err != nil {
		return err
	}
	if err := s.StartTask(ctx, t); err != nil {
		return err
	}
	started = true
	return nil
}
