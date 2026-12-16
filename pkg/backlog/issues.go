package backlog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cdalar/onctl/pkg/forge"
	"github.com/cdalar/onctl/pkg/project"
)

// The labels an issue in the backlog carries: Label puts it there, a
// state label says where it is, and a priority label (onctl:p1, ...) how
// soon it goes. See docs/plans/agent-layer.md.
const (
	Label         = "onctl"
	labelPrefix   = "onctl:"
	priorityLabel = "onctl:p"
)

// RepoLabel, followed by a repository's name in the project's
// project.yaml, says which repository a ledger's issue is a task on.
const RepoLabel = "repo:"

var stateLabels = map[State]string{
	Queued:    "onctl:queued",
	Active:    "onctl:active",
	NeedsYou:  "onctl:needs-you",
	Done:      "onctl:done",
	Cancelled: "onctl:cancelled",
}

// markerStart begins the part of the backlog's comments that's read back:
// <!-- onctl {json} -->. JSON escapes < and >, so nothing inside ends it.
const markerStart = "<!-- onctl "

// Issues is the backlog on a forge's issues: an item is an open issue
// labelled Label in one of Repos, and its history is the store's own
// comments on it. Only what isn't task data stays in the file at Path:
// the limits, the backoff, who runs the passes, and the index of item IDs
// (Path + ".index"), which are handles for issues -- box names and
// commands use them -- not data.
type Issues struct {
	Tasks forge.Tasks
	Repos []string
	Path  string
	// Me is whose comments are read back (forge.Tasks.Me): a marker in
	// anyone else's is ignored, since what they hold -- the head a pull
	// request may be merged at, say -- decides what the backlog does.
	Me  string
	Now func() time.Time
	// Project, when set, makes the issues a project's ledger: Repos is
	// the one repository they're kept in -- the project's own, which
	// also holds its notes (pkg/project) -- and each issue's repo:<name>
	// label names the repository of Project its task is on.
	Project *project.Project
}

// home is the repository an item's issue is in: the ledger's, else the
// item's own.
func (s *Issues) home(it *Item) string {
	if s.Project != nil {
		return s.Repos[0]
	}
	return it.Repo
}

// itemFields is what an item marker holds: everything of an item that
// isn't its labels or runs.
type itemFields struct {
	Goal     string    `json:"goal"`
	Model    string    `json:"model,omitempty"`
	Harness  string    `json:"harness,omitempty"`
	Note     string    `json:"note,omitempty"`
	Branch   string    `json:"branch,omitempty"`
	PR       int       `json:"pr,omitempty"`
	Extra    int       `json:"extra_budget,omitempty"`
	Reruns   []string  `json:"reruns,omitempty"`
	Updates  []string  `json:"updates,omitempty"`
	ReadySHA string    `json:"ready_sha,omitempty"`
	Change   string    `json:"change,omitempty"`
	Asked    time.Time `json:"asked,omitzero"`
	Created  time.Time `json:"created,omitzero"`
}

type marker struct {
	Item *itemFields `json:"item,omitempty"`
	Run  *Run        `json:"run,omitempty"`
}

func fieldsOf(it *Item) itemFields {
	return itemFields{Goal: it.Goal, Model: it.Model, Harness: it.Harness, Note: it.Note, Branch: it.Branch, PR: it.PR, Extra: it.Extra,
		Reruns: it.Reruns, Updates: it.Updates, ReadySHA: it.ReadySHA, Change: it.Change, Asked: it.Asked, Created: it.Created}
}

func (f itemFields) apply(it *Item) {
	it.Goal, it.Model, it.Harness, it.Note, it.Branch, it.PR, it.Extra = f.Goal, f.Model, f.Harness, f.Note, f.Branch, f.PR, f.Extra
	it.Reruns, it.Updates, it.ReadySHA, it.Change, it.Asked, it.Created = f.Reruns, f.Updates, f.ReadySHA, f.Change, f.Asked, f.Created
}

