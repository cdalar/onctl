package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The page answers "what did this task's box try to reach?": only its
// own box's requests may show, and a denial has to be countable at a glance.
func TestTaskAuditShowsOnlyItsBoxsRequests(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	require.NoError(t, os.WriteFile(path, []byte(strings.Join([]string{
		`{"time":"2027-01-01T10:00:00Z","sandbox":"box-a","decision":"allow","method":"GET","host":"github.com","path":"/x/y","status":200}`,
		`{"time":"2027-01-01T10:00:01Z","sandbox":"box-b","decision":"allow","method":"GET","host":"other.example","path":"/"}`,
		`not json`,
		`{"time":"2027-01-01T10:00:02Z","sandbox":"box-a","decision":"deny","method":"POST","host":"api.github.com","path":"/graphql","status":403,"reason":"no rule"}`,
	}, "\n")+"\n"), 0o600))
	old := proxyAuditFile
	proxyAuditFile = path
	t.Cleanup(func() { proxyAuditFile = old })

	out := strings.Join(taskAuditLines(7, "box-a"), "\n")
	assert.Contains(t, out, "2 requests")
	assert.Contains(t, out, "1 denied")
	assert.Contains(t, out, "api.github.com/graphql")
	assert.Contains(t, out, "(no rule)")
	assert.NotContains(t, out, "other.example")
}

func TestTaskAuditSaysWhyThereIsNothing(t *testing.T) {
	old := proxyAuditFile
	t.Cleanup(func() { proxyAuditFile = old })
	proxyAuditFile = filepath.Join(t.TempDir(), "none.jsonl")
	assert.Contains(t, taskAuditLines(1, "box-a")[0], "keeps no sandbox-proxy log")
	assert.Contains(t, taskAuditLines(1, "")[0], "hasn't been on a box")
	require.NoError(t, os.WriteFile(proxyAuditFile, []byte(`{"sandbox":"other"}`+"\n"), 0o600))
	assert.Contains(t, taskAuditLines(1, "box-a")[0], "No request of box-a")
}

func TestReadProxyAuditKeepsTheNewestWhenTheFileIsLong(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	var b strings.Builder
	for i := 0; i < proxyAuditMax+5; i++ {
		b.WriteString(`{"sandbox":"b","method":"GET","host":"h","path":"/` + strings.Repeat("x", i%3) + `"}` + "\n")
	}
	require.NoError(t, os.WriteFile(path, []byte(b.String()), 0o600))
	reqs, err := readProxyAudit(path, "b")
	require.NoError(t, err)
	assert.Len(t, reqs, proxyAuditMax)
}

// A retry loop is noise: the same request, refused again and again in one
// second, is one line with its count; a different second is its own line.
func TestGroupRequestsFoldsTheSameRequestInTheSameSecond(t *testing.T) {
	at := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	deny := proxyRequest{at: at, decision: "deny", method: "POST", target: "api.github.com/graphql"}
	later := deny
	later.at = at.Add(time.Second)
	other := deny
	other.target = "example.com/"
	in := []proxyRequest{deny, {at: at.Add(300 * time.Millisecond), decision: "deny", method: "POST", target: "api.github.com/graphql"}, other, later}
	got := groupRequests(in)
	require.Len(t, got, 3)
	assert.Equal(t, 2, got[0].n)
	assert.Equal(t, 1, got[1].n)
	assert.Equal(t, 1, got[2].n)
}

// Denials are what the operator is looking for: they get their own mark
// (and the red of a failure where the terminal has colour), so they stand
// out from the allowed requests, and a burst shows its count.
func TestAuditPageMarksDenials(t *testing.T) {
	at := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	page := auditPage("box-a", []proxyRequest{
		{at: at, decision: "allow", method: "GET", target: "github.com/x"},
		{at: at.Add(time.Minute), decision: "deny", method: "GET", target: "evil.example/"},
		{at: at.Add(time.Minute), decision: "deny", method: "GET", target: "evil.example/"},
	})
	var allow, deny string
	for _, l := range page {
		switch {
		case strings.Contains(l, "github.com/x"):
			allow = l
		case strings.Contains(l, "evil.example"):
			deny = l
		}
	}
	assert.Contains(t, allow, "✔")
	assert.NotContains(t, allow, "✖")
	assert.Contains(t, deny, "✖")
	assert.Contains(t, deny, "×2")
	assert.Contains(t, page[0], "2 denied")
}
