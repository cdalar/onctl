package run

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// CopyProject puts dir on the box at the same absolute path, as a
// gzipped tar streamed over ssh into `tar -x` there.
//
// In a git repository the files are what git itself considers part of
// the project -- `git ls-files --cached --others --exclude-standard`:
// tracked files as they are now (uncommitted changes included) and
// untracked ones that aren't ignored -- plus .git, so the box has the
// history, branches and remotes. Nothing is translated, so ignore rules
// mean exactly what they mean to git. Outside a repository it's the
// whole directory. uploads shows its progress; progress gets the line
// saying it's done.
func CopyProject(ctx context.Context, box *SSH, dir string, progress io.Writer, uploads Uploads) error {
	files, size, err := ProjectCopy(dir)
	if err != nil {
		return err
	}
	var up Upload
	if uploads != nil {
		up = uploads("Copying "+dir, size)
	}
	if err := StreamTar(ctx, box, "mkdir -p "+ShellQuote(dir)+" && tar -xzf - -C "+ShellQuote(dir), up,
		func(tw *tar.Writer) error { return AddFiles(tw, dir, files) }); err != nil {
		return err
	}
	say(progress, "Copied %s to %s (%d files, %s).", dir, box.Name, len(files), FormatBytes(size))
	return nil
}

// CheckCopy checks, before anything is sent, that the project in dir can
// go to the box. A git repository with an origin is cloned there, so
// there's nothing to check. Anything else is copied, and mustn't be over
// MaxProjectCopy -- and a directory that isn't a git repository at all
// is refused outright, before walking it (a folder of repositories or a
// home directory takes a while just to count), unless force says to copy
// it whole anyway.
func CheckCopy(dir string, force bool) error {
	if CloneURL(dir) != "" {
		return nil
	}
	if exec.Command("git", "-C", dir, "rev-parse", "--git-dir").Run() != nil && !force {
		return fmt.Errorf("%s isn't a git repository\n"+
			"run %s in a project's directory, or use --repo owner/name\n"+
			"or pass --force to copy all of it to the box anyway", dir, CLI.Command)
	}
	_, _, err := ProjectCopy(dir)
	return err
}

// MaxProjectCopy is the most a project copy sends. A directory past it is
// almost never one project but a folder of them, or a home directory --
// everything in it, node_modules and all, since it isn't a repository
// whose ignore rules could leave things out -- and copying it takes long
// enough to look hung.
const MaxProjectCopy = 1 << 30

// ProjectCopy is what CopyProject sends for dir: its files and their
// total size, or an error when that's over MaxProjectCopy.
func ProjectCopy(dir string) ([]string, int64, error) {
	files, err := projectFiles(dir)
	if err != nil {
		return nil, 0, err
	}
	var size int64
	for _, rel := range files {
		if st, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel))); err == nil && st.Mode().IsRegular() {
			size += st.Size()
		}
	}
	if size > MaxProjectCopy {
		return nil, 0, fmt.Errorf("%s is too big to copy to the box (over %s)\n"+
			"run %s in the project's own directory, or use --repo owner/name",
			dir, FormatBytes(MaxProjectCopy), CLI.Command)
	}
	return files, size, nil
}

// projectFiles lists dir's files to copy, as slash-separated paths
// relative to it, sorted.
func projectFiles(dir string) ([]string, error) {
	out, err := exec.Command("git", "-C", dir, "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		// Not a repository: everything.
		return walkFiles(dir, "")
	}
	seen := map[string]bool{}
	var files []string
	add := func(rel string) {
		if rel != "" && !seen[rel] {
			seen[rel] = true
			files = append(files, rel)
		}
	}
	for _, rel := range strings.Split(string(out), "\x00") {
		if rel == "" {
			continue
		}
		st, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))
		switch {
		case err != nil:
			// Deleted in the working tree but not yet in the index: the
			// box gets the working tree, so it's gone there too.
			continue
		case st.IsDir():
			// A submodule: its whole checkout.
			sub, err := walkFiles(dir, rel)
			if err != nil {
				return nil, err
			}
			for _, s := range sub {
				add(s)
			}
		default:
			add(rel)
		}
	}
	gitFiles, err := walkFiles(dir, ".git")
	if err != nil {
		return nil, err
	}
	for _, f := range gitFiles {
		add(f)
	}
	sort.Strings(files)
	return files, nil
}

