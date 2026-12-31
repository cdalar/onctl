package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/cdalar/onctl/pkg/board"
	boxrun "github.com/cdalar/onctl/pkg/run"
)

// The Board asks GitHub itself for a task's pull request, from here: the
// box's own gh can't (StatusScript's pr= is empty) when the token is only
// in the agent's environment (--github env, the default) or behind the
// proxy, and gh there looks at the current branch, which is main again
// once the agent merged. What the box does know is the branches its
// project was on (Run.Branches). The newest of them with a pull request
// is the task's, and a task whose pull request is merged is done -- unless
// the agent has since moved on to a newer branch: then it was asked for
// more.

// prCheckEvery is how often GitHub is asked about one task, and
// prRecheckEvery about one with no box to say its branches: only its pull
// request's state can change, and a Board keeps many such tasks.
const (
	prCheckEvery   = time.Minute
	prRecheckEvery = 10 * time.Minute
)

// prBranches is the most branches of a box GitHub is asked about.
const prBranches = 3

// taskPR is a pull request as GitHub has it; the zero value is none.
type taskPR struct {
	url    string
	merged bool
	// closed: without being merged.
	closed bool
	// mergedAt is when, zero for one that isn't.
	mergedAt time.Time
	// last: it is of the last branch the box worked on, not an earlier one.
	last bool
}

// ghPull is what is read of a pull request in GitHub's answer.
type ghPull struct {
	URL    string  `json:"html_url"`
	State  string  `json:"state"`
	Merged *string `json:"merged_at"`
}

func (p ghPull) task() taskPR {
	pr := taskPR{url: p.URL, merged: p.Merged != nil, closed: p.Merged == nil && p.State == "closed"}
	if pr.merged {
		pr.mergedAt, _ = time.Parse(time.RFC3339, *p.Merged)
	}
	return pr
}

func (p taskPR) state() board.PRState {
	switch {
	case p.merged:
		return board.PRMerged
	case p.closed:
		return board.PRClosed
	}
	return board.PROpen
}

// githubPRAt is the pull request at url, one of repo's (owner/name). A
// variable for tests.
var githubPRAt = func(ctx context.Context, repo string, n int) (taskPR, error) {
	out, err := ghAPI(ctx, fmt.Sprintf("repos/%s/pulls/%d", repo, n))
	if err != nil {
		return taskPR{}, err
	}
	var p ghPull
	if err := json.Unmarshal(out, &p); err != nil {
		return taskPR{}, err
	}
	return p.task(), nil
}

// githubPR is the newest pull request of repo (owner/name) from the first
// of branches that has one. A variable for tests.
var githubPR = func(ctx context.Context, repo string, branches []string) (taskPR, error) {
	owner, _, _ := strings.Cut(repo, "/")
	asked := 0
	for _, b := range branches {
		if b == "main" || b == "master" {
			continue
		}
		if asked++; asked > prBranches {
			break
		}
		out, err := ghAPI(ctx, fmt.Sprintf("repos/%s/pulls?state=all&per_page=1&head=%s", repo, url.QueryEscape(owner+":"+b)))
		if err != nil {
			return taskPR{}, err
		}
		var prs []ghPull
		if err := json.Unmarshal(out, &prs); err != nil {
			return taskPR{}, err
		}
		if len(prs) > 0 {
			pr := prs[0].task()
			pr.last = asked == 1
			return pr, nil
		}
	}
	return taskPR{}, nil
}

