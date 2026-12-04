package cmd

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/cdalar/onctl/internal/ui"
	"github.com/cdalar/onctl/pkg/boxesapi"
)

// browserLogin is `onctl login` without a pasted token: start a login on
// the service, show its approval page, and collect the token once the
// user clicks Approve. With callback set the page redirects to a loopback
// address listened on here, so the terminal logs in the moment the user
// clicks; polling runs as well as a backstop, and is the whole mechanism
// without a callback (--no-browser, ssh), where the user opens the
// printed link anywhere.
type browserLogin struct {
	api      *boxesapi.Client
	label    string
	callback bool
	// open opens a URL in the browser; nil never opens one. Tests
	// substitute it for the real opener.
	open func(url string)
	out  io.Writer
}

// loginCallbackPath is where the approval page sends the browser; it
// carries only the state nonce, never the token.
const loginCallbackPath = "/callback"

// openLoginURL opens the approval page, swappable in tests.
var openLoginURL = openbrowser

func (b *browserLogin) run(ctx context.Context) (*boxesapi.LoginStatus, error) {
	var (
		ln                 net.Listener
		redirectURI, state string
	)
	if b.callback {
		var err error
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, fmt.Errorf("listening for the browser's callback: %w", err)
		}
		defer func() { _ = ln.Close() }()
		state = nonce()
		redirectURI = "http://" + ln.Addr().String() + loginCallbackPath
	}

	start, err := b.api.StartLogin(ctx, b.label, redirectURI, state)
	if err != nil {
		return nil, err
	}

	var arrived chan struct{}
	if ln != nil {
		arrived = make(chan struct{}, 1)
		srv := &http.Server{
			Handler:           callbackHandler(state, loginDoneURL(start.VerifyURL), arrived),
			ReadHeaderTimeout: 10 * time.Second,
		}
		go func() { _ = srv.Serve(ln) }()
		defer func() {
			// Not long: the callback's answer is already sent, and a
			// browser's spare connections would hold this the whole time.
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			_ = srv.Shutdown(shutdownCtx)
		}()
	}

	// The link is printed whether or not a browser is opened: the opener
	// can't report that nothing opened.
	if b.open != nil {
		_, _ = fmt.Fprintln(b.out, "Opening your browser to approve this computer.")
		b.open(start.VerifyURL)
		_, _ = fmt.Fprintln(b.out, "If it didn't open, visit: "+start.VerifyURL)
	} else {
		_, _ = fmt.Fprintln(b.out, "Open this on any computer: "+start.VerifyURL)
	}
	_, _ = fmt.Fprintf(b.out, "The page must show the code %s.\n", start.UserCode)

	interval := time.Duration(start.Interval) * time.Second
	if interval < time.Second {
		interval = 2 * time.Second
	}
	expires := time.Duration(start.ExpiresIn) * time.Second
	if expires <= 0 {
		expires = 10 * time.Minute
	}
	deadline := time.NewTimer(expires)
	defer deadline.Stop()
	tick := time.NewTicker(interval)
	defer tick.Stop()

	sp := ui.New()
	sp.Suffix = " Waiting for you to click Approve..."
	sp.Start()
	defer sp.Stop()
	errExpired := errors.New("the login expired before it was approved; run `onctl login` again")
	for {
		select {
		case <-ctx.Done():
			return nil, errors.New("login cancelled")
		case <-deadline.C:
			return nil, errExpired
		case <-arrived:
			// The browser came back, so the service has the token; a
			// poll that still says pending is the approval and the
			// redirect racing, and the next tick resolves it.
		case <-tick.C:
		}
		st, err := b.api.PollLogin(ctx, start.ID)
		if err != nil {
			return nil, err
		}
		switch st.Status {
		case "pending":
			continue
		case "approved":
			if st.Token == "" {
				return nil, errors.New("the service approved the login but sent no token")
			}
			return st, nil
		case "denied":
			return nil, errors.New("login denied in the browser")
		case "expired":
			return nil, errExpired
		default:
			return nil, fmt.Errorf("unexpected login status %q", st.Status)
		}
	}
}

// callbackHandler answers the approval page's redirect: the right state
// signals arrived once and sends the browser on to the done page; a
// wrong or missing state is refused and changes nothing, so a stray
// local request can't end the wait.
func callbackHandler(state, doneURL string, arrived chan<- struct{}) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != loginCallbackPath {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("state") != state {
			http.Error(w, "this isn't the login onctl is waiting for", http.StatusBadRequest)
			return
		}
		// The redirect is on its way to the browser before the wait is
		// told: run stops this server as soon as it has the token.
		http.Redirect(w, r, doneURL, http.StatusFound)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case arrived <- struct{}{}:
		default:
		}
	})
}

// loginDoneURL is the dashboard's "you're logged in, close this tab"
// page, on the same origin as the approval page so a self-hosted
// dashboard gets its own.
func loginDoneURL(verifyURL string) string {
	u, err := url.Parse(verifyURL)
	if err != nil || u.Host == "" {
		return boxesDashboardURL
	}
	return u.Scheme + "://" + u.Host + "/cli/login/done"
}

func nonce() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// newBrowserLogin decides how to log in from here: a browser and a
// callback when this isn't an ssh session (the browser would be
// elsewhere) and --no-browser wasn't given, otherwise the printed link
// and polling.
func newBrowserLogin(api *boxesapi.Client, noBrowser bool) *browserLogin {
	host, _ := os.Hostname()
	if host == "" {
		host = "this computer"
	}
	b := &browserLogin{api: api, label: "cli: " + host, out: os.Stderr}
	if !noBrowser && os.Getenv("SSH_CONNECTION") == "" {
		b.callback = true
		b.open = openLoginURL
	}
	return b
}
