package offlinebundle

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cdalar/onctl/pkg/harness"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func zst(t *testing.T, b []byte) []byte {
	t.Helper()
	w, err := zstd.NewWriter(nil)
	require.NoError(t, err)
	return w.EncodeAll(b, nil)
}

func tgz(t *testing.T, name string, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(b))}))
	_, err := tw.Write(b)
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

// elfFile is a file with just an ELF header, for machine.
func elfFile(t *testing.T, machine elf.Machine, tail string) string {
	t.Helper()
	h := elf.Header64{Type: uint16(elf.ET_EXEC), Machine: uint16(machine), Version: 1, Ehsize: 64}
	copy(h.Ident[:], elf.ELFMAG)
	h.Ident[elf.EI_CLASS], h.Ident[elf.EI_DATA], h.Ident[elf.EI_VERSION] = byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), 1
	var buf bytes.Buffer
	require.NoError(t, binary.Write(&buf, binary.LittleEndian, h))
	buf.WriteString(tail)
	path := filepath.Join(t.TempDir(), "bin")
	require.NoError(t, os.WriteFile(path, buf.Bytes(), 0o755))
	return path
}

// image is mostly zeros with something after them, as a filesystem is.
var image = append(make([]byte, 300<<10), []byte("rootfs")...)

var harnessCommit = strings.Repeat("a", 40)

// testSources serves everything a build downloads; override replaces a path's body.
func testSources(t *testing.T, override map[string][]byte) Sources {
	t.Helper()
	fc := tgz(t, "release-"+firecrackerVersion+"-x86_64/firecracker-"+firecrackerVersion+"-x86_64", []byte("fc"))
	onctl := tgz(t, "onctl", []byte("released onctl"))
	proxy := tgz(t, "sandbox-proxy", []byte("released proxy"))
	manifest := func(name, kind, key string, b []byte) []byte {
		return fmt.Appendf(nil, `{"name":%q,"kind":%q,"status":"available","current":{"sha256":%q,"size_bytes":%d,"key":%q}}`, name, kind, sum(b), len(b), key)
	}
	files := map[string][]byte{
		"/fc.tgz":                          fc,
		"/proxy.tgz":                       proxy,
		"/rel/v1/onctl-linux-amd64.tar.gz": onctl,
		"/rel/v1/checksums.txt":            []byte(sum(onctl) + "  onctl-linux-amd64.tar.gz\n"),
		"/catalog/onctl-kernel.json":       manifest("onctl-kernel", "kernel", "k.zst", []byte("kernel")),
		"/catalog/claude-agent.json":       manifest("claude-agent", "rootfs", "c.zst", image),
		"/catalog/alpine.json":             manifest("alpine", "rootfs", "a.zst", []byte("alpine")),
		"/k.zst":                           zst(t, []byte("kernel")),
		"/c.zst":                           zst(t, image),
		"/a.zst":                           zst(t, []byte("alpine")),
		// The harness repository: the API's commit, and its tarball.
		"/repos/" + harness.DefaultRepo + "/commits/main":      []byte(harnessCommit),
		"/" + harness.DefaultRepo + "/tar.gz/" + harnessCommit: tgz(t, "repo-sha/pr-only/CLAUDE.md", []byte("open a PR")),
	}
	for k, v := range override {
		files[k] = v
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return Sources{Catalog: srv.URL, Firecracker: srv.URL + "/fc.tgz", FirecrackerSHA256: sum(fc), SandboxProxy: srv.URL + "/proxy.tgz", SandboxProxySHA256: sum(proxy), Releases: srv.URL + "/rel"}
}

func buildOptions(t *testing.T, override map[string][]byte) BuildOptions {
	src := testSources(t, override)
	return BuildOptions{
		Out: filepath.Join(t.TempDir(), "b.tar"), Sources: src, Harnesses: harness.Store{API: src.Catalog, Download: src.Catalog}, Images: []string{"claude-agent", "alpine"},
		OnctlRelease: "v1", OnctlVersion: "v1-abc",
		Agent: elfFile(t, elf.EM_X86_64, "agent"), AgentName: "opencode-9-x86_64", Progress: io.Discard,
	}
}

// host is an empty host whose systemctl starts a proxy that makes its CA.
func host(t *testing.T) (Installer, *[]string) {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "run/systemd/system"), 0o755))
	var ran []string
	return Installer{
		Root: root, AgentDir: filepath.Join(root, "root/.onctl/cache"), HarnessDir: filepath.Join(root, "root/.onctl/harness-cache"), Progress: io.Discard,
		LookPath: func(string) (string, error) { return "/bin/x", nil },
		Run: func(_ context.Context, name string, args ...string) error {
			ran = append(ran, name+" "+strings.Join(args, " "))
			if args[0] == "restart" {
				return os.WriteFile(root+proxyCA, []byte("ca"), 0o644)
			}
			return nil
		},
	}, &ran
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