// followPRs keeps each started task in step with its pull request on
// GitHub: the task gets the newest pull request of its box's branches, is
// done once the last branch's is merged and its agent has stopped working,
// and is active again when a done task's agent opened another -- unless the
// agent itself says the task is done (recordTaskDone), whose word counts
// for more. A task you reopened (reopenTask) isn't done by what was
// merged or said before that. GitHub not answering changes nothing: the next poll asks again.
//
// It also keeps the pull request's state, for the Board to show. A task
// with no box to ask about is followed by the pull request it has, until
// that is merged.
func (m *tuiModel) followPRs() tea.Cmd {
	type check struct {
		id       int
		box, pr  string
		repo     string
		branches []string
		number   int // of pr, asked by it when there are no branches
		prState  board.PRState
		state    board.State
		atRest   bool
		saidDone bool
		reopened time.Time
	}
	if m.prChecked == nil {
		m.prChecked, m.prRechecked = map[int]time.Time{}, map[int]time.Time{}
	}
	var todo []check
	for _, t := range m.tasks {
		if boxrun.IsAzureDevOps(t.Repo) || strings.Count(t.Repo, "/") != 1 {
			continue
		}
		c := check{id: t.ID, box: t.Box, pr: t.PR, prState: t.PRState, repo: t.Repo, state: t.State, reopened: t.Reopened}
		// Each way of asking has its own clock: a box whose branches show up
		// later isn't kept waiting by a look at its pull request before.
		every, asked := prCheckEvery, m.prChecked
		if r := findRun(m.runs, t.Box); t.Box != "" && t.State != board.Todo && r != nil && len(r.Branches) > 0 {
			c.branches, c.atRest, c.saidDone = r.Branches, r.Status != "working", r.TaskDone
		} else if !m.loaded["runs"] {
			continue // not known yet whether it has a box to ask about
		} else {
			// Only a pull request of the task's own repository has a number
			// that means anything there.
			c.number, every, asked = prOf(t.PR), prRecheckEvery, m.prRechecked
			if t.PRState == board.PRMerged || !strings.HasPrefix(t.PR, "https://github.com/"+t.Repo+"/pull/") {
				continue
			}
		}
		if c.number == 0 && c.branches == nil || time.Since(asked[t.ID]) < every {
			continue
		}
		asked[t.ID] = time.Now()
		todo = append(todo, c)
	}
	if len(todo) == 0 {
		return nil
	}
	return func() tea.Msg {
		changed := false
		for _, c := range todo {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			var pr taskPR
			var err error
			if c.branches != nil {
				pr, err = githubPR(ctx, c.repo, c.branches)
			} else {
				pr, err = githubPRAt(ctx, c.repo, c.number) // no box to ask about
			}
			cancel()
			if err != nil || pr.url == "" {
				continue
			}
			state := c.state
			switch {
			case c.branches == nil: // no box: the task stays where it is
			case pr.merged && pr.last && c.atRest && !pr.mergedAt.Before(c.reopened):
				state = board.Done
			case !pr.merged && pr.url != c.pr && c.pr != "" && !c.saidDone:
				state = board.Active
			}
			if pr.url == c.pr && state == c.state && pr.state() == c.prState {
				continue
			}
			if err := board.Change(boardPath(), c.id, func(t *board.Task) {
				if t.Box == c.box && t.State == c.state && t.Reopened.Equal(c.reopened) { // not started again, or marked by hand, meanwhile
					t.PR, t.PRState, t.State = pr.url, pr.state(), state
					if state == board.Done && c.state != board.Done {
						t.Finish(time.Now())
					}
				}
			}); err != nil {
				return tuiFlashMsg{text: fmt.Sprintf("writing #%d's pull request on the Board: %v", c.id, err), isErr: true}
			}
			changed = true
		}
		f, err := loadBoard()
		if !changed || err != nil {
			return nil
		}
		return tuiListMsg{resource: "board", tasks: f.Tasks, saved: savedConversations(f.Tasks)} // show it now, not at the next tick
	}
}

// recordTaskDone marks done each active task and whose agent said
// so (boxrun.TaskDoneBin: its harness tells it when) and has ended its
// turn. It needs no forge, so it is also how a task on Azure DevOps, or
// with no pull request at all, gets done by itself.
func (m *tuiModel) recordTaskDone() tea.Cmd {
	type said struct {
		id  int
		box string
	}
	var todo []said
	for _, t := range m.tasks {
		r := findRun(m.runs, t.Box)
		if t.Box == "" || t.State != board.Active || r == nil || !r.TaskDone || r.Status == "working" || r.TaskDoneAt.Before(t.Reopened) {
			continue
		}
		t.Finish(time.Now()) // the Board's copy too, so the next poll doesn't write it again
		todo = append(todo, said{t.ID, t.Box})
	}
	if len(todo) == 0 {
		return nil
	}
	return func() tea.Msg {
		for _, s := range todo {
			if err := board.Change(boardPath(), s.id, func(t *board.Task) {
				if t.Box == s.box && t.State == board.Active {
					t.Finish(time.Now())
				}
			}); err != nil {
				return tuiFlashMsg{text: fmt.Sprintf("marking #%d done on the Board: %v", s.id, err), isErr: true}
			}
		}
		return nil
	}
}
