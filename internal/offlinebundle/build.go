package offlinebundle

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cdalar/onctl/internal/providerfc"
	"github.com/cdalar/onctl/pkg/harness"
	"github.com/klauspost/compress/zstd"
)

// Arch is the only machine a bundle can be made for: the image catalog has
// no others.
const Arch = "x86_64"

// Firecracker is pinned: a new version is tried with the images first.
const (
	firecrackerVersion = "v1.18.0"
	firecrackerSHA256  = "1ac8eec866dd5eea14efecf6323e22b23eea24054545338a5b34bc5bca6623cd"
)

// sandbox-proxy is pinned too: onctl writes policies in its format.
const (
	sandboxProxyVersion = "v0.1.2"
	sandboxProxySHA256  = "6c693a4b984dabb523b00132d2e456808d02992057a27d6cd26e992c6e5b066a"
)

const kernelImage = "boxctl-kernel"

// Sources are where a bundle's parts are downloaded from.
type Sources struct {
	Catalog            string // the image catalog
	Firecracker        string // the release tarball
	FirecrackerSHA256  string
	SandboxProxy       string // the release tarball
	SandboxProxySHA256 string
	Releases           string // onctl's releases; <Releases>/<tag>/<asset>
}

// DefaultSources are the public ones.
func DefaultSources() Sources {
	return Sources{
		Catalog:            providerfc.PublicCatalogURL,
		Firecracker:        "https://github.com/firecracker-microvm/firecracker/releases/download/" + firecrackerVersion + "/firecracker-" + firecrackerVersion + "-" + Arch + ".tgz",
		FirecrackerSHA256:  firecrackerSHA256,
		SandboxProxy:       "https://github.com/cdalar/sandbox-proxy/releases/download/" + sandboxProxyVersion + "/sandbox-proxy-linux-amd64.tar.gz",
		SandboxProxySHA256: sandboxProxySHA256,
		Releases:           "https://github.com/cdalar/onctl/releases/download",
	}
}

// BuildOptions says what goes in a bundle.
type BuildOptions struct {
	Out     string
	Sources Sources
	// Images are catalog names; the first is what boxes boot by default.
	Images []string
	// Onctl is a Linux onctl to put in the bundle; empty downloads
	// OnctlRelease's.
	Onctl        string
	OnctlRelease string // a release tag
	OnctlVersion string
	// SandboxProxy is a Linux sandbox-proxy to put in the bundle; empty
	// downloads the pinned release.
	SandboxProxy string
	// Agent is a coding agent's binary and AgentName its name in onctl's
	// cache; empty leaves it out.
	Agent, AgentName string
	// Harnesses says which harness repository to include; its Cache isn't
	// used.
	Harnesses harness.Store
	Progress  io.Writer
}

// Build makes the bundle o.Out. Out appears only when it is complete.
func Build(ctx context.Context, o BuildOptions) (Manifest, error) {
	m := Manifest{Schema: schema, Arch: Arch, Onctl: o.OnctlVersion, Created: time.Now().UTC().Truncate(time.Second)}
	if len(o.Images) == 0 {
		return m, errors.New("no image to put in the bundle")
	}
	// What was given is checked before anything is downloaded.
	for _, bin := range []string{o.Onctl, o.SandboxProxy, o.Agent} {
		if bin == "" {
			continue
		}
		if err := checkLinuxBinary(bin); err != nil {
			return m, err
		}
	}
	work, err := os.MkdirTemp(filepath.Dir(o.Out), ".onctl-offline-*")
	if err != nil {
		return m, err
	}
	defer func() { _ = os.RemoveAll(work) }()
	say := func(format string, args ...any) { _, _ = fmt.Fprintf(o.Progress, format+"\n", args...) }

	onctl := o.Onctl
	if onctl == "" {
		say("Downloading onctl %s...", o.OnctlRelease)
		if onctl, err = downloadOnctl(ctx, o, work); err != nil {
			return m, fmt.Errorf("onctl %s: %w (give a Linux %s onctl with --onctl)", o.OnctlRelease, err, Arch)
		}
	}
	m.Files = append(m.Files, File{Name: "onctl", Kind: KindBinary, Version: o.OnctlVersion, path: onctl})

	say("Downloading Firecracker %s...", firecrackerVersion)
	tgz := filepath.Join(work, "firecracker.tgz")
	if err := download(ctx, o.Sources.Firecracker, tgz, o.Sources.FirecrackerSHA256); err != nil {
		return m, err
	}
	fc := filepath.Join(work, "firecracker")
	if err := extract(tgz, "release-"+firecrackerVersion+"-"+Arch+"/firecracker-"+firecrackerVersion+"-"+Arch, fc); err != nil {
		return m, err
	}
	m.Files = append(m.Files, File{Name: "firecracker", Kind: KindBinary, Version: firecrackerVersion, path: fc})

	proxy := File{Name: proxyName, Kind: KindBinary, path: o.SandboxProxy}
	if proxy.path == "" {
		say("Downloading sandbox-proxy %s...", sandboxProxyVersion)
		tgz := filepath.Join(work, "sandbox-proxy.tar.gz")
		if err := download(ctx, o.Sources.SandboxProxy, tgz, o.Sources.SandboxProxySHA256); err != nil {
			return m, err
		}
		proxy.Version, proxy.path = sandboxProxyVersion, filepath.Join(work, proxyName)
		if err := extract(tgz, proxyName, proxy.path); err != nil {
			return m, err
		}
	}
	m.Files = append(m.Files, proxy)
	if o.Agent != "" {
		m.Files = append(m.Files, File{Name: o.AgentName, Kind: KindAgent, path: o.Agent})
	}

	say("Downloading the harnesses...")
	harnesses := File{Name: "harnesses.tar", Kind: KindHarnesses, path: filepath.Join(work, "harnesses.tar")}
	if err := packHarnesses(ctx, o.Harnesses, filepath.Join(work, "harness-cache"), harnesses.path); err != nil {
		return m, err
	}
	m.Files = append(m.Files, harnesses)

	catalog := providerfc.CatalogLister{BaseURL: o.Sources.Catalog}
	for i, name := range append([]string{kernelImage}, o.Images...) {
		img, err := catalog.Image(ctx, name)
		if err != nil {
			return m, err
		}
		f := File{Name: name + ".ext4.zst", Kind: KindImage, Version: img.SHA256}
		wantKind := "rootfs"
		if i == 0 {
			f.Name, f.Kind, wantKind = name+".vmlinux.zst", KindKernel, "kernel"
		}
		if img.Kind != wantKind {
			return m, fmt.Errorf("%s is a %s, not a %s", name, img.Kind, wantKind)
		}
		if m.Has(f.Name) {
			continue // the same image named twice
		}
		say("Downloading %s...", name)
		f.path = filepath.Join(work, f.Name)
		if err := download(ctx, img.URL, f.path, ""); err != nil {
			return m, err
		}
		// The catalog's checksum is of the unpacked image.
		if err := checkUnpacked(f.path, img.SHA256); err != nil {
			return m, fmt.Errorf("%s: %w", img.URL, err)
		}
		m.Files = append(m.Files, f)
	}

	say("Compressing...")
	for i, f := range m.Files {
		if f.Name == "onctl" || (f.Kind != KindBinary && f.Kind != KindAgent) {
			continue
		}
		m.Files[i].Name, m.Files[i].path = f.Name+packed, filepath.Join(work, f.Name+packed)
		if err := pack(f.path, m.Files[i].path); err != nil {
			return m, fmt.Errorf("%s: %w", f.Name, err)
		}
	}

	say("Writing %s...", o.Out)
	out, err := os.Create(filepath.Join(work, "bundle.tar"))
	if err != nil {
		return m, err
	}
	err = write(out, m)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return m, err
	}
	return m, os.Rename(out.Name(), o.Out)
}

