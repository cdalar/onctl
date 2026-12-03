// Package boxesapi talks to boxctl-vms's REST API
// (/api/vms*), authenticating with a personal token minted from the
// boxctl-web dashboard ("CLI access tokens") rather than the shared
// dashboard token boxctl-web itself uses -- see boxctl-vms's README
// ("Personal API tokens (the `boxctl` CLI)") for how the server scopes a
// personal token's requests to that user's own VMs automatically.
package boxesapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

type Client struct {
	baseURL string
	token   string
	http    *http.Client
	// Progress gets the lines a long call draws as it goes -- an upload's
	// or download's bytes, waiting for a box to boot or a backup to
	// finish -- redrawn in place with carriage returns, so it's for a
	// terminal: nil (the default) for none.
	Progress io.Writer
}

// Commands are the CLI commands the client's messages tell you to run;
// a CLI other than boxctl sets its own.
var Commands = struct {
	// Login logs in again; Destroy deletes a box (a box name follows);
	// PortForward reaches a box's port privately; SSHDetached runs a long
	// command on a box ("" when the CLI has none).
	Login, Destroy, PortForward, SSHDetached string
}{"boxctl login", "boxctl rm", "boxctl port-forward", "boxctl ssh <box> --detach -- command"}

// PublicURLsDocs is the docs page named when an account's plan has no
// public URLs; cmd sets it from the dashboard setting.
var PublicURLsDocs = "https://boxctl.io/docs/public-urls"

func New(baseURL, token string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		http:    &http.Client{Timeout: 60 * time.Second},
	}
}

// BaseURL returns the configured API URL (http/https), for cmd/ssh.go to
// derive the ws/wss terminal URL from.
func (c *Client) BaseURL() string { return c.baseURL }

// VM mirrors boxctl-vms's internal/vm.VM as returned by /api/vms* --
// Name/ID always the caller's own bare box name for a personal token
// (the server strips its owner prefix before responding).
type VM struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	IP        string    `json:"ip"`
	State     string    `json:"state"`
	Provider  string    `json:"provider"`
	Ready     bool      `json:"ready"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// Image is the boot image's name (as `boxctl images` lists it), or
	// empty when the server doesn't know it -- e.g. a box created before
	// images were tracked.
	Image string `json:"image"`
	// VCPU/MemMiB are what the box actually runs with; Size is the
	// matching preset name from /api/sizes, empty for a shape that
	// isn't one (a Windows box) or from a server that predates sizes.
	VCPU   int    `json:"vcpu"`
	MemMiB int    `json:"mem_mib"`
	Size   string `json:"size"`
	// Ingress lists the box's publicly exposed ports, lowest first --
	// absent when nothing is exposed or the server has no public ingress.
	Ingress []Ingress `json:"ingress,omitempty"`
	// DeleteAt is when the server's idle reaper will delete this box,
	// which it paused for being unused, unless it's resumed or kept
	// first; KeepUntil is how long Keep holds that off. Both absent when
	// they don't apply, or from a server without idle delete.
	DeleteAt  *time.Time `json:"delete_at,omitempty"`
	KeepUntil *time.Time `json:"keep_until,omitempty"`
	// LastActivityAt is when the box was last used through the server
	// (a terminal, exec, port-forward -- not a list), as its idle reaper
	// sees it; nil when the server doesn't track it.
	LastActivityAt *time.Time `json:"last_activity_at,omitempty"`
	// Labels are the box's own key/value tags, set at create. Absent from
	// a server without labels.
	Labels map[string]string `json:"labels,omitempty"`
	// RunStatus is the latest status the box itself reported over vsock
	// (boxctl-vms's docs/plans/run-status.md) -- for a `claude --goal`
	// box, its status.json -- and RunStatusAt when the host got it. Both
	// absent for a box that never reported, or from an older server.
	RunStatus   json.RawMessage `json:"run_status,omitempty"`
	RunStatusAt *time.Time      `json:"run_status_at,omitempty"`
}

// Ingress is one port of a box exposed at a public URL, as boxctl-vms's
// /api/vms/{id}/ingress returns it. Status is "active" once the URL is
// serving, "pending" until then, and "paused" while the box isn't
// running (the URL comes back, unchanged, when it resumes).
type Ingress struct {
	Label      string    `json:"label"`
	URL        string    `json:"url"`
	Port       int       `json:"port"`
	Status     string    `json:"status"`
	HostHeader string    `json:"host_header,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	// BasicAuth says the URL asks visitors for a username and password;
	// BasicAuthUser is the username. The password is never returned.
	BasicAuth     bool   `json:"basic_auth,omitempty"`
	BasicAuthUser string `json:"basic_auth_user,omitempty"`
}

