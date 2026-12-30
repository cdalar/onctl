package run

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// A conversation outlives its box: Claude Code keeps each one as files
// under ~/.claude/projects on the box, SaveConversations copies those to
// this machine, and a new box gets them back through a handoff
// (Options.Handoff with HandoffFrom, CopyTranscript), so the agent
// resumes where it was. Only the conversation is kept: what the agent
// hadn't pushed went with the box.

// conversationsMax is the most a box's conversations may unpack to here:
// a box decides what it sends.
const conversationsMax = 1 << 30

// saveConversationsScript writes the box's conversations to stdout as a
// gzipped tar; nothing when it has none.
const saveConversationsScript = `cd "$HOME/.claude/projects" 2>/dev/null || exit 0; tar -czf - .`

// SaveConversations copies the conversations on box into dir, in place of
// what was saved there before. A box with none leaves dir as it was, and
// so does a copy that fails: the last good one is worth more than half of
// a new one.
func SaveConversations(ctx context.Context, box *SSH, dir string) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dir), filepath.Base(dir)+".saving-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	pr, pw := io.Pipe()
	done := make(chan error, 1)
	var files int
	go func() {
		n, err := untarConversations(pr, tmp)
		files = n
		_, _ = io.Copy(io.Discard, pr) // let ssh finish writing
		done <- err
	}()
	err = box.StreamTo(ctx, saveConversationsScript, pw)
	_ = pw.Close()
	if uerr := <-done; err == nil {
		err = uerr
	}
	if err != nil {
		return fmt.Errorf("saving %s's conversations: %w", box.Name, err)
	}
	if files == 0 {
		return nil
	}
	old := dir + ".old"
	_ = os.RemoveAll(old)
	if err := os.Rename(dir, old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(tmp, dir); err != nil {
		_ = os.Rename(old, dir)
		return err
	}
	return os.RemoveAll(old)
}

// untarConversations unpacks the gzipped tar r into dir and says how many
// files it held. It takes files and directories only, under dir only,
// and keeps their times: the newest is the conversation to resume.
func untarConversations(r io.Reader, dir string) (int, error) {
	gz, err := gzip.NewReader(r)
	if errors.Is(err, io.EOF) {
		return 0, nil // the box has none
	}
	if err != nil {
		return 0, err
	}
	tr := tar.NewReader(gz)
	var files int
	var size int64
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return files, err
		}
		name := filepath.FromSlash(strings.TrimPrefix(h.Name, "./"))
		if name == "" || name == "." {
			continue
		}
		if !filepath.IsLocal(name) {
			return files, fmt.Errorf("%q is not a path under the conversations", h.Name)
		}
		path := filepath.Join(dir, name)
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(path, 0o700); err != nil {
				return files, err
			}
		case tar.TypeReg:
			if size += h.Size; size > conversationsMax {
				return files, fmt.Errorf("more than %d MiB of conversations", conversationsMax>>20)
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return files, err
			}
			f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				return files, err
			}
			_, err = io.CopyN(f, tr, h.Size)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return files, err
			}
			_ = os.Chtimes(path, h.ModTime, h.ModTime)
			files++
		}
	}
}

// LatestConversation is the ID of the conversation saved in dir that was
// written to last, "" when dir holds none: the one a box's agent was in.
func LatestConversation(dir string) string {
	matches, _ := filepath.Glob(filepath.Join(dir, "*", "*.jsonl"))
	sort.Slice(matches, func(i, j int) bool {
		a, _ := os.Stat(matches[i])
		b, _ := os.Stat(matches[j])
		return a != nil && b != nil && a.ModTime().After(b.ModTime())
	})
	for _, m := range matches {
		if id := strings.TrimSuffix(filepath.Base(m), ".jsonl"); sessionIDPattern.MatchString(id) {
			return id
		}
	}
	return ""
}
