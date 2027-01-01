package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	assert.Contains(t, out, "2 requests, 1 denied")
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