// Size is one box size offered by boxctl-vms, as returned by /api/sizes
// -- Name is exactly what a caller passes to Create's size.
type Size struct {
	Name   string `json:"name"`
	VCPU   int    `json:"vcpu"`
	MemMiB int    `json:"mem_mib"`
	// DiskMiB is the root disk a box of this size gets; 0 from a server
	// that predates per-size disks.
	DiskMiB int  `json:"disk_mib"`
	Default bool `json:"default"`
}

// Image is a boot image offered by boxctl-vms, as returned by
// /api/images -- Name is exactly what a caller passes to Create's
// --image flag. The server has no default image; cmd/create.go's
// defaultImage is the CLI's own choice when --image isn't given.
type Image struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// Provider is the onctl provider a VM booted from this image will
	// run under ("fc" or "ch"), mirroring VM.Provider.
	Provider string `json:"provider"`
}

// apiError carries the backend's status and body text so callers see
// something more useful than a bare status code.
type apiError struct {
	status int
	body   string
}

// refusal is the JSON body boxctl-vms answers a refused new box with:
// 409 "box_limit" (the account's active-box limit) or 503 "capacity"
// (no room on the fleet, and the account was put on the waitlist).
type refusal struct {
	Error      string   `json:"error"`
	Limit      int      `json:"limit"`
	Boxes      []string `json:"boxes"`
	Waitlisted bool     `json:"waitlisted"`
}

// refusalMessage is what to tell the user about a refused new box, or ""
// when body isn't one.
func refusalMessage(status int, body string) string {
	var r refusal
	if json.Unmarshal([]byte(body), &r) != nil {
		return ""
	}
	switch {
	case status == http.StatusConflict && r.Error == "box_limit":
		return fmt.Sprintf("You have %d active boxes (%s). Delete one with `"+Commands.Destroy+" <box>` or keep working in an existing one.", len(r.Boxes), strings.Join(r.Boxes, ", "))
	case status == http.StatusServiceUnavailable && r.Error == "capacity" && r.Waitlisted:
		return "We're at capacity right now. You're on the list -- we'll email you when a slot opens."
	case status == http.StatusServiceUnavailable && r.Error == "capacity":
		return "We're at capacity right now. Try again in a while."
	}
	return ""
}

func (e *apiError) Error() string {
	if msg := refusalMessage(e.status, e.body); msg != "" {
		return msg
	}
	body := strings.TrimSpace(e.body)
	if body != "" {
		return fmt.Sprintf("%s (HTTP %d)", body, e.status)
	}
	return fmt.Sprintf("HTTP %d", e.status)
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	return c.doWith(c.http, ctx, method, path, body, out)
}

// doLong is do's sibling for a call whose duration is bounded by the
// caller's own timeout/ctx rather than c.http's fixed 60s -- Exec's
// server-side wait can legitimately run for minutes. Reuses streamClient
// (no fixed Timeout) for exactly the same reason Download/Import's byte
// transfers do (see streamClient's doc comment).
func (c *Client) doLong(ctx context.Context, method, path string, body, out any) error {
	return c.doWith(streamClient, ctx, method, path, body, out)
}

func (c *Client) doWith(hc *http.Client, ctx context.Context, method, path string, body, out any) error {
	var reqBody io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reqBody = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reqBody)
	if err != nil {
		return err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	res, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("contacting %s: %w", c.baseURL, err)
	}
	defer func() { _ = res.Body.Close() }()

	if res.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf("unauthorized -- your token may be wrong or revoked; run `%s` again", Commands.Login)
	}
	if res.StatusCode >= 300 {
		data, _ := io.ReadAll(res.Body)
		return &apiError{status: res.StatusCode, body: string(data)}
	}
	if out != nil {
		return json.NewDecoder(res.Body).Decode(out)
	}
	return nil
}

// List returns the caller's boxes. Each of labels ("key" or "key=value")
// narrows it to the boxes with that label, on the server (boxctl-vms's
// ?label=, ANDed).
func (c *Client) List(ctx context.Context, labels ...string) ([]VM, error) {
	path := "/api/vms"
	if len(labels) > 0 {
		q := url.Values{"label": labels}
		path += "?" + q.Encode()
	}
	var vms []VM
	if err := c.do(ctx, http.MethodGet, path, nil, &vms); err != nil {
		return nil, err
	}
	return vms, nil
}

func (c *Client) ListImages(ctx context.Context) ([]Image, error) {
	var images []Image
	if err := c.do(ctx, http.MethodGet, "/api/images", nil, &images); err != nil {
		return nil, err
	}
	return images, nil
}

func (c *Client) ListSizes(ctx context.Context) ([]Size, error) {
	var sizes []Size
	if err := c.do(ctx, http.MethodGet, "/api/sizes", nil, &sizes); err != nil {
		return nil, err
	}
	return sizes, nil
}

