package cmd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"

	"github.com/cdalar/onctl/pkg/forge"
	"github.com/cdalar/onctl/pkg/overlay"
)

// onctl claude --task ... --overlay owner/name: the task also gets the
// project's overlay repository (pkg/overlay), its notes for agents. It is
// cloned beside the task's repositories on the same branch, so the
// runner opens its pull request like theirs, and the task's prompt says
// which notes to read, which are stale, and how to record what was
// learned. Which notes are stale is worked out here, before a box exists,
// from GitHub: the target repositories aren't cloned anywhere yet.

// claudeOverlay is --overlay, as given.
var claudeOverlay string

// overlaySource is what --overlay reads from GitHub.
type overlaySource interface {
	File(ctx context.Context, repo, path string) ([]byte, error)
	Head(ctx context.Context, repo string) (branch, sha string, err error)
	Changed(ctx context.Context, repo, base, head string) ([]string, error)
}

// overlayGitHub is GitHub with token. A variable so tests stand in for it.
var overlayGitHub = func(token string) overlaySource { return forge.NewGitHub("github.com", token) }

// overlayPrompt is what a task's prompt adds for the overlay repository
// cloned at dir: targets are the task's repositories, cloned at
// targetDirs.
func overlayPrompt(ctx context.Context, src overlaySource, repo, dir string, targets, targetDirs []string) (string, error) {
	data, err := src.File(ctx, repo, overlay.ProjectFile)
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("--overlay %s has no %s on its default branch: write one first, or have a run write it with --bootstrap", repo, overlay.ProjectFile)
	}
	if err != nil {
		return "", fmt.Errorf("--overlay %s: %w", repo, err)
	}
	p, err := overlay.Parse(data)
	if err != nil {
		return "", fmt.Errorf("--overlay %s: %w", repo, err)
	}
	read := func(rel string) ([]byte, error) { return src.File(ctx, repo, rel) }
	var ts []overlay.Target
	for i, target := range targets {
		_, base, err := src.Head(ctx, target)
		if err != nil {
			return "", fmt.Errorf("--overlay: the commit %s starts from: %w", target, err)
		}
		t := overlay.Target{Repo: target, Dir: targetDirs[i], Base: base, Project: p.RepoFor(target)}
		if t.Project == nil {
			fmt.Fprintf(os.Stderr, "warning: %s isn't in %s's %s: the task gets no notes for it\n", target, repo, overlay.ProjectFile)
		} else {
			_, err := read(path.Join("repos", t.Project.Name, overlay.NotesFile))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return "", fmt.Errorf("--overlay %s: %w", repo, err)
			}
			t.NoRepoNotes = err != nil
			changed := func(sha string) ([]string, error) { return src.Changed(ctx, target, sha, base) }
			if t.Stale, err = t.Project.Stale(read, changed); err != nil {
				return "", fmt.Errorf("--overlay %s: %w", repo, err)
			}
		}
		ts = append(ts, t)
	}
	return overlay.Prompt(repo, dir, ts), nil
}

// claudeBootstrap is --bootstrap: the overlay's first notes.
var claudeBootstrap bool

// overlayBootstrapPrompt is overlayPrompt for --bootstrap: the overlay
// must have no project.yaml yet, and a commit for the notes pull request
// to start from.
func overlayBootstrapPrompt(ctx context.Context, src overlaySource, repo, dir string, targets, targetDirs []string) (string, error) {
	_, err := src.File(ctx, repo, overlay.ProjectFile)
	if err == nil {
		return "", fmt.Errorf("--bootstrap: %s already has a %s: run tasks on it with --overlay, or edit it by hand", repo, overlay.ProjectFile)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("--overlay %s: %w", repo, err)
	}
	if _, _, err := src.Head(ctx, repo); err != nil {
		return "", fmt.Errorf("--bootstrap: %s needs a commit for the notes pull request to start from (push one, a README will do): %w", repo, err)
	}
	ts := make([]overlay.Target, len(targets))
	for i, target := range targets {
		_, base, err := src.Head(ctx, target)
		if err != nil {
			return "", fmt.Errorf("--overlay: the commit %s starts from: %w", target, err)
		}
		ts[i] = overlay.Target{Repo: target, Dir: targetDirs[i], Base: base}
	}
	return overlay.BootstrapPrompt(repo, dir, ts), nil
}

func init() {
	claudeCmd.Flags().BoolVar(&claudeBootstrap, "bootstrap", false, "with --overlay: write the overlay repository's first notes (project.yaml, AGENTS.md files) from the code, in a pull request of its own; --task adds guidance")
	claudeCmd.Flags().StringVar(&claudeOverlay, "overlay", "", "with --task or --issue: the project's overlay repository (owner/name), its notes for agents; cloned beside the repositories on the same branch, its notes named in the task, and what the run learns opened as a pull request of its own")
}