// packHarnesses fetches s's repository into the new cache dir, and puts
// that cache in a tarball at path.
func packHarnesses(ctx context.Context, s harness.Store, dir, path string) error {
	s.Cache = dir
	if err := s.Fetch(ctx); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	tw := tar.NewWriter(f)
	if err := tw.AddFS(os.DirFS(dir)); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return f.Close()
}

// downloadOnctl gets the release's Linux onctl, checked against the
// release's checksums.txt.
func downloadOnctl(ctx context.Context, o BuildOptions, work string) (string, error) {
	const asset = "onctl-linux-amd64.tar.gz"
	base := o.Sources.Releases + "/" + o.OnctlRelease + "/"
	sums := filepath.Join(work, "checksums.txt")
	if err := download(ctx, base+"checksums.txt", sums, ""); err != nil {
		return "", err
	}
	b, err := os.ReadFile(sums)
	if err != nil {
		return "", err
	}
	var want string
	for line := range strings.Lines(string(b)) {
		if f := strings.Fields(line); len(f) == 2 && f[1] == asset {
			want = f[0]
		}
	}
	if want == "" {
		return "", fmt.Errorf("%schecksums.txt doesn't list %s", base, asset)
	}
	tgz := filepath.Join(work, asset)
	if err := download(ctx, base+asset, tgz, want); err != nil {
		return "", err
	}
	bin := filepath.Join(work, "onctl")
	return bin, extract(tgz, "onctl", bin)
}

// download saves url to path, and checks its SHA-256 unless sum is empty.
func download(ctx context.Context, url, path, sum string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, res.Status)
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), res.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && sum != "" {
		err = checkSum(h.Sum(nil), sum)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", url, err)
	}
	return nil
}

// extract writes the file called name in the tarball tgz to path.
func extract(tgz, name, path string) error {
	in, err := os.Open(tgz)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	zr, err := gzip.NewReader(bufio.NewReader(in))
	if err != nil {
		return err
	}
	for tr := tar.NewReader(zr); ; {
		hdr, err := tr.Next()
		if err != nil {
			return fmt.Errorf("no %s in %s: %w", name, filepath.Base(tgz), err)
		}
		if strings.TrimPrefix(hdr.Name, "./") != name {
			continue
		}
		out, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, tr)
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		return err
	}
}

// pack writes the file at src to dst, zstd-compressed.
func pack(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer func() { _ = out.Close() }()
	zw, err := zstd.NewWriter(out)
	if err != nil {
		return err
	}
	if _, err := io.Copy(zw, in); err != nil {
		_ = zw.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return out.Close()
}

// checkUnpacked checks the SHA-256 of what the zstd file at path unpacks to.
func checkUnpacked(path, sum string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	zr, err := zstd.NewReader(f)
	if err != nil {
		return err
	}
	defer zr.Close()
	h := sha256.New()
	if _, err := io.Copy(h, zr); err != nil {
		return err
	}
	return checkSum(h.Sum(nil), sum)
}

// checkLinuxBinary refuses a binary the host couldn't run, such as the
// macOS build of it: that would otherwise show only on the air-gapped host.
func checkLinuxBinary(path string) error {
	f, err := elf.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return err
		}
		return fmt.Errorf("%s is not a Linux binary: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	if f.Machine != elf.EM_X86_64 {
		return fmt.Errorf("%s is for %s, the bundle is for %s", path, f.Machine, Arch)
	}
	return nil
}
