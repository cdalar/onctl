package providerfc

// Tests for providerfc package.

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeFCEnv, when set to "1", causes TestMain to turn this test
// binary into a fake firecracker process that serves the API endpoints
// configureAndBoot relies on. This lets ProcessManager.Start/Stop/IsRunning
// be exercised end-to-end via os.Args[0] re-exec, the standard pattern for
// testing exec.Command-based code.
const fakeFCEnv = "ONCTL_TEST_FAKE_FIRECRACKER"

func TestMain(m *testing.M) {
	if os.Getenv(fakeFCEnv) == "1" {
		runFakeFC()
		return
	}
	os.Exit(m.Run())
}

func runFakeFC() {
	var sock string
	for i, a := range os.Args {
		if a == "--api-sock" && i+1 < len(os.Args) {
			sock = os.Args[i+1]
		}
	}
	if sock == "" {
		os.Exit(1)
	}
	l, err := net.Listen("unix", sock)
	if err != nil {
		os.Exit(1)
	}
	mux := http.NewServeMux()
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }
	mux.HandleFunc("/boot-source", ok)
	mux.HandleFunc("/drives/rootfs", ok)
	mux.HandleFunc("/network-interfaces/eth0", ok)
	mux.HandleFunc("/machine-config", ok)
	mux.HandleFunc("/actions", ok)
	mux.HandleFunc("/vm", ok)
	_ = http.Serve(l, mux)
}

// startUnixServer serves mux over a fresh unix socket at sock, closing it on
// test cleanup.
func startUnixServer(t *testing.T, sock string, mux *http.ServeMux) {
	t.Helper()
	l, err := net.Listen("unix", sock)
	require.NoError(t, err)
	server := &http.Server{Handler: mux}
	go func() { _ = server.Serve(l) }()
	t.Cleanup(func() { _ = server.Close() })
}

// installFakeDebugfs puts a fake `debugfs` binary on PATH that copies the
// script file it's given (its 3rd argument, from `-f <script>`) to
// recordPath and exits with exitCode. readDebugfsFile's two read-only `-R`
// requests (e.g. injectHostname reading /etc/hosts before rewriting it)
// are handled specially, rather than being recorded: `stat <path>` is
// answered as a plain regular file, and `dump <path> <outfile>` is
// answered with a small stand-in /etc/hosts, so callers that both read and
// then write via this same fake (like injectHostname) see realistic
// content to rewrite.
func installFakeDebugfs(t *testing.T, recordPath string, exitCode int) {
	t.Helper()
	binDir := t.TempDir()
	script := fmt.Sprintf(
		"#!/bin/sh\n"+
			"if [ \"$1\" = \"-R\" ]; then\n"+
			"  case \"$2\" in\n"+
			"    \"stat \"*) printf 'Type: regular    Mode:  0644\\n'; exit %d ;;\n"+
			"    \"dump \"*)\n"+
			"      out=$(echo \"$2\" | awk '{print $3}')\n"+
			"      printf '127.0.0.1\\tlocalhost\\n::1\\t\\tlocalhost ip6-localhost ip6-loopback\\n127.0.1.1\\tfc-base\\n' > \"$out\"\n"+
			"      exit %d ;;\n"+
			"  esac\n"+
			"fi\n"+
			"cat \"$3\" > %q\n"+
			"exit %d\n",
		exitCode, exitCode, recordPath, exitCode,
	)
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "debugfs"), []byte(script), 0755))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestExpandHome(t *testing.T) {
	home, err := os.UserHomeDir()
	require.NoError(t, err)

	assert.Equal(t, home, expandHome("~"))
	assert.Equal(t, filepath.Join(home, "foo/bar"), expandHome("~/foo/bar"))
	assert.Equal(t, "/abs/path", expandHome("/abs/path"))
	assert.Equal(t, "relative/path", expandHome("relative/path"))
	assert.Equal(t, "~user/foo", expandHome("~user/foo"))
}

func TestGetConfig_Defaults(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)

	cfg := GetConfig()
	assert.Equal(t, defaultFCStateDir, cfg.StateDir)
	assert.Equal(t, int64(1), cfg.VCPUCount)
	assert.Equal(t, int64(2048), cfg.MemSizeMib)
	assert.Equal(t, "fcbr0", cfg.Bridge)
	assert.Equal(t, "172.16.0.1/24", cfg.CIDR)
	assert.Equal(t, "root", cfg.Username)
	assert.Equal(t, "firecracker", cfg.BinPath)
	assert.Empty(t, cfg.KernelImage)
	assert.Empty(t, cfg.RootfsImage)
}

