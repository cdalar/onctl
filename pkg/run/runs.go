package run

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ProjectMarker on the box records which project it holds, so a box is
// never handed a second one by running onctl agent --box from another
// directory.
const ProjectMarker = "/root/.boxctl/project"

// Claude's runs on boxes, as the tui's :runs view lists them: a
// proof of concept of working the way herdr does, each run a box of
// its own. A new run is `onctl agent --repo` detached on a new box,
// in herdr (whose agent status says when Claude is waiting) with a
// GitHub token stored there (so Claude can open the PR it's asked to
// open when it's done). The view polls every box over ssh, and a desktop
// notification goes out when a Claude starts waiting for you. On a
// provider other than boxes only the VMs onctl agent started a run on
// from here (the registry) are polled: connecting to a VM gives root ssh
// on it (connectClaudeVM), which isn't for VMs onctl agent never touched.

// PRInstruction is added to every task's description: making the PR
// is the point of the run, and writing its title and body is Claude's to do.
// Where the task ends is the harness's to say (pr-merge goes on to merge),
// so the message, which the agent would follow over its rules, must not
// end it at the pull request.
const PRInstruction = "\n\nWhen the task is done: commit your work on the current branch, push it to origin, and open a pull request with `gh pr create`, with a clear title and a body that says what changed and why." + afterPR + "Reply with the pull request's URL when you're finished."

// afterPR hands what follows the pull request to the box's rules.
const afterPR = " If your rules on this box say what comes next, such as waiting for its checks and merging it, carry on and do that: opening it doesn't end the task. "

// PRInstructionFor is PRInstruction for repo: GitHub's, or for an Azure
// DevOps repository, which has no gh, how to open the pull request over
// its REST API -- curl on the box sends the login already
// (StoreAzureDevOpsLogin).
func PRInstructionFor(repo string) string {
	if !IsAzureDevOps(repo) {
		return PRInstruction
	}
	api := AzureDevOpsAPI(repo)
	return "\n\nWhen the task is done: commit your work on the current branch and push it to origin. Then open a pull request with Azure DevOps' REST API (there is no gh for it; curl on this box sends the login already): get the default branch with `curl -fsS '" + api + "?api-version=7.0'` (its defaultBranch), then POST to '" + api + "/pullrequests?api-version=7.0' with Content-Type: application/json and a body of sourceRefName (refs/heads/<your branch>), targetRefName (the default branch), title, and description (what changed and why, at most 4000 characters)." + afterPR + "Reply with the pull request's URL when you're finished: " + repo + "/pullrequest/<the pullRequestId in the answer>."
}

// Run is a run: a box with a Claude project on it, as the list shows
// it. (Not `run`: the package's tests have a run helper.)
type Run struct {
	Box, Repo, Dir, Branch, Mux, Status, PR, Err string
	// Branches is the branches the project was on, the last one first, as
	// git's reflog has them: Branch is back on main once the agent merged
	// its pull request, and this still names the branch it was made from.
	Branches []string
	// TaskDone: the agent said its task is finished (TaskDoneBin).
	TaskDone bool
	// TaskDoneAt is when it said so, by the box's clock.
	TaskDoneAt time.Time
	// Pushed: nothing in the project is only on the box -- no uncommitted
	// or stashed changes, no commit that isn't on a remote-tracking
	// branch. False when the box couldn't tell.
	Pushed bool
	// Title is what the agent's session is about, in the agent's own
	// words; "" when it has none yet.
	Title string
	// Started is when its box was made; zero when the provider doesn't say.
	Started time.Time
	// Attached: a terminal is open on the box. OthersBusy: another session
	// there is at work, or can't be told not to be. Said is when the agent
	// last changed what it says it is doing, as the box wrote it.
	Attached, OthersBusy bool
	Said                 string
	// Activity is what the agent is at just now, as its hooks wrote it
	// (agentstatus.go): "thinking", or the name of the tool it is using;
	// "" when it says nothing.
	Activity string
}

// Waiting reports whether Claude needs you: herdr's blocked (asking for
// a permission, a question) or done (finished its turn).
func (s Run) Waiting() bool { return s.Status == "blocked" || s.Status == "done" }

// Down reports whether the run's box isn't running: paused, or dead (its
// VM went with the host's reboot). The conversation is on its disk.
func (s Run) Down() bool { return s.Status == Paused || s.Status == Dead }

