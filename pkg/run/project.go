package run

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/cdalar/onctl/pkg/boxesapi"
)

// CheckProject reports whether dir still has to be copied to the box,
// refusing a box that holds a different project, and the multiplexer
// the box's sessions run in ("" if none has started). A box from before
// the marker existed is taken to hold whichever project it has at dir.
// OtherProjectError: the box holds Project, not Dir.
type OtherProjectError struct{ Box, Project, Dir string }

func (e *OtherProjectError) Error() string {
	return fmt.Sprintf("%s holds %s, not %s -- run %s from there, or pick another box with --box", e.Box, e.Project, e.Dir, CLI.Command)
}

// BoxOnlyProject reports whether dir is where a --repo run clones on a
// box (/root/<name>, /root/workspace): a path no project here has.
func BoxOnlyProject(dir string) bool {
	return path.Dir(dir) == repoCloneRoot || dir == RepoWorkspace
}

func CheckProject(ctx context.Context, box *SSH, dir string) (needsCopy bool, boxMux string, err error) {
	out, err := box.Output(ctx, projectCheckScript(dir))
	status, boxMux := parseProjectCheck(string(out))
	switch {
	case err != nil:
		return false, "", fmt.Errorf("checking %s's project: %w", box.Name, err)
	case status == "copy":
		return true, boxMux, nil
	case status == "ok":
		return false, boxMux, nil
	case strings.HasPrefix(status, "other "):
		return false, boxMux, &OtherProjectError{Box: box.Name, Project: strings.TrimPrefix(status, "other "), Dir: dir}
	default:
		return false, "", fmt.Errorf("checking %s's project: unexpected %q", box.Name, status)
	}
}

// parseProjectCheck splits projectCheckScript's output: the project's
// status on the first line, the box's multiplexer on the second.
func parseProjectCheck(out string) (status, boxMux string) {
	status, boxMux, _ = strings.Cut(strings.TrimSpace(out), "\n")
	return strings.TrimSpace(status), strings.TrimSpace(boxMux)
}

func projectCheckScript(dir string) string { return projectCheckScriptAt(ProjectMarker, dir) }

func projectCheckScriptAt(marker, dir string) string {
	d := ShellQuote(dir)
	return `m=` + ShellQuote(marker) + `; s=copy
if [ -s "$m" ] && [ "$(cat "$m")" != ` + d + ` ]; then s="other $(cat "$m")"
elif [ -e ` + d + ` ]; then mkdir -p "$(dirname "$m")" && printf '%s' ` + d + ` >"$m"; s=ok; fi
printf '%s\n' "$s"; cat ` + ShellQuote(MuxMarker) + ` 2>/dev/null || true`
}

// MarkProject records dir as the box's project, and lets onctl claude
// push update the branch checked out there (receive.denyCurrentBranch
// updateInstead: the working tree follows the push, and git refuses it if
// Claude has uncommitted changes, rather than overwriting them).
func MarkProject(ctx context.Context, box *SSH, dir string) error {
	d := ShellQuote(dir)
	return box.Run(ctx, `mkdir -p "$(dirname `+ProjectMarker+`)" && printf '%s' `+d+` >`+ProjectMarker+`
[ ! -d `+d+`/.git ] || git -C `+d+` config receive.denyCurrentBranch updateInstead`, nil)
}

// Sessions is the Claude sessions in m's list output, sorted --
// claude and claude-<workspace>, not whatever else runs in the multiplexer.
func Sessions(m Multiplexer, out string) []string {
	var names []string
	for name := range m.ParseList(out) {
		if name == MainSession || strings.HasPrefix(name, MainSession+"-") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// BoxName is the project's box, named like the Claude Code plugin's
// project-mode box: claude-<directory name, slugged, at most 20 chars>.
func BoxName(dir string) string {
	slug := slugUnsafe.ReplaceAllString(strings.ToLower(filepath.Base(dir)), "-")
	if len(slug) > 20 {
		slug = slug[:20]
	}
	slug = strings.Trim(slug, "-")
	if slug == "" {
		slug = "project"
	}
	return "claude-" + slug
}

// EnsureKey returns the private key onctl uses for boxes it runs
// Claude on, ~/.onctl/claude/id_ed25519, generating it the first time.
func EnsureKey() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	key := filepath.Join(home, CLI.Dir, "claude", "id_ed25519")
	if _, err := os.Stat(key); err == nil {
		return key, nil
	}
	if err := os.MkdirAll(filepath.Dir(key), 0o700); err != nil {
		return "", err
	}
	out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", strings.TrimPrefix(CLI.Dir, ".")+"-claude", "-f", key).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("ssh-keygen: %w: %s", err, out)
	}
	return key, nil
}