// Create sends name as-is (a bare display name); the server prepends
// this token's owner prefix and returns the box with it already
// stripped back off, so the caller never has to think about it. An
// empty size leaves the choice to the server's default.
// Create makes a box. labels may be nil; a server without labels
// ignores them.
func (c *Client) Create(ctx context.Context, name, template, image, size string, labels map[string]string) (*VM, error) {
	return c.CreateWithEnv(ctx, name, template, image, size, labels, nil)
}

// CreateWithEnv is Create with variables for the template's script to
// read (onctl's -e NAME=value). The server refuses them without a
// template, and refuses values it can't pass on unchanged -- see
// boxctl-vms's templateEnvArgs.
func (c *Client) CreateWithEnv(ctx context.Context, name, template, image, size string, labels, env map[string]string) (*VM, error) {
	body := map[string]any{"name": name, "image": image}
	if template != "" {
		body["template"] = template
	}
	if len(env) > 0 {
		body["env"] = env
	}
	if size != "" {
		body["size"] = size
	}
	if len(labels) > 0 {
		body["labels"] = labels
	}
	// The server answers only once `onctl create` finishes, including any
	// template (a Rancher install runs for minutes), under its own 5 minute
	// limit (boxctl-vms's Service.Create) -- c.http's 60s gave up long
	// before that, reporting a failure for a box that was still being
	// created. A minute past the server's limit, so its own error arrives
	// first.
	ctx, cancel := context.WithTimeout(ctx, createTimeout)
	defer cancel()
	var vm VM
	if err := c.doLong(ctx, http.MethodPost, "/api/vms", body, &vm); err != nil {
		return nil, err
	}
	return &vm, nil
}

// createTimeout bounds Create -- see the comment there.
const createTimeout = 6 * time.Minute

func (c *Client) Destroy(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodDelete, "/api/vms/"+url.PathEscape(name), nil, nil)
}

func (c *Client) Pause(ctx context.Context, name string) (*VM, error) {
	var vm VM
	if err := c.do(ctx, http.MethodPost, "/api/vms/"+url.PathEscape(name)+"/pause", nil, &vm); err != nil {
		return nil, err
	}
	return &vm, nil
}

// SetIdleTTL sets how long name may go unused before the idle reaper
// pauses it -- boxctl-vms's per-box TTL, between 10 minutes and 30 days.
// Zero means never pause it.
func (c *Client) SetIdleTTL(ctx context.Context, name string, ttl time.Duration) (*VM, error) {
	body := map[string]int64{"idle_ttl_seconds": int64(ttl.Seconds())}
	var vm VM
	if err := c.do(ctx, http.MethodPut, "/api/vms/"+url.PathEscape(name)+"/idle-ttl", body, &vm); err != nil {
		return nil, err
	}
	return &vm, nil
}

// SetLabels replaces name's labels with labels (none for an empty map)
// and returns the box.
func (c *Client) SetLabels(ctx context.Context, name string, labels map[string]string) (*VM, error) {
	if labels == nil {
		labels = map[string]string{}
	}
	body := map[string]any{"labels": labels}
	var vm VM
	if err := c.do(ctx, http.MethodPut, "/api/vms/"+url.PathEscape(name)+"/labels", body, &vm); err != nil {
		return nil, err
	}
	return &vm, nil
}

// Keep holds name off the idle reaper's deletion for a day from now.
func (c *Client) Keep(ctx context.Context, name string) (*VM, error) {
	var vm VM
	if err := c.do(ctx, http.MethodPost, "/api/vms/"+url.PathEscape(name)+"/keep", nil, &vm); err != nil {
		return nil, err
	}
	return &vm, nil
}

func (c *Client) Resume(ctx context.Context, name string) (*VM, error) {
	var vm VM
	if err := c.do(ctx, http.MethodPost, "/api/vms/"+url.PathEscape(name)+"/resume", nil, &vm); err != nil {
		return nil, err
	}
	return &vm, nil
}

// ingressUnavailable turns the two answers that need explaining -- the
// bare 404 of a server without public ingress (the routes aren't
// registered at all there) and the 402 of an account whose plan doesn't
// include public URLs -- into something a person can act on. A 404 with a message of its own -- "vm
// not found", "that port is not exposed" -- is left as it is.
func ingressUnavailable(err error) error {
	var ae *apiError
	if errors.As(err, &ae) && ae.status == http.StatusNotFound && strings.Contains(ae.body, "page not found") {
		return errors.New("this server doesn't offer public URLs for boxes")
	}
	// 402: the account's plan doesn't include public URLs. No plan is
	// set up that way today -- they are free for everyone -- but the
	// server can be, so say what to use meanwhile rather than echo its
	// one line.
	if errors.As(err, &ae) && ae.status == http.StatusPaymentRequired {
		return errors.New("public URLs aren't included in this account's plan -- see " + PublicURLsDocs + "\n" +
			"To reach a port yourself without making it public, use `" + Commands.PortForward + "`, which is free on every plan")
	}
	return err
}

