//go:build js

package cmd

// :repos in the page. The list comes from GitHub's API with the token
// given above the terminal (ONCTL_GITHUB_TOKEN), since there is no gh to
// ask. Enter (or a) on a repository is a local LLM session: a new box on
// boxes with it cloned, and Claude Code there on aimax's llama-server
// rather than Anthropic's API (repollm.go), in the box's terminal.

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/cdalar/onctl/pkg/cloud"
	boxrun "github.com/cdalar/onctl/pkg/run"
	tea "github.com/charmbracelet/bubbletea"
)

// browserRepos sets :repos up for the page.
func browserRepos() {
	listGitHubRepos = func(ctx context.Context) ([]ghRepo, error) {
		return listGitHubReposWith(ctx, http.DefaultClient, strings.TrimSpace(os.Getenv("ONCTL_GITHUB_TOKEN")))
	}
	repoInPage = browserLLMSession
	reposView.empty = "No repositories: add a GitHub token under Tokens, above the terminal, then R."
	reposView.hotkeys = []hotkey{{"enter", "local LLM session"}, {"d", "describe"}, {"y", "json"}, {"R", "refresh"}}
}

// browserLLMSession is enter on a repository in the page: a session on
// a new box, on boxes only -- they run on aimax, where the model is.
func browserLLMSession(m tuiModel, repo string) (tea.Model, tea.Cmd) {
	p, ok := provider.(*cloud.ProviderBoxes)
	if !ok {
		return m, m.fail("a local LLM session runs on a box, next to aimax's model: switch to boxes (:provider) to start one")
	}
	r := m.repo(repo)
	if r == nil {
		return m, nil
	}
	name, err := m.repoBoxName(repo)
	if err != nil {
		return m, m.fail("naming a box for %s: %v", repo, err)
	}
	s := llmSession{p: p, repo: *r, box: name}
	if r.Private {
		s.token = strings.TrimSpace(os.Getenv("ONCTL_GITHUB_TOKEN"))
	}
	return m, tea.Exec(s, func(err error) tea.Msg {
		msg := tuiClaudeDoneMsg{repo: repo, box: name, err: err,
			said: fmt.Sprintf("%s is kept, with Claude still running on it: s on it comes back to the session", name)}
		if err != nil {
			msg.stderr = err.Error()
		}
		return msg
	})
}

// llmSession makes the box and sets it up, saying how far it got in
// the terminal, then hands the terminal to the box's shell with the
// session's command typed in.
type llmSession struct {
	p     *cloud.ProviderBoxes
	repo  ghRepo
	box   string
	token string // a private repository's, for the clone
}

func (s llmSession) SetStdin(io.Reader)  {}
func (s llmSession) SetStdout(io.Writer) {}
func (s llmSession) SetStderr(io.Writer) {}

func (s llmSession) Run() error {
	bt.mu.Lock()
	in := bt.in
	bt.mu.Unlock()
	if in != nil {
		in.wake()
	}
	say := func(format string, a ...any) { fmt.Fprintf(bt, "\x1b[1m"+format+"\x1b[0m\r\n", a...) }
	ctx := context.Background()
	c := s.p.Client
	image := llmSessionImage(s.repo.Language)
	fmt.Fprint(bt, "\r\n")
	say("Making %s (%s) on boxctl.io for a local LLM session on %s…", s.box, image, s.repo.FullName)
	if _, err := c.Create(ctx, s.box, "", image, "", nil); err != nil {
		return fmt.Errorf("making %s: %w", s.box, err)
	}
	kept := func(err error) error {
		return fmt.Errorf("%w (%s is kept: ctrl-d on :vms destroys it)", err, s.box)
	}
	if _, err := c.WaitReady(ctx, s.box, 3*time.Minute); err != nil {
		return kept(err)
	}
	say("Cloning %s and pointing Claude Code at aimax's model…", s.repo.FullName)
	res, err := c.ExecWhenUp(ctx, s.box, llmSessionScript(s.repo.FullName, boxrun.RepoBranch(), s.token), 3*time.Minute, boxesapi.SSHWait)
	if err != nil {
		return kept(fmt.Errorf("setting %s up: %w", s.box, err))
	}
	if res.Error != "" || res.ExitCode != 0 {
		why := lastLine(res.Stderr)
		if why == "" {
			why = res.Error
		}
		if why == "" {
			why = fmt.Sprintf("exit status %d", res.ExitCode)
		}
		return kept(fmt.Errorf("setting %s up: %s", s.box, why))
	}
	say("Claude Code on %s. Ctrl-] leaves it running; s on %s comes back.", lastLine(res.Stdout), s.box)
	return browserShell{name: s.box, box: s.p, input: llmSessionCommand(s.repo.FullName)}.Run()
}

// llmSessionCommand is what is typed into the box's terminal to start
// the session: Claude Code in the clone.
func llmSessionCommand(repo string) string {
	return "cd " + boxrun.ShellQuote(boxrun.RepoDir(repo)) + " && claude\r"
}
