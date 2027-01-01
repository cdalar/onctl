// Package update finds onctl's latest release on GitHub, tells whether a
// build is older, and installs a release over the running binary.
//
// It reads releases as scripts/release-build.sh publishes them, the same
// layout docs/static/get.sh installs from:
//
//	onctl-<os>-<arch>.tar.gz   (.zip on windows) holding onctl(.exe)
//	checksums.txt              sha256sum's format, one line per archive
//
// Without GitHub, ImageEnv names an image to read them from instead, as
// scripts/release-image.sh pushes it.
package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/cdalar/onctl/internal/ui"
)

// Where releases are looked up and downloaded from; tests point them at a
// fake server.
var (
	APIURL      = "https://api.github.com/repos/cdalar/onctl/releases/latest"
	EdgeURL     = "https://api.github.com/repos/cdalar/onctl/releases/tags/" + EdgeTag
	DownloadURL = "https://github.com/cdalar/onctl/releases/download"
)

// EdgeTag is the rolling prerelease .github/workflows/edge.yml rebuilds
// from the tip of main on every push.
const EdgeTag = "edge"

// ImageEnv names the image releases are read from instead of GitHub: Docker
// Hub's cdalar/onctl, or a mirror of it. Not a setting in onctl.yaml: that
// can come with a cloned repository, which must not choose the binary
// `onctl update` installs.
const ImageEnv = "ONCTL_UPDATE_IMAGE"

func image() string { return strings.TrimSpace(os.Getenv(ImageEnv)) }

// maxArchive caps a download: a release archive is about 30 MB.
const maxArchive = 256 << 20

// reRelease is a published release's tag. GitHub's /releases/latest already
// skips prereleases; this also keeps the rolling edge tag and any rc out.
var reRelease = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

// reBuild is a build's Version as scripts/release-build.sh stamps it: the
// tag (or the next patch with -edge) and the commit, v0.1.36-1348e0b.
var reBuild = regexp.MustCompile(`^(v\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)-[0-9a-f]{7}$`)

// ReleaseVersion is the release part of a build's Version, without the
// commit: v0.1.36-1348e0b is v0.1.36, v0.1.37-edge-1348e0b is
// v0.1.37-edge. ok is false for builds that carry no release version
// (make build, plain go build), which can't be compared with releases.
func ReleaseVersion(build string) (version string, ok bool) {
	m := reBuild.FindStringSubmatch(build)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// Newer reports whether release (vX.Y.Z) is newer than current, a
// ReleaseVersion. A prerelease such as v0.1.37-edge is older than v0.1.37
// and newer than v0.1.36.
func Newer(release, current string) bool {
	r, _, okR := parse(release)
	c, pre, okC := parse(current)
	if !okR || !okC {
		return false
	}
	for i := range r {
		if r[i] != c[i] {
			return r[i] > c[i]
		}
	}
	return pre
}

func parse(v string) (n [3]int, prerelease bool, ok bool) {
	v, _, prerelease = strings.Cut(strings.TrimPrefix(v, "v"), "-")
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return n, false, false
	}
	for i, p := range parts {
		x, err := strconv.Atoi(p)
		if err != nil {
			return n, false, false
		}
		n[i] = x
	}
	return n, prerelease, true
}

// Latest is the tag of onctl's latest release. GITHUB_TOKEN, when set,
// lifts GitHub's anonymous rate limit. With ImageEnv set, the image says.
func Latest(ctx context.Context, client *http.Client) (string, error) {
	if repo := image(); repo != "" {
		return latestFromImage(ctx, client, repo)
	}
	release, err := githubRelease(ctx, client, APIURL)
	if err != nil {
		return "", err
	}
	if !reRelease.MatchString(release.TagName) {
		return "", fmt.Errorf("latest release %q is not a vX.Y.Z tag", release.TagName)
	}
	return release.TagName, nil
}

// reEdgeCommit is the commit edge.yml writes into the edge release's
// notes: "Automated, unsigned build of main @ <sha>". The notes are edited
// after the assets are uploaded, so they name the commit the assets were
// built from; the edge tag is moved before, and can run ahead of them.
var reEdgeCommit = regexp.MustCompile(`main @ ([0-9a-f]{40})`)

var reCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

// EdgeCommit is the commit the edge build was built from. With ImageEnv
// set, the image's :edge says, through its revision label; "" when it
// carries none.
func EdgeCommit(ctx context.Context, client *http.Client) (string, error) {
	if repo := image(); repo != "" {
		return edgeFromImage(ctx, client, repo)
	}
	release, err := githubRelease(ctx, client, EdgeURL)
	if err != nil {
		return "", err
	}
	m := reEdgeCommit.FindStringSubmatch(release.Body)
	if m == nil {
		return "", errors.New("the edge release's notes name no commit")
	}
	return m[1], nil
}

var reShortCommit = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// EdgeCommitTag is the image tag of commit's edge build, edge-<7 hex>, as
// edge.yml pushes it beside :edge. Unlike :edge it never moves, so a
// mirror's cache can't serve an older build under it.
func EdgeCommitTag(commit string) (string, error) {
	if !reShortCommit.MatchString(commit) {
		return "", fmt.Errorf("%q is not a commit: give at least 7 hex digits, as in v0.1.45-edge-a09b30c", commit)
	}
	return EdgeTag + "-" + commit[:7], nil
}

// Commit is the short commit a build's Version ends in: v0.1.37-edge-1348e0b
// is 1348e0b. ok is false for builds that carry none.
func Commit(build string) (commit string, ok bool) {
	if _, ok := ReleaseVersion(build); !ok {
		return "", false
	}
	return build[len(build)-7:], true
}

