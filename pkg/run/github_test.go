package run

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// unixClient talks HTTP to a Unix socket, as curl --unix-socket does on
// the box.
func unixClient(socket string) *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}
}

func get(t *testing.T, c *http.Client, path string) (int, string) {
	t.Helper()
	res, err := c.Get("http://boxctl" + path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(body)
}

func TestTokenServer(t *testing.T) {
	prev := GHToken
	t.Cleanup(func() { GHToken = prev })
	GHToken = func(_ context.Context, host string) (string, error) {
		if host == "github.com" {
			return "tok123", nil
		}
		return "", errors.New("gh has no token for " + host)
	}

	logPath := filepath.Join(t.TempDir(), "github.log")
	srv, err := StartTokenServer("claude-x", logPath)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(srv.Socket); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode: %v %v", st, err)
	}
	if len(srv.Socket) > 100 {
		t.Errorf("socket path is %d bytes; macOS allows 104", len(srv.Socket))
	}
	c := unixClient(srv.Socket)

	if code, body := get(t, c, "/token?host=github.com&for=gh-pr-create"); code != 200 || body != "tok123" {
		t.Errorf("github.com: %d %q", code, body)
	}
	if code, body := get(t, c, "/token?host=gitlab.com&for=git"); code != 403 || strings.Contains(body, "tok123") {
		t.Errorf("gitlab.com: %d %q", code, body)
	}
	for _, bad := range []string{"/token", "/other?host=github.com", "/token?host=a%2Fb"} {
		if code, _ := get(t, c, bad); code != 403 {
			t.Errorf("%s: %d, want 403", bad, code)
		}
	}

	dir := srv.dir
	given, refused := srv.Close()
	if given != 1 || refused != 4 {
		t.Errorf("given %d refused %d, want 1 and 4", given, refused)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("the socket's directory outlived the server")
	}
	log, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), "claude-x asked for a github.com token for gh-pr-create: given") ||
		!strings.Contains(string(log), "gitlab.com token for git: refused") {
		t.Errorf("log:\n%s", log)
	}
	if strings.Contains(string(log), "tok123") {
		t.Error("the token was written to the log")
	}
}

// An agent on a box with no git identity makes one up to be able to
// commit, so the box always gets one: yours, or onctl's own with a
// warning. The fake box shares this machine's global git config, so
// "yours" is the project's.
func TestCopyGitIdentity(t *testing.T) {
	for _, c := range []struct {
		name, mine, author, warning string
	}{
		{"yours", "git config user.name Ada; git config user.email ada@example.com", "Ada <ada@example.com>", ""},
		{"none here", "true", "onctl <onctl@localhost>", "no user.name or user.email"},
		{"no email here", "git config user.name Ada", "Ada <onctl@localhost>", "no user.email"},
	} {
		t.Run(c.name, func(t *testing.T) {
			fakeSSH(t)
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", "")
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			old := CLI.Branch
			CLI.Branch = "onctl"
			t.Cleanup(func() { CLI.Branch = old })
			project, clone := t.TempDir(), t.TempDir()
			runIn(t, project, "sh", "-c", "git init -q; "+c.mine)
			runIn(t, clone, "git", "init", "-q")
			var progress bytes.Buffer
			box := NewSSH("b", "root@b")

			require.NoError(t, CopyGitIdentity(context.Background(), box, project, &progress))

			runIn(t, clone, "git", "commit", "-q", "--allow-empty", "-m", "x")
			out, err := exec.Command("git", "-C", clone, "log", "-1", "--format=%an <%ae>").Output()
			require.NoError(t, err)
			assert.Equal(t, c.author, strings.TrimSpace(string(out)))
			if c.warning == "" {
				assert.Empty(t, progress.String())
			} else {
				assert.Contains(t, progress.String(), c.warning)
			}
		})
	}
}