// walkFiles lists every file and symlink under dir/sub (sub "" for dir
// itself), relative to dir, skipping macOS's .DS_Store.
func walkFiles(dir, sub string) ([]string, error) {
	var files []string
	root := filepath.Join(dir, filepath.FromSlash(sub))
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() || d.Name() == ".DS_Store" {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	return files, err
}

// AddFiles writes files (relative to dir) into tw: regular files with
// their contents and modes, symlinks as links, owned by root on the box.
// Parent directories are created by tar -x as it goes.
func AddFiles(tw *tar.Writer, dir string, files []string) error {
	for _, rel := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		st, err := os.Lstat(full)
		if err != nil {
			continue // gone since it was listed
		}
		link := ""
		if st.Mode()&fs.ModeSymlink != 0 {
			if link, err = os.Readlink(full); err != nil {
				return err
			}
		} else if !st.Mode().IsRegular() {
			continue // sockets, fifos: nothing to copy
		}
		hdr, err := tar.FileInfoHeader(st, link)
		if err != nil {
			return err
		}
		hdr.Name = rel
		hdr.Uid, hdr.Gid, hdr.Uname, hdr.Gname = 0, 0, "root", "root"
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if st.Mode().IsRegular() {
			f, err := os.Open(full)
			if err != nil {
				return err
			}
			_, err = io.Copy(tw, f)
			_ = f.Close()
			if err != nil {
				return fmt.Errorf("%s: %w", rel, err)
			}
		}
	}
	return nil
}

// StreamTar runs remote on the box with a gzipped tar, written by fill,
// as its stdin -- counted by up as it's written, unless nil. The pipe to
// ssh doesn't buffer, so what's written is what's been sent.
func StreamTar(ctx context.Context, box *SSH, remote string, up Upload, fill func(*tar.Writer) error) error {
	pr, pw := io.Pipe()
	go func() {
		gz := gzip.NewWriter(pw)
		var w io.Writer = gz
		if up != nil {
			w = io.MultiWriter(gz, up)
		}
		tw := tar.NewWriter(w)
		err := fill(tw)
		if err == nil {
			err = tw.Close()
		}
		if err == nil {
			err = gz.Close()
		}
		pw.CloseWithError(err)
	}()
	err := box.Run(ctx, remote, pr)
	_ = pr.Close()
	if up != nil {
		up.Finish(err == nil)
	}
	return err
}

// claudeConfigEntries are the parts of ~/.claude that shape how Claude
// works and mean the same thing on the box. Not credentials, history,
// projects/ or plugins: those are this machine's.
var claudeConfigEntries = []string{"CLAUDE.md", "agents", "skills", "commands"}

// claudeSettingsDropped are the settings.json keys that point at this
// machine -- programs to run, plugins installed here -- or hold its
// secrets (env), so they'd break or leak on the box.
var claudeSettingsDropped = []string{
	"hooks", "statusLine", "apiKeyHelper", "awsAuthRefresh", "awsCredentialExport",
	"otelHeadersHelper", "enabledPlugins", "extraKnownMarketplaces", "env",
}

