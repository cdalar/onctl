package boxesapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// route serves one canned reply and records the request it got, so a
// test can check both what the client sent and what it made of the answer.
func route(t *testing.T, status int, reply string) (*Client, *http.Request, *string) {
	t.Helper()
	var got http.Request
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = *r.Clone(r.Context())
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, "tok"), &got, &body
}

func TestBaseURLTrimsSlash(t *testing.T) {
	if got := New("http://x/", "t").BaseURL(); got != "http://x" {
		t.Fatalf("BaseURL = %q", got)
	}
}

func TestVMActionsHitTheirRoutes(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name, method, path string
		call               func(c *Client) (*VM, error)
	}{
		{"keep", "POST", "/api/vms/a%20b/keep", func(c *Client) (*VM, error) { return c.Keep(ctx, "a b") }},
		{"labels", "PUT", "/api/vms/a/labels", func(c *Client) (*VM, error) { return c.SetLabels(ctx, "a", nil) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, req, body := route(t, 200, `{"name":"a"}`)
			vm, err := tc.call(c)
			if err != nil || vm.Name != "a" {
				t.Fatalf("got %+v, %v", vm, err)
			}
			if req.Method != tc.method || req.URL.EscapedPath() != tc.path {
				t.Fatalf("hit %s %s", req.Method, req.URL.EscapedPath())
			}
			if tc.name == "labels" && !strings.Contains(*body, `"labels":{}`) {
				t.Fatalf("nil labels must be sent as {} so they are cleared, got %s", *body)
			}
		})
		t.Run(tc.name+" error", func(t *testing.T) {
			c, _, _ := route(t, 500, "boom")
			if _, err := tc.call(c); err == nil {
				t.Fatal("want error")
			}
		})
	}
}

func TestBasicAuthValidation(t *testing.T) {
	good := []struct{ u, p string }{{"bob", "password1"}, {"a.b_c@d+e-f", "Abcdefg!"}}
	for _, g := range good {
		if err := ValidateBasicAuth(g.u, g.p); err != nil {
			t.Errorf("%q/%q: %v", g.u, g.p, err)
		}
	}
	bad := []struct{ u, p, want string }{
		{"", "password1", "username"},
		{"bad name", "password1", "username"},
		{strings.Repeat("a", 65), "password1", "username"},
		{"bob", "short", "8-128"},
		{"bob", strings.Repeat("a", 129), "8-128"},
		{"bob", "pass word1", "printable"},
		{"bob", "pass{word1", "printable"},
		{"bob", "pässword1", "printable"},
	}
	for _, b := range bad {
		err := ValidateBasicAuth(b.u, b.p)
		if err == nil || !strings.Contains(err.Error(), b.want) {
			t.Errorf("%q/%q: got %v, want %q", b.u, b.p, err, b.want)
		}
	}
}

