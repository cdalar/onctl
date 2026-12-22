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

	"github.com/klauspost/compress/zstd"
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
	zr, err := zstd.NewReader(&downloadProgress{r: res.Body, out: os.Stderr, name: name, total: res.ContentLength})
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

// downloadProgress reports a download's start and every fifth of it, a
// line each: `onctl create`'s spinner is running on the line below.
type downloadProgress struct {
	r           io.Reader
	out         io.Writer
	name        string
	total, read int64
	next        int64 // the percentage to report next
}

func (p *downloadProgress) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.read += int64(n)
	if p.total > 0 && p.read*100/p.total >= p.next {
		pct := p.read * 100 / p.total
		_, _ = fmt.Fprintf(p.out, "\r\033[KDownloading %s (%s): %d%%\n", p.name, formatMiB(p.total), pct)
		p.next = pct - pct%20 + 20
	}
	return n, err
}