// CopyClaudeConfig copies the user-level Claude configuration to the
// box's ~/.claude, every time, so the box follows edits made here: the
// claudeConfigEntries (less this machine's build output), the files
// CLAUDE.md @imports, and settings.json less what points at this
// machine. progress gets the warnings and the line saying what went;
// uploads shows its progress.
func CopyClaudeConfig(ctx context.Context, box *SSH, progress io.Writer, uploads Uploads) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	src := filepath.Join(home, ".claude")
	files, size, rules, warnings, err := configFilesWithImports(src, home)
	if err != nil {
		return err
	}
	for _, w := range warnings {
		say(progress, "warning: %s", w)
	}
	settings, err := boxSettings(filepath.Join(src, "settings.json"))
	if err != nil {
		return err
	}
	total := size + int64(len(settings))
	var up Upload
	if uploads != nil {
		up = uploads("Copying your Claude configuration", total)
	}
	err = StreamTar(ctx, box, "mkdir -p ~/.claude && tar -xzf - -C ~/.claude", up, func(tw *tar.Writer) error {
		if err := AddFiles(tw, src, files); err != nil {
			return err
		}
		hdr := &tar.Header{Name: "settings.json", Mode: 0o644, Size: int64(len(settings)), Typeflag: tar.TypeReg, Uname: "root", Gname: "root"}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err := tw.Write(settings)
		return err
	})
	if err == nil {
		what := FormatBytes(total)
		if len(rules) > 0 {
			what = strings.Join(rules, ", ") + "; " + what
		}
		say(progress, "Copied your Claude configuration (%s).", what)
	}
	return err
}

// configSkippedDirs are directories under claudeConfigEntries that are
// this machine's build output or history, not configuration: a skill's
// node_modules or checkout can be hundreds of MB, and uploading it every
// run is what made starting slow.
var configSkippedDirs = map[string]bool{"node_modules": true, ".git": true}

// configFiles lists the files of claudeConfigEntries under src, relative
// to it, without configSkippedDirs or .DS_Store, and their total size.
func configFiles(src string) ([]string, int64, error) {
	return ConfigFilesIn(src, claudeConfigEntries)
}

// ConfigFilesIn lists the files of the given entries of src, relative to
// it, without configSkippedDirs or .DS_Store, and their total size: what
// configFiles does for claudeConfigEntries, for another set (a harness).
func ConfigFilesIn(src string, entries []string) ([]string, int64, error) {
	var (
		files []string
		size  int64
	)
	for _, entry := range entries {
		err := filepath.WalkDir(filepath.Join(src, entry), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if d.IsDir() {
				if configSkippedDirs[d.Name()] {
					return fs.SkipDir
				}
				return nil
			}
			if d.Name() == ".DS_Store" {
				return nil
			}
			if info, err := d.Info(); err == nil {
				size += info.Size()
			}
			rel, err := filepath.Rel(src, p)
			if err != nil {
				return err
			}
			files = append(files, filepath.ToSlash(rel))
			return nil
		})
		if err != nil {
			return nil, 0, err
		}
	}
	return files, size, nil
}