func TestGetConfig_BridgeCidrFormat(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)

	viper.Set("fc.network.bridge", "mybr0/10.0.0.1/24")
	cfg := GetConfig()
	assert.Equal(t, "mybr0", cfg.Bridge)
	assert.Equal(t, "10.0.0.1/24", cfg.CIDR)
}

func TestGetConfig_BridgeCidrFormat_OnlyBridge(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)

	viper.Set("fc.network.bridge", "mybr0/")
	cfg := GetConfig()
	assert.Equal(t, "mybr0", cfg.Bridge)
	assert.Equal(t, "172.16.0.1/24", cfg.CIDR)
}

func TestGetConfig_BridgeCidrFormat_WithExistingCidr(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)

	viper.Set("fc.network.bridge", "mybr0/10.0.0.1/24")
	viper.Set("fc.network.cidr", "192.168.1.1/24")
	cfg := GetConfig()
	assert.Equal(t, "mybr0", cfg.Bridge)
	assert.Equal(t, "10.0.0.1/24", cfg.CIDR)
}

func TestUnixHTTPClient(t *testing.T) {
	client := unixHTTPClient("/tmp/does-not-matter.sock")
	assert.Equal(t, 5*time.Second, client.Timeout)
}

func TestFCRequest(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "api.sock")

	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPut, r.Method)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/fail", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"fault_message":"boom"}`))
	})
	startUnixServer(t, sock, mux)

	client := unixHTTPClient(sock)

	require.NoError(t, fcRequest(client, http.MethodPut, "/ok", map[string]string{"a": "b"}))

	err := fcRequest(client, http.MethodPut, "/fail", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boom")
	assert.Contains(t, err.Error(), "/fail")
}

func TestFCRequest_MarshalError(t *testing.T) {
	client := unixHTTPClient("/tmp/does-not-matter.sock")
	err := fcRequest(client, http.MethodPut, "/x", make(chan int))
	assert.Error(t, err)
}

func TestFCRequest_ConnectionError(t *testing.T) {
	client := unixHTTPClient(filepath.Join(t.TempDir(), "nonexistent.sock"))
	err := fcRequest(client, http.MethodPut, "/x", nil)
	assert.Error(t, err)
}

func TestConfigureAndBoot(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "api.sock")

	var gotPaths []string
	mux := http.NewServeMux()
	record := func(path string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) {
			gotPaths = append(gotPaths, path)
			w.WriteHeader(http.StatusNoContent)
		}
	}
	mux.HandleFunc("/boot-source", record("/boot-source"))
	mux.HandleFunc("/drives/rootfs", record("/drives/rootfs"))
	mux.HandleFunc("/network-interfaces/eth0", record("/network-interfaces/eth0"))
	mux.HandleFunc("/machine-config", record("/machine-config"))
	mux.HandleFunc("/actions", record("/actions"))
	startUnixServer(t, sock, mux)

	cfg := cloud.FCVMConfig{
		KernelImage: "/images/vmlinux",
		KernelArgs:  "console=ttyS0",
		RootfsPath:  "/vms/test/rootfs.ext4",
		VCPUCount:   1,
		MemSizeMib:  512,
		TapDevice:   "fc0123456789abc",
		MacAddress:  "02:FC:00:00:00:00",
	}
	require.NoError(t, configureAndBoot(sock, cfg))
	assert.Equal(t, []string{"/boot-source", "/drives/rootfs", "/network-interfaces/eth0", "/machine-config", "/actions"}, gotPaths)
}

func TestConfigureAndBoot_Vsock(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "api.sock")

	var gotPaths []string
	var vsock map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.URL.Path)
		if r.URL.Path == "/vsock" {
			_ = json.NewDecoder(r.Body).Decode(&vsock)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	startUnixServer(t, sock, mux)

	require.NoError(t, configureAndBoot(sock, cloud.FCVMConfig{VsockPath: "/vms/test/v.sock"}))
	assert.Equal(t, []string{"/boot-source", "/drives/rootfs", "/network-interfaces/eth0", "/vsock", "/machine-config", "/actions"}, gotPaths)
	assert.Equal(t, map[string]any{"guest_cid": float64(cloud.FCGuestCID), "uds_path": "/vms/test/v.sock"}, vsock)
}