type githubReleaseJSON struct {
	TagName string `json:"tag_name"`
	Body    string `json:"body"`
}

// githubRelease reads a release from GitHub's API. GITHUB_TOKEN, when set,
// lifts GitHub's anonymous rate limit.
func githubRelease(ctx context.Context, client *http.Client, url string) (githubReleaseJSON, error) {
	var release githubReleaseJSON
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return release, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if token := os.Getenv("GITHUB_TOKEN"); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return release, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return release, fmt.Errorf("GitHub answered %s", resp.Status)
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&release)
	return release, err
}

// archiveName and binName are this platform's release archive and the
// binary inside it.
func archiveName() string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf("onctl-%s-%s.zip", runtime.GOOS, runtime.GOARCH)
	}
	return fmt.Sprintf("onctl-%s-%s.tar.gz", runtime.GOOS, runtime.GOARCH)
}

func binName() string {
	if runtime.GOOS == "windows" {
		return "onctl.exe"
	}
	return "onctl"
}

// Install replaces the binary at exe with release tag's, once its archive
// matches the release's checksums.txt, or, with ImageEnv set, once the
// image's layer matches its digest. exe is left as it was on any error.
func Install(ctx context.Context, client *http.Client, tag, exe string) error {
	if repo := image(); repo != "" {
		bin, err := binaryFromImage(ctx, client, repo, tag)
		if err != nil {
			return err
		}
		return replace(exe, bin)
	}
	archive := archiveName()
	sums, err := download(ctx, client, DownloadURL+"/"+tag+"/checksums.txt", 1<<20, "")
	if err != nil {
		return fmt.Errorf("checksums.txt: %w", err)
	}
	want := ""
	for line := range strings.SplitSeq(string(sums), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[1] == archive {
			want = f[0]
		}
	}
	if want == "" {
		return fmt.Errorf("%s has no %s for this OS and architecture", tag, archive)
	}
	data, err := download(ctx, client, DownloadURL+"/"+tag+"/"+archive, maxArchive, "onctl "+tag)
	if err != nil {
		return fmt.Errorf("%s: %w", archive, err)
	}
	if got := sha256.Sum256(data); hex.EncodeToString(got[:]) != want {
		return fmt.Errorf("%s does not match checksums.txt", archive)
	}
	bin, err := extract(data)
	if err != nil {
		return fmt.Errorf("%s: %w", archive, err)
	}
	return replace(exe, bin)
}

// download is url's body, at most limit bytes of it. With a name, a person
// at a terminal sees a progress bar called that.
func download(ctx context.Context, client *http.Client, url string, limit int64, name string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download answered %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(progress(resp.Body, name, resp.ContentLength), limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("download is larger than expected")
	}
	return data, nil
}

// progress is r with a progress bar called name, for a person at a
// terminal. A script or a log gets nothing: onctl update says what it is
// doing in a line before and a line after.
func progress(r io.Reader, name string, total int64) io.Reader {
	if name == "" || !ui.ProgressBar() {
		return r
	}
	return ui.NewDownload(r, name, total)
}

var errNoBinary = fmt.Errorf("no %s in the archive", binName())

// extract is the onctl binary from a release archive.
func extract(data []byte) ([]byte, error) {
	if runtime.GOOS == "windows" {
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, err
		}
		for _, f := range zr.File {
			if f.Name == binName() {
				rc, err := f.Open()
				if err != nil {
					return nil, err
				}
				defer func() { _ = rc.Close() }()
				return io.ReadAll(io.LimitReader(rc, maxArchive))
			}
		}
		return nil, errNoBinary
	}
	return extractTarGz(data)
}

// extractTarGz is the onctl binary from a release's .tar.gz or an image's
// layer. In a Windows image's layer it is Files/onctl.exe.
func extractTarGz(data []byte) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil, errNoBinary
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeReg && strings.TrimPrefix(h.Name, "Files/") == binName() {
			return io.ReadAll(io.LimitReader(tr, maxArchive))
		}
	}
}

// replace swaps exe for bin: written beside it, then renamed over it, so
// exe is either the old binary or the new one, never half of either.
// Windows can't rename over a running binary but can rename it away.
func replace(exe string, bin []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(exe), ".onctl-update-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(bin); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		old := exe + ".old"
		_ = os.Remove(old)
		if err := os.Rename(exe, old); err != nil {
			return err
		}
		if err := os.Rename(tmp.Name(), exe); err != nil {
			_ = os.Rename(old, exe)
			return err
		}
		return nil
	}
	return os.Rename(tmp.Name(), exe)
}

// checkEvery is how often Check asks GitHub; in between it answers from
// its state file.
const checkEvery = 24 * time.Hour

type state struct {
	CheckedAt time.Time `json:"checked_at"`
	Latest    string    `json:"latest"`
}

// Check returns the latest release when it is newer than current (a
// ReleaseVersion), else "". It asks GitHub at most once a day, keeping the
// answer in stateFile.
func Check(ctx context.Context, client *http.Client, stateFile, current string, now time.Time) (string, error) {
	var s state
	if data, err := os.ReadFile(stateFile); err == nil {
		_ = json.Unmarshal(data, &s)
	}
	if s.Latest == "" || now.Sub(s.CheckedAt) >= checkEvery || now.Before(s.CheckedAt) {
		latest, err := Latest(ctx, client)
		if err != nil {
			return "", err
		}
		s = state{CheckedAt: now, Latest: latest}
		if data, err := json.Marshal(s); err == nil {
			_ = os.MkdirAll(filepath.Dir(stateFile), 0o755)
			_ = os.WriteFile(stateFile, data, 0o644)
		}
	}
	if Newer(s.Latest, current) {
		return s.Latest, nil
	}
	return "", nil
}