// What is built where there is internet has to give a host without any
// everything onctl looks for, at the paths onctl looks in by default.
func TestBuildThenInstall(t *testing.T) {
	o := buildOptions(t, nil)
	_, err := Build(context.Background(), o)
	require.NoError(t, err)

	i, ran := host(t)
	_, err = i.Install(context.Background(), o.Out, "x86_64")
	require.NoError(t, err)

	assert.Equal(t, "released onctl", read(t, i.Root+"/usr/local/bin/onctl"))
	assert.Equal(t, "fc", read(t, i.Root+"/usr/local/bin/firecracker"))
	assert.Equal(t, "kernel", read(t, i.Root+"/opt/fc/images/vmlinux"))
	assert.Equal(t, string(image), read(t, i.Root+"/opt/fc/images/rootfs.ext4"), "the first image is the default one")
	assert.Equal(t, "alpine", read(t, i.Root+"/opt/fc/images/alpine.ext4"))
	assert.FileExists(t, i.AgentDir+"/opencode-9-x86_64")
	// An unattended run asks GitHub for its harness, which can't answer here.
	offline := harness.Store{Cache: i.HarnessDir, API: "http://127.0.0.1:1"}
	dir, _, err := offline.Resolve(context.Background(), "pr-only")
	require.NoError(t, err)
	assert.Equal(t, "open a PR", read(t, dir+"/CLAUDE.md"))
	assert.Equal(t, "released proxy", read(t, i.Root+"/usr/local/bin/sandbox-proxy"))
	info, err := os.Stat(i.Root + "/usr/local/bin/sandbox-proxy")
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), info.Mode().Perm())
	assert.Contains(t, *ran, "systemctl enable sandbox-proxy", "the proxy has to come back after a reboot")
}

// RHEL's firewalld refuses the boxes' connections to the proxy, so without
// this no agent run works there. Only the proxy's port may be opened, and a
// firewall the operator set up for the bridge isn't ours to change.
func TestInstallOpensFirewalldForTheProxyOnly(t *testing.T) {
	const getZone = "firewall-cmd --permanent --get-zone-of-interface=fcbr0"
	o := buildOptions(t, nil)
	_, err := Build(context.Background(), o)
	require.NoError(t, err)
	opened := []string{
		"firewall-cmd --permanent --new-zone=onctl",
		"firewall-cmd --permanent --zone=onctl --add-port=3128/tcp",
		"firewall-cmd --permanent --zone=onctl --add-interface=fcbr0",
		"firewall-cmd --reload",
	}
	for name, c := range map[string]struct {
		absent bool
		fails  string
		want   []string
	}{
		"running":           {fails: getZone, want: opened},
		"not installed":     {absent: true},
		"not running":       {fails: "firewall-cmd --state"},
		"bridge has a zone": {},
	} {
		t.Run(name, func(t *testing.T) {
			i, ran := host(t)
			if c.absent {
				i.LookPath = func(b string) (string, error) {
					if b == "firewall-cmd" {
						return "", errors.New("no")
					}
					return b, nil
				}
			}
			run := i.Run
			i.Run = func(ctx context.Context, name string, args ...string) error {
				if name+" "+strings.Join(args, " ") == c.fails {
					return errors.New("no")
				}
				return run(ctx, name, args...)
			}
			_, err := i.Install(context.Background(), o.Out, "x86_64")
			require.NoError(t, err)
			var changes []string
			for _, r := range *ran {
				if strings.HasPrefix(r, "firewall-cmd") && r != "firewall-cmd --state" && r != getZone {
					changes = append(changes, r)
				}
			}
			assert.Equal(t, c.want, changes)
		})
	}
}