// read is an item as one issue has it, and whether the store has written
// its fields there yet.
type read struct {
	item   *Item
	repo   string // the repository the issue is in
	issue  forge.Issue
	marked bool
}

// Load is the backlog as the issues have it. It writes nothing to them:
// only an issue new to the index gets its ID.
func (s *Issues) Load(ctx context.Context) (*Backlog, error) {
	var q *Backlog
	err := s.update(ctx, func(b *Backlog) error {
		q = b
		return nil
	}, false)
	return q, err
}

// Update is Update on the issues: it reads them, lets fn change the
// backlog, and writes the difference back -- a label for a state or a
// priority, a comment for a run or anything else -- and opens an issue
// for an item fn added. fn returning an error writes nothing. The issues
// are read before the file is locked, so a slow forge doesn't hold up the
// rest; two Updates at once can both write, which is why only one loop
// runs the passes (Claim).
func (s *Issues) Update(ctx context.Context, fn func(q *Backlog) error) error {
	return s.update(ctx, fn, true)
}

func (s *Issues) update(ctx context.Context, fn func(q *Backlog) error, write bool) error {
	var issues []struct {
		repo string
		is   forge.Issue
	}
	for _, repo := range s.Repos {
		found, err := s.Tasks.Issues(ctx, repo, Label)
		if err != nil {
			return fmt.Errorf("%s's issues: %w", repo, err)
		}
		for _, is := range found {
			issues = append(issues, struct {
				repo string
				is   forge.Issue
			}{repo, is})
		}
	}
	// A ledger issue's blockers that aren't open issues of the backlog
	// are asked about now, before the file is locked.
	gone := map[int]string{}
	if s.Project != nil {
		listed := map[int]bool{}
		for _, x := range issues {
			listed[x.is.Number] = true
		}
		for _, x := range issues {
			for _, n := range blockerRefs(x.is.Body) {
				if _, asked := gone[n]; listed[n] || asked {
					continue
				}
				why, err := s.gone(ctx, n)
				if err != nil {
					return err
				}
				gone[n] = why
			}
		}
	}
	return Update(s.Path, func(local *Backlog) error {
		index, err := loadIndex(s.Path + ".index")
		if err != nil {
			return err
		}
		reads := map[int]read{}
		q := *local
		q.Items = nil
		for _, x := range issues {
			key := x.repo + "#" + strconv.Itoa(x.is.Number)
			id, ok := index[key]
			if !ok {
				q.Next++
				id = q.Next
				index[key] = id
			}
			r := s.fold(id, x.repo, x.is)
			reads[id] = r
			q.Items = append(q.Items, r.item)
		}
		// Every issue has its ID now: a blocker in the backlog is one.
		for _, it := range q.Items {
			for i := range it.BlockedBy {
				b := &it.BlockedBy[i]
				if why, ok := gone[b.Issue]; ok {
					b.Gone = why
				} else {
					b.ID = index[s.Repos[0]+"#"+strconv.Itoa(b.Issue)]
				}
			}
		}
		before := map[int]*Item{}
		for _, it := range q.Items {
			before[it.ID] = cloneItem(it)
		}
		if err := fn(&q); err != nil {
			return err
		}
		for _, it := range q.Items {
			if !write {
				break
			}
			r, ok := reads[it.ID]
			if !ok {
				n, err := s.open(ctx, it)
				if err != nil {
					return err
				}
				index[s.home(it)+"#"+strconv.Itoa(n)] = it.ID
				continue
			}
			if err := s.write(ctx, r, before[it.ID], it); err != nil {
				return fmt.Errorf("%s#%d: %w", r.repo, r.issue.Number, err)
			}
		}
		if write {
			items := local.Items // the file's own, from before the issues: left as they are
			*local = q
			local.Items = items
		}
		local.Next = max(local.Next, q.Next) // the IDs the index gave out
		return saveIndex(s.Path+".index", index)
	})
}