func TestConfigureAndBoot_Error(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "api.sock")

	mux := http.NewServeMux()
	mux.HandleFunc("/boot-source", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	startUnixServer(t, sock, mux)

	err := configureAndBoot(sock, cloud.FCVMConfig{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boot-source")
}

func TestWaitForSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exists.sock")
	require.NoError(t, os.WriteFile(path, nil, 0600))
	require.NoError(t, waitForSocket(path, time.Second))
}

func TestWaitForSocket_Timeout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.sock")
	err := waitForSocket(path, 100*time.Millisecond)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timed out")
}

func TestNewProcessManager(t *testing.T) {
	assert.Equal(t, ProcessManager{BinPath: "firecracker"}, NewProcessManager(""))
	assert.Equal(t, ProcessManager{BinPath: "/usr/local/bin/firecracker"}, NewProcessManager("/usr/local/bin/firecracker"))
}

func TestProcessManager_Start_BinaryNotFound(t *testing.T) {
	dir := t.TempDir()
	pm := NewProcessManager(filepath.Join(dir, "no-such-binary"))
	_, err := pm.Start(filepath.Join(dir, "api.sock"), cloud.FCVMConfig{}, filepath.Join(dir, "fc.log"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to start")
}

func TestProcessManager_IsRunning(t *testing.T) {
	pm := ProcessManager{}
	assert.False(t, pm.IsRunning(0))
	assert.False(t, pm.IsRunning(-1))
	assert.True(t, pm.IsRunning(os.Getpid()))
}

// TestProcessManager_IsRunning_EPERM guards against regressing IsRunning to
// treat "process exists but we can't signal it" (EPERM, e.g. it's owned by
// another user) the same as "process doesn't exist" (ESRCH). PID 1 is
// always alive and, when this test isn't running as root, always
// unsignalable, giving a reliable EPERM without root privileges.
func TestProcessManager_IsRunning_EPERM(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: PID 1 is signalable, can't force EPERM")
	}
	pm := ProcessManager{}
	assert.True(t, pm.IsRunning(1), "EPERM on a live process must count as running, not dead")
}

func TestProcessManager_Stop_InvalidPID(t *testing.T) {
	pm := ProcessManager{}
	assert.NoError(t, pm.Stop(0))
	assert.NoError(t, pm.Stop(-1))
}

// TestProcessManager_StartStopIsRunning re-execs the test binary as a fake
// firecracker process (see runFakeFC) to exercise Start's full
// success path along with Stop and IsRunning.
func TestProcessManager_StartStopIsRunning(t *testing.T) {
	t.Setenv(fakeFCEnv, "1")

	// Use a short path under os.TempDir() rather than t.TempDir(): the long,
	// test-name-derived paths from t.TempDir() can exceed the ~104 byte
	// AF_UNIX path limit on macOS, causing net.Listen("unix", ...) to fail.
	dir, err := os.MkdirTemp("", "fcproc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	pm := NewProcessManager(os.Args[0])
	cfg := cloud.FCVMConfig{
		KernelImage: "/images/vmlinux",
		RootfsPath:  "/vms/test/rootfs.ext4",
		VCPUCount:   1,
		MemSizeMib:  512,
		TapDevice:   "fctest",
		MacAddress:  "02:FC:00:00:00:00",
	}

	pid, err := pm.Start(filepath.Join(dir, "api.sock"), cfg, filepath.Join(dir, "fc.log"))
	require.NoError(t, err)
	assert.Greater(t, pid, 0)
	assert.True(t, pm.IsRunning(pid))

	// The test process stands in for a long-running parent such as onctl
	// host-agent: pm.Start must reap the child itself. If it didn't, the
	// stopped child would linger as a zombie, which kill -0 still sees, so
	// Stop would wait its full 5s and IsRunning would keep saying true.
	start := time.Now()
	require.NoError(t, pm.Stop(pid))
	assert.Less(t, time.Since(start), 3*time.Second, "Stop waited for a zombie")
	assert.False(t, pm.IsRunning(pid))
}

func TestProcessManager_Owns(t *testing.T) {
	pm := ProcessManager{}
	assert.False(t, pm.Owns(0, "/tmp/api.sock"))
	assert.False(t, pm.Owns(1234, ""))
	assert.False(t, pm.Owns(999999999, "/tmp/api.sock"))

	if _, err := os.Stat("/proc/self/cmdline"); err != nil {
		t.Skip("/proc/<pid>/cmdline not available on this platform")
	}

	dir, err := os.MkdirTemp("", "fcowns")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "api.sock")

	cmd := exec.Command(os.Args[0], "--api-sock", sock)
	cmd.Env = append(os.Environ(), fakeFCEnv+"=1")
	require.NoError(t, cmd.Start())
	pid := cmd.Process.Pid
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	require.NoError(t, waitForSocket(sock, 5*time.Second))

	assert.True(t, pm.Owns(pid, sock))
	assert.False(t, pm.Owns(pid, filepath.Join(dir, "other.sock")))
}

func TestNewAPIClient(t *testing.T) {
	assert.Equal(t, APIClient{}, NewAPIClient())
}

func TestAPIClient_SetState(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "api.sock")

	var gotState string
	mux := http.NewServeMux()
	mux.HandleFunc("/vm", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPatch, r.Method)
		var body map[string]string
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		gotState = body["state"]
		w.WriteHeader(http.StatusNoContent)
	})
	startUnixServer(t, sock, mux)

	api := NewAPIClient()
	require.NoError(t, api.SetState(sock, "Paused"))
	assert.Equal(t, "Paused", gotState)
}

