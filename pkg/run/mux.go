package run

import (
	"encoding/json"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"
)

// A multiplexer keeps Claude's session running on the box between
// attaches -- across a detach, a dropped connection, a --detach start.
// tmux is the default. herdr (herdr.dev) is the alternative, --mux herdr:
// a terminal workspace manager made for coding agents, which tells a
// working one from a blocked one from an idle one, and shows every run
// on the box in one window. Which one a box uses is recorded on it
// (muxMarker) when a session starts, so later runs -- attaching again,
// claude ls -- look for the session where it is without being told.
// Ported from boxctl.
type Multiplexer interface {
	Name() string
	// DetachKeys is what detaches from an attached session.
	DetachKeys() string
	// Setup is shell that installs the multiplexer on the box if it's
	// missing.
	Setup() string
	// Start is shell that starts s's Claude with line as its command, or
	// attaches to it if it's running already; detached starts it without
	// attaching (--detach).
	Start(s Workspace, line string, detached bool) string
	// Running is shell that exits 0 if s's Claude is running.
	Running(s Workspace) string
	// List is shell printing the sessions, for parseList.
	List() string
	// ParseList maps each running session's name to what claude ls shows
	// for it: when it last showed activity, or what its Claude is doing.
	ParseList(out string) map[string]string
}

var (
	// MuxMarker on the box records which multiplexer its sessions run in.
	// Variables, these two, so a test can point them at a temporary
	// directory.
	MuxMarker = "/root/.boxctl/mux"
	// RunDir on the box, a tmpfs, holds a session's secrets and its
	// command while it starts.
	RunDir = "/run/boxctl"
)

// MuxNamed is the multiplexer called name.
func MuxNamed(name string) (Multiplexer, error) {
	switch name {
	case "tmux":
		return Tmux{}, nil
	case "herdr":
		return Herdr{}, nil
	}
	return nil, fmt.Errorf("the multiplexer is tmux or herdr, not %q", name)
}

// MuxMarkScript is shell that records name as the box's multiplexer.
func MuxMarkScript(name string) string {
	return "mkdir -p " + ShellQuote(path.Dir(MuxMarker)) + " && printf '%s' " + name + " >" + ShellQuote(MuxMarker)
}

// --- tmux -----------------------------------------------------------------

// DetachHint is the line the multiplexer shows while you're attached
// (herdr: the tab bar's right; tmux: the status line's right), for someone
// who doesn't know DetachKeys: that it leaves, and what stays.
func DetachHint(m Multiplexer) string { return m.DetachKeys() + " leaves; the agent keeps running" }

type Tmux struct{}

func (Tmux) Name() string { return "tmux" }

// DetachKeys is one key, the same as herdr's, not tmux's own prefix+d
// (Ctrl-b, then d): someone who has never used tmux can't guess a
// prefix, and the hints say this. Setup binds it; prefix+d still works.
func (Tmux) DetachKeys() string { return "Ctrl-q" }

// Setup: the claude-agent image has tmux; other images get it from apt
// (Agent.SetupScript installs it with git and curl, in one apt run).
// It also binds detach to DetachKeys, a line at the end of ~/.tmux.conf,
// unless the file binds C-q already (to anything: someone's own binding
// stays), and puts DetachHint on the status line's right, where the clock
// was, unless the file sets status-right itself. A server already running
// read the file when it started, so it's given both itself; with no
// server, that fails quietly.
func (m Tmux) Setup() string {
	hint := DetachHint(m)
	return `command -v tmux >/dev/null || { echo "Installing tmux..." >&2; apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq tmux >/dev/null; }
tc="$HOME/.tmux.conf"
if ! grep -qsE '^[[:space:]]*bind(-key)?[[:space:]](.*[[:space:]])?C-q([[:space:]]|$)' "$tc"; then
  printf '%s\n' '# leave the box with one key, no prefix' 'bind-key -n C-q detach-client' >>"$tc"
  tmux bind-key -n C-q detach-client >/dev/null 2>&1 || true
fi
if ! grep -qsE '^[[:space:]]*set(-option)?[[:space:]](.*[[:space:]])?status-right([[:space:]]|$)' "$tc"; then
  printf '%s\n' '# and say so on the screen' ` + ShellQuote(`set -g status-right "`+hint+`"`) + ` >>"$tc"
  tmux set -g status-right ` + ShellQuote(hint) + ` >/dev/null 2>&1 || true
fi`
}

// Start: one tmux session per Claude session. -A attaches to it if it's
// running already, -d starts it without attaching. -u: the box has no
// locale set, and Claude's interface is Unicode.
func (Tmux) Start(s Workspace, line string, detached bool) string {
	mode := "-A"
	if detached {
		mode = "-d"
	}
	return MuxMarkScript("tmux") + fmt.Sprintf("; tmux -u new-session %s -s %s -c %s %s",
		mode, s.Session, ShellQuote(s.Dir), ShellQuote(line))
}