// The instructions take onctl out with tar and run it, on a host that may
// have no zstd; the rest is compressed, because the bundle is big.
func TestOnlyOnctlIsNotCompressed(t *testing.T) {
	o := buildOptions(t, nil)
	_, err := Build(context.Background(), o)
	require.NoError(t, err)
	_, err = walk(o.Out, func(f File, r io.Reader) error {
		b, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		switch f.Kind {
		case KindBinary, KindAgent:
			assert.Equal(t, f.Name != "onctl", bytes.HasPrefix(b, []byte("\x28\xb5\x2f\xfd")), f.Name)
		}
		return nil
	})
	require.NoError(t, err)
}

// Installing again is how a host is upgraded: the operator's proxy
// configuration and own images must survive it, the bundle's be replaced.
func TestInstallAgainKeepsWhatIsYours(t *testing.T) {
	o := buildOptions(t, nil)
	_, err := Build(context.Background(), o)
	require.NoError(t, err)
	i, _ := host(t)
	for path, body := range map[string]string{
		proxyConfig: "mine", imagesDir + "/rootfs.ext4": "my image", binDir + "/firecracker": "old",
	} {
		require.NoError(t, os.MkdirAll(filepath.Dir(i.Root+path), 0o755))
		require.NoError(t, os.WriteFile(i.Root+path, []byte(body), 0o644))
	}
	for range 2 {
		_, err = i.Install(context.Background(), o.Out, "x86_64")
		require.NoError(t, err)
	}
	assert.Equal(t, "mine", read(t, i.Root+proxyConfig))
	assert.Equal(t, "my image", read(t, i.Root+imagesDir+"/rootfs.ext4"))
	assert.Equal(t, "fc", read(t, i.Root+binDir+"/firecracker"))
	assert.Equal(t, "kernel", read(t, i.Root+imagesDir+"/vmlinux"))
}

// A host that can't be set up has to be left as it was, not half installed.
func TestInstallChangesNothingWhenItCannotFinish(t *testing.T) {
	o := buildOptions(t, nil)
	_, err := Build(context.Background(), o)
	require.NoError(t, err)
	good, err := os.ReadFile(o.Out)
	require.NoError(t, err)
	// A byte inside the last file: everything before it is intact.
	flipped := bytes.Clone(good)
	flipped[bytes.LastIndex(flipped, zst(t, []byte("alpine")))+5] ^= 0xff

	for name, c := range map[string]struct {
		bundle  []byte
		machine string
		host    func(*Installer)
		want    string
	}{
		"damaged":    {flipped, "x86_64", nil, "wrong checksum"},
		"cut short":  {good[:len(good)/2], "x86_64", nil, "unexpected EOF"},
		"other arch": {good, "aarch64", nil, "this host is aarch64"},
		"not one":    {[]byte("hello"), "x86_64", nil, "not an onctl offline bundle"},
		"no nft": {good, "x86_64", func(i *Installer) {
			i.LookPath = func(b string) (string, error) {
				if b == "nft" {
					return "", errors.New("no")
				}
				return b, nil
			}
		}, "apt-get install nftables; RHEL: dnf install nftables"},
		"no systemd": {good, "x86_64", func(i *Installer) { _ = os.RemoveAll(i.Root + "/run") }, "systemd"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "b.tar")
			require.NoError(t, os.WriteFile(path, c.bundle, 0o644))
			i, ran := host(t)
			if c.host != nil {
				c.host(&i)
			}
			_, err := i.Install(context.Background(), path, c.machine)
			require.ErrorContains(t, err, c.want)
			assert.NoDirExists(t, i.Root+"/usr")
			assert.NoDirExists(t, i.Root+"/opt")
			assert.Empty(t, *ran)
		})
	}
}