func TestNewNetworkManager(t *testing.T) {
	assert.Equal(t, LinuxNetworkManager{}, NewNetworkManager())
}

func TestLinkExists_NotFound(t *testing.T) {
	if _, err := exec.LookPath("ip"); err != nil {
		t.Skip("ip command not available")
	}
	assert.False(t, linkExists("onctl-test-nonexistent0"))
}

func TestRunIP_Error(t *testing.T) {
	if _, err := exec.LookPath("ip"); err != nil {
		t.Skip("ip command not available")
	}
	err := runIP("definitely-not-a-subcommand")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ip definitely-not-a-subcommand")
}

func TestLinuxNetworkManager_DeleteTap_NotExist(t *testing.T) {
	if _, err := exec.LookPath("ip"); err != nil {
		t.Skip("ip command not available")
	}
	nm := LinuxNetworkManager{}
	assert.NoError(t, nm.DeleteTap("onctl-test-nonexistent0"))
}

func TestNewRootfsPreparer(t *testing.T) {
	assert.Equal(t, DebugfsRootfsPreparer{}, NewRootfsPreparer())
}

func TestCopyFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	dst := filepath.Join(dir, "dst")
	require.NoError(t, os.WriteFile(src, []byte("hello"), 0644))

	require.NoError(t, copyFile(src, dst))
	data, err := os.ReadFile(dst)
	require.NoError(t, err)
	assert.Equal(t, "hello", string(data))
}

func TestCopyFile_MissingSource(t *testing.T) {
	dir := t.TempDir()
	err := copyFile(filepath.Join(dir, "nope"), filepath.Join(dir, "dst"))
	assert.Error(t, err)
}

func TestHashFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "image")
	require.NoError(t, os.WriteFile(path, []byte("hello"), 0644))

	hash, err := hashFile(path)
	require.NoError(t, err)
	// sha256("hello")
	assert.Equal(t, "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824", hash)
}

func TestHashFile_MissingSource(t *testing.T) {
	_, err := hashFile(filepath.Join(t.TempDir(), "nope"))
	assert.Error(t, err)
}

func TestBaseImageIdentity_MissingSource(t *testing.T) {
	_, _, err := baseImageIdentity(filepath.Join(t.TempDir(), "nope"))
	assert.Error(t, err)
}

func TestBaseImageIdentity_ComputesAndCaches(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "image")
	require.NoError(t, os.WriteFile(path, []byte("hello"), 0644))

	hash, size, err := baseImageIdentity(path)
	require.NoError(t, err)
	assert.Equal(t, "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824", hash)
	assert.Equal(t, int64(5), size)

	sidecarPath := path + baseImageSidecarSuffix
	sidecarBefore, err := os.ReadFile(sidecarPath)
	require.NoError(t, err)

	// Corrupt the cached hash in place (leaving size/mtime untouched) --
	// a second call that still returns the corrupted value proves the
	// sidecar cache was actually used, not silently recomputed every time.
	corrupted := "deadbeef" + strings.TrimPrefix(string(sidecarBefore), hash)
	require.NoError(t, os.WriteFile(sidecarPath, []byte(corrupted), 0644))

	hash2, size2, err := baseImageIdentity(path)
	require.NoError(t, err)
	assert.Equal(t, "deadbeef", hash2)
	assert.Equal(t, int64(5), size2)
}