// ExposeOptions are the optional parts of an Expose request.
type ExposeOptions struct {
	// HostHeader, when not empty, replaces the Host header the app sees.
	HostHeader string
	// BasicAuthUser nil leaves the URL's credentials as they are; a
	// pointer to "" removes them; otherwise it and BasicAuthPassword
	// set or replace them.
	BasicAuthUser     *string
	BasicAuthPassword string
}

var basicAuthUserRE = regexp.MustCompile(`^[A-Za-z0-9._@+-]{1,64}$`)

// BasicAuthRules is the server's rule for credentials, for messages.
const BasicAuthRules = "the username is 1-64 characters from A-Z a-z 0-9 . _ @ + -; the password is 8-128 printable ASCII characters, no spaces, no { or }"

// ValidateBasicAuth checks credentials the way the server will, so a
// mistake is reported before anything is sent.
func ValidateBasicAuth(user, password string) error {
	if err := ValidateBasicAuthUser(user); err != nil {
		return err
	}
	return ValidateBasicAuthPassword(password)
}

// ValidateBasicAuthUser checks the username alone, naming only its rule.
func ValidateBasicAuthUser(user string) error {
	if !basicAuthUserRE.MatchString(user) {
		return errors.New("invalid basic-auth username: it must be 1-64 characters from A-Z a-z 0-9 . _ @ + -")
	}
	return nil
}

// ValidateBasicAuthPassword checks the password alone, naming only its rule.
func ValidateBasicAuthPassword(password string) error {
	if len(password) < 8 || len(password) > 128 {
		return errors.New("invalid basic-auth password: it must be 8-128 characters")
	}
	for _, r := range password {
		if r <= ' ' || r > '~' || r == '{' || r == '}' {
			return errors.New("invalid basic-auth password: it must be printable ASCII with no spaces and no { or }")
		}
	}
	return nil
}

// serverMessage is a response body as text: the "error" of a JSON object
// body, else the trimmed body.
func serverMessage(body string) string {
	body = strings.TrimSpace(body)
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal([]byte(body), &e) == nil && strings.TrimSpace(e.Error) != "" {
		return strings.TrimSpace(e.Error)
	}
	return body
}

// Expose gives port on box name a public HTTPS URL. Exposing a port that
// is already exposed returns the existing URL, with credentials changed
// as opts says.
func (c *Client) Expose(ctx context.Context, name string, port int, opts ExposeOptions) (*Ingress, error) {
	body := map[string]any{"port": port}
	if opts.HostHeader != "" {
		body["host_header"] = opts.HostHeader
	}
	if opts.BasicAuthUser != nil {
		body["basic_auth_user"] = *opts.BasicAuthUser
		if *opts.BasicAuthUser != "" {
			body["basic_auth_password"] = opts.BasicAuthPassword
		}
	}
	var in Ingress
	if err := c.do(ctx, http.MethodPost, "/api/vms/"+url.PathEscape(name)+"/ingress", body, &in); err != nil {
		if opts.BasicAuthUser != nil {
			var ae *apiError
			if errors.As(err, &ae) {
				switch ae.status {
				case http.StatusBadRequest:
					if msg := serverMessage(ae.body); msg != "" {
						return nil, fmt.Errorf("the server refused the request: %s", msg)
					}
					return nil, fmt.Errorf("the server refused the request; basic auth: %s", BasicAuthRules)
				case http.StatusConflict:
					if opts.BasicAuthPassword != "" {
						return nil, errors.New("this server can't store passwords for public URLs (it has no secret key configured) -- ask its operator, or expose the port without a password")
					}
				}
			}
		}
		return nil, ingressUnavailable(err)
	}
	return &in, nil
}

// ListIngress returns box name's exposed ports, lowest port first.
func (c *Client) ListIngress(ctx context.Context, name string) ([]Ingress, error) {
	var list []Ingress
	if err := c.do(ctx, http.MethodGet, "/api/vms/"+url.PathEscape(name)+"/ingress", nil, &list); err != nil {
		return nil, ingressUnavailable(err)
	}
	return list, nil
}

// Unexpose takes port on box name off the internet. Its URL is retired,
// not kept for later: exposing the port again gives a new one.
func (c *Client) Unexpose(ctx context.Context, name string, port int) error {
	return ingressUnavailable(c.do(ctx, http.MethodDelete, "/api/vms/"+url.PathEscape(name)+"/ingress/"+strconv.Itoa(port), nil, nil))
}

