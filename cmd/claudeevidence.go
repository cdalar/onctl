package cmd

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
)

// boxEvidenceDir is where a run leaves its screenshots and recordings on
// the box. A var for tests.
var boxEvidenceDir = "/root/evidence"

// claudeEvidenceOpenBox opens the box evidence is fetched from; tests
// replace it.
var claudeEvidenceOpenBox = openBox

var claudeEvidenceCmd = &cobra.Command{
	Use:               "evidence <box> [dir]",
	ValidArgsFunction: completeVMName,
	Short:             "Fetch a run's /root/evidence/ from its box",
	Long: `Copies the box's /root/evidence/ -- the screenshots and recordings a run
leaves there -- into ./evidence/<box>/ (or dir), and lists what arrived with
sizes. A box with no /root/evidence says so and exits non-zero.

The files come as a tar stream over ssh into a fresh directory that then
replaces ./evidence/<box>/ (or a dir that is empty or an earlier fetch).
Symbolic links and other special files are skipped, never followed, so
nothing outside /root/evidence is copied.`,
	Args: cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		dest, own := filepath.Join("evidence", args[0]), true
		if len(args) == 2 {
			dest, own = args[1], false
		}
		box, err := claudeEvidenceOpenBox(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		defer box.Close()
		return fetchEvidence(cmd.Context(), box, args[0], dest, own)
	},
}

func init() { claudeCmd.AddCommand(claudeEvidenceCmd) }

// evidenceMarker marks a directory as an earlier evidence fetch, which a
// later one may replace.
const evidenceMarker = ".onctl-evidence"

// errTarEscape is a tar entry that would be written outside the
// destination.
var errTarEscape = errors.New("outside the destination")

// fetchEvidence tars boxEvidenceDir on the box (tar doesn't follow
// symlinks), unpacks it into a fresh directory beside dest, and moves that
// into place. own says dest is the default ./evidence/<box>, which is
// always replaced; another dir only if it's empty or an earlier fetch.
func fetchEvidence(ctx context.Context, box *boxSSH, name, dest string, own bool) error {
	if box.Run(ctx, "test -d "+shellQuote(boxEvidenceDir), nil) != nil {
		return fmt.Errorf("%s has no %s", name, boxEvidenceDir)
	}
	absDest, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	if cwd, err := os.Getwd(); err == nil && (cwd == absDest || strings.HasPrefix(cwd, absDest+string(filepath.Separator))) {
		return fmt.Errorf("%s holds the current directory -- name a directory of its own", dest)
	}
	_, statErr := os.Stat(dest)
	replace := statErr == nil
	if replace && !own {
		if ents, _ := os.ReadDir(dest); len(ents) > 0 {
			if _, err := os.Stat(filepath.Join(dest, evidenceMarker)); err != nil {
				return fmt.Errorf("%s exists and isn't an earlier evidence fetch -- pick another directory or remove it", dest)
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(absDest), 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(absDest), ".evidence-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	pr, pw := io.Pipe()
	go func() {
		pw.CloseWithError(box.StreamTo(ctx, "tar -C "+shellQuote(boxEvidenceDir)+" -cf - .", pw))
	}()
	files, skipped, extractErr := extractTar(pr, tmp)
	_, _ = io.Copy(io.Discard, pr) // let ssh finish
	_ = pr.Close()
	for _, s := range skipped {
		fmt.Fprintf(os.Stderr, "warning: skipped %s\n", s)
	}
	// A stream that broke off leaves what arrived; one with an entry
	// outside the destination leaves nothing.
	if extractErr != nil && (len(files) == 0 || errors.Is(extractErr, errTarEscape)) {
		return fmt.Errorf("fetching %s's %s: %w", name, boxEvidenceDir, extractErr)
	}
	if extractErr == nil && len(files) == 0 {
		return fmt.Errorf("%s's %s is empty", name, boxEvidenceDir)
	}
	if err := os.WriteFile(filepath.Join(tmp, evidenceMarker), nil, 0o644); err != nil {
		return err
	}
	if replace {
		fmt.Fprintf(os.Stderr, "Replacing the earlier contents of %s\n", dest)
		if err := os.RemoveAll(dest); err != nil {
			return err
		}
	}
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	if err := os.Chmod(dest, 0o755); err != nil {
		return err
	}
	if extractErr == nil {
		fmt.Fprintf(os.Stderr, "Fetched %d files from %s into %s\n", len(files), name, dest)
	} else {
		fmt.Fprintf(os.Stderr, "warning: only part of %s's evidence arrived: %d files in %s\n", name, len(files), dest)
	}
	for _, f := range files {
		fmt.Fprintf(os.Stderr, "    %10s  %s\n", humanBytes(f.size), f.path)
	}
	if extractErr != nil {
		return fmt.Errorf("fetching %s's %s: %w", name, boxEvidenceDir, extractErr)
	}
	return nil
}

// tarFile is a regular file extractTar wrote: its path under the root,
// with forward slashes, and its size.
type tarFile struct {
	path string
	size int64
}

// extractTar unpacks regular files and directories from a tar stream into
// root. An entry whose name would leave root is an error (errTarEscape);
// symlinks, hard links and devices are skipped and returned as notes.
// files is what was written, sorted, even when err says the stream broke
// off.
func extractTar(r io.Reader, root string) (files []tarFile, skipped []string, err error) {
	tr := tar.NewReader(r)
	defer func() { sort.Slice(files, func(i, j int) bool { return files[i].path < files[j].path }) }()
	for {
		h, herr := tr.Next()
		if herr == io.EOF {
			return files, skipped, nil
		}
		if herr != nil {
			return files, skipped, herr
		}
		rel := path.Clean(strings.TrimPrefix(h.Name, "./"))
		if rel == "." {
			continue
		}
		if path.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, "../") || strings.Contains(rel, `\`) || rel == evidenceMarker {
			return files, skipped, fmt.Errorf("refusing tar entry %q: %w", h.Name, errTarEscape)
		}
		target := filepath.Join(root, filepath.FromSlash(rel))
		// The same refusal, read off the path that will be written.
		if !strings.HasPrefix(target, filepath.Clean(root)+string(os.PathSeparator)) {
			return files, skipped, fmt.Errorf("refusing tar entry %q: %w", h.Name, errTarEscape)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return files, skipped, err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return files, skipped, err
			}
			mode := os.FileMode(0o644)
			if h.Mode&0o111 != 0 {
				mode = 0o755
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return files, skipped, err
			}
			n, cerr := io.Copy(f, tr)
			if err := f.Close(); cerr == nil {
				cerr = err
			}
			if cerr != nil {
				return files, skipped, cerr
			}
			files = append(files, tarFile{rel, n})
		default:
			skipped = append(skipped, fmt.Sprintf("%s (not a regular file; links are not followed)", rel))
		}
	}
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGT"[exp])
}