func TestBaseImageIdentity_RecomputesWhenFileChanges(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "image")
	require.NoError(t, os.WriteFile(path, []byte("hello"), 0644))

	hash1, _, err := baseImageIdentity(path)
	require.NoError(t, err)

	// A different mtime alone (same size) must also invalidate the cache
	// -- not just a size change -- since the sidecar keys on both.
	future := time.Now().Add(time.Hour)
	require.NoError(t, os.Chtimes(path, future, future))
	require.NoError(t, os.WriteFile(path, []byte("world"), 0644))
	require.NoError(t, os.Chtimes(path, future, future))

	hash2, size2, err := baseImageIdentity(path)
	require.NoError(t, err)
	assert.NotEqual(t, hash1, hash2)
	assert.Equal(t, int64(5), size2)
}

func TestDebugfsRootfsPreparer_Prepare_NoBaseImage(t *testing.T) {
	p := NewRootfsPreparer()
	err := p.Prepare("", filepath.Join(t.TempDir(), "rootfs.ext4"), "", "ssh-key", "root")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "rootfsImage is not configured")
}

func TestDebugfsRootfsPreparer_Prepare_CopyError(t *testing.T) {
	dir := t.TempDir()
	p := NewRootfsPreparer()
	err := p.Prepare(filepath.Join(dir, "no-such-base.ext4"), filepath.Join(dir, "rootfs.ext4"), "", "", "root")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to copy base rootfs")
}

func TestDebugfsRootfsPreparer_Prepare_NoSSHKey(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "base.ext4")
	dst := filepath.Join(dir, "rootfs.ext4")
	require.NoError(t, os.WriteFile(src, []byte("image-data"), 0644))

	p := NewRootfsPreparer()
	require.NoError(t, p.Prepare(src, dst, "", "", "root"))

	data, err := os.ReadFile(dst)
	require.NoError(t, err)
	assert.Equal(t, "image-data", string(data))
}

func TestDebugfsRootfsPreparer_Prepare_InjectsKey(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "base.ext4")
	dst := filepath.Join(dir, "rootfs.ext4")
	require.NoError(t, os.WriteFile(src, []byte("image-data"), 0644))

	calls := filepath.Join(dir, "debugfs-calls.txt")
	installFakeDebugfs(t, calls, 0)

	p := NewRootfsPreparer()
	require.NoError(t, p.Prepare(src, dst, "", "ssh-ed25519 AAAA... user@host", "root"))

	script, err := os.ReadFile(calls)
	require.NoError(t, err)
	assert.Contains(t, string(script), "mkdir /root/.ssh\n")
	assert.Contains(t, string(script), "rm /root/.ssh/authorized_keys\n")
	assert.Contains(t, string(script), "/root/.ssh/authorized_keys\n")
	assert.Contains(t, string(script), "sif /root/.ssh/authorized_keys mode 0100600\n")
	assert.Contains(t, string(script), "sif /root/.ssh mode 040700\n")
}

func TestDebugfsRootfsPreparer_Prepare_NonRootUser(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "base.ext4")
	dst := filepath.Join(dir, "rootfs.ext4")
	require.NoError(t, os.WriteFile(src, []byte("image-data"), 0644))

	calls := filepath.Join(dir, "debugfs-calls.txt")
	installFakeDebugfs(t, calls, 0)

	p := NewRootfsPreparer()
	require.NoError(t, p.Prepare(src, dst, "", "ssh-ed25519 AAAA... user@host", "ubuntu"))

	script, err := os.ReadFile(calls)
	require.NoError(t, err)
	assert.Contains(t, string(script), "/home/ubuntu/.ssh")
}

func TestDebugfsRootfsPreparer_Prepare_DebugfsFails(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "base.ext4")
	dst := filepath.Join(dir, "rootfs.ext4")
	require.NoError(t, os.WriteFile(src, []byte("image-data"), 0644))

	installFakeDebugfs(t, filepath.Join(dir, "calls.txt"), 1)

	p := NewRootfsPreparer()
	err := p.Prepare(src, dst, "", "ssh-ed25519 AAAA... user@host", "root")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "debugfs failed")
}

func TestDebugfsRootfsPreparer_Prepare_NoHostname(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "base.ext4")
	dst := filepath.Join(dir, "rootfs.ext4")
	require.NoError(t, os.WriteFile(src, []byte("image-data"), 0644))

	p := NewRootfsPreparer()
	require.NoError(t, p.Prepare(src, dst, "", "", "root"))

	data, err := os.ReadFile(dst)
	require.NoError(t, err)
	assert.Equal(t, "image-data", string(data))
}