// MintTerminalTicket returns a single-use ticket plus the resolved
// (owner-prefixed) vm_id cmd/ssh.go must embed in the /ws/terminal/{id}
// URL -- the CLI has no way to compute that prefix itself.
func (c *Client) MintTerminalTicket(ctx context.Context, name string) (ticket, vmID string, err error) {
	var res struct {
		Ticket string `json:"ticket"`
		VMID   string `json:"vm_id"`
	}
	if err := c.do(ctx, http.MethodPost, "/api/vms/"+url.PathEscape(name)+"/terminal-ticket", nil, &res); err != nil {
		return "", "", err
	}
	return res.Ticket, res.VMID, nil
}

// DialPort opens one raw TCP relay to port inside box name, as a
// WebSocket carrying the bytes verbatim in binary messages -- boxctl-vms's
// GET /api/vms/{id}/port/{port}. One call per TCP connection: the server
// asks the box's host agent to dial the port afresh each time. Unlike the
// terminal there's no ticket; the personal token goes on the upgrade
// request itself, the same as every other call here.
func (c *Client) DialPort(ctx context.Context, name string, port int) (*websocket.Conn, error) {
	wsURL := strings.Replace(c.baseURL, "http", "ws", 1) +
		"/api/vms/" + url.PathEscape(name) + "/port/" + strconv.Itoa(port)
	header := http.Header{"Authorization": []string{"Bearer " + c.token}}
	conn, res, err := websocket.DefaultDialer.DialContext(ctx, wsURL, header)
	if err != nil {
		// A refused upgrade (box not running, not found, host
		// unreachable) comes back as an ordinary HTTP response with the
		// reason in its body -- surface that, not gorilla's generic
		// "bad handshake".
		if res != nil {
			defer func() { _ = res.Body.Close() }()
			if res.StatusCode == http.StatusUnauthorized {
				return nil, fmt.Errorf("unauthorized -- your token may be wrong or revoked; run `%s` again", Commands.Login)
			}
			data, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
			return nil, &apiError{status: res.StatusCode, body: string(data)}
		}
		return nil, fmt.Errorf("contacting %s: %w", c.baseURL, err)
	}
	return conn, nil
}

// streamClient is used for the actual bundle-byte transfers in
// Download/Import -- both now go straight to R2 (see boxctl-vms's
// docs/plans/s3-transfer.md), not through boxctl-vms itself -- and,
// via doLong, for Exec's own JSON call to boxctl-vms, which blocks
// server-side for as long as the remote command takes to run. All three
// need a client with no fixed timeout (unlike c.http's 60s, fine for
// every other, fast JSON call this client makes) since their duration
// is bounded by something else instead (size/bandwidth for a transfer,
// the command's own timeout for Exec). Relies on the caller's context
// for cancellation.
var streamClient = &http.Client{}

// waitReadyPollInterval paces WaitReady's polling of GET /api/vms while a
// freshly created box finishes booting.
var waitReadyPollInterval = 500 * time.Millisecond // a var for tests

// WaitReady polls until name reports ready (see VM.Ready's doc comment)
// or timeout elapses -- boxctl.io's own dashboard says a box is "usually
// ready in a few seconds", but there's no per-VM status endpoint to poll
// instead of the full list (see List), so this just filters List's
// result by name each tick. Used by Exec's ephemeral box, where a
// created-but-not-yet-reachable box would otherwise just fail the exec
// call outright.
func (c *Client) WaitReady(ctx context.Context, name string, timeout time.Duration) (*VM, error) {
	deadline := time.Now().Add(timeout)
	start := time.Now()
	for tick := 0; ; tick++ {
		vms, err := c.List(ctx)
		if err != nil {
			finishWaiting(c.Progress)
			return nil, err
		}
		for i := range vms {
			if vms[i].Name == name && vms[i].Ready {
				finishWaiting(c.Progress)
				return &vms[i], nil
			}
		}
		if time.Now().After(deadline) {
			finishWaiting(c.Progress)
			return nil, fmt.Errorf("timed out after %s waiting for %s to become ready", timeout, name)
		}
		printWaiting(c.Progress, fmt.Sprintf("waiting for %s to boot", name), tick, time.Since(start))
		select {
		case <-ctx.Done():
			finishWaiting(c.Progress)
			return nil, ctx.Err()
		case <-time.After(waitReadyPollInterval):
		}
	}
}

// ExecResult is POST /api/vms/{name}/exec's response.
type ExecResult struct {
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	// Error is set only for a transport-level failure (couldn't reach
	// the box at all, or the command timed out) -- a normal nonzero
	// exit from the command itself is reported via ExitCode alone, not
	// this field.
	Error string `json:"error,omitempty"`
}

var timedOutAfter = regexp.MustCompile(`timed out after (\S+)`)

// HTTPStatus is the HTTP status of an error from the API, or 0 when err
// isn't one (a network failure, say).
func HTTPStatus(err error) int {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae.status
	}
	return 0
}