// boxSettings is settings.json without claudeSettingsDropped, with the
// box's own hooks (ClaudeStatusHooks, which say what Claude is doing) and
// no question about running with permissions off.
func boxSettings(p string) ([]byte, error) {
	settings := map[string]json.RawMessage{}
	data, err := os.ReadFile(p)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		if err := json.Unmarshal(data, &settings); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
	}
	for _, k := range claudeSettingsDropped {
		delete(settings, k)
	}
	settings["hooks"] = ClaudeStatusHooks()
	// Every session runs with permissions off (Agent.NoAsk): without this
	// Claude first asks to confirm that, and "No, exit" is its default.
	settings["skipDangerousModePermissionPrompt"] = json.RawMessage("true")
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(settings); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// sessionIDPattern is what a Claude Code session ID looks like (a UUID),
// checked before it goes into a path or a glob.
var sessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{7,63}$`)

// claudeProjectKey is the directory name Claude Code keeps a project's
// sessions under in ~/.claude/projects: its absolute path with every
// character but letters and digits turned into "-"
// (/Users/me/.src/app -> -Users-me--src-app). The project has the same
// path on the box, so the box's Claude looks for its sessions under the
// same key.
func claudeProjectKey(dir string) string {
	return projectKeyUnsafe.ReplaceAllString(dir, "-")
}

var projectKeyUnsafe = regexp.MustCompile(`[^A-Za-z0-9]`)

// FindTranscript locates session id's transcript under projects (the
// local ~/.claude/projects), whichever project key it's under -- a
// session started in a subdirectory has its own -- the newest if more
// than one.
func FindTranscript(projects, id string) (string, error) {
	if !sessionIDPattern.MatchString(id) {
		return "", fmt.Errorf("%q isn't a Claude Code session ID", id)
	}
	matches, err := filepath.Glob(filepath.Join(projects, "*", id+".jsonl"))
	if err != nil {
		return "", err
	}
	if len(matches) == 0 {
		return "", fmt.Errorf("no transcript for session %s under %s", id, projects)
	}
	sort.Slice(matches, func(i, j int) bool {
		a, _ := os.Stat(matches[i])
		b, _ := os.Stat(matches[j])
		return a != nil && b != nil && a.ModTime().After(b.ModTime())
	})
	return matches[0], nil
}

// CopyTranscript copies session id's transcript (jsonl, from
// FindTranscript) -- and its directory of
// subagent transcripts and saved tool results, when it has one -- into
// the box's ~/.claude/projects under the project's key there, so
// `claude --resume <id>` on the box picks the conversation up. The
// session's local rewind checkpoints don't come along.
func CopyTranscript(ctx context.Context, box *SSH, dir, jsonl, id string, progress io.Writer) error {
	src := filepath.Dir(jsonl)
	files := []string{id + ".jsonl"}
	sub, err := walkFiles(src, id)
	if err != nil {
		return err
	}
	files = append(files, sub...)
	key := claudeProjectKey(dir)
	say(progress, "Copying this session (%s) to %s...", id, box.Name)
	return StreamTar(ctx, box, "mkdir -p ~/.claude/projects/"+ShellQuote(key)+" && tar -xzf - -C ~/.claude/projects/"+ShellQuote(key), nil,
		func(tw *tar.Writer) error { return AddFiles(tw, src, files) })
}

// CloneURL is where the box clones the project from: its origin, with a
// GitHub one as https so the box's credential helper (forwarded or
// stored token) serves it -- or "" for a repository without an origin,
// or no repository, which is copied instead.
func CloneURL(dir string) string {
	if repo := GitHubRepo(dir); repo != "" {
		return "https://github.com/" + repo + ".git"
	}
	out, err := exec.Command("git", "-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// CloneScript clones url's default branch into dir and branches -- or
// fails if dir is already there, rather than cloning into it. The
// clone fetches one branch, but maps them all, so a later fetch sees the
// rest. GIT_TERMINAL_PROMPT=0 makes a repository GitHub answers 401 for
// (a private one, or a mistyped name) fail at once instead of waiting
// for a username nobody can type.
func CloneScript(url, dir, branch string) string {
	d := ShellQuote(dir)
	return `set -e
[ ! -e ` + d + ` ] || { echo "` + dir + ` already exists on this box" >&2; exit 1; }
mkdir -p "$(dirname ` + d + `)"
GIT_TERMINAL_PROMPT=0 git clone -q --single-branch ` + ShellQuote(url) + ` ` + d + `
git -C ` + d + ` config remote.origin.fetch '+refs/heads/*:refs/remotes/origin/*'
git -C ` + d + ` checkout -q -b ` + ShellQuote(branch)
}

// ProjectRepo is the project's repository as ParseRepo returns it, from
// its origin: GitHubRepo's owner/name, or an Azure DevOps repository's
// URL -- or "" for neither.
func ProjectRepo(dir string) string {
	if repo := GitHubRepo(dir); repo != "" {
		return repo
	}
	out, err := exec.Command("git", "-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return ""
	}
	if repo, err := parseAzureDevOps(strings.TrimSpace(string(out))); err == nil {
		return repo
	}
	return ""
}

// GitHubRepo is the project's GitHub repository as owner/name, from its
// origin, or "" -- only for telling the user what to scope a token to.
func GitHubRepo(dir string) string {
	out, err := exec.Command("git", "-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return ""
	}
	url := strings.TrimSpace(string(out))
	for _, prefix := range []string{"git@github.com:", "ssh://git@github.com/", "https://github.com/"} {
		if rest, ok := strings.CutPrefix(url, prefix); ok {
			return strings.TrimSuffix(rest, ".git")
		}
	}
	return ""
}