func TestDebugfsRootfsPreparer_Prepare_InjectsHostname(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "base.ext4")
	dst := filepath.Join(dir, "rootfs.ext4")
	require.NoError(t, os.WriteFile(src, []byte("image-data"), 0644))

	calls := filepath.Join(dir, "debugfs-calls.txt")
	installFakeDebugfs(t, calls, 0)

	p := NewRootfsPreparer()
	require.NoError(t, p.Prepare(src, dst, "gh-runner-12345", "", "root"))

	script, err := os.ReadFile(calls)
	require.NoError(t, err)
	assert.Contains(t, string(script), "rm /etc/hostname\n")
	assert.Contains(t, string(script), "write ")
	assert.Contains(t, string(script), " /etc/hostname\n")
	assert.Contains(t, string(script), "sif /etc/hostname mode 0100644\n")
	// The stale 127.0.1.1 entry needs rewriting too (see injectHostname's
	// doc comment) -- not just /etc/hostname -- or the new hostname won't
	// resolve its own FQDN via /etc/hosts at all.
	assert.Contains(t, string(script), "rm /etc/hosts\n")
	assert.Contains(t, string(script), " /etc/hosts\n")
	assert.Contains(t, string(script), "sif /etc/hosts mode 0100644\n")
}

// installFakeDebugfsNoHosts puts a fake `debugfs` binary on PATH whose
// `-R "stat <path>"` always reports the path missing, for
// TestDebugfsRootfsPreparer_Prepare_CreatesHostsWhenMissing -- a minimal
// rootfs with no /etc/hosts at all, which must not abort Prepare.
func installFakeDebugfsNoHosts(t *testing.T, recordPath string) {
	t.Helper()
	binDir := t.TempDir()
	script := fmt.Sprintf(
		"#!/bin/sh\n"+
			"if [ \"$1\" = \"-R\" ]; then\n"+
			"  case \"$2\" in\n"+
			"    \"stat \"*) printf '%%s: File not found by ext2_lookup\\n' \"$2\"; exit 0 ;;\n"+
			"  esac\n"+
			"fi\n"+
			"cat \"$3\" > %q\n"+
			"exit 0\n",
		recordPath,
	)
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "debugfs"), []byte(script), 0755))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestDebugfsRootfsPreparer_Prepare_CreatesHostsWhenMissing(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "base.ext4")
	dst := filepath.Join(dir, "rootfs.ext4")
	require.NoError(t, os.WriteFile(src, []byte("image-data"), 0644))

	calls := filepath.Join(dir, "debugfs-calls.txt")
	installFakeDebugfsNoHosts(t, calls)

	p := NewRootfsPreparer()
	require.NoError(t, p.Prepare(src, dst, "gh-runner-12345", "", "root"))

	script, err := os.ReadFile(calls)
	require.NoError(t, err)
	assert.Contains(t, string(script), "rm /etc/hosts\n")
	assert.Contains(t, string(script), " /etc/hosts\n")
	assert.Contains(t, string(script), "sif /etc/hosts mode 0100644\n")
}

func TestRewriteEtcHosts(t *testing.T) {
	t.Run("replaces the 127.0.1.1 line, keeping everything else", func(t *testing.T) {
		in := "127.0.0.1\tlocalhost\n" +
			"::1\t\tlocalhost ip6-localhost ip6-loopback\n" +
			"127.0.1.1\tboxctl-desktop\n"
		out := string(rewriteEtcHosts([]byte(in), "gh-runner-12345"))
		assert.Contains(t, out, "127.0.0.1\tlocalhost\n")
		assert.Contains(t, out, "::1\t\tlocalhost ip6-localhost ip6-loopback\n")
		assert.Contains(t, out, "127.0.1.1\tgh-runner-12345\n")
		assert.NotContains(t, out, "boxctl-desktop")
	})

	t.Run("appends a 127.0.1.1 line when none exists", func(t *testing.T) {
		in := "127.0.0.1\tlocalhost\n"
		out := string(rewriteEtcHosts([]byte(in), "gh-runner-12345"))
		assert.Contains(t, out, "127.0.0.1\tlocalhost\n")
		assert.Contains(t, out, "127.0.1.1\tgh-runner-12345\n")
	})
}