// IsTransient reports whether err is worth retrying: a network failure
// or a 5xx (a deploy restarting the API answers 502/503, or 500 "no VM
// state reported yet"). A cancelled context, a 4xx and anything else
// is not.
func IsTransient(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if st := HTTPStatus(err); st != 0 {
		return st >= 500
	}
	var ue *url.Error
	var ne net.Error
	return errors.As(err, &ue) || errors.As(err, &ne) || errors.Is(err, io.ErrUnexpectedEOF)
}

// MaxExecTimeout is the longest command boxctl-vms's exec endpoint
// runs (default 30s); a larger timeout_seconds is silently replaced by
// the 30s default server-side, so the CLI refuses it instead.
const MaxExecTimeout = 5 * time.Minute

// ValidateExecTimeout refuses a timeout the exec endpoint cannot honour:
// not a whole number of seconds, under 1s or over MaxExecTimeout.
func ValidateExecTimeout(d time.Duration) error {
	if d < time.Second || d > MaxExecTimeout || d%time.Second != 0 {
		msg := fmt.Sprintf("timeout %s not supported: a one-shot command takes a whole number of seconds from 1s to %s (the server's maximum)", d, MaxExecTimeout)
		if Commands.SSHDetached != "" {
			msg += fmt.Sprintf("; for longer commands use %q", Commands.SSHDetached)
		}
		return errors.New(msg)
	}
	return nil
}

// Exec runs command on name over SSH, no pty -- unlike the interactive
// ssh session above (WebSocket+pty relay), stdout/stderr/exit code come
// back cleanly separated, for a caller (a script, an AI agent) that
// needs a structured result rather than a terminal transcript. Blocks
// server-side until the command finishes or timeout elapses --
// boxctl-vms itself enforces timeout host-side too; this call's own HTTP
// deadline is timeout plus headroom for the round trip, via doLong since
// c.http's fixed 60s would otherwise cut off a longer-running command.
func (c *Client) Exec(ctx context.Context, name, command string, timeout time.Duration) (*ExecResult, error) {
	if err := ValidateExecTimeout(timeout); err != nil {
		return nil, err
	}
	body := map[string]any{
		"command":         command,
		"timeout_seconds": int(timeout.Seconds()),
	}
	ctx, cancel := context.WithTimeout(ctx, timeout+15*time.Second)
	defer cancel()

	var result ExecResult
	if err := c.doLong(ctx, http.MethodPost, "/api/vms/"+url.PathEscape(name)+"/exec", body, &result); err != nil {
		return nil, err
	}
	// The server's message is passed through; when the limit it names is
	// not the one asked for, say both.
	if strings.Contains(result.Error, "timed out") {
		if m := timedOutAfter.FindStringSubmatch(result.Error); m != nil {
			if d, err := time.ParseDuration(m[1]); err == nil && d != timeout {
				result.Error += fmt.Sprintf(" (this client asked for %s)", timeout)
			}
		}
	}
	return &result, nil
}

// transferPollInterval paces Download/Import's polling of boxctl-vms's
// backup/import status endpoints while the agent works in the
// background (building+uploading a bundle, or fetching+reconstructing
// one) -- see pollTransfer.
const transferPollInterval = 1 * time.Second

// transferStatus is the shape both GET /api/vms/{id}/backup/{backup_job_id}
// and GET /api/imports/{import_id} respond with -- see boxctl-vms's
// docs/plans/s3-transfer.md and docs/plans/backups.md. Only the field
// relevant to whichever one is actually populated.
type transferStatus struct {
	Status   string `json:"status"`
	BackupID string `json:"backup_id,omitempty"`
	VM       *VM    `json:"vm,omitempty"`
	Error    string `json:"error,omitempty"`
	// Warning, ColdBoot and Readdressed are set on a finished import or
	// restore; see TransferNotice.
	Warning     string          `json:"warning,omitempty"`
	ColdBoot    bool            `json:"cold_boot,omitempty"`
	Readdressed json.RawMessage `json:"readdressed,omitempty"`
}

// TransferNotice is what the server says about how a restore or import
// went beyond "done": free-form Warning text, whether the box was booted
// from its disk instead of resumed (ColdBoot, its memory state dropped)
// and whether it got a new address (Readdressed).
type TransferNotice struct {
	Warning     string
	ColdBoot    bool
	Readdressed bool
}

func (s *transferStatus) notice() TransferNotice {
	r := bytes.TrimSpace(s.Readdressed)
	return TransferNotice{
		Warning:     strings.TrimSpace(s.Warning),
		ColdBoot:    s.ColdBoot,
		Readdressed: len(r) > 0 && string(r) != "null" && string(r) != "false",
	}
}

