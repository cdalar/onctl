package cmd

import (
	"archive/tar"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// evidenceTar builds a tar stream from headers, each with body as its
// content when it is a regular file.
func evidenceTar(t *testing.T, headers ...tar.Header) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, h := range headers {
		body := ""
		if h.Typeflag == tar.TypeReg {
			body = "data"
		}
		h.Size = int64(len(body))
		if h.Mode == 0 {
			h.Mode = 0o644
		}
		require.NoError(t, tw.WriteHeader(&h))
		_, err := tw.Write([]byte(body))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	return buf.Bytes()
}

// What comes off a box is not trusted: a link is never created (it could
// point anywhere on this machine), and an entry named to land outside the
// destination stops the unpacking.
func TestExtractTarSkipsLinksAndRefusesEscapes(t *testing.T) {
	root := filepath.Join(t.TempDir(), "dest")
	require.NoError(t, os.Mkdir(root, 0o755))
	files, skipped, err := extractTar(bytes.NewReader(evidenceTar(t,
		tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o755},
		tar.Header{Name: "./a.png", Typeflag: tar.TypeReg},
		tar.Header{Name: "./sub/b.txt", Typeflag: tar.TypeReg},
		tar.Header{Name: "./link", Typeflag: tar.TypeSymlink, Linkname: "/"},
	)), root)
	require.NoError(t, err)
	assert.Equal(t, []tarFile{{"a.png", 4}, {"sub/b.txt", 4}}, files)
	assert.Equal(t, []string{"link (not a regular file; links are not followed)"}, skipped)
	_, err = os.Lstat(filepath.Join(root, "link"))
	assert.Error(t, err, "the symlink was created")

	for _, name := range []string{"../evil", "/abs", "./a/../../evil", evidenceMarker} {
		root := filepath.Join(t.TempDir(), "dest")
		require.NoError(t, os.Mkdir(root, 0o755))
		_, _, err := extractTar(bytes.NewReader(evidenceTar(t, tar.Header{Name: name, Typeflag: tar.TypeReg})), root)
		assert.ErrorIs(t, err, errTarEscape, name)
		ents, _ := os.ReadDir(filepath.Dir(root))
		assert.Len(t, ents, 1, "%s wrote beside the destination", name)
	}
}

// evidenceBox is a box whose evidence directory is a directory here.
func evidenceBox(t *testing.T) (dir string) {
	t.Helper()
	root := taskFakeSSH(t)
	t.Setenv("COPYFILE_DISABLE", "1") // macOS tar: no ._ files
	dir = filepath.Join(root, "evidence")
	orig := boxEvidenceDir
	t.Cleanup(func() { boxEvidenceDir = orig })
	boxEvidenceDir = dir
	return dir
}

// evidenceFiles lists the regular files under dir, relative to it.
func evidenceFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	require.NoError(t, filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return err
	}))
	return out
}

// A fetch brings the run's files and directories, replaces the earlier
// fetch of the same box whole, and never follows a link out of the
// evidence directory.
func TestFetchEvidence(t *testing.T) {
	ev := evidenceBox(t)
	write(t, filepath.Join(ev, "a.png"), "png")
	write(t, filepath.Join(ev, "sub", "b.txt"), "bb")
	require.NoError(t, os.Symlink("/etc", filepath.Join(ev, "etc")))

	t.Chdir(t.TempDir())
	dest := filepath.Join("evidence", "goal-web")
	write(t, filepath.Join(dest, "stale.png"), "old")
	var err error
	stderr := captureStderr(t, func() { err = fetchEvidence(context.Background(), taskTestBox(), "goal-web", dest, true) })
	require.NoError(t, err)
	assert.Equal(t, []string{evidenceMarker, "a.png", "sub/b.txt"}, evidenceFiles(t, dest), "the stale file is gone and the link skipped")
	assert.Contains(t, stderr, "skipped etc")
	ents, _ := os.ReadDir("evidence")
	assert.Len(t, ents, 1, "nothing is left beside the destination")

	// An empty evidence directory leaves the earlier fetch alone.
	require.NoError(t, os.RemoveAll(ev))
	require.NoError(t, os.MkdirAll(ev, 0o755))
	err = fetchEvidence(context.Background(), taskTestBox(), "goal-web", dest, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is empty")
	assert.Len(t, evidenceFiles(t, dest), 3)

	// So does a box without one.
	require.NoError(t, os.RemoveAll(ev))
	err = fetchEvidence(context.Background(), taskTestBox(), "goal-web", dest, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "goal-web has no "+ev)
}

// A directory the user names is theirs: it is only replaced when it is
// empty or an earlier fetch left its marker there.
func TestFetchEvidenceIntoANamedDirectory(t *testing.T) {
	ev := evidenceBox(t)
	write(t, filepath.Join(ev, "a.png"), "png")
	work := t.TempDir()
	t.Chdir(work)

	mine := filepath.Join(work, "mine")
	write(t, filepath.Join(mine, "keep.txt"), "x")
	err := fetchEvidence(context.Background(), taskTestBox(), "goal-web", mine, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "isn't an earlier evidence fetch")
	assert.Equal(t, []string{"keep.txt"}, evidenceFiles(t, mine))

	assert.Error(t, fetchEvidence(context.Background(), taskTestBox(), "goal-web", ".", false), "the current directory")

	out := filepath.Join(work, "out")
	require.NoError(t, os.Mkdir(out, 0o755))
	_ = captureStderr(t, func() {
		require.NoError(t, fetchEvidence(context.Background(), taskTestBox(), "goal-web", out, false), "an empty directory")
		require.NoError(t, fetchEvidence(context.Background(), taskTestBox(), "goal-web", out, false), "an earlier fetch")
	})
	assert.Equal(t, []string{evidenceMarker, "a.png"}, evidenceFiles(t, out))
}

// A box whose tar names a file outside the destination gets nothing
// onto this machine: not that file, not the ones before it, and the
// earlier fetch stays.
func TestFetchEvidenceRefusesAnEscapingEntry(t *testing.T) {
	ev := evidenceBox(t)
	require.NoError(t, os.MkdirAll(ev, 0o755))
	root := filepath.Dir(ev)
	hostile := filepath.Join(root, "hostile.tar")
	require.NoError(t, os.WriteFile(hostile, evidenceTar(t,
		tar.Header{Name: "./a.png", Typeflag: tar.TypeReg},
		tar.Header{Name: "../evil", Typeflag: tar.TypeReg},
	), 0o644))
	// The box's tar, which the fake ssh finds first on PATH.
	write(t, filepath.Join(root, "bin", "tar"), "#!/bin/sh\nexec cat "+hostile+"\n")
	require.NoError(t, os.Chmod(filepath.Join(root, "bin", "tar"), 0o755))

	work := t.TempDir()
	t.Chdir(work)
	dest := filepath.Join("evidence", "goal-web")
	write(t, filepath.Join(dest, "earlier.png"), "old")
	err := fetchEvidence(context.Background(), taskTestBox(), "goal-web", dest, true)
	assert.ErrorIs(t, err, errTarEscape)
	assert.Equal(t, []string{"evidence/goal-web/earlier.png"}, evidenceFiles(t, work))
}

func TestHumanBytes(t *testing.T) {
	assert.Equal(t, "12 B", humanBytes(12))
	assert.Equal(t, "5.5 MiB", humanBytes(5<<20+1<<19))
}
