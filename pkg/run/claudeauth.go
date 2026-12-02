package run

import (
	"errors"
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
// `onctl claude login` (SaveClaudeToken) in a 0600 file, on macOS and
// Linux alike. Not your normal Claude login copied around: that one's
// refresh token rotates, so several machines sharing it would log each
// other (and this one) out.

// ClaudeTokenFile is the token's file, in ~/<CLI.Dir>/claude.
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
	return SaveSecret(p, token)
}

// LoadSecret is the token SaveSecret saved at path, "" when there's none.
// One an older version kept in the macOS Keychain under legacyService --
// which it read before the file, so it's the one in use -- is moved to
// path first, so nobody logs in again; after that (path.moved says so)
// the Keychain is never read again, even if deleting it there failed.
func LoadSecret(legacyService, path string) (string, error) {
	if legacyService != "" {
		if _, err := os.Stat(path + ".moved"); errors.Is(err, os.ErrNotExist) {
			if token := keychainFind(legacyService); token != "" {
				if _, err := SaveSecret(path, token); err != nil {
					return token, nil // still in the Keychain: moved next time
				}
				_ = os.WriteFile(path+".moved", nil, 0o600)
				keychainDelete(legacyService)
				return token, nil
			}
		}
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(data)), err
}

// keychainFind is the token an older version kept in the macOS Keychain
// under service, "" for none (or off macOS); keychainDelete removes it.
// Variables, so tests never touch the developer's Keychain.
var keychainFind = func(service string) string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	out, err := exec.Command("security", "find-generic-password", "-s", service, "-a", tokenAccount(), "-w").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

var keychainDelete = func(service string) {
	if runtime.GOOS == "darwin" {
		_ = exec.Command("security", "delete-generic-password", "-s", service, "-a", tokenAccount()).Run()
	}
}

// SaveSecret stores token in a 0600 file at path, on macOS and Linux
// alike, and says where.
func SaveSecret(path, token string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
		return "", err
	}
	// WriteFile keeps an existing file's mode.
	if err := os.Chmod(path, 0o600); err != nil {
		return "", err
	}
	return "in " + path, nil
}

// RemoveClaudeToken forgets the token: its file, and an older version's
// Keychain entry.
func RemoveClaudeToken() {
	keychainDelete(CLI.Keychain)
	if p, err := ClaudeTokenPath(); err == nil {
		_ = os.Remove(p)
		_ = os.Remove(p + ".moved")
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

// tokenAccount is the Keychain account an older version filed the token
// under: this user.
func tokenAccount() string {
	if u, err := user.Current(); err == nil && regexp.MustCompile(`^[A-Za-z0-9._-]+$`).MatchString(u.Username) {
		return u.Username
	}
	return CLI.Branch
}