// Text is what to tell the user, or "" if there's nothing to say. The
// server's warning wins; without one, a plain sentence of ours covers a
// re-addressed or cold-booted box.
func (n TransferNotice) Text() string {
	if n.Warning != "" {
		return n.Warning
	}
	switch {
	case n.Readdressed && n.ColdBoot:
		return "The box got a new address and its memory state was dropped; it cold-booted."
	case n.Readdressed:
		return "The box got a new address."
	case n.ColdBoot:
		return "The box's memory state was dropped and it cold-booted."
	}
	return ""
}

// Download streams name's paused snapshot bundle to w. This is a
// four-step dance hidden entirely behind this one call: kick off a backup
// (POST .../backup, the same one boxctl-web's own Backup button drives),
// poll until the agent's finished building and uploading the bundle to R2
// (GET .../backup/{backup_job_id}), fetch a fresh presigned GET for it
// (GET /api/backups/{backup_id}/download), then stream straight from that
// URL -- boxctl-vms is never in the byte path itself. See vmbundle.Stream
// for exactly what's in the bundle (docs/plans/vm-snapshot-download.md).
//
// Unlike the old export-based Download (removed once this landed -- see
// boxctl-vms's handleBackupVM doc comment), this also leaves a durable,
// catalogued backup behind in boxctl-web's Backups tab, aging out after
// the normal retention period rather than vanishing the moment the
// download finishes.
func (c *Client) Download(ctx context.Context, name string, w io.Writer) error {
	var kickoff struct {
		BackupJobID string `json:"backup_job_id"`
	}
	if err := c.do(ctx, http.MethodPost, "/api/vms/"+url.PathEscape(name)+"/backup", nil, &kickoff); err != nil {
		return err
	}

	status, err := c.pollTransfer(ctx, "/api/vms/"+url.PathEscape(name)+"/backup/"+url.PathEscape(kickoff.BackupJobID), "waiting for the host to build and upload the bundle")
	if err != nil {
		return err
	}

	var link struct {
		URL string `json:"url"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/backups/"+url.PathEscape(status.BackupID)+"/download", nil, &link); err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link.URL, nil)
	if err != nil {
		return err
	}
	res, err := streamClient.Do(req)
	if err != nil {
		return fmt.Errorf("downloading bundle from object storage: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode >= 300 {
		data, _ := io.ReadAll(res.Body)
		return fmt.Errorf("downloading bundle from object storage: http %d: %s", res.StatusCode, string(data))
	}

	// total is 0 (unknown) unless R2 reported a real Content-Length --
	// only true for a "diff" backup (see boxctl-vms's
	// vmbundle.SizedBundle); a "full" backup is unsized upfront, so
	// progress there is just a running byte count instead of a
	// percentage.
	pw := &progressWriter{out: c.Progress, w: w}
	if res.ContentLength > 0 {
		pw.total = res.ContentLength
	}
	_, err = io.Copy(pw, res.Body)
	finishProgress(c.Progress, pw.written, pw.total)
	return err
}

// Import uploads r (size bytes, a bundle previously produced by
// Download) as a new box named name. As of boxctl-vms's
// docs/plans/s3-transfer.md this is a four-step dance hidden entirely
// behind this one call: kick off an import (POST /api/vms/import,
// returning a presigned R2 upload URL), PUT r straight to R2 (boxctl-vms
// is never in the byte path itself), tell boxctl-vms the upload finished
// (POST .../complete), then poll until the agent's fetched the bundle
// back from R2 and reconstructed it (GET /api/imports/{import_id}).
// size doubles as both the upload's Content-Length and the progress
// display's total.
func (c *Client) Import(ctx context.Context, name string, r io.Reader, size int64) (*VM, TransferNotice, error) {
	var kickoff struct {
		ImportID  string `json:"import_id"`
		UploadURL string `json:"upload_url"`
		Name      string `json:"name"`
	}
	if err := c.do(ctx, http.MethodPost, "/api/vms/import", map[string]string{"name": name}, &kickoff); err != nil {
		return nil, TransferNotice{}, err
	}

	pr := &progressReader{out: c.Progress, r: r, total: size}
	putReq, err := http.NewRequestWithContext(ctx, http.MethodPut, kickoff.UploadURL, pr)
	if err != nil {
		return nil, TransferNotice{}, err
	}
	if size > 0 {
		putReq.ContentLength = size
	}
	putRes, err := streamClient.Do(putReq)
	finishProgress(c.Progress, pr.read, pr.total)
	if err != nil {
		return nil, TransferNotice{}, fmt.Errorf("uploading bundle to object storage: %w", err)
	}
	defer func() { _ = putRes.Body.Close() }()
	if putRes.StatusCode >= 300 {
		data, _ := io.ReadAll(putRes.Body)
		return nil, TransferNotice{}, fmt.Errorf("uploading bundle to object storage: http %d: %s", putRes.StatusCode, string(data))
	}

	completePath := "/api/imports/" + url.PathEscape(kickoff.ImportID) + "/complete?name=" + url.QueryEscape(kickoff.Name)
	if err := c.do(ctx, http.MethodPost, completePath, nil, nil); err != nil {
		return nil, TransferNotice{}, err
	}

	status, err := c.pollTransfer(ctx, "/api/imports/"+url.PathEscape(kickoff.ImportID), "waiting for the host to reconstruct the box")
	if err != nil {
		return nil, TransferNotice{}, err
	}
	return status.VM, status.notice(), nil
}

// Backup is one entry of GET /api/backups: a saved copy of a paused box
// (what `download` and the dashboard's Backup button create).
type Backup struct {
	ID        string    `json:"id"`
	VMName    string    `json:"vm_name"`
	SizeBytes int64     `json:"size_bytes"`
	CreatedAt time.Time `json:"created_at"`
	// UploadStatus is "uploaded", "uploading" or "failed" -- how far the
	// host's copy to object storage has got. A backup can be restored in
	// any of them.
	UploadStatus string `json:"upload_status"`
	UploadError  string `json:"upload_error,omitempty"`
}

func (c *Client) ListBackups(ctx context.Context) ([]Backup, error) {
	var backups []Backup
	if err := c.do(ctx, http.MethodGet, "/api/backups", nil, &backups); err != nil {
		return nil, err
	}
	return backups, nil
}

// DeleteBackup deletes the backup backupID for good.
func (c *Client) DeleteBackup(ctx context.Context, backupID string) error {
	return c.do(ctx, http.MethodDelete, "/api/backups/"+url.PathEscape(backupID), nil, nil)
}

// Restore rebuilds backupID as a new box named name and waits for it. An
// empty size keeps the one the box was backed up at, and it comes back
// paused; with another size the server boots it fresh from the backup's
// disk at that size, so it comes back running.
func (c *Client) Restore(ctx context.Context, backupID, name, size string) (*VM, TransferNotice, error) {
	body := map[string]string{"name": name}
	if size != "" {
		body["size"] = size
	}
	var kickoff struct {
		ImportID string `json:"import_id"`
	}
	if err := c.do(ctx, http.MethodPost, "/api/backups/"+url.PathEscape(backupID)+"/restore", body, &kickoff); err != nil {
		return nil, TransferNotice{}, err
	}
	status, err := c.pollTransfer(ctx, "/api/imports/"+url.PathEscape(kickoff.ImportID), "waiting for the host to rebuild the box")
	if err != nil {
		return nil, TransferNotice{}, err
	}
	return status.VM, status.notice(), nil
}

// pollTransfer polls path (a backup or import status endpoint) at
// transferPollInterval until it reports "done" or "failed", or ctx ends.
// label names what it's waiting on (e.g. "waiting for aimax to build and
// upload the bundle") for printWaiting's spinner -- there's nothing else
// to show while this runs (no byte count, no percentage: the backend
// doesn't report incremental progress for either its build+upload or
// fetch+reconstruct step), so without this a caller sees total silence
// for anywhere from seconds to a couple of minutes and no way to tell
// "still working" from "stuck".
func (c *Client) pollTransfer(ctx context.Context, path, label string) (*transferStatus, error) {
	start := time.Now()
	for tick := 0; ; tick++ {
		var status transferStatus
		if err := c.do(ctx, http.MethodGet, path, nil, &status); err != nil {
			finishWaiting(c.Progress)
			return nil, err
		}
		switch status.Status {
		case "done":
			finishWaiting(c.Progress)
			return &status, nil
		case "failed":
			finishWaiting(c.Progress)
			return nil, errors.New(status.Error)
		}
		printWaiting(c.Progress, label, tick, time.Since(start))
		select {
		case <-ctx.Done():
			finishWaiting(c.Progress)
			return nil, ctx.Err()
		case <-time.After(transferPollInterval):
		}
	}
}

// sshFailed is ssh's exit code for a failure of its own -- it couldn't
// connect -- as opposed to the remote command's.
const sshFailed = 255

// ExecWhenUp is Exec on a box that may have only just become ready,
// tried again while it fails with ssh's own exit code, for up to wait.
// The server calls a box ready once it's running (onctl's fc SSHReady),
// a moment before its sshd answers, and it runs exec over ssh: until
// then exec exits 255 with nothing on stderr.
func (c *Client) ExecWhenUp(ctx context.Context, name, command string, timeout, wait time.Duration) (*ExecResult, error) {
	deadline := time.Now().Add(wait)
	for {
		res, err := c.Exec(ctx, name, command, timeout)
		if err != nil || res.ExitCode != sshFailed || !time.Now().Before(deadline) {
			return res, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(execRetryDelay):
		}
	}
}

// execRetryDelay paces ExecWhenUp. A var for tests.
var execRetryDelay = time.Second

// SSHWait is how long a caller authorizing its key on a box just made
// waits for the box's sshd (ExecWhenUp).
const SSHWait = time.Minute
