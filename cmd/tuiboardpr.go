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

// prCheckEvery is how often GitHub is asked about one task.
const prCheckEvery = time.Minute

// prBranches is the most branches of a box GitHub is asked about.
const prBranches = 3

// taskPR is a pull request as GitHub has it; the zero value is none.
type taskPR struct {
	url    string
	merged bool
	// mergedAt is when, zero for one that isn't.
	mergedAt time.Time
	// last: it is of the last branch the box worked on, not an earlier one.
	last bool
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
		var prs []struct {
			URL    string  `json:"html_url"`
			Merged *string `json:"merged_at"`
		}
		if err := json.Unmarshal(out, &prs); err != nil {
			return taskPR{}, err
		}
		if len(prs) > 0 {
			pr := taskPR{url: prs[0].URL, merged: prs[0].Merged != nil, last: asked == 1}
			if pr.merged {
				pr.mergedAt, _ = time.Parse(time.RFC3339, *prs[0].Merged)
			}
			return pr, nil
		}
	}
	return taskPR{}, nil
}

// followPRs keeps each started task in step with its pull request on
// GitHub: the task gets the newest pull request of its box's branches, is
// done once the last branch's is merged and its agent has stopped working,
// and is doing again when a done task's agent opened another -- unless the
// agent itself says the task is done (recordTaskDone), whose word counts
// for more. A task you reopened (reopenTask) isn't done by what was
// merged or said before that. GitHub not answering changes nothing: the next poll asks again.
func (m *tuiModel) followPRs() tea.Cmd {
	type check struct {
		id       int
		box, pr  string
		repo     string
		branches []string
		state    board.State
		atRest   bool
		saidDone bool
		reopened time.Time
	}
	if m.prChecked == nil {
		m.prChecked = map[int]time.Time{}
	}
	var todo []check
	for _, t := range m.tasks {
		r := findRun(m.runs, t.Box)
		if t.Box == "" || t.State == board.Todo || r == nil || len(r.Branches) == 0 ||
			boxrun.IsAzureDevOps(t.Repo) || strings.Count(t.Repo, "/") != 1 || time.Since(m.prChecked[t.ID]) < prCheckEvery {
			continue
		}
		m.prChecked[t.ID] = time.Now()
		todo = append(todo, check{id: t.ID, box: t.Box, pr: t.PR, repo: t.Repo, branches: r.Branches, state: t.State, atRest: r.Status != "working", saidDone: r.TaskDone, reopened: t.Reopened})
	}
	if len(todo) == 0 {
		return nil
	}
	return func() tea.Msg {
		changed := false
		for _, c := range todo {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			pr, err := githubPR(ctx, c.repo, c.branches)
			cancel()
			if err != nil || pr.url == "" {
				continue
			}
			state := c.state
			switch {
			case pr.merged && pr.last && c.atRest && !pr.mergedAt.Before(c.reopened):
				state = board.Done
			case !pr.merged && pr.url != c.pr && c.pr != "" && !c.saidDone:
				state = board.Doing
			}
			if pr.url == c.pr && state == c.state {
				continue
			}
			if err := board.Change(boardPath(), c.id, func(t *board.Task) {
				if t.Box == c.box && t.State == c.state && t.Reopened.Equal(c.reopened) { // not started again, or marked by hand, meanwhile
					t.PR, t.State = pr.url, state
					if state == board.Done {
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

// recordTaskDone marks done each task that is doing and whose agent said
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
		if t.Box == "" || t.State != board.Doing || r == nil || !r.TaskDone || r.Status == "working" || r.TaskDoneAt.Before(t.Reopened) {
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
				if t.Box == s.box && t.State == board.Doing {
					t.Finish(time.Now())
				}
			}); err != nil {
				return tuiFlashMsg{text: fmt.Sprintf("marking #%d done on the Board: %v", s.id, err), isErr: true}
			}
		}
		return nil
	}
}
