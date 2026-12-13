package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// GHToken returns the token gh has for host. A variable so tests can
// stand in for gh.
var GHToken = func(ctx context.Context, host string) (string, error) {
	out, err := exec.CommandContext(ctx, "gh", "auth", "token", "--hostname", host).Output()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", errors.New("gh isn't installed on this machine")
		}
		return "", fmt.Errorf("gh has no token for %s here (gh auth login --hostname %s)", host, host)
	}
	token := strings.TrimSpace(string(out))
	if token == "" {
		return "", fmt.Errorf("gh has no token for %s here", host)
	}
	return token, nil
}

// TokenServer serves GitHub tokens to one box on a local Unix socket:
//
//	GET /token?host=<host>&for=<what>  ->  200 and the token, or 403 and why
//
// Every request is appended to log, not printed: the terminal belongs to
// Claude's interface while you're attached.
type TokenServer struct {
	box    string
	Socket string // what the box's side forwards to
	dir    string
	srv    *http.Server
	log    *os.File

	mu      sync.Mutex
	given   int
	refused int
}

// StartTokenServer listens in a fresh private directory: macOS caps a
// Unix socket path at 104 bytes, so it goes under the system temp dir
// rather than somewhere deeper.
func StartTokenServer(box, logPath string) (*TokenServer, error) {
	dir, err := os.MkdirTemp("", "onctl-gh-")
	if err != nil {
		return nil, err
	}
	s := &TokenServer{box: box, dir: dir, Socket: filepath.Join(dir, "gh.sock")}
	ln, err := net.Listen("unix", s.Socket)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	if err := os.Chmod(s.Socket, 0o600); err != nil {
		_ = ln.Close()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	if logPath != "" {
		if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			s.log = f
		}
	}
	s.srv = &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.srv.Serve(ln) }()
	return s, nil
}

func (s *TokenServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host, what := r.URL.Query().Get("host"), r.URL.Query().Get("for")
	if what == "" {
		what = "?"
	}
	var token string
	var err error
	switch {
	case r.Method != http.MethodGet || r.URL.Path != "/token":
		err = errors.New("unknown request")
	case host == "" || strings.ContainsAny(host, "/ \t"):
		err = errors.New("no host")
	default:
		token, err = GHToken(r.Context(), host)
	}

	s.mu.Lock()
	if err == nil {
		s.given++
	} else {
		s.refused++
	}
	s.mu.Unlock()
	if s.log != nil {
		outcome := "given"
		if err != nil {
			outcome = "refused: " + err.Error()
		}
		_, _ = fmt.Fprintf(s.log, "%s %s asked for a %s token for %s: %s\n", time.Now().Format(time.RFC3339), s.box, host, what, outcome)
	}

	w.Header().Set("Content-Type", "text/plain")
	if err != nil {
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprintln(w, err)
		return
	}
	_, _ = fmt.Fprint(w, token)
}

// Close stops serving and reports what the box asked for.
func (s *TokenServer) Close() (given, refused int) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = s.srv.Shutdown(ctx)
	_ = os.RemoveAll(s.dir)
	if s.log != nil {
		_ = s.log.Close()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.given, s.refused
}

// StoreGitHubToken logs token in to gh on the box and makes gh git's
// credential helper there, so work goes on while nobody is attached. It
// stays on the box until the box is destroyed, so give it one that can
// do little: a fine-grained token for the one repository.
func StoreGitHubToken(ctx context.Context, box *SSH, token string) error {
	// /usr/bin/gh, not the image's wrapper: with a forwarded token around,
	// the wrapper would set GH_TOKEN, and gh refuses to log in over it.
	err := box.Run(ctx, `gh=/usr/bin/gh; [ -x "$gh" ] || gh=gh
"$gh" auth login --hostname github.com --with-token && "$gh" auth setup-git --hostname github.com`, strings.NewReader(token+"\n"))
	if err != nil {
		return fmt.Errorf("storing the GitHub token on %s: %w", box.Name, err)
	}
	return nil
}

// CopyGitIdentity gives git on the box your user.name and user.email, so
// Claude's commits there are yours and git doesn't refuse to commit. What
// this machine doesn't have (a server, say), and the box doesn't either,
// becomes onctl's own, and progress is told: without one the agent makes
// an author up.
func CopyGitIdentity(ctx context.Context, box *SSH, dir string, progress io.Writer) error {
	var script []string
	for _, id := range []struct{ key, fallback string }{
		{"user.name", CLI.Branch}, {"user.email", CLI.Branch + "@localhost"},
	} {
		out, _ := exec.Command("git", "-C", dir, "config", "--get", id.key).Output() // fails when unset
		if v := strings.TrimSpace(string(out)); v != "" {
			script = append(script, "git config --global "+id.key+" "+ShellQuote(v))
			continue
		}
		script = append(script, "{ git config --global --get "+id.key+" >/dev/null || { git config --global "+id.key+" "+ShellQuote(id.fallback)+" && echo "+id.key+"; }; }")
	}
	out, err := box.Output(ctx, strings.Join(script, " && "))
	if err != nil {
		return err
	}
	if missing := strings.Fields(string(out)); len(missing) > 0 {
		say(progress, "warning: git has no %s on this machine, so commits on %s get %s's own (%s <%s@localhost>). To make them yours, set it with git config --global.", strings.Join(missing, " or "), box.Name, CLI.Branch, CLI.Branch, CLI.Branch)
	}
	return nil
}
