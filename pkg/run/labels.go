package run

import (
	"encoding/json"
	"strings"
)

// The labels a run's box carries on the boxes server: what boxctl-cli
// and onctl both set when they make one, and what the server, ls and
// Runs read back to tell what runs there -- without connecting to it.
const (
	LabelRun     = "boxctl.run"     // the run's kind: RunSession, RunBox, RunRepo, or an unattended one's
	LabelAgent   = "boxctl.agent"   // the agent's name (claude)
	LabelProject = "boxctl.project" // the project directory, when it came from here
	LabelRepo    = "boxctl.repo"    // owner/name, comma-separated for several
	LabelBranch  = "boxctl.branch"  // the branch the agent works on
	LabelPR      = "boxctl.pr"      // the pull request's number, for a run on its branch
	LabelIssue   = "boxctl.issue"   // the issue's number, for a run that resolves it
	LabelBacklog = "boxctl.backlog" // the backlog item an unattended run is for
	LabelModel   = "boxctl.model"   // the model the run chose (ModelChoice), when it chose one
	LabelEffort  = "boxctl.effort"  // and its effort
	// LabelPauseWhenDone asks the server to pause an unattended run's box
	// once its run has finished and it's gone unused this long.
	LabelPauseWhenDone = "boxctl.pause-when-done"
)

// Run kinds of an attended run (LabelRun). An unattended run's box has
// its own (code, ci_fix, ...), set by the CLI that starts it.
const (
	RunSession = "session" // an ephemeral run's box, deleted when it ends
	RunBox     = "box"     // the project's own box, kept
	RunRepo    = "repo"    // repositories cloned from GitHub
)

// Run kinds of an unattended run (--task, --issue, --pr).
const (
	RunCode   = "code"   // a new branch, ending in a pull request
	RunChange = "change" // on a pull request's branch: the changes asked for
)

// PauseWhenDone is how long a finished unattended run's box may go unused
// before the boxes server pauses it, so a box someone is looking into
// isn't paused under them (LabelPauseWhenDone).
const PauseWhenDone = "10m"

// maxLabel is the longest value the server keeps for a label.
const maxLabel = 255

// RunLabels are a run's box's labels. A value too long for the server
// (a deep project path, a workspace of many repositories) is left out.
func RunLabels(kind, agent, project string, repos []string, branch string) map[string]string {
	labels := map[string]string{LabelRun: kind, LabelAgent: agent}
	set := func(k, v string) {
		if v != "" && len(v) <= maxLabel {
			labels[k] = v
		}
	}
	set(LabelProject, project)
	set(LabelRepo, strings.Join(repos, ","))
	set(LabelBranch, branch)
	return labels
}

// ReportedStatus is what a box reports about its run to its host, over
// vsock, and the server keeps as the box's run_status: an unattended
// run's status.json. An attended run reports none.
type ReportedStatus struct {
	Status  string   `json:"status,omitempty"` // running, done or failed
	Branch  string   `json:"branch,omitempty"`
	PRURL   string   `json:"pr_url,omitempty"`  // the first
	PRURLs  []string `json:"pr_urls,omitempty"` // one per repository
	Error   string   `json:"error,omitempty"`
	Updated string   `json:"updated,omitempty"`
}

// ParseReportedStatus is nil for a box that reported none.
func ParseReportedStatus(raw []byte) (*ReportedStatus, error) {
	if strings.TrimSpace(string(raw)) == "" {
		return nil, nil
	}
	var s ReportedStatus
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	return &s, nil
}