// installFakeDebugfsDump puts a fake `debugfs` binary on PATH that answers
// readDebugfsFile's two `-R` requests: `stat <path>` (replies with
// statOutput, always exiting 0) and `dump <path> <outfile>` (writes
// fileContent to <outfile>, always exiting 0) -- for exercising
// readDebugfsFile's type-check-then-read flow without a real debugfs
// binary or ext4 image.
func installFakeDebugfsDump(t *testing.T, statOutput string, fileContent []byte) {
	t.Helper()
	binDir := t.TempDir()
	contentFile := filepath.Join(binDir, "content")
	require.NoError(t, os.WriteFile(contentFile, fileContent, 0644))
	statFile := filepath.Join(binDir, "stat-output")
	require.NoError(t, os.WriteFile(statFile, []byte(statOutput), 0644))
	script := fmt.Sprintf(
		"#!/bin/sh\n"+
			"case \"$2\" in\n"+
			"  \"stat \"*) cat %q; exit 0 ;;\n"+
			"  \"dump \"*)\n"+
			"    out=$(echo \"$2\" | awk '{print $3}')\n"+
			"    cp %q \"$out\"\n"+
			"    exit 0 ;;\n"+
			"esac\n",
		statFile, contentFile,
	)
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "debugfs"), []byte(script), 0755))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestReadDebugfsFile(t *testing.T) {
	t.Run("accepts a legitimately empty regular file", func(t *testing.T) {
		installFakeDebugfsDump(t, "Type: regular    Mode:  0644\n", []byte{})
		content, err := readDebugfsFile("irrelevant-rootfs-path", "/etc/hosts")
		require.NoError(t, err)
		assert.Empty(t, content)
	})

	t.Run("treats a confirmed-missing path as empty, not an error", func(t *testing.T) {
		// A minimal/custom rootfs with no /etc/hosts at all worked fine
		// before injectHostname ever touched this file -- unlike a
		// symlink, there's nothing here to accidentally clobber, so this
		// must let the caller create it fresh rather than aborting Prepare.
		installFakeDebugfsDump(t, "/etc/hosts: File not found by ext2_lookup\n", []byte{})
		content, err := readDebugfsFile("irrelevant-rootfs-path", "/etc/hosts")
		require.NoError(t, err)
		assert.Empty(t, content)
	})

	t.Run("rejects a symlink rather than silently truncating it", func(t *testing.T) {
		installFakeDebugfsDump(t, "Type: symlink    Mode:  0777\n", []byte{})
		_, err := readDebugfsFile("irrelevant-rootfs-path", "/etc/hosts")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "refusing to read/rewrite")
	})

	t.Run("returns real content on success", func(t *testing.T) {
		installFakeDebugfsDump(t, "Type: regular    Mode:  0644\n", []byte("127.0.0.1\tlocalhost\n"))
		content, err := readDebugfsFile("irrelevant-rootfs-path", "/etc/hosts")
		require.NoError(t, err)
		assert.Equal(t, "127.0.0.1\tlocalhost\n", string(content))
	})
}

func TestDebugfsRootfsPreparer_Prepare_HostnameDebugfsFails(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "base.ext4")
	dst := filepath.Join(dir, "rootfs.ext4")
	require.NoError(t, os.WriteFile(src, []byte("image-data"), 0644))

	installFakeDebugfs(t, filepath.Join(dir, "calls.txt"), 1)

	p := NewRootfsPreparer()
	err := p.Prepare(src, dst, "gh-runner-12345", "", "root")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "debugfs failed")
}

