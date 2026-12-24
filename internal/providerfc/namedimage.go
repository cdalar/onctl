package providerfc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/klauspost/compress/zstd"
	"golang.org/x/term"
)

// ResolveNamedImage returns cacheDir's <name>.ext4, downloading it from
// the image catalog the first time. A file already there is used as it
// is, without asking the catalog: it is where an offline bundle puts its
// images, for a host that can't reach one. Deleting it gets the version
// published now.
func (DebugfsRootfsPreparer) ResolveNamedImage(name, cacheDir string) (string, error) {
	image := filepath.Join(cacheDir, name+".ext4")
	if _, err := os.Stat(image); err == nil {
		return image, nil
	}
	ctx := context.Background()
	img, err := CatalogLister{BaseURL: CatalogURL()}.Image(ctx, name)
	if err != nil {
		return "", err
	}
	if img.Kind != "rootfs" {
		return "", fmt.Errorf("%s is a %s, not a root filesystem to boot", name, img.Kind)
	}
	if err := os.MkdirAll(cacheDir, 0755); err != nil {
		return "", err
	}
	unlock, err := lockPath(image)
	if err != nil {
		return "", err
	}
	defer unlock()
	// Another create may have downloaded it while this one waited for the lock.
	if _, err := os.Stat(image); err == nil {
		return image, nil
	}
	if err := downloadImage(ctx, name, img, image); err != nil {
		return "", fmt.Errorf("downloading %s: %w", img.URL, err)
	}
	return image, nil
}

// downloadImage unpacks img to dst through a temporary file, so dst only
// ever exists whole and with the catalog's checksum. The temporary file's
// name is fixed: what an interrupted download leaves is overwritten by the
// next one (the caller holds dst's lock).
func downloadImage(ctx context.Context, name string, img CatalogImage, dst string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, img.URL, nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s", res.Status)
	}
	zr, err := zstd.NewReader(&downloadProgress{r: res.Body, out: os.Stderr, name: name, total: res.ContentLength, bar: progressBar(os.Stderr, os.Stdout, os.Getenv)})
	if err != nil {
		return err
	}
	defer zr.Close()

	tmp := dst + ".downloading"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close(); _ = os.Remove(tmp) }()
	h := sha256.New()
	if err := CopySparse(f, io.TeeReader(zr, h)); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != img.SHA256 {
		return fmt.Errorf("wrong checksum: SHA-256 %s, not %s", got, img.SHA256)
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// downloadProgress reports a download. On a terminal it is one line with
// a bar, redrawn in place and replaced by a "Downloaded" line at the end.
// Elsewhere (a log, a pipe) it is the start and every fifth of it, a line
// each. Every write ends its line: `onctl create`'s spinner is running on
// the line below, and redraws itself there.
type downloadProgress struct {
	r           io.Reader
	out         io.Writer
	name        string
	total, read int64
	next        int64 // the percentage to report next
	bar         bool  // out is a terminal wide enough for the bar
	drawn       bool  // the bar's line is there, above the cursor
}

// barCells is how wide the bar is; a line with it fits in barMinColumns.
const (
	barCells      = 24
	barMinColumns = 70
)

// StderrForwardedEnv is set, to anything, for a child whose stderr is a
// pipe that its parent copies to the terminal as it comes: the tui's
// children, whose stderr it also keeps to say why one failed.
const StderrForwardedEnv = "ONCTL_STDERR_FORWARDED"

// progressBar reports whether what is written to stderr lands on a
// terminal the bar's line fits on without wrapping, which redrawing it in
// place depends on. Under the tui stderr is a pipe to that terminal, whose
// width stdout knows.
func progressBar(stderr, stdout *os.File, getenv func(string) string) bool {
	f := stderr
	if !term.IsTerminal(int(f.Fd())) {
		if getenv(StderrForwardedEnv) == "" {
			return false
		}
		f = stdout
	}
	if !term.IsTerminal(int(f.Fd())) {
		return false
	}
	width, _, err := term.GetSize(int(f.Fd()))
	return err == nil && width >= barMinColumns
}

func (p *downloadProgress) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.read += int64(n)
	if p.total <= 0 || p.read*100/p.total < p.next {
		return n, err
	}
	pct := p.read * 100 / p.total
	if !p.bar {
		_, _ = fmt.Fprintf(p.out, "\r\033[KDownloading %s (%s): %d%%\n", p.name, formatMiB(p.total), pct)
		p.next = pct - pct%20 + 20
		return n, err
	}
	// The first line takes the spinner's; later ones go back up to it.
	up := ""
	if p.drawn {
		up = "\033[1A"
	}
	p.drawn, p.next = true, pct+1
	line := fmt.Sprintf("\033[32m✔\033[0m Downloaded %s (%s)", p.name, formatMiB(p.total))
	if pct < 100 {
		filled := int(pct) * barCells / 100
		line = fmt.Sprintf("  Downloading %s \033[32m%s\033[2m%s\033[0m %3d%%  %s of %s", p.name,
			strings.Repeat("█", filled), strings.Repeat("░", barCells-filled), pct, formatMiB(p.read), formatMiB(p.total))
	}
	_, _ = fmt.Fprintf(p.out, "%s\r\033[K%s\n", up, line)
	return n, err
}