// fold is the item issue is: its labels, then the store's own comments
// in order -- the newest fields, and each run as last written. A ledger's
// issue is a task on the repository its repo:<name> label names; with
// none, or a name the project doesn't have, or two, its Repo is "" and
// it waits for you to label it (Decide).
func (s *Issues) fold(id int, repo string, is forge.Issue) read {
	target := repo
	if s.Project != nil {
		target = ""
		var named []string
		for _, l := range is.Labels {
			if name, ok := strings.CutPrefix(l, RepoLabel); ok {
				named = append(named, name)
			}
		}
		if len(named) == 1 {
			if r := s.Project.Repo(named[0]); r != nil {
				target = project.GitHubRepo(r.URL)
			}
		}
	}
	it := &Item{ID: id, Repo: target, State: Queued, Goal: strings.TrimSpace(is.Title + "\n\n" + is.Body), Updated: s.now()}
	if s.Project != nil {
		for _, n := range blockerRefs(is.Body) {
			it.BlockedBy = append(it.BlockedBy, Blocker{Issue: n})
		}
	}
	for _, l := range is.Labels {
		for st, name := range stateLabels {
			if l == name {
				it.State = st
			}
		}
		if p, err := strconv.Atoi(strings.TrimPrefix(l, priorityLabel)); err == nil && strings.HasPrefix(l, priorityLabel) {
			it.Priority = p
		}
	}
	r := read{item: it, repo: repo, issue: is}
	for _, c := range is.Comments {
		if c.Author != s.Me {
			continue
		}
		m, ok := parseMarker(c.Body)
		if !ok {
			continue
		}
		if m.Item != nil {
			m.Item.apply(it)
			r.marked = true
		}
		if m.Run != nil {
			if i := slices.IndexFunc(it.Runs, func(x Run) bool { return x.Box == m.Run.Box }); i >= 0 {
				it.Runs[i] = *m.Run
			} else {
				it.Runs = append(it.Runs, *m.Run)
			}
		}
	}
	return r
}

// blockerLine is a ledger issue's "blocked-by: #12, #15" line.
var blockerLine = regexp.MustCompile(`(?im)^[ \t]*blocked-by:(.*)$`)
var issueRef = regexp.MustCompile(`#(\d+)`)

// blockerRefs is the issue numbers body's blocked-by lines name, each
// once, in order.
func blockerRefs(body string) []int {
	var refs []int
	for _, line := range blockerLine.FindAllStringSubmatch(body, -1) {
		for _, m := range issueRef.FindAllStringSubmatch(line[1], -1) {
			if n, err := strconv.Atoi(m[1]); err == nil && !slices.Contains(refs, n) {
				refs = append(refs, n)
			}
		}
	}
	return refs
}

// issueStater is a forge that can say what became of an issue its list
// no longer has: GitHub, which a ledger is on.
type issueStater interface {
	IssueState(ctx context.Context, repo string, n int) (state string, labels []string, err error)
}

// gone says what became of ledger issue n, which isn't an open issue of
// the backlog: "done" when its task was finished, else why it can't be
// waited for, to follow "which" ("was cancelled").
func (s *Issues) gone(ctx context.Context, n int) (string, error) {
	ledger := s.Repos[0]
	st, ok := s.Tasks.(issueStater)
	if !ok {
		return "", errors.New("blocked-by needs a forge that can look up an issue: GitHub")
	}
	state, labels, err := st.IssueState(ctx, ledger, n)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "doesn't exist in " + ledger, nil
	case err != nil:
		return "", fmt.Errorf("blocker %s#%d: %w", ledger, n, err)
	case slices.Contains(labels, stateLabels[Done]):
		return "done", nil
	case slices.Contains(labels, stateLabels[Cancelled]):
		return "was cancelled", nil
	case state == "closed":
		return "was closed without being done", nil
	default:
		return fmt.Sprintf("isn't a backlog task (no %s label)", Label), nil
	}
}