// AuthorizeKey adds key's public half to the box's root authorized_keys
// over the boxes exec endpoint -- the one way in that needs no key.
func AuthorizeKey(ctx context.Context, c *boxesapi.Client, name, key string) error {
	pub, err := os.ReadFile(key + ".pub")
	if err != nil {
		return err
	}
	line := ShellQuote(strings.TrimSpace(string(pub)))
	script := "mkdir -p ~/.ssh && chmod 700 ~/.ssh && { grep -qxF " + line + " ~/.ssh/authorized_keys 2>/dev/null || echo " + line + " >>~/.ssh/authorized_keys; }"
	res, err := c.ExecWhenUp(ctx, name, script, 30*time.Second, boxesapi.SSHWait)
	if err != nil {
		return fmt.Errorf("authorizing %s's key on %s: %w", strings.Fields(CLI.Command)[0], name, err)
	}
	if res.Error != "" || res.ExitCode != 0 {
		return fmt.Errorf("authorizing %s's key on %s: exit %d: %s%s", strings.Fields(CLI.Command)[0], name, res.ExitCode, res.Error, res.Stderr)
	}
	return nil
}

var slugUnsafe = regexp.MustCompile(`[^a-z0-9-]+`)

// RootLoginScript lets root in with pubkey, run with sudo as the
// provider's user. Cloud images that make a user put the launch key in
// root's authorized_keys too, prefixed with command="echo Please login as
// ..." -- and sshd takes the first line that matches a key, so a line of
// ours after it would never be reached: lines for this key are replaced,
// not added to. PermitRootLogin is set to prohibit-password (keys only)
// in a drop-in that sorts first, and in sshd_config itself where there is
// no drop-in directory.
func RootLoginScript(pubkey string) string {
	return rootLoginScriptAt("/root", "/etc/ssh", pubkey)
}

func rootLoginScriptAt(home, sshd, pubkey string) string {
	body := pubkey
	if fields := strings.Fields(pubkey); len(fields) >= 2 {
		body = fields[1]
	}
	ak := ShellQuote(home + "/.ssh/authorized_keys")
	return `set -e
sudo -n mkdir -p ` + ShellQuote(home+"/.ssh") + ` && sudo -n chmod 700 ` + ShellQuote(home+"/.ssh") + `
{ sudo -n cat ` + ak + ` 2>/dev/null | grep -vF ` + ShellQuote(body) + ` || true; echo ` + ShellQuote(pubkey) + `; } | sudo -n tee ` + ak + `.onctl >/dev/null
sudo -n mv ` + ak + `.onctl ` + ak + ` && sudo -n chmod 600 ` + ak + `
if [ -d ` + ShellQuote(sshd+"/sshd_config.d") + ` ]; then echo 'PermitRootLogin prohibit-password' | sudo -n tee ` + ShellQuote(sshd+"/sshd_config.d/00-onctl-claude.conf") + ` >/dev/null; fi
sudo -n sh -c 'sed "s/^#*[[:space:]]*PermitRootLogin.*/PermitRootLogin prohibit-password/" "$1" >"$1.onctl" && mv "$1.onctl" "$1"' sh ` + ShellQuote(sshd+"/sshd_config") + `
sudo -n systemctl reload ssh 2>/dev/null || sudo -n systemctl reload sshd 2>/dev/null || sudo -n service ssh reload 2>/dev/null || true`
}