// installFakeResizeTools puts fake e2fsck and resize2fs on PATH, each
// appending "<tool> <args>" to recordPath and exiting with its given code.
func installFakeResizeTools(t *testing.T, recordPath string, e2fsckExit, resize2fsExit int) {
	t.Helper()
	binDir := t.TempDir()
	for tool, code := range map[string]int{"e2fsck": e2fsckExit, "resize2fs": resize2fsExit} {
		script := fmt.Sprintf("#!/bin/sh\necho %s \"$@\" >> %q\nexit %d\n", tool, recordPath, code)
		require.NoError(t, os.WriteFile(filepath.Join(binDir, tool), []byte(script), 0755))
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func readCalls(t *testing.T, recordPath string) string {
	t.Helper()
	data, err := os.ReadFile(recordPath)
	if os.IsNotExist(err) {
		return ""
	}
	require.NoError(t, err)
	return string(data)
}

func TestDebugfsRootfsPreparer_GrowRootfs(t *testing.T) {
	dir := t.TempDir()
	rootfs := filepath.Join(dir, "rootfs.ext4")
	require.NoError(t, os.WriteFile(rootfs, make([]byte, 1<<20), 0600))
	calls := filepath.Join(dir, "calls.txt")
	installFakeResizeTools(t, calls, 0, 0)

	require.NoError(t, DebugfsRootfsPreparer{}.GrowRootfs(rootfs, 4))

	info, err := os.Stat(rootfs)
	require.NoError(t, err)
	assert.Equal(t, int64(4<<20), info.Size())
	// resize2fs refuses to grow an unchecked filesystem, so the check has
	// to come first.
	assert.Equal(t, "e2fsck -f -y "+rootfs+"\nresize2fs "+rootfs+"\n", readCalls(t, calls))
}

func TestDebugfsRootfsPreparer_GrowRootfs_SameSizeIsNoop(t *testing.T) {
	dir := t.TempDir()
	rootfs := filepath.Join(dir, "rootfs.ext4")
	require.NoError(t, os.WriteFile(rootfs, make([]byte, 1<<20), 0600))
	calls := filepath.Join(dir, "calls.txt")
	installFakeResizeTools(t, calls, 0, 0)

	require.NoError(t, DebugfsRootfsPreparer{}.GrowRootfs(rootfs, 1))
	assert.Empty(t, readCalls(t, calls))
}

func TestDebugfsRootfsPreparer_GrowRootfs_RefusesToShrink(t *testing.T) {
	dir := t.TempDir()
	rootfs := filepath.Join(dir, "rootfs.ext4")
	require.NoError(t, os.WriteFile(rootfs, make([]byte, 2<<20), 0600))
	calls := filepath.Join(dir, "calls.txt")
	installFakeResizeTools(t, calls, 0, 0)

	err := DebugfsRootfsPreparer{}.GrowRootfs(rootfs, 1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "smaller than the base image")

	// Truncating below the filesystem's own size would corrupt it.
	info, statErr := os.Stat(rootfs)
	require.NoError(t, statErr)
	assert.Equal(t, int64(2<<20), info.Size())
	assert.Empty(t, readCalls(t, calls))
}

func TestDebugfsRootfsPreparer_GrowRootfs_E2fsckExitCodes(t *testing.T) {
	tests := []struct {
		name       string
		e2fsckExit int
		wantErr    bool
	}{
		{"errors corrected is still usable", 1, false},
		{"uncorrected errors fail", 4, true},
		{"operational error fails", 8, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			rootfs := filepath.Join(dir, "rootfs.ext4")
			require.NoError(t, os.WriteFile(rootfs, make([]byte, 1<<20), 0600))
			calls := filepath.Join(dir, "calls.txt")
			installFakeResizeTools(t, calls, tt.e2fsckExit, 0)

			err := DebugfsRootfsPreparer{}.GrowRootfs(rootfs, 2)
			if !tt.wantErr {
				require.NoError(t, err)
				assert.Contains(t, readCalls(t, calls), "resize2fs")
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), "e2fsck")
			assert.NotContains(t, readCalls(t, calls), "resize2fs")
		})
	}
}

func TestDebugfsRootfsPreparer_GrowRootfs_Resize2fsFailure(t *testing.T) {
	dir := t.TempDir()
	rootfs := filepath.Join(dir, "rootfs.ext4")
	require.NoError(t, os.WriteFile(rootfs, make([]byte, 1<<20), 0600))
	installFakeResizeTools(t, filepath.Join(dir, "calls.txt"), 0, 1)

	err := DebugfsRootfsPreparer{}.GrowRootfs(rootfs, 2)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "resize2fs")
}

// TestDebugfsRootfsPreparer_GrowRootfs_RealExt4 runs the real e2fsprogs
// against a real ext4 image: the filesystem, not just the file, has to
// end up at the new size, or the guest sees none of the extra space.
func TestDebugfsRootfsPreparer_GrowRootfs_RealExt4(t *testing.T) {
	for _, tool := range []string{"mkfs.ext4", "e2fsck", "resize2fs", "dumpe2fs"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not available")
		}
	}
	rootfs := filepath.Join(t.TempDir(), "rootfs.ext4")
	require.NoError(t, os.WriteFile(rootfs, nil, 0600))
	require.NoError(t, os.Truncate(rootfs, 16<<20))
	out, err := exec.Command("mkfs.ext4", "-q", "-F", "-b", "4096", rootfs).CombinedOutput()
	require.NoError(t, err, string(out))

	require.NoError(t, DebugfsRootfsPreparer{}.GrowRootfs(rootfs, 64))

	out, err = exec.Command("dumpe2fs", "-h", rootfs).CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Regexp(t, `(?m)^Block count:\s+16384$`, string(out)) // 64 MiB / 4 KiB
	out, err = exec.Command("e2fsck", "-f", "-n", rootfs).CombinedOutput()
	assert.NoError(t, err, "grown filesystem should check clean: %s", out)
}
