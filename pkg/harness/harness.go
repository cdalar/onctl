// Package harness is rules for the Claude on a box that don't belong in
// your own ~/.claude, which also steers the Claude on this machine. A
// harness is a directory:
//
//	CLAUDE.md             -> /etc/claude-code/CLAUDE.md (managed memory:
//	                         loaded in every session, can't be excluded)
//	managed-settings.json -> /etc/claude-code/managed-settings.json (the
//	                         highest-precedence settings: permission
//	                         rules the user and project settings can't undo)
//	agents/ skills/ commands/ -> ~/.claude, on top of your own
//	model.json            the run's model and effort: read here, never
//	                      copied to the box
//	harness.json          its label and description, for listing
//
// A Store finds one by path or by name -- yours, or the harness
// repository's (remote.go) -- and picks the one a run gets. The package
// prints nothing: what it has to say goes to the Store's Note.
package harness

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/cdalar/onctl/pkg/run"
)

const (
	// ManagedDir is where a harness's managed files go on the box.
	ManagedDir = "/etc/claude-code"
	// ModelFile, in a harness directory, sets the run's model and effort.
	ModelFile = "model.json"
	// MetaFile, in a harness directory, describes it for listing.
	MetaFile = "harness.json"
	// None, as a harness's name, is no harness at all.
	None = "none"
	// PROnly is an unattended run's harness, by name: pull request,
	// never merge.
	PROnly = "pr-only"
)

// managedFiles are the harness files that go to ManagedDir.
var managedFiles = []string{"CLAUDE.md", "managed-settings.json"}

// configEntries are the harness entries that go to ~/.claude.
var configEntries = []string{"agents", "skills", "commands"}

// Harness is a harness read from a directory and checked.
type Harness struct {
	Dir     string   // where it's read from
	Label   string   // how it's named in output: Dir, or name (repo@ref sha)
	Managed []string // files for ManagedDir, relative to Dir
	Config  []string // files for ~/.claude, relative to Dir
	Size    int64
	// Model is the path of its model.json, "" without one.
	Model string
	// ModelFrom names the harness Model came from when it isn't this
	// one: a model-only harness under pr-only.
	ModelFrom string
}

// Rules says whether the harness has anything for the box -- rules for
// Claude -- rather than only a model.json.
func (h *Harness) Rules() bool { return len(h.Managed) > 0 || len(h.Config) > 0 }