// Nobody can look anything up on the air-gapped host, so whatever is wrong
// with a part has to stop the build, and leave no bundle to copy over.
func TestBuildRefusesBadParts(t *testing.T) {
	for name, c := range map[string]struct {
		override map[string][]byte
		change   func(*testing.T, *BuildOptions)
		want     string
	}{
		"tampered image":       {map[string][]byte{"/c.zst": zst(t, []byte("evil"))}, nil, "wrong checksum"},
		"tampered firecracker": {nil, func(_ *testing.T, o *BuildOptions) { o.Sources.FirecrackerSHA256 = sum(nil) }, "wrong checksum"},
		"tampered proxy":       {nil, func(_ *testing.T, o *BuildOptions) { o.Sources.SandboxProxySHA256 = sum(nil) }, "wrong checksum"},
		"tampered onctl":       {map[string][]byte{"/rel/v1/checksums.txt": []byte(sum(nil) + "  onctl-linux-amd64.tar.gz\n")}, nil, "wrong checksum"},
		"unknown image":        {nil, func(_ *testing.T, o *BuildOptions) { o.Images = []string{"nope"} }, "onctl images -p fc"},
		"kernel as image":      {nil, func(_ *testing.T, o *BuildOptions) { o.Images = []string{"onctl-kernel"} }, "not a rootfs"},
		"not a Linux binary": {nil, func(t *testing.T, o *BuildOptions) {
			o.SandboxProxy = filepath.Join(t.TempDir(), "mac")
			require.NoError(t, os.WriteFile(o.SandboxProxy, []byte("\xcf\xfa\xed\xfe macOS, not ELF"), 0o755))
		}, "not a Linux binary"},
		"ARM binary": {nil, func(t *testing.T, o *BuildOptions) { o.Onctl = elfFile(t, elf.EM_AARCH64, "") }, "for x86_64"},
	} {
		t.Run(name, func(t *testing.T) {
			o := buildOptions(t, c.override)
			if c.change != nil {
				c.change(t, &o)
			}
			_, err := Build(context.Background(), o)
			require.ErrorContains(t, err, c.want)
			left, err := os.ReadDir(filepath.Dir(o.Out))
			require.NoError(t, err)
			assert.Empty(t, left)
		})
	}
}

// A bundle's names become paths, written as root.
func TestInstallRefusesPathsInNames(t *testing.T) {
	src := filepath.Join(t.TempDir(), "x")
	require.NoError(t, os.WriteFile(src, []byte("x"), 0o644))
	path := filepath.Join(t.TempDir(), "b.tar")
	f, err := os.Create(path)
	require.NoError(t, err)
	require.NoError(t, write(f, Manifest{Schema: schema, Arch: Arch, Files: []File{{Name: "../../etc/x", Kind: KindBinary, path: src}}}))
	require.NoError(t, f.Close())
	i, _ := host(t)
	_, err = i.Install(context.Background(), path, "x86_64")
	require.ErrorContains(t, err, "bad file name")
}

