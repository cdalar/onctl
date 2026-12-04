package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeLoginToken is the token the fake server mints on approval, and the
// only one its box list accepts.
const fakeLoginToken = "bxc_test"

// fakeLoginServer is the boxes service's two login routes and its box
// list, with the approval click replaced by a call to set from the test.
type fakeLoginServer struct {
	mu          sync.Mutex
	srv         *httptest.Server
	status      string // what the next poll answers
	starts      int    // logins started
	redirectURI string // from the start request
	state       string
	label       string
	auth        string // Authorization header seen on the start request
	collected   bool   // the token was handed out: the login is gone
}

func newFakeLoginServer(t *testing.T) *fakeLoginServer {
	t.Helper()
	f := &fakeLoginServer{status: "pending"}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeLoginServer) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/api/cli-login":
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.starts++
		f.label, f.redirectURI, f.state = body["label"], body["redirect_uri"], body["state"]
		f.auth = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(boxesapi.LoginStart{
			ID: "id-1", UserCode: "ABCD-1234",
			VerifyURL: f.srv.URL + "/cli/login?code=ABCD-1234",
			ExpiresIn: 600, Interval: 1,
		})
	case r.Method == http.MethodGet && r.URL.Path == "/api/cli-login/id-1" && !f.collected:
		st := boxesapi.LoginStatus{Status: f.status}
		if f.status == "approved" {
			st.Token, st.Email = fakeLoginToken, "you@example.com"
			f.collected = true
		}
		_ = json.NewEncoder(w).Encode(st)
	case r.Method == http.MethodGet && r.URL.Path == "/api/vms":
		if r.Header.Get("Authorization") != "Bearer "+fakeLoginToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte("[]"))
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeLoginServer) set(status string) {
	f.mu.Lock()
	f.status = status
	f.mu.Unlock()
}

func (f *fakeLoginServer) startReq() (starts int, redirectURI, state, label, auth string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.starts, f.redirectURI, f.state, f.label, f.auth
}

// hit is the browser following the approval page's redirect to the
// callback, without following the callback's own redirect onward.
func hit(t *testing.T, url string) *http.Response {
	t.Helper()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Get(url)
	require.NoError(t, err)
	_ = res.Body.Close()
	return res
}

// lockedBuffer lets the test read what run printed while run is still
// going.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// The callback is what lets the terminal log in the moment the user
// clicks Approve, so it must wake the wait for the right state only: any
// local process can reach a loopback port, and a stray request must not
// end the login. The token travels only in the poll's answer.
func TestBrowserLoginCallback(t *testing.T) {
	f := newFakeLoginServer(t)
	opened := make(chan string, 1)
	out := &lockedBuffer{}
	b := &browserLogin{
		api: boxesapi.New(f.srv.URL, ""), label: "cli: test", callback: true,
		open: func(u string) { opened <- u },
		out:  out,
	}

	type result struct {
		st  *boxesapi.LoginStatus
		err error
	}
	done := make(chan result, 1)
	go func() {
		st, err := b.run(context.Background())
		done <- result{st, err}
	}()

	verifyURL := f.srv.URL + "/cli/login?code=ABCD-1234"
	select {
	case u := <-opened:
		assert.Equal(t, verifyURL, u)
	case <-time.After(5 * time.Second):
		t.Fatal("the browser was never opened")
	}
	_, redirectURI, state, label, auth := f.startReq()
	assert.True(t, strings.HasPrefix(redirectURI, "http://127.0.0.1:"), "redirect_uri = %q", redirectURI)
	assert.True(t, strings.HasSuffix(redirectURI, "/callback"), "redirect_uri = %q", redirectURI)
	assert.Len(t, state, 32)
	assert.Equal(t, "cli: test", label)
	assert.Empty(t, auth, "starting a login needs no token")

	// The browser comes back with the wrong state: refused, still waiting.
	assert.Equal(t, http.StatusBadRequest, hit(t, redirectURI+"?state=nope").StatusCode)
	assert.Equal(t, http.StatusNotFound, hit(t, strings.TrimSuffix(redirectURI, "/callback")+"/other?state="+state).StatusCode)
	select {
	case r := <-done:
		t.Fatalf("run ended on a bad callback: %+v", r)
	case <-time.After(100 * time.Millisecond):
	}

	// Approve, then the real redirect: the token is collected at once and
	// the browser goes on to the dashboard's done page.
	f.set("approved")
	res := hit(t, redirectURI+"?state="+state)
	assert.Equal(t, http.StatusFound, res.StatusCode)
	assert.Equal(t, f.srv.URL+"/cli/login/done", res.Header.Get("Location"))
	select {
	case r := <-done:
		require.NoError(t, r.err)
		assert.Equal(t, fakeLoginToken, r.st.Token)
		assert.Equal(t, "you@example.com", r.st.Email)
	case <-time.After(900 * time.Millisecond):
		// The fake server's poll interval is a second: finishing only
		// then would mean the callback woke nothing.
		t.Fatal("the callback didn't end the wait early")
	}

	// The link is printed even though a browser was opened: nothing
	// reports whether it really did open.
	assert.Contains(t, out.String(), verifyURL)
	assert.NotContains(t, out.String(), fakeLoginToken)
	assert.NotContains(t, redirectURI+res.Header.Get("Location"), fakeLoginToken)
}

func TestLoginDoneURL(t *testing.T) {
	assert.Equal(t, "https://boxctl.io/cli/login/done", loginDoneURL("https://boxctl.io/cli/login?code=X"))
	// A self-hosted dashboard gets its own done page.
	assert.Equal(t, "http://localhost:3000/cli/login/done", loginDoneURL("http://localhost:3000/cli/login?code=X"))
	assert.Equal(t, boxesDashboardURL, loginDoneURL("::nonsense"))
}
