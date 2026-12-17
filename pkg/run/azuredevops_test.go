package run

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// The script run for real: afterwards plain git and curl, as the runner
// and the agent call them, send the token to the repository's server --
// and to no other -- and running it again replaces the token.
func TestAzureDevOpsLoginScript(t *testing.T) {
	for _, bin := range []string{"git", "curl", "base64"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip("no " + bin)
		}
	}
	var mu sync.Mutex
	auth := map[string]string{} // user agent's first word -> password sent
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pass, _ := r.BasicAuth()
		mu.Lock()
		auth[strings.SplitN(r.UserAgent(), "/", 2)[0]] = pass
		mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
	})
	// sent is what was sent since it was last asked.
	sent := func() map[string]string {
		mu.Lock()
		defer mu.Unlock()
		got := auth
		auth = map[string]string{}
		return got
	}
	srv := httptest.NewTLSServer(handler)
	defer srv.Close()
	home := t.TempDir()
	env := append(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME="+home, "GIT_CONFIG_NOSYSTEM=1", "GIT_SSL_NO_VERIFY=1", "GIT_TERMINAL_PROMPT=0")
	sh := func(script, stdin string) {
		cmd := exec.Command("sh", "-c", script)
		cmd.Env, cmd.Stdin = env, strings.NewReader(stdin)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	repo := srv.URL + "/c/My%20Project/_git/web"
	for _, token := range []string{"old-token", "new-token"} {
		script, err := azureDevOpsLoginScript(AzureDevOpsLogin{Repos: []string{repo, repo + "2"}, Token: token})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(script, token) {
			t.Error("the token is in the script, so in the box's process list")
		}
		sh(script, token+"\n")
	}
	ask := "curl -sk -o /dev/null '" + repo + "'; git ls-remote '" + repo + "' >/dev/null 2>&1 || true"
	sh(ask, "")
	if got := sent(); got["git"] != "new-token" || got["curl"] != "new-token" {
		t.Errorf("the server got %v, want new-token from both", got)
	}
	if fi, err := os.Stat(filepath.Join(home, ".netrc")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf(".netrc: %v %v", fi, err)
	}

	// The same server by another name is another host.
	sh(strings.ReplaceAll(ask, "127.0.0.1", "localhost"), "")
	if got := sent(); len(got) != 2 || got["git"] != "" || got["curl"] != "" {
		t.Errorf("another host got %v, want two requests with no token", got)
	}
}

func TestAzureDevOpsLoginScriptRefuses(t *testing.T) {
	for _, l := range []AzureDevOpsLogin{
		{Repos: []string{"https://h/c/p/_git/r"}},
		{Repos: []string{"https://h/c/p/_git/r"}, Token: "two\nlines"},
		{Repos: []string{"acme/web"}, Token: "t"},
	} {
		if _, err := azureDevOpsLoginScript(l); err == nil {
			t.Errorf("%+v wasn't refused", l.Repos)
		}
	}
}