// A host that was installed has to pass its own check, and one whose proxy
// stopped, or whose firewalld was turned on later, has to be told that:
// agent runs fail there with nothing that points at the cause.
func TestChecksAfterInstall(t *testing.T) {
	o := buildOptions(t, nil)
	_, err := Build(context.Background(), o)
	require.NoError(t, err)
	i, _ := host(t)
	_, err = i.Install(context.Background(), o.Out, "x86_64")
	require.NoError(t, err)

	problems := func(fails string) map[string]string {
		c := i
		c.Run = func(_ context.Context, name string, args ...string) error {
			if name+" "+strings.Join(args, " ") == fails {
				return errors.New("no")
			}
			return nil
		}
		got := map[string]string{}
		for _, check := range c.Checks(context.Background()) {
			got[check.Name] = check.Problem
		}
		return got
	}
	assert.Equal(t, map[string]string{"packages": "", "egress proxy": "", "firewall": "", "internet for boxes": ""}, problems(""))
	assert.Contains(t, problems("systemctl is-active --quiet onctl-nat")["internet for boxes"], "no network")
	assert.Contains(t, problems("systemctl is-active --quiet sandbox-proxy")["egress proxy"], "isn't running")
	assert.Contains(t, problems("firewall-cmd --permanent --get-zone-of-interface=fcbr0")["firewall"], "fcbr0")

	require.NoError(t, os.Remove(i.Root+proxyCA))
	assert.Contains(t, problems("")["egress proxy"], "ca.crt")
	require.NoError(t, os.Remove(i.Root+"/usr/local/bin/sandbox-proxy"))
	assert.Contains(t, problems("")["egress proxy"], "/usr/local/bin/sandbox-proxy")
}

// A host with internet access needs no bundle: what it lacks is downloaded
// and checked, and it then passes the same check as a host set up from
// one. What it has already is the operator's and isn't downloaded over:
// a second run, or a host with its own kernel, must not lose anything.
func TestInstallMissing(t *testing.T) {
	src := testSources(t, nil)
	i, ran := host(t)
	i.LookPath = func(b string) (string, error) {
		if b == "firecracker" || b == proxyName {
			return "", errors.New("no")
		}
		return "/bin/x", nil
	}
	require.NoError(t, os.MkdirAll(i.Root+imagesDir, 0o755))
	require.NoError(t, os.WriteFile(i.Root+imagesDir+"/vmlinux", []byte("my kernel"), 0o644))

	require.NoError(t, i.InstallMissing(context.Background(), src, "claude-agent"))
	assert.Equal(t, "fc", read(t, i.Root+"/usr/local/bin/firecracker"))
	assert.Equal(t, "released proxy", read(t, i.Root+"/usr/local/bin/sandbox-proxy"))
	assert.Equal(t, "my kernel", read(t, i.Root+"/opt/fc/images/vmlinux"))
	assert.Equal(t, string(image), read(t, i.Root+"/opt/fc/images/rootfs.ext4"))
	assert.Contains(t, *ran, "systemctl enable sandbox-proxy")
	left, err := filepath.Glob(i.Root + imagesDir + "/.download-*")
	require.NoError(t, err)
	assert.Empty(t, left, "the downloads are gone")
	for _, c := range i.Checks(context.Background()) {
		assert.Empty(t, c.Problem, c.Name)
	}

	// firewalld runs here (host's LookPath finds it), and its zone keeps
	// boxes to the proxy: an install mustn't route around it.
	assert.NoFileExists(t, i.Root+natUnit)

	// Without it, boxes get the host's internet access: a box that isn't
	// behind the proxy can't even resolve a name otherwise, and its first
	// git clone fails.
	open, ran := host(t)
	open.LookPath = func(b string) (string, error) {
		if b == "firewall-cmd" {
			return "", errors.New("no")
		}
		return "/bin/x", nil
	}
	require.NoError(t, open.InstallMissing(context.Background(), src, "claude-agent"))
	assert.Contains(t, read(t, open.Root+natRules), "ip saddr 172.16.0.0/24 oifname != \"fcbr0\" masquerade")
	assert.Contains(t, read(t, open.Root+natUnit), "ip_forward")
	assert.Contains(t, *ran, "systemctl enable onctl-nat")
	assert.Contains(t, *ran, "systemctl restart onctl-nat")

	// Again, with nothing to download from.
	require.NoError(t, i.InstallMissing(context.Background(), Sources{Catalog: "http://127.0.0.1:1"}, "claude-agent"))

	// A download that isn't what was published installs nothing.
	bad, _ := host(t)
	bad.LookPath = i.LookPath
	src.FirecrackerSHA256 = strings.Repeat("0", 64)
	require.Error(t, bad.InstallMissing(context.Background(), src, "claude-agent"))
	assert.NoFileExists(t, bad.Root+"/usr/local/bin/firecracker")
}