// Running: =name is exact. A bare -t name falls back to a prefix match,
// so "claude" would find "claude-auth" and take the main session for
// running.
func (Tmux) Running(s Workspace) string {
	return "tmux has-session -t =" + s.Session + " 2>/dev/null"
}

func (Tmux) List() string {
	return "tmux ls -F '#{session_name} #{session_activity}' 2>/dev/null || true"
}

// ParseList: each session's last activity, as "5m ago".
func (Tmux) ParseList(out string) map[string]string {
	active := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		name, at, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			continue
		}
		if n, err := strconv.ParseInt(at, 10, 64); err == nil {
			active[name] = Ago(time.Unix(n, 0))
		}
	}
	return active
}

// --- herdr ----------------------------------------------------------------

// herdr runs one server per box (its default session), and each Claude
// session is a workspace of it labeled with the session's name (claude,
// claude-auth): an attached herdr shows every run on the box, with what
// its Claude is doing, and claude ls reads them all from one `herdr
// workspace list`. Verified against herdr 0.9.5.
type Herdr struct{}

func (Herdr) Name() string { return "herdr" }

// DetachKeys is one key, not herdr's own prefix+q (Ctrl-b, then q):
// someone who has never used herdr or tmux can't guess a prefix, and
// the hints say this; tmux gets the same key. Setup binds it. herdr takes one binding per
// action and no key sequences (so no double-Esc, which Claude Code uses
// anyway), so prefix+q no longer detaches; the rest of prefix mode
// (Ctrl-b ? for help) stays.
func (Herdr) DetachKeys() string { return "Ctrl-q" }

// Setup installs herdr with its own installer, into /usr/local/bin: the
// installer's default, ~/.local/bin, isn't on a non-login shell's PATH.
// It also sets up config.toml, leaving alone what the file already says:
// herdr's first-run screen (a welcome and an integrations picker over
// every attach until someone dismisses it -- Start installs the agent's
// integration itself) is turned off, `onboarding = false` at the top,
// unless the file says either way; detach is bound to DetachKeys, a
// [keys] table at the end, unless the file has a keys table of its own
// (a second would be a parse error, and herdr would drop the whole file
// for its defaults); and DetachHint goes at the right of the tab bar, a
// [ui] table, unless the file has one of those. A server already running
// is told to reload it.
func (m Herdr) Setup() string {
	hint := DetachHint(m)
	return `command -v herdr >/dev/null || { echo "Installing herdr..." >&2; curl -fsSL https://herdr.dev/install.sh | HERDR_INSTALL_DIR=/usr/local/bin sh >&2; }
hc="$HOME/.config/herdr/config.toml"
changed=
if ! grep -qsE '^[[:space:]]*onboarding[[:space:]]*=' "$hc"; then
  mkdir -p "$(dirname "$hc")"
  { printf '%s\n' '# no first-run screen on a box' 'onboarding = false'; cat "$hc" 2>/dev/null || true; } >"$hc.tmp" && mv "$hc.tmp" "$hc"
  changed=1
fi
if ! grep -qsE '^[[:space:]]*\[\[?keys[].]' "$hc"; then
  mkdir -p "$(dirname "$hc")"
  printf '%s\n' '' '# leave the box with one key, no prefix' '[keys]' 'detach = "ctrl+q"' >>"$hc"
  changed=1
fi
if ! grep -qsE '^[[:space:]]*\[\[?ui[].]' "$hc"; then
  mkdir -p "$(dirname "$hc")"
  printf '%s\n' '' '# and say so on the screen' '[ui]' ` + ShellQuote(`tab_bar_right = [{ type = "text", text = "`+hint+`" }]`) + ` >>"$hc"
  changed=1
fi
[ -z "$changed" ] || herdr server reload-config >/dev/null 2>&1 || true`
}

