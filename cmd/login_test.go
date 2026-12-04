package cmd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cdalar/onctl/internal/providerboxes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stdinFile returns a plain file holding content, opened for reading:
// not a terminal, so the token is its first line.
func stdinFile(t *testing.T, content string) *os.File {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stdin")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	f, err := os.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// loginRun is one `onctl login` in a test.
type loginRun struct {
	ctx       context.Context
	apiURL    string
	terminal  bool   // whether standard input counts as a terminal
	stdin     string // what standard input holds
	noBrowser bool
}

// run runs the login command under a temp home, with the browser opener
// replaced by a recorder. It returns everything printed, the URLs handed
// to the opener, and the command's error.
func (l loginRun) run(t *testing.T) (out string, opened []string, err error) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SSH_CONNECTION", "")

	prevURL, prevNoBrowser, prevPaste := loginAPIURL, loginNoBrowser, loginPaste
	prevTerminal, prevOpen := stdinIsTerminal, openLoginURL
	prevStdin, prevStdout, prevStderr := os.Stdin, os.Stdout, os.Stderr
	t.Cleanup(func() {
		loginAPIURL, loginNoBrowser, loginPaste = prevURL, prevNoBrowser, prevPaste
		stdinIsTerminal, openLoginURL = prevTerminal, prevOpen
		os.Stdin, os.Stdout, os.Stderr = prevStdin, prevStdout, prevStderr
		loginCmd.SetContext(context.Background())
	})

	loginAPIURL, loginNoBrowser, loginPaste = l.apiURL, l.noBrowser, false
	stdinIsTerminal = func() bool { return l.terminal }
	openLoginURL = func(u string) { opened = append(opened, u) }
	os.Stdin = stdinFile(t, l.stdin)
	printed, err := os.Create(filepath.Join(t.TempDir(), "out"))
	require.NoError(t, err)
	os.Stdout, os.Stderr = printed, printed

	ctx := l.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	loginCmd.SetContext(ctx)
	runErr := loginCmd.RunE(loginCmd, nil)

	os.Stdout, os.Stderr = prevStdout, prevStderr
	require.NoError(t, printed.Close())
	data, err := os.ReadFile(printed.Name())
	require.NoError(t, err)
	return string(data), opened, runErr
}

// savedBoxesToken is the token in the temp home's boxes.json, or "" when
// nothing was saved.
func savedBoxesToken(t *testing.T) string {
	t.Helper()
	p, err := providerboxes.CredentialsPath()
	require.NoError(t, err)
	if _, err := os.Stat(p); os.IsNotExist(err) {
		return ""
	}
	creds, err := providerboxes.LoadCredentials("")
	require.NoError(t, err)
	return creds.Token
}

// With --no-browser the browser is on another computer: the link and the
// code to check are all the user gets, so both must be printed, nothing
// may be opened or listened for, and approving there logs this one in.
func TestLoginNoBrowser(t *testing.T) {
	f := newFakeLoginServer(t)
	go func() {
		time.Sleep(300 * time.Millisecond)
		f.set("approved")
	}()

	out, opened, err := loginRun{apiURL: f.srv.URL, terminal: true, noBrowser: true}.run(t)
	require.NoError(t, err)

	assert.Contains(t, out, f.srv.URL+"/cli/login?code=ABCD-1234")
	assert.Contains(t, out, "ABCD-1234.")
	assert.Contains(t, out, "you@example.com")
	assert.NotContains(t, out, fakeLoginToken, "the token must not be printed")
	assert.Empty(t, opened)
	starts, redirectURI, state, label, _ := f.startReq()
	assert.Equal(t, 1, starts)
	assert.Empty(t, redirectURI+state, "a login that only polls has no callback")
	host, _ := os.Hostname()
	assert.Equal(t, "cli: "+host, label, "the approval page shows the computer's name from this label")
	assert.Equal(t, fakeLoginToken, savedBoxesToken(t))
}

// A login nobody approved must not leave this computer logged in, and
// the error must say which of the two happened.
func TestLoginDeniedOrExpired(t *testing.T) {
	for _, status := range []string{"denied", "expired"} {
		t.Run(status, func(t *testing.T) {
			f := newFakeLoginServer(t)
			f.set(status)
			_, _, err := loginRun{apiURL: f.srv.URL, terminal: true, noBrowser: true}.run(t)
			require.ErrorContains(t, err, status)
			assert.Empty(t, savedBoxesToken(t))
		})
	}
}

func TestLoginCancelled(t *testing.T) {
	f := newFakeLoginServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(200 * time.Millisecond); cancel() }()
	_, _, err := loginRun{ctx: ctx, apiURL: f.srv.URL, terminal: true, noBrowser: true}.run(t)
	require.ErrorContains(t, err, "cancelled")
	assert.Empty(t, savedBoxesToken(t))
}

// A service without the login routes can still be logged in to: the
// command asks for a token instead of failing.
func TestLoginServerWithoutBrowserLogin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/vms" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("[]"))
	}))
	defer srv.Close()

	// The prompt reads the test's standard input, which holds the token.
	out, opened, err := loginRun{apiURL: srv.URL, terminal: true, stdin: "pasted-token\n"}.run(t)
	require.NoError(t, err)
	assert.Contains(t, out, "no browser login")
	assert.Empty(t, opened)
	assert.Equal(t, "pasted-token", savedBoxesToken(t))
}

// `pbpaste | onctl login` and CI must keep working with no browser step.
func TestLoginPipedToken(t *testing.T) {
	f := newFakeLoginServer(t)
	out, opened, err := loginRun{apiURL: f.srv.URL, stdin: fakeLoginToken + "\nsecond line\n"}.run(t)
	require.NoError(t, err)
	starts, _, _, _, _ := f.startReq()
	assert.Zero(t, starts, "a piped token must not start a browser login")
	assert.Empty(t, opened)
	assert.NotContains(t, out, fakeLoginToken)
	assert.Equal(t, fakeLoginToken, savedBoxesToken(t))
}

// Saving a token the service rejects would make every later command fail
// with an error that doesn't point back at the login.
func TestLoginRejectedTokenNotSaved(t *testing.T) {
	f := newFakeLoginServer(t)
	_, _, err := loginRun{apiURL: f.srv.URL, stdin: "wrong-token\n"}.run(t)
	require.ErrorContains(t, err, "didn't work")
	assert.Empty(t, savedBoxesToken(t))
}