// NewlyWaiting is the runs that started waiting since the last poll,
// whose statuses were prev (nil on the first poll: nothing is new then,
// or every waiting run would notify each time the view opens).
func NewlyWaiting(prev map[string]string, now []Run) []Run {
	if prev == nil {
		return nil
	}
	var out []Run
	for _, s := range now {
		if was, seen := prev[s.Box]; s.Waiting() && (!seen || was != s.Status) && was != Paused { // you just resumed it: no news
			out = append(out, s)
		}
	}
	return out
}

// BoxGH is the box's own gh, not the image's wrapper (as in
// claudegithub.go). A var so tests can point it at a stand-in: CI runners
// have a real gh at /usr/bin/gh.
var BoxGH = "/usr/bin/gh"

// StatusScript prints what the list shows of the box's project as
// key=value lines, or nothing on a box without one.
func StatusScript() string {
	return `d=$(cat ` + ProjectMarker + ` 2>/dev/null); [ -n "$d" ] || exit 0
gh=` + ShellQuote(BoxGH) + `; [ -x "$gh" ] || gh=gh
echo "dir=$d"
echo "mux=$(cat ` + MuxMarker + ` 2>/dev/null)"
echo "origin=$(git -C "$d" remote get-url origin 2>/dev/null)"
echo "branch=$(git -C "$d" branch --show-current 2>/dev/null)"
echo "pr=$(cd "$d" && timeout 5 "$gh" pr view --json url -q .url 2>/dev/null)"
echo "branches=$(git -C "$d" reflog --format=%gs 2>/dev/null | sed -n 's/^checkout: moving from .* to //p' | awk '!seen[$0]++' | head -5 | tr '\n' ',')"
echo "herdr=$(herdr workspace list 2>/dev/null | tr -d '\n')"
echo "agent=$(cat ` + AgentStatusFile + ` 2>/dev/null | tr -d '\n')"
` + unpushedLine + `
echo "taskdone=$(cat ` + TaskDoneFile + ` 2>/dev/null | tr -d '\n')"
echo "title=$(` + sessionTitleScript + `)"
echo "sessions=$(tmux ls 2>/dev/null | wc -l)"
echo "tty=$(cat /proc/[0-9]*/cmdline 2>/dev/null | tr '\0' '\n' | grep -c '^sshd.*[@]pts/[0-9]')"`
}

// sessionTitleScript prints the title line of the box's newest Claude
// session: Claude Code writes one into the session's transcript, again as
// the conversation moves on ("ai-title"), and the name /rename gives it
// ("custom-title"), which counts for more.
const sessionTitleScript = `f=$(ls -t "$HOME"/.claude/projects/*/*.jsonl 2>/dev/null | head -1); [ -n "$f" ] || exit 0
t=$(grep '^{"type":"custom-title"' "$f" | tail -1); [ -n "$t" ] || t=$(grep '^{"type":"ai-title"' "$f" | tail -1)
printf %s "$t"`

// maxTitle is the most of a session's title that is kept.
const maxTitle = 120

// sessionTitle is the title in sessionTitleScript's line raw, on one
// line, "" for none.
func sessionTitle(raw string) string {
	var v struct {
		AI     string `json:"aiTitle"`
		Custom string `json:"customTitle"`
	}
	if json.Unmarshal([]byte(raw), &v) != nil {
		return ""
	}
	title := v.Custom
	if title == "" {
		title = v.AI
	}
	title = strings.Join(strings.Fields(title), " ")
	if r := []rune(title); len(r) > maxTitle {
		title = string(r[:maxTitle])
	}
	return title
}

// NotStarted is the status of a run whose agent never started: the box
// holds the project but no multiplexer session -- nothing to attach to --
// or not even the project, when its making was cut off before the clone.
const NotStarted = "not started"

// The statuses of a run whose agent isn't running: Stopped, on a box that
// is; Paused and Dead, the box's own state.
const (
	Stopped = "stopped"
	Paused  = "paused"
	Dead    = "dead"
)