// Start starts the server headless if it isn't running (`herdr
// workspace list` fails without one; `herdr status` exits 0 either way),
// with the whole subshell's output redirected, not only the server's: a
// subshell left holding the ssh session's output would keep the start --
// a detached one, a goal's launch -- from ever returning.
// A server started afresh restores its last layout -- shells in the old
// sessions' directories, not the sessions, which died with it -- so
// those workspaces are closed first, or an old session's label would
// pass for a running one. Then it makes the session's workspace unless
// it exists: its root pane's shell starts in the session's directory,
// and line is typed into that shell by way of a file -- a typed line is
// capped by the tty (4 KB on Linux), and a --prompt isn't. Attaching is
// focusing the workspace and running the client. The integration (a
// Claude Code hook that reports the session to herdr, for restoring it)
// is installed with the workspace, by which time the Claude
// configuration is on the box.
//
// All of that, from the server check to the pane, runs under a lock on
// the box (flock, where there is one): two runs at once would otherwise
// both find no workspace and make one each -- two Claudes in one
// directory, under one label, which focus can't take -- or one's server
// restart would close the workspace the other just made. The lock is let
// go before attaching, and the server doesn't inherit it. A label already
// on two workspaces attaches to the first.
//
// A pane whose process ends is closed; an attached client then shows a
// plain shell workspace (detach with Ctrl-q), and the server stays for
// the box's other sessions -- a box outlives its runs here.
func (Herdr) Start(s Workspace, line string, detached bool) string {
	cmdFile := RunDir + "/" + s.Session + ".cmd"
	pane := "exec sh " + ShellQuote(cmdFile)
	stop := ""
	if !detached && s.Ephemeral {
		// The run deletes the box once Claude exits, so the attached
		// client (exec herdr, below) has to return then: stopping the
		// server does that. A kept box's server outlives the session --
		// a run that detaches keeps its box, and removes the stop file.
		stop = HerdrStopFile(s)
		pane = "sh " + ShellQuote(cmdFile) + "; [ ! -e " + ShellQuote(stop) + " ] || herdr server stop"
	}
	script := MuxMarkScript("herdr") + `
(umask 077 && mkdir -p ` + ShellQuote(RunDir) + `) && exec 9>` + ShellQuote(RunDir+"/herdr.lock") + ` || exit 1
if command -v flock >/dev/null; then flock 9; fi
if ! herdr workspace list >/dev/null 2>&1; then
  (cd / && exec setsid herdr server) >/dev/null 2>&1 </dev/null 9>&- &
  n=0; until herdr workspace list >/dev/null 2>&1; do n=$((n+1)); [ "$n" -lt 100 ] || { echo "herdr's server didn't start" >&2; exit 1; }; sleep 0.1; done
  for w in $(herdr workspace list 2>/dev/null | grep -o '"workspace_id":"[^"]*"' | sed 's/.*:"//; s/"$//'); do herdr workspace close "$w" >/dev/null 2>&1; done
fi
ws=$(herdr workspace list 2>/dev/null | grep -o ` + ShellQuote(`"label":"`+s.Session+`"[^}]*"workspace_id":"[^"]*"`) + ` | sed 's/.*"workspace_id":"//; s/"$//' | head -n 1)
if [ -n "$ws" ]; then herdr workspace focus "$ws" >/dev/null || exit 1
else
  herdr integration install claude >/dev/null 2>&1 || true
  (umask 077 && mkdir -p ` + ShellQuote(RunDir) + ` && printf '%s\n' ` + ShellQuote(line) + ` >` + ShellQuote(cmdFile) + stopTouch(stop) + `) || exit 1
  p=$(herdr workspace create --cwd ` + ShellQuote(s.Dir) + ` --label ` + ShellQuote(s.Session) + ` --focus | sed -n 's/.*"root_pane":{[^}]*"pane_id":"\([^"]*\)".*/\1/p')
  [ -n "$p" ] || { echo "couldn't make a herdr workspace for ` + s.Session + `" >&2; exit 1; }
  herdr pane run "$p" ` + ShellQuote(pane) + ` >/dev/null || exit 1
fi
exec 9>&-`
	if !detached {
		script += "\nexec herdr"
	}
	return script
}

// HerdrStopFile, while it exists, has an ephemeral session's pane stop
// herdr's server when Claude exits.
func HerdrStopFile(s Workspace) string { return RunDir + "/" + s.Session + ".stop" }

// stopTouch is shell, after the command file is written, that makes the
// stop file -- none when there's no stop.
func stopTouch(stop string) string {
	if stop == "" {
		return ""
	}
	return " && : >" + ShellQuote(stop)
}

// Running: the session's workspace exists. A workspace goes when its
// pane's process ends, so one still listed is one still running.
func (Herdr) Running(s Workspace) string {
	return "herdr workspace list 2>/dev/null | grep -q " + ShellQuote(`"label":"`+s.Session+`"`)
}

func (Herdr) List() string {
	return "herdr workspace list 2>/dev/null || true"
}

// ParseList: each workspace's agent status -- working, blocked, idle,
// done, or unknown for one herdr can't classify.
func (Herdr) ParseList(out string) map[string]string {
	var v struct {
		Result struct {
			Workspaces []struct {
				Label       string `json:"label"`
				AgentStatus string `json:"agent_status"`
			} `json:"workspaces"`
		} `json:"result"`
	}
	active := map[string]string{}
	if json.Unmarshal([]byte(strings.TrimSpace(out)), &v) != nil {
		return active
	}
	for _, w := range v.Result.Workspaces {
		status := w.AgentStatus
		if status == "" {
			status = "-"
		}
		active[w.Label] = status
	}
	return active
}

// Ago is how long ago t was, as a list shows it: "just now", "5m ago".
func Ago(t time.Time) string {
	d := time.Since(t).Round(time.Second)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}