// open opens the issue for an item fn added, returning its number.
func (s *Issues) open(ctx context.Context, it *Item) (int, error) {
	// A goal's first line is its title (the tui asks a model for one);
	// the rest is the body, so fold's title + body gives the goal back.
	title, body, more := strings.Cut(it.Goal, "\n")
	if body = strings.TrimSpace(body); !more || body == "" || len(title) > 120 {
		body = it.Goal // the whole goal, when the title can't carry its first line
	}
	if len(title) > 120 {
		title = title[:117] + "..."
	}
	home, labels := s.home(it), wantLabels(it, true)
	if s.Project != nil {
		r := s.Project.RepoFor(it.Repo)
		if r == nil {
			return 0, fmt.Errorf("%s isn't a repository of the project %s (its %s)", it.Repo, s.Project.Name, project.ProjectFile)
		}
		labels = append(labels, RepoLabel+r.Name)
	}
	is, err := s.Tasks.NewIssue(ctx, home, title, body, labels)
	if err != nil {
		return 0, fmt.Errorf("opening %s's issue: %w", home, err)
	}
	if err := s.Tasks.Comment(ctx, home, is.Number, comment("onctl: "+string(it.State), marker{Item: ptr(fieldsOf(it))})); err != nil {
		return 0, fmt.Errorf("%s#%d: %w", home, is.Number, err)
	}
	for _, run := range it.Runs { // an imported item's
		if err := s.Tasks.Comment(ctx, home, is.Number, comment(runLine(run), marker{Run: ptr(run)})); err != nil {
			return 0, fmt.Errorf("%s#%d: %w", home, is.Number, err)
		}
	}
	return is.Number, nil
}

// Import opens an issue for each open item of the backlog file at
// s.Path that's in one of s's Repos, with its runs and everything else,
// so the backlog carries on from the issues where the file left off. In
// the file each one is then cancelled, with the issue it moved to as its
// note, so going back to the file doesn't run it twice. It returns the
// issues opened, as owner/name#n; done and cancelled items, and those of
// other repositories, stay as they are.
func (s *Issues) Import(ctx context.Context) ([]string, error) {
	from, err := Load(s.Path)
	if err != nil {
		return nil, err
	}
	moved := map[int]int{} // the file's ID -> the issue's item ID
	err = s.Update(ctx, func(q *Backlog) error {
		for _, it := range from.Items {
			if it.State == Done || it.State == Cancelled || !slices.Contains(s.Repos, it.Repo) {
				continue
			}
			c := cloneItem(it)
			q.Next++
			c.ID = q.Next
			q.Items = append(q.Items, c)
			moved[it.ID] = c.ID
		}
		return nil
	})
	if err != nil || len(moved) == 0 {
		return nil, err
	}
	index, err := loadIndex(s.Path + ".index")
	if err != nil {
		return nil, err
	}
	issueOf := map[int]string{}
	for key, id := range index {
		issueOf[id] = key
	}
	var opened []string
	err = Update(s.Path, func(q *Backlog) error {
		for _, it := range q.Items {
			if id, ok := moved[it.ID]; ok && issueOf[id] != "" {
				it.State, it.Note, it.Updated = Cancelled, "moved to "+issueOf[id], s.now()
				opened = append(opened, issueOf[id])
			}
		}
		return nil
	})
	slices.Sort(opened)
	return opened, err
}