// Load reads and checks the harness in dir.
func Load(dir string) (*Harness, error) {
	h := &Harness{Dir: dir, Label: dir}
	for _, name := range managedFiles {
		st, err := os.Stat(filepath.Join(dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !st.Mode().IsRegular() {
			return nil, fmt.Errorf("harness %s: %s is not a regular file", dir, name)
		}
		if name == "managed-settings.json" {
			data, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				return nil, err
			}
			var v map[string]json.RawMessage
			if err := json.Unmarshal(data, &v); err != nil {
				return nil, fmt.Errorf("harness %s: %s: %w", dir, name, err)
			}
		}
		h.Managed = append(h.Managed, name)
		h.Size += st.Size()
	}
	files, size, err := run.ConfigFilesIn(dir, configEntries)
	if err != nil {
		return nil, err
	}
	h.Config, h.Size = files, h.Size+size
	if st, err := os.Stat(filepath.Join(dir, ModelFile)); err == nil && st.Mode().IsRegular() {
		h.Model = filepath.Join(dir, ModelFile)
	}
	if !h.Rules() && h.Model == "" {
		return nil, fmt.Errorf("harness %s has none of %s, %s, %s", dir,
			strings.Join(managedFiles, ", "), strings.Join(configEntries, ", "), ModelFile)
	}
	return h, nil
}

// copyStep is one tar stream to the box: files, relative to the
// harness's directory, unpacked by the remote command.
type copyStep struct {
	remote string
	files  []string
}

// copySteps are what puts the harness on the box: its managed files into
// ManagedDir, its agents, skills and commands into ~/.claude. Nothing
// else in the directory goes.
func (h *Harness) copySteps() []copyStep {
	var steps []copyStep
	if len(h.Managed) > 0 {
		steps = append(steps, copyStep{"mkdir -p " + ManagedDir + " && tar -xzf - -C " + ManagedDir + " && chmod 0644 " + ManagedDir + "/*", h.Managed})
	}
	if len(h.Config) > 0 {
		steps = append(steps, copyStep{"mkdir -p ~/.claude && tar -xzf - -C ~/.claude", h.Config})
	}
	return steps
}

// Apply puts the harness on the box. Its ~/.claude entries overwrite
// your configuration's, so it runs after that is copied, not alongside.
// progress gets the line saying what went; uploads shows its progress.
func (h *Harness) Apply(ctx context.Context, box *run.SSH, progress io.Writer, uploads run.Uploads) error {
	steps := h.copySteps()
	if len(steps) == 0 {
		return nil // only a model.json, which isn't the box's
	}
	var up run.Upload
	if uploads != nil {
		up = uploads("Copying the harness "+h.Label, h.Size)
	}
	for _, s := range steps {
		err := run.StreamTar(ctx, box, s.remote, up, func(tw *tar.Writer) error { return run.AddFiles(tw, h.Dir, s.files) })
		if err != nil {
			return fmt.Errorf("harness: %w", err)
		}
	}
	if progress != nil {
		_, _ = fmt.Fprintf(progress, "Copied the harness %s (%s).\n", h.Label, run.FormatBytes(h.Size))
	}
	return nil
}

// Which harness a run gets, first match:
//
//	none                 none
//	<dir|name[@ref]>     that one (Resolve)
//	<Store.Dir>/default  your default, for every run
//	an unattended run    pr-only, by name: it runs with nobody to ask,
//	                     so it is the run that most needs a guardrail
//	                     you didn't have to ask for
//
// A harness with nothing but a model.json has no rules, so for an
// unattended run it doesn't stand in for pr-only: its model and
// pr-only's rules both apply (withRules). Whatever is picked besides an
// explicit one is noted, and so is pr-only under one.

// Pick is the harness a run gets for arg (--harness's, or a backlog
// item's), as the table above says: nil for none.
func (s *Store) Pick(ctx context.Context, arg string, unattended bool) (*Harness, error) {
	switch {
	case arg == None:
		return nil, nil
	case arg != "":
		h, err := s.Open(ctx, arg)
		if err != nil {
			return nil, err
		}
		return s.withRules(ctx, h, "--harness "+h.Label, unattended)
	}
	dir := filepath.Join(s.Dir, "default")
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		h, err := Load(dir)
		if err != nil {
			return nil, err
		}
		if h.Rules() || !unattended {
			s.note("Using your default harness %s (--harness %s to skip it)", dir, None)
		}
		return s.withRules(ctx, h, "your default harness "+dir, unattended)
	}
	if !unattended {
		return nil, nil
	}
	h, err := s.openPROnly(ctx)
	if err != nil {
		return nil, fmt.Errorf("an unattended run gets the %s harness (--harness %s to skip it): %w", PROnly, None, err)
	}
	s.note("An unattended run gets the %s harness: pull request, never merge (--harness %s to skip it, or --harness <dir|name> for another)", h.Label, None)
	return h, nil
}

// Open resolves and loads arg.
func (s *Store) Open(ctx context.Context, arg string) (*Harness, error) {
	return s.load(s.Resolve(ctx, arg))
}

// openPROnly loads the harness an unattended run gets unasked, by name
// only (see resolveName).
func (s *Store) openPROnly(ctx context.Context) (*Harness, error) {
	return s.load(s.resolveName(ctx, PROnly))
}

func (s *Store) load(dir, label string, err error) (*Harness, error) {
	if err != nil {
		return nil, err
	}
	h, err := Load(dir)
	if err != nil {
		return nil, err
	}
	h.Label = label
	return h, nil
}

// withRules keeps a model-only harness own (named by what) from standing
// in for an unattended run's rules: pr-only takes its place, carrying
// its model. Anything else comes back as it is.
func (s *Store) withRules(ctx context.Context, own *Harness, what string, unattended bool) (*Harness, error) {
	if own.Rules() || !unattended {
		return own, nil
	}
	h, err := s.openPROnly(ctx)
	if err != nil {
		return nil, fmt.Errorf("%s has no rules, so this unattended run needs the %s harness too: %w", what, PROnly, err)
	}
	h.Model, h.ModelFrom = own.Model, own.Label
	s.note("Using the %s of %s, which has no rules, so this unattended run also gets the %s harness: pull request, never merge (--harness %s to skip both)", ModelFile, what, h.Label, None)
	return h, nil
}
