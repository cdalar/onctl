package run

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// The Claude token every box's Claude is started with, so nobody logs in
// on a box: a one-year subscription token from `claude setup-token`
// (Claude Code reads it as CLAUDE_CODE_OAUTH_TOKEN), saved here once by
// `onctl claude login` (SaveClaudeToken) -- in the macOS Keychain, or a 0600 file
// elsewhere. Not your normal Claude login copied around: that one's
// refresh token rotates, so several machines sharing it would log each
// other (and this one) out.

// ClaudeTokenFile is the token's file, in ~/<CLI.Dir>/claude, off macOS.
const ClaudeTokenFile = "oauth-token"

var ClaudeTokenPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{20,512}$`)

// LoadClaudeToken is the token Claude on a box is started with:
// CLAUDE_CODE_OAUTH_TOKEN if it's set here, else the saved one, else "".
func LoadClaudeToken() (string, error) {
	if t := strings.TrimSpace(os.Getenv("CLAUDE_CODE_OAUTH_TOKEN")); t != "" {
		return t, nil
	}
	p, err := ClaudeTokenPath()
	if err != nil {
		return "", err
	}
	return LoadSecret(CLI.Keychain, p)
}

// SaveClaudeToken stores token and says where.
func SaveClaudeToken(token string) (string, error) {
	if !ClaudeTokenPattern.MatchString(token) {
		return "", errors.New("invalid token")
	}
	p, err := ClaudeTokenPath()
	if err != nil {
		return "", err
	}
	return SaveSecret(CLI.Keychain, p, token)
}

// LoadSecret is a token SaveSecret saved: from the macOS Keychain's
// service, else the file at path; "" when there's none.
func LoadSecret(service, path string) (string, error) {
	if runtime.GOOS == "darwin" {
		out, err := exec.Command("security", "find-generic-password", "-s", service, "-a", tokenAccount(), "-w").Output()
		if err == nil {
			return strings.TrimSpace(string(out)), nil
		}
		// Not in the Keychain: fall through to the file, which is where a
		// Keychain that refused the write sent it.
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(data)), err
}

// SaveSecret stores token -- plain characters only, it's part of a
// security -i command line -- in the macOS Keychain under service, or
// elsewhere in a 0600 file at path, and says where.
func SaveSecret(service, path, token string) (string, error) {
	if runtime.GOOS == "darwin" {
		// security -i reads the command from stdin, so the token never
		// appears on a command line.
		c := exec.Command("security", "-i")
		c.Stdin = strings.NewReader(fmt.Sprintf("add-generic-password -U -a %s -s %s -w %s\n", tokenAccount(), service, token))
		if out, err := c.CombinedOutput(); err == nil && !strings.Contains(string(out), "error") {
			return "in the macOS Keychain", nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
		return "", err
	}
	return "in " + path, nil
}

// RemoveClaudeToken forgets the token where it's read from: the Keychain
// and the file.
func RemoveClaudeToken() {
	if runtime.GOOS == "darwin" {
		_ = exec.Command("security", "delete-generic-password", "-s", CLI.Keychain, "-a", tokenAccount()).Run()
	}
	if p, err := ClaudeTokenPath(); err == nil {
		_ = os.Remove(p)
	}
}

// ClaudeTokenPath is the token file, ~/<CLI.Dir>/claude/oauth-token.
func ClaudeTokenPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, CLI.Dir, "claude", ClaudeTokenFile), nil
}

// tokenAccount is the Keychain account the token is filed under: this
// user, so the entry reads as theirs in Keychain Access. Plain
// characters only -- it's part of a security -i command line.
func tokenAccount() string {
	if u, err := user.Current(); err == nil && regexp.MustCompile(`^[A-Za-z0-9._-]+$`).MatchString(u.Username) {
		return u.Username
	}
	return CLI.Branch
}