// write writes what fn changed of an item back to its issue.
func (s *Issues) write(ctx context.Context, r read, was, now *Item) error {
	repo, n := r.repo, r.issue.Number
	// A finished item stays in the backlog until a pass has seen it so:
	// that's the pass that deletes its boxes. Then a done one's issue is
	// closed and a cancelled one's loses Label.
	finished := was.State == now.State && (now.State == Done || now.State == Cancelled)
	want := wantLabels(now, !(finished && now.State == Cancelled))
	var add, remove []string
	for _, l := range want {
		if !slices.Contains(r.issue.Labels, l) {
			add = append(add, l)
		}
	}
	for _, l := range r.issue.Labels {
		if (l == Label || strings.HasPrefix(l, labelPrefix)) && !slices.Contains(want, l) {
			remove = append(remove, l)
		}
	}
	if len(add) > 0 || len(remove) > 0 {
		if err := s.Tasks.Relabel(ctx, repo, n, add, remove); err != nil {
			return err
		}
	}
	for _, run := range now.Runs {
		i := slices.IndexFunc(was.Runs, func(x Run) bool { return x.Box == run.Box })
		if i >= 0 && reflect.DeepEqual(was.Runs[i], run) {
			continue
		}
		line := runLine(run)
		if i >= 0 && run.Ended == nil {
			// A run already recorded as started changed (its launch
			// returned): not a second start.
			line = fmt.Sprintf("onctl: the %s run on %s is going", run.Kind, run.Box)
		}
		if err := s.Tasks.Comment(ctx, repo, n, comment(line, marker{Run: ptr(run)})); err != nil {
			return err
		}
	}
	if f := fieldsOf(now); !r.marked || !reflect.DeepEqual(fieldsOf(was), f) {
		line := "onctl: " + string(now.State)
		if now.Note != "" {
			line += ": " + now.Note
		}
		if err := s.Tasks.Comment(ctx, repo, n, comment(line, marker{Item: &f})); err != nil {
			return err
		}
	}
	if finished && now.State == Done {
		return s.Tasks.Close(ctx, repo, n)
	}
	return nil
}

// wantLabels is the labels an item's state and priority call for, with
// Label itself when it stays in the backlog.
func wantLabels(it *Item, listed bool) []string {
	var l []string
	if listed {
		l = append(l, Label)
	}
	l = append(l, stateLabels[it.State])
	if it.Priority > 0 {
		l = append(l, priorityLabel+strconv.Itoa(it.Priority))
	}
	return l
}

func runLine(r Run) string {
	if r.Ended == nil {
		return fmt.Sprintf("onctl: a %s run started on %s", r.Kind, r.Box)
	}
	line := fmt.Sprintf("onctl: the %s run on %s ended: %s", r.Kind, r.Box, r.Outcome)
	if r.Error != "" {
		line += " (" + r.Error + ")"
	}
	return line
}

// comment is a comment for people, then its marker.
func comment(line string, m marker) string {
	data, _ := json.Marshal(m)
	return line + "\n\n" + markerStart + string(data) + " -->"
}

// parseMarker reads a comment's marker.
func parseMarker(body string) (marker, bool) {
	i := strings.LastIndex(body, markerStart)
	if i < 0 {
		return marker{}, false
	}
	rest := body[i+len(markerStart):]
	j := strings.LastIndex(rest, " -->")
	if j < 0 {
		return marker{}, false
	}
	var m marker
	if err := json.Unmarshal([]byte(rest[:j]), &m); err != nil {
		return marker{}, false
	}
	return m, m.Item != nil || m.Run != nil
}

func cloneItem(it *Item) *Item {
	c := *it
	c.Runs = slices.Clone(it.Runs)
	c.Reruns = slices.Clone(it.Reruns)
	c.Updates = slices.Clone(it.Updates)
	c.BlockedBy = slices.Clone(it.BlockedBy)
	return &c
}

func ptr[T any](v T) *T { return &v }

func (s *Issues) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func loadIndex(path string) (map[string]int, error) {
	index := map[string]int{}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return index, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &index); err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	return index, nil
}

func saveIndex(path string, index map[string]int) error {
	data, err := json.Marshal(index)
	if err != nil {
		return err
	}
	tmp := path + ".tmp." + strconv.Itoa(os.Getpid())
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Store is where a backlog is kept: a file (File) or a forge's issues
// (Issues). Update loads it, lets fn change it and keeps the result; fn
// returning an error keeps nothing.
type Store interface {
	Load(ctx context.Context) (*Backlog, error)
	Update(ctx context.Context, fn func(q *Backlog) error) error
}

// File is the backlog kept in the file at its path, as boxctl always has.
type File string

func (f File) Load(context.Context) (*Backlog, error) { return Load(string(f)) }

func (f File) Update(_ context.Context, fn func(q *Backlog) error) error {
	return Update(string(f), fn)
}

var (
	_ Store = File("")
	_ Store = (*Issues)(nil)
)