func TestServerMessage(t *testing.T) {
	for in, want := range map[string]string{
		`{"error":" nope "}`: "nope",
		`{"error":""}`:       `{"error":""}`,
		"  plain text\n":     "plain text",
	} {
		if got := serverMessage(in); got != want {
			t.Errorf("serverMessage(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIngressUnavailable(t *testing.T) {
	if ingressUnavailable(nil) != nil {
		t.Fatal("nil stays nil")
	}
	err := ingressUnavailable(&apiError{status: 404, body: "404 page not found\n"})
	if err == nil || !strings.Contains(err.Error(), "doesn't offer public URLs") {
		t.Fatalf("bare 404: %v", err)
	}
	own := &apiError{status: 404, body: "vm not found"}
	if ingressUnavailable(own) != error(own) {
		t.Fatal("a 404 with its own message must pass through")
	}
	err = ingressUnavailable(&apiError{status: 402})
	if err == nil || !strings.Contains(err.Error(), PublicURLsDocs) || !strings.Contains(err.Error(), Commands.PortForward) {
		t.Fatalf("402: %v", err)
	}
}

func TestExpose(t *testing.T) {
	ctx := context.Background()
	user := "bob"
	empty := ""

	t.Run("sends options", func(t *testing.T) {
		c, req, body := route(t, 200, `{"port":8080,"url":"https://x"}`)
		in, err := c.Expose(ctx, "a", 8080, ExposeOptions{HostHeader: "h", BasicAuthUser: &user, BasicAuthPassword: "password1"})
		if err != nil || in.URL != "https://x" {
			t.Fatalf("got %+v, %v", in, err)
		}
		var m map[string]any
		_ = json.Unmarshal([]byte(*body), &m)
		if req.URL.Path != "/api/vms/a/ingress" || m["host_header"] != "h" || m["basic_auth_user"] != "bob" || m["basic_auth_password"] != "password1" {
			t.Fatalf("%s %v", req.URL.Path, m)
		}
	})
	t.Run("empty user removes credentials without a password", func(t *testing.T) {
		c, _, body := route(t, 200, `{}`)
		if _, err := c.Expose(ctx, "a", 1, ExposeOptions{BasicAuthUser: &empty, BasicAuthPassword: "ignored"}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(*body, "basic_auth_password") || !strings.Contains(*body, `"basic_auth_user":""`) {
			t.Fatalf("body %s", *body)
		}
	})
	t.Run("400 with basic auth names the server's reason", func(t *testing.T) {
		c, _, _ := route(t, 400, `{"error":"weak password"}`)
		_, err := c.Expose(ctx, "a", 1, ExposeOptions{BasicAuthUser: &user})
		if err == nil || !strings.Contains(err.Error(), "refused the request: weak password") {
			t.Fatal(err)
		}
	})
	t.Run("400 with no message falls back to the rules", func(t *testing.T) {
		c, _, _ := route(t, 400, "")
		_, err := c.Expose(ctx, "a", 1, ExposeOptions{BasicAuthUser: &user})
		if err == nil || !strings.Contains(err.Error(), BasicAuthRules) {
			t.Fatal(err)
		}
	})
	t.Run("409 with a password means no server secret", func(t *testing.T) {
		c, _, _ := route(t, 409, "x")
		_, err := c.Expose(ctx, "a", 1, ExposeOptions{BasicAuthUser: &user, BasicAuthPassword: "password1"})
		if err == nil || !strings.Contains(err.Error(), "secret key") {
			t.Fatal(err)
		}
	})
	t.Run("plain failure", func(t *testing.T) {
		c, _, _ := route(t, 404, "404 page not found")
		_, err := c.Expose(ctx, "a", 1, ExposeOptions{})
		if err == nil || !strings.Contains(err.Error(), "public URLs") {
			t.Fatal(err)
		}
	})
}

func TestIngressListUnexposeTicket(t *testing.T) {
	ctx := context.Background()

	c, req, _ := route(t, 200, `[{"port":80},{"port":81}]`)
	list, err := c.ListIngress(ctx, "a")
	if err != nil || len(list) != 2 || req.Method != "GET" {
		t.Fatalf("%v %v", list, err)
	}
	c, _, _ = route(t, 402, "")
	if _, err := c.ListIngress(ctx, "a"); err == nil || !strings.Contains(err.Error(), "plan") {
		t.Fatal(err)
	}

	c, req, _ = route(t, 204, "")
	if err := c.Unexpose(ctx, "a", 8080); err != nil || req.Method != "DELETE" || req.URL.Path != "/api/vms/a/ingress/8080" {
		t.Fatalf("%v %s %s", err, req.Method, req.URL.Path)
	}
	c, _, _ = route(t, 404, "404 page not found")
	if err := c.Unexpose(ctx, "a", 1); err == nil {
		t.Fatal("want error")
	}

	c, req, _ = route(t, 200, `{"ticket":"T","vm_id":"owner-a"}`)
	tk, id, err := c.MintTerminalTicket(ctx, "a")
	if err != nil || tk != "T" || id != "owner-a" || req.URL.Path != "/api/vms/a/terminal-ticket" {
		t.Fatalf("%q %q %v", tk, id, err)
	}
	c, _, _ = route(t, 500, "x")
	if _, _, err := c.MintTerminalTicket(ctx, "a"); err == nil {
		t.Fatal("want error")
	}
}

func TestLogin(t *testing.T) {
	ctx := context.Background()

	c, req, body := route(t, 200, `{"id":"i","user_code":"U","verify_url":"https://v","expires_in":60,"interval":2}`)
	ls, err := c.StartLogin(ctx, "laptop", "http://127.0.0.1:1/callback", "nonce")
	if err != nil || ls.ID != "i" || ls.Interval != 2 || req.URL.Path != "/api/cli-login" {
		t.Fatalf("%+v %v", ls, err)
	}
	if !strings.Contains(*body, `"state":"nonce"`) || !strings.Contains(*body, "redirect_uri") {
		t.Fatalf("body %s", *body)
	}
	c, _, body = route(t, 200, `{"id":"i","verify_url":"https://v"}`)
	if _, err := c.StartLogin(ctx, "l", "", ""); err != nil || strings.Contains(*body, "redirect_uri") {
		t.Fatalf("headless login must not send a redirect: %s %v", *body, err)
	}

	c, _, _ = route(t, 404, "404 page not found")
	if _, err := c.StartLogin(ctx, "l", "", ""); err != ErrNoBrowserLogin {
		t.Fatalf("a server without the route must give ErrNoBrowserLogin, got %v", err)
	}
	c, _, _ = route(t, 500, "x")
	if _, err := c.StartLogin(ctx, "l", "", ""); err == nil || err == ErrNoBrowserLogin {
		t.Fatalf("got %v", err)
	}
	c, _, _ = route(t, 200, `{}`)
	if _, err := c.StartLogin(ctx, "l", "", ""); err == nil {
		t.Fatal("a reply with no id must be refused")
	}

	c, req, _ = route(t, 200, `{"status":"approved","token":"tk","email":"e"}`)
	st, err := c.PollLogin(ctx, "a/b")
	if err != nil || st.Token != "tk" || st.Status != "approved" || req.URL.EscapedPath() != "/api/cli-login/a%2Fb" {
		t.Fatalf("%+v %v %s", st, err, req.URL.EscapedPath())
	}
	c, _, _ = route(t, 500, "x")
	if _, err := c.PollLogin(ctx, "i"); err == nil {
		t.Fatal("want error")
	}
}

func TestFormatBytes(t *testing.T) {
	for in, want := range map[int64]string{
		0: "0 B", 1023: "1023 B", 1024: "1.0 KB", 1536: "1.5 KB",
		1 << 20: "1.0 MB", 5 << 30: "5.0 GB", 1 << 40: "1.0 TB",
	} {
		if got := FormatBytes(in); got != want {
			t.Errorf("FormatBytes(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestProgressPrinting(t *testing.T) {
	var buf bytes.Buffer
	printProgress(&buf, 512, 1024)
	if !strings.Contains(buf.String(), "50%") {
		t.Fatalf("known total shows a percentage: %q", buf.String())
	}
	buf.Reset()
	printProgress(&buf, 2048, 0)
	if strings.Contains(buf.String(), "%") || !strings.Contains(buf.String(), "2.0 KB") {
		t.Fatalf("unknown total shows only bytes: %q", buf.String())
	}
	buf.Reset()
	finishProgress(&buf, 1, 0)
	if !strings.HasSuffix(buf.String(), "\n") {
		t.Fatalf("finish must end the line: %q", buf.String())
	}
	buf.Reset()
	printWaiting(&buf, "backup", 5, 1500*time.Millisecond)
	if !strings.Contains(buf.String(), "backup") || !strings.Contains(buf.String(), "2s") {
		t.Fatalf("%q", buf.String())
	}
	buf.Reset()
	finishWaiting(&buf)
	if !strings.Contains(buf.String(), "\033[K") {
		t.Fatalf("%q", buf.String())
	}
	// A nil writer is the default (no terminal): nothing may panic.
	printProgress(nil, 1, 1)
	finishProgress(nil, 1, 1)
	printWaiting(nil, "x", 0, 0)
	finishWaiting(nil)
}

func TestProgressReaderAndWriter(t *testing.T) {
	var out bytes.Buffer
	pr := &progressReader{out: &out, r: strings.NewReader("hello"), total: 5}
	data, err := io.ReadAll(pr)
	if err != nil || string(data) != "hello" || pr.read != 5 {
		t.Fatalf("%q %v read=%d", data, err, pr.read)
	}
	if !strings.Contains(out.String(), "100%") {
		t.Fatalf("first read prints immediately: %q", out.String())
	}

	out.Reset()
	var sink bytes.Buffer
	pw := &progressWriter{out: &out, w: &sink, total: 0}
	if n, err := pw.Write([]byte("abc")); n != 3 || err != nil || sink.String() != "abc" || pw.written != 3 {
		t.Fatalf("%d %v", n, err)
	}
	if out.Len() == 0 {
		t.Fatal("no progress printed")
	}
}
