package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testClaudeToken = "sk-ant-oat01-abcdefghijklmnopqrstuvwxyz"

// useTempHome points the token file at a throwaway home and clears the
// env override, so a test never reads or writes the developer's real token.
func useTempHome(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	// Never the developer's Keychain: a token there would be moved.
	fakeKeychain(t, map[string]string{})
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
}

// TestClaudeTokenRoundTrip: a token saved by login is the one a box is
// started with, and logout makes the next run fall back to no token.
func TestClaudeTokenRoundTrip(t *testing.T) {
	useTempHome(t)

	if got, err := LoadClaudeToken(); err != nil || got != "" {
		t.Fatalf("no saved token: got %q, %v; want \"\", nil", got, err)
	}
	where, err := SaveClaudeToken(testClaudeToken)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := ClaudeTokenPath()
	if where != "in "+p {
		t.Errorf("saved %q, want %q", where, "in "+p)
	}
	// The token is a credential: only its owner may read it.
	if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("token file mode = %v, %v; want 0600", fi.Mode().Perm(), err)
	}
	if got, err := LoadClaudeToken(); err != nil || got != testClaudeToken {
		t.Errorf("load = %q, %v; want the saved token", got, err)
	}

	RemoveClaudeToken()
	if got, _ := LoadClaudeToken(); got != "" {
		t.Errorf("after logout load = %q, want \"\"", got)
	}
}

// A token is a file in ~/.onctl on macOS as on Linux -- one place to
// look, back up or delete -- and a file that was readable is made the
// owner's alone when a token goes in it.
func TestSaveSecretIsAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d", "token")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	where, err := SaveSecret(path, "tok_0123456789abcdefghij")
	if err != nil || where != "in "+path {
		t.Fatalf("SaveSecret = %q, %v; want %q", where, err, "in "+path)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", fi.Mode().Perm())
	}
	if got, err := LoadSecret("", path); err != nil || got != "tok_0123456789abcdefghij" {
		t.Errorf("LoadSecret = %q, %v", got, err)
	}
}

// TestSaveClaudeTokenRejectsJunk: whitespace or shell metacharacters must
// never reach the token file.
func TestSaveClaudeTokenRejectsJunk(t *testing.T) {
	useTempHome(t)
	for _, tok := range []string{"", "short", "has space in it 0123456789", "semi;colon-0123456789abcdef"} {
		if _, err := SaveClaudeToken(tok); err == nil {
			t.Errorf("saveClaudeToken(%q) succeeded, want error", tok)
		}
	}
}

// TestLoadClaudeTokenEnvWins: a token in the environment is used over a
// saved one, so CI can supply its own without touching ~/.onctl.
func TestLoadClaudeTokenEnvWins(t *testing.T) {
	useTempHome(t)
	if _, err := SaveClaudeToken(testClaudeToken); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "  from-env-token  ")
	if got, _ := LoadClaudeToken(); got != "from-env-token" {
		t.Errorf("load = %q, want the trimmed env token", got)
	}
}

// TestTokenAccount: the account name goes into a security -i command
// line, so it has to be plain characters.
func TestTokenAccount(t *testing.T) {
	if got := tokenAccount(); got == "" || !claudeTokenAccountOK(got) {
		t.Errorf("tokenAccount() = %q, want plain characters", got)
	}
}

func claudeTokenAccountOK(s string) bool {
	for _, r := range s {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-'
		if !ok {
			return false
		}
	}
	return true
}

// fakeKeychain stands in for the macOS Keychain: service -> token.
func fakeKeychain(t *testing.T, entries map[string]string) {
	t.Helper()
	oldFind, oldDelete := keychainFind, keychainDelete
	keychainFind = func(service string) string { return entries[service] }
	keychainDelete = func(service string) { delete(entries, service) }
	t.Cleanup(func() { keychainFind, keychainDelete = oldFind, oldDelete })
}

// A token an older version kept in the macOS Keychain is the one in use
// (it was read first): it moves to the file, over an older one there,
// and leaves the Keychain -- nobody logs in again, and it's in one place.
// Moved once, the file is the token: a login after writes it there, and
// it's the one read even if the Keychain's delete failed.
func TestLoadSecretMovesTheKeychainsToTheFile(t *testing.T) {
	keychain := map[string]string{"old-service": "tok_fromkeychain0123456789"}
	fakeKeychain(t, keychain)
	path := filepath.Join(t.TempDir(), "token")
	if _, err := SaveSecret(path, "tok_olderfile0123456789"); err != nil {
		t.Fatal(err)
	}

	if got, err := LoadSecret("old-service", path); err != nil || got != "tok_fromkeychain0123456789" {
		t.Fatalf("LoadSecret = %q, %v; want the Keychain's", got, err)
	}
	if data, _ := os.ReadFile(path); strings.TrimSpace(string(data)) != "tok_fromkeychain0123456789" {
		t.Errorf("file has %q, want the Keychain's token", data)
	}
	if _, ok := keychain["old-service"]; ok {
		t.Error("still in the Keychain")
	}

	keychain["old-service"] = "tok_fromkeychain0123456789" // its delete failed
	if _, err := SaveSecret(path, "tok_newlogin0123456789"); err != nil {
		t.Fatal(err)
	}
	if got, _ := LoadSecret("old-service", path); got != "tok_newlogin0123456789" {
		t.Errorf("LoadSecret = %q, want the new login's", got)
	}
}
