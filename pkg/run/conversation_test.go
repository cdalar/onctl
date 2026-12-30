package run

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type tarFile struct {
	name, body string
	mod        time.Time
	link       bool
}

func conversationsTar(t *testing.T, files ...tarFile) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		h := &tar.Header{Name: f.name, Mode: 0o644, Size: int64(len(f.body)), ModTime: f.mod, Typeflag: tar.TypeReg}
		if f.link {
			h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, "/etc/passwd", 0
		}
		require.NoError(t, tw.WriteHeader(h))
		if !f.link {
			_, err := tw.Write([]byte(f.body))
			require.NoError(t, err)
		}
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	return &buf
}

// What a box sends is unpacked as the conversations it should be: files
// under the directory, with their times, since the newest is the one the
// agent was in and the one a new box resumes. A subagent's transcript,
// which sits a level down, is never taken for the conversation.
func TestUntarConversationsKeepsTheNewest(t *testing.T) {
	dir := t.TempDir()
	old, recent := time.Now().Add(-2*time.Hour), time.Now().Add(-time.Minute)
	n, err := untarConversations(conversationsTar(t,
		tarFile{name: "./-root-app/11111111-aaaa.jsonl", body: "first", mod: old},
		tarFile{name: "./-root-app/22222222-bbbb.jsonl", body: "second", mod: recent},
		tarFile{name: "./-root-app/22222222-bbbb/subagents/33333333-cccc.jsonl", body: "sub", mod: time.Now()},
	), dir)
	require.NoError(t, err)
	assert.Equal(t, 3, n)
	assert.Equal(t, "22222222-bbbb", LatestConversation(dir))
	got, err := os.ReadFile(filepath.Join(dir, "-root-app", "22222222-bbbb.jsonl"))
	require.NoError(t, err)
	assert.Equal(t, "second", string(got))

	assert.Empty(t, LatestConversation(t.TempDir()), "nothing saved, nothing to resume")
}

// The box decides what it sends, so a path that leaves the directory is
// refused and a link is not made: a box must not write where it likes on
// this machine. A box with no conversations sends nothing, which is not
// an error.
func TestUntarConversationsStaysInItsDirectory(t *testing.T) {
	dir := t.TempDir()
	_, err := untarConversations(conversationsTar(t, tarFile{name: "../escaped.jsonl", body: "x"}), dir)
	require.Error(t, err)
	_, statErr := os.Stat(filepath.Join(filepath.Dir(dir), "escaped.jsonl"))
	assert.True(t, os.IsNotExist(statErr))

	n, err := untarConversations(conversationsTar(t, tarFile{name: "./k/link.jsonl", link: true}), dir)
	require.NoError(t, err)
	assert.Zero(t, n, "a link is left out")
	_, statErr = os.Lstat(filepath.Join(dir, "k", "link.jsonl"))
	assert.True(t, os.IsNotExist(statErr))

	n, err = untarConversations(bytes.NewReader(nil), dir)
	require.NoError(t, err)
	assert.Zero(t, n)
}