// ParseStatus reads runStatusScript's output for the box named
// box; ok is false when the box holds no project.
func ParseStatus(box, out string) (s Run, ok bool) {
	kv := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if k, v, found := strings.Cut(line, "="); found {
			kv[k] = strings.TrimSpace(v)
		}
	}
	if kv["dir"] == "" {
		return s, false
	}
	defer func() {
		s.Attached = kv["tty"] != "" && kv["tty"] != "0"
		s.OthersBusy = othersBusy(s.Mux, kv["herdr"], kv["sessions"])
		s.Said = agentSaid(kv["agent"])
		s.Activity = agentActivity(kv["agent"])
		s.Title = sessionTitle(kv["title"])
		s.Pushed = kv["unpushed"] == "0"
		s.TaskDone = kv["taskdone"] != ""
		s.TaskDoneAt, _ = time.Parse(time.RFC3339, kv["taskdone"])
		if b := strings.Trim(kv["branches"], ","); b != "" {
			s.Branches = strings.Split(b, ",")
		}
	}()
	s = Run{Box: box, Dir: kv["dir"], Branch: kv["branch"], Mux: kv["mux"], PR: kv["pr"], Repo: originRepo(kv["origin"])}
	switch s.Mux {
	case "herdr":
		s.Status = Herdr{}.ParseList(kv["herdr"])[MainSession]
		if s.Status == "" {
			s.Status = "stopped"
		}
	case "":
		s.Status = NotStarted
	default:
		s.Status = s.Mux // tmux tells nothing of what Claude is doing
	}
	// What the agent says of itself (agentstatus.go) beats what its
	// multiplexer sees, while it has a session at all.
	if s.Status != "stopped" && s.Mux != "" {
		if st := agentStatus(kv["agent"]); st != "" {
			s.Status = st
		}
	}
	return s, true
}

// othersBusy reports whether a session on the box beside the main one may
// be at work: anything but herdr saying it's done or idle. The agents there
// share one status file, so with several herdr's word counts for the main
// one too; tmux has none to give.
func othersBusy(mux, herdr, tmuxSessions string) bool {
	if mux == "tmux" {
		n, err := strconv.Atoi(tmuxSessions)
		return err == nil && n > 1
	}
	all := Herdr{}.ParseList(herdr)
	if _, main := all[MainSession]; main && len(all) == 1 {
		return false
	}
	for _, status := range all {
		if status != "done" && status != "idle" {
			return true
		}
	}
	return false
}

// The registry of the boxes made for an agent, beside RegistryPath's: box
// name -> its provider. A VM of the user's own that an agent was run on is
// in RegistryPath's only, and isn't onctl's to pause.
func madePath() (string, error) {
	p, err := RegistryPath()
	return filepath.Join(filepath.Dir(p), "agent-boxes.json"), err
}

// MadeForAgent is the boxes onctl agent made from here, with the provider
// each is on.
func MadeForAgent() map[string]string {
	p, err := madePath()
	if err != nil {
		return map[string]string{}
	}
	return readNames(p)
}

// RememberMade records that onctl agent made box on provider.
func RememberMade(box, provider string) error {
	p, err := madePath()
	if err != nil {
		return err
	}
	return addName(p, box, provider)
}

// IsPRURL reports whether url, which a box wrote, is a pull request's and
// not just any address: on GitHub, or on one of repos (comma-separated,
// as the box was started with them) on Azure DevOps.
func IsPRURL(url, repos string) bool {
	if strings.HasPrefix(url, "https://github.com/") {
		return true
	}
	for _, r := range strings.Split(repos, ",") {
		if IsAzureDevOps(r) && strings.HasPrefix(url, r+"/pullrequest/") {
			return true
		}
	}
	return false
}

// originRepo is a GitHub remote URL as owner/name, or the URL itself.
func originRepo(url string) string {
	for _, prefix := range []string{"git@github.com:", "ssh://git@github.com/", "https://github.com/"} {
		if rest, ok := strings.CutPrefix(url, prefix); ok {
			return strings.TrimSuffix(rest, ".git")
		}
	}
	return url
}

// RegistryPath, ~/<CLI.Dir>/agents.json, lists the boxes onctl agent
// started a run on from here (box name -> its repositories,
// comma-separated). A variable for tests.
var RegistryPath = func() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, CLI.Dir, "agents.json"), nil
}

func ReadRegistry() map[string]string {
	p, err := RegistryPath()
	if err != nil {
		return map[string]string{}
	}
	return readNames(p)
}

func readNames(path string) map[string]string {
	names := map[string]string{}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &names)
	}
	return names
}

func AddToRegistry(box, repo string) error {
	p, err := RegistryPath()
	if err != nil {
		return err
	}
	return addName(p, box, repo)
}

func addName(p, name, value string) error {
	names := readNames(p)
	names[name] = value
	data, err := json.Marshal(names)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o600)
}

// AttachScript is what attaching runs on the box: herdr focused on
// the run's herdr workspace, or its tmux session.
func AttachScript(s Run) string {
	if s.Mux != "herdr" {
		return "exec tmux -u attach -t =" + MainSession
	}
	return `ws=$(herdr workspace list 2>/dev/null | grep -o ` + ShellQuote(`"label":"`+MainSession+`"[^}]*"workspace_id":"[^"]*"`) + ` | sed 's/.*"workspace_id":"//; s/"$//')
[ -z "$ws" ] || herdr workspace focus "$ws" >/dev/null
exec herdr`
}
