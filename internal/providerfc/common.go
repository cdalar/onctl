// Package providerfc provides the host-side implementations (process
// management, networking, rootfs preparation and API access) backing
// cloud.ProviderFC, plus configuration loading from viper.
package providerfc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cdalar/onctl/internal/tools"
	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/spf13/viper"
)

// expandHome expands a leading "~" or "~/" in path to the user's home
// directory. Config values come from a YAML file, so the shell never gets a
// chance to expand "~" itself.
func expandHome(path string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[2:])
	}
	return path
}

// defaultFCStateDir is used when fc.stateDir isn't configured. Firecracker
// microVM state is host-local, not per-user (Deploy needs CAP_NET_ADMIN to
// set up the bridge/TAP devices anyway, so it's only ever usable as root or
// a similarly privileged account) — a fixed system path avoids every user
// account ending up with its own, inconsistent view of the same host's VMs.
const defaultFCStateDir = "/opt/fc"

// defaultEgressCACert is sandbox-proxy's CA certificate when
// fc.egressProxy.caCert isn't configured: where `onctl offline-bundle
// install` has the proxy keep it.
const defaultEgressCACert = "/etc/sandbox-proxy/ca.crt"

// GetConfig reads fc.* settings from viper, applying defaults for
// anything that isn't set.
func GetConfig() cloud.FCConfig {
	stateDir := viper.GetString("fc.stateDir")
	if stateDir == "" {
		stateDir = defaultFCStateDir
	} else {
		stateDir = expandHome(stateDir)
	}

	vcpu := viper.GetInt64("fc.vcpuCount")
	if vcpu == 0 {
		vcpu = 1
	}
	mem := viper.GetInt64("fc.memSizeMib")
	if mem == 0 {
		mem = 2048
	}

	bridge := viper.GetString("fc.network.bridge")
	cidr := viper.GetString("fc.network.cidr")

	if bridge != "" && strings.Contains(bridge, "/") {
		parts := strings.SplitN(bridge, "/", 2)
		bridge = parts[0]
		if parts[1] != "" {
			cidr = parts[1]
		}
	}

	if bridge == "" {
		bridge = "fcbr0"
	}
	if cidr == "" {
		cidr = "172.16.0.1/24"
	}

	username := viper.GetString("fc.vm.username")
	if username == "" {
		username = "root"
	}
	binPath := viper.GetString("fc.binPath")
	if binPath == "" {
		binPath = "firecracker"
	}
	cacheSizeMib := viper.GetInt64("fc.cacheSizeMib")
	if cacheSizeMib == 0 {
		cacheSizeMib = 8192
	}

	return cloud.FCConfig{
		KernelImage:   expandHome(viper.GetString("fc.kernelImage")),
		RootfsImage:   expandHome(viper.GetString("fc.rootfsImage")),
		KernelArgs:    viper.GetString("fc.kernelArgs"),
		VCPUCount:     vcpu,
		MemSizeMib:    mem,
		RootfsSizeMib: viper.GetInt64("fc.rootfsSizeMib"),
		Bridge:        bridge,
		CIDR:          cidr,
		Username:      username,
		BinPath:       binPath,
		StateDir:      stateDir,
		CacheImage:    expandHome(viper.GetString("fc.cacheImage")),
		CacheSizeMib:  cacheSizeMib,
		// Shared with every other provider's SSH usage (onctl.yaml's
		// top-level ssh.privateKey), not fc-specific — reused here only to
		// flush a job VM's cache-disk writes before Destroy merges them back.
		PrivateKey:  expandHome(viper.GetString("ssh.privateKey")),
		EgressProxy: egressProxyConfig(),
	}
}

// egressProxyConfig reads fc.egressProxy. Its allow list is passed to
// sandbox-proxy as is, so it is decoded generically rather than into a
// struct that would have to track sandbox-proxy's rule format.
func egressProxyConfig() cloud.FCEgressProxy {
	c := cloud.FCEgressProxy{
		Port:         viper.GetInt("fc.egressProxy.port"),
		CACert:       expandHome(viper.GetString("fc.egressProxy.caCert")),
		SandboxesDir: viper.GetString("fc.egressProxy.sandboxesDir"),
	}
	if c.CACert == "" {
		c.CACert = defaultEgressCACert
	}
	rules, _ := viper.Get("fc.egressProxy.allow").([]any) // unset: none
	for i, r := range rules {
		m, ok := r.(map[string]any)
		if !ok {
			fmt.Fprintf(os.Stderr, "warning: fc.egressProxy.allow[%d] is not a rule (a map), ignoring it\n", i)
			continue
		}
		c.Allow = append(c.Allow, m)
	}
	return c
}

// unixHTTPClient returns an HTTP client that talks to the Firecracker API
// over its Unix domain socket.
func unixHTTPClient(socketPath string) *http.Client {
	return unixHTTPClientWithTimeout(socketPath, 5*time.Second)
}

// unixHTTPClientWithTimeout is unixHTTPClient with a caller-chosen timeout.
// Snapshot create/load dump or map the entire guest memory to/from disk, so
// they need far more than the 5s default other API calls use — how much
// more scales with mem_size_mib, which onctl has no fixed bound on.
func unixHTTPClientWithTimeout(socketPath string, timeout time.Duration) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", socketPath)
			},
		},
		Timeout: timeout,
	}
}

// snapshotAPITimeout bounds Firecracker's /snapshot/create and
// /snapshot/load calls, which are disk-I/O-bound on guest memory size
// rather than the sub-second config calls the 5s default is sized for.
const snapshotAPITimeout = 5 * time.Minute

func fcRequest(client *http.Client, method, path string, body any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(method, "http://unix"+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("firecracker API %s %s returned %s: %s", method, path, resp.Status, string(respBody))
	}
	return nil
}

// configureAndBoot configures a freshly started firecracker VMM over its API
// socket and starts the microVM.
func configureAndBoot(socketPath string, cfg cloud.FCVMConfig) error {
	client := unixHTTPClient(socketPath)

	if err := fcRequest(client, http.MethodPut, "/boot-source", map[string]string{
		"kernel_image_path": cfg.KernelImage,
		"boot_args":         cfg.KernelArgs,
	}); err != nil {
		return fmt.Errorf("boot-source: %w", err)
	}

	if err := fcRequest(client, http.MethodPut, "/drives/rootfs", map[string]any{
		"drive_id":       "rootfs",
		"path_on_host":   cfg.RootfsPath,
		"is_root_device": true,
		"is_read_only":   false,
	}); err != nil {
		return fmt.Errorf("drives/rootfs: %w", err)
	}

	if cfg.CachePath != "" {
		if err := fcRequest(client, http.MethodPut, "/drives/cache", map[string]any{
			"drive_id":       "cache",
			"path_on_host":   cfg.CachePath,
			"is_root_device": false,
			"is_read_only":   false,
		}); err != nil {
			return fmt.Errorf("drives/cache: %w", err)
		}
	}

	if err := fcRequest(client, http.MethodPut, "/network-interfaces/eth0", map[string]string{
		"iface_id":      "eth0",
		"host_dev_name": cfg.TapDevice,
		"guest_mac":     cfg.MacAddress,
	}); err != nil {
		return fmt.Errorf("network-interfaces: %w", err)
	}

	if cfg.VsockPath != "" {
		if err := fcRequest(client, http.MethodPut, "/vsock", map[string]any{
			"guest_cid": cloud.FCGuestCID,
			"uds_path":  cfg.VsockPath,
		}); err != nil {
			return fmt.Errorf("vsock: %w", err)
		}
	}

	if err := fcRequest(client, http.MethodPut, "/machine-config", map[string]any{
		"vcpu_count":   cfg.VCPUCount,
		"mem_size_mib": cfg.MemSizeMib,
	}); err != nil {
		return fmt.Errorf("machine-config: %w", err)
	}

	if err := fcRequest(client, http.MethodPut, "/actions", map[string]string{
		"action_type": "InstanceStart",
	}); err != nil {
		return fmt.Errorf("start instance: %w", err)
	}

	return nil
}

func waitForSocket(path string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for firecracker API socket %q", path)
}

// ProcessManager is the real cloud.FCProcess implementation: it
// spawns the firecracker binary, configures it over its API socket and
// manages the resulting OS process.
type ProcessManager struct {
	BinPath string
}

// installedFirecracker is where onctl offline-bundle install puts it, which
// isn't on the PATH sudo gives on RHEL. A variable for tests.
var installedFirecracker = "/usr/local/bin/firecracker"

// NewProcessManager returns a cloud.FCProcess backed by the
// firecracker binary at binPath ("firecracker" if empty).
func NewProcessManager(binPath string) cloud.FCProcess {
	if binPath == "" {
		binPath = "firecracker"
	}
	if binPath == "firecracker" {
		if _, err := exec.LookPath(binPath); err != nil {
			if _, err := os.Stat(installedFirecracker); err == nil {
				binPath = installedFirecracker
			}
		}
	}
	return ProcessManager{BinPath: binPath}
}

func (m ProcessManager) Start(socketPath string, cfg cloud.FCVMConfig, logFile string) (int, error) {
	pid, err := m.spawn(socketPath, logFile, nil)
	if err != nil {
		return 0, err
	}
	if cfg.CPUSet != "" {
		if err := pinCPUs(pid, cfg.CPUSet); err != nil {
			_ = m.Stop(pid)
			return 0, fmt.Errorf("pinning firecracker to CPUs %s: %w", cfg.CPUSet, err)
		}
	}
	if err := configureAndBoot(socketPath, cfg); err != nil {
		_ = m.Stop(pid)
		return 0, err
	}
	return pid, nil
}

func (m ProcessManager) StartBare(socketPath, logFile string, mounts []cloud.FCBindMount) (int, error) {
	return m.spawn(socketPath, logFile, mounts)
}

// bindMountScript makes its argument pairs' bind mounts, then execs the
// last two: the firecracker binary and its API socket. Run under
// `unshare --mount --propagation slave`, so the mounts are the process's
// alone while mounts made on the host still reach it.
const bindMountScript = `set -e
while [ "$#" -gt 2 ]; do mount --bind "$1" "$2"; shift 2; done
exec "$1" --api-sock "$2"`

// spawn launches the firecracker binary bound to socketPath and waits for
// its API socket to come up, without configuring or booting it — the
// shared first half of both Start (config comes from an FCVMConfig) and
// StartBare (config comes from a snapshot loaded separately). With mounts,
// firecracker starts in a mount namespace of its own that has them; the
// unshare and sh in between exec, so the PID is still firecracker's.
func (m ProcessManager) spawn(socketPath, logFile string, mounts []cloud.FCBindMount) (int, error) {
	_ = os.Remove(socketPath)

	// 0600: guest serial console output can contain sensitive boot/runtime
	// data, and now lives under the world-traversable shared StateDir.
	logFd, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return 0, fmt.Errorf("failed to open log file %q: %w", logFile, err)
	}
	defer func() { _ = logFd.Close() }()

	cmd := exec.Command(m.BinPath, "--api-sock", socketPath)
	if len(mounts) > 0 {
		args := []string{"--mount", "--propagation", "slave", "--", "sh", "-c", bindMountScript, "sh"}
		for _, mt := range mounts {
			args = append(args, mt.Source, mt.Target)
		}
		cmd = exec.Command("unshare", append(args, m.BinPath, socketPath)...)
	}
	cmd.Stdout = logFd
	cmd.Stderr = logFd
	setSysProcAttr(cmd)
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("failed to start %s: %w", m.BinPath, err)
	}
	pid := cmd.Process.Pid
	// The microVM process outlives this onctl invocation (Setsid). Reap it
	// when it exits rather than releasing it: in a long-running parent such
	// as onctl host-agent, a released child stays a zombie, which IsRunning
	// still reports as running.
	go func() { _ = cmd.Wait() }()

	if err := waitForSocket(socketPath, 5*time.Second); err != nil {
		_ = m.Stop(pid)
		return 0, err
	}

	return pid, nil
}

func (m ProcessManager) Stop(pid int) error {
	if pid <= 0 {
		return nil
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	if err := process.Signal(syscall.SIGTERM); err != nil {
		if errors.Is(err, os.ErrProcessDone) {
			return nil
		}
		return err
	}
	for i := 0; i < 50; i++ {
		if !m.IsRunning(pid) {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return process.Signal(syscall.SIGKILL)
}

func (m ProcessManager) IsRunning(pid int) bool {
	if pid <= 0 {
		return false
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	// Signaling with 0 delivers nothing but still probes existence. If the
	// process is owned by a different user (e.g. onctl invoked as a
	// non-root user querying a firecracker process started by root), the
	// kernel returns EPERM rather than ESRCH -- that's proof the process
	// exists, just that we can't signal it. Only treat "no such process"
	// as evidence of death; any other error (permission denied included)
	// must not be read as "not running", since Deploy() reclaims a "dead"
	// microVM's on-disk state via os.RemoveAll, which would race a live
	// firecracker process still holding that rootfs open.
	err = process.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}

// Owns reports whether pid is a firecracker process bound to socketPath, by
// checking its command line for a "--api-sock socketPath" argument pair.
// This guards against a persisted PID having been reused by an unrelated
// host process after a VMM exit or host reboot.
func (m ProcessManager) Owns(pid int, socketPath string) bool {
	if pid <= 0 || socketPath == "" {
		return false
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return false
	}
	args := strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
	for i, arg := range args {
		if arg == "--api-sock" && i+1 < len(args) && args[i+1] == socketPath {
			return true
		}
	}
	return false
}

// APIClient is the real cloud.FCAPI implementation.
type APIClient struct{}

// NewAPIClient returns a cloud.FCAPI that talks to firecracker over
// its API socket.
func NewAPIClient() cloud.FCAPI {
	return APIClient{}
}

func (APIClient) SetState(socketPath, state string) error {
	client := unixHTTPClient(socketPath)
	return fcRequest(client, http.MethodPatch, "/vm", map[string]string{"state": state})
}

func (APIClient) CreateSnapshot(socketPath, snapshotPath, memFilePath string) error {
	client := unixHTTPClientWithTimeout(socketPath, snapshotAPITimeout)
	return fcRequest(client, http.MethodPut, "/snapshot/create", map[string]string{
		"snapshot_type": "Full",
		"snapshot_path": snapshotPath,
		"mem_file_path": memFilePath,
	})
}

func (APIClient) LoadSnapshot(socketPath, snapshotPath, memFilePath string, resume bool, overrides []cloud.FCNetworkOverride, vsockPath string) error {
	client := unixHTTPClientWithTimeout(socketPath, snapshotAPITimeout)
	body := map[string]any{
		"snapshot_path": snapshotPath,
		"mem_file_path": memFilePath,
		"resume_vm":     resume,
	}
	if len(overrides) > 0 {
		netOverrides := make([]map[string]string, len(overrides))
		for i, o := range overrides {
			netOverrides[i] = map[string]string{"iface_id": o.IfaceID, "host_dev_name": o.TapDevice}
		}
		body["network_overrides"] = netOverrides
	}
	if vsockPath != "" {
		body["vsock_override"] = map[string]string{"uds_path": vsockPath}
	}
	return fcRequest(client, http.MethodPut, "/snapshot/load", body)
}

func (APIClient) UpdateDrive(socketPath, driveID, pathOnHost string) error {
	client := unixHTTPClient(socketPath)
	return fcRequest(client, http.MethodPatch, "/drives/"+driveID, map[string]string{
		"drive_id":     driveID,
		"path_on_host": pathOnHost,
	})
}

// LinuxNetworkManager is the real cloud.NetworkManager implementation,
// shelling out to `ip` (iproute2). Creating bridges and TAP devices requires
// CAP_NET_ADMIN (typically root).
type LinuxNetworkManager struct{}

// NewNetworkManager returns a cloud.NetworkManager backed by `ip`.
func NewNetworkManager() cloud.NetworkManager {
	return LinuxNetworkManager{}
}

func (LinuxNetworkManager) EnsureBridge(bridge, cidr string) error {
	if linkExists(bridge) {
		return nil
	}
	if err := runIP("link", "add", "name", bridge, "type", "bridge"); err != nil {
		return err
	}
	if err := runIP("addr", "add", cidr, "dev", bridge); err != nil {
		return err
	}
	return runIP("link", "set", bridge, "up")
}

func (LinuxNetworkManager) CreateTap(tapName, bridge string) error {
	if linkExists(tapName) {
		return nil
	}
	if err := runIP("tuntap", "add", "dev", tapName, "mode", "tap"); err != nil {
		return err
	}
	if err := runIP("link", "set", tapName, "master", bridge); err != nil {
		return err
	}
	return runIP("link", "set", tapName, "up")
}

func (LinuxNetworkManager) DeleteTap(tapName string) error {
	if !linkExists(tapName) {
		return nil
	}
	return runIP("link", "delete", tapName)
}

func (LinuxNetworkManager) ForgetNeighbor(bridge, ip string) error {
	out, err := exec.Command("ip", "neigh", "del", ip, "dev", bridge).CombinedOutput()
	if err != nil && !strings.Contains(string(out), "No such file or directory") {
		return fmt.Errorf("ip neigh del %s dev %s: %w: %s", ip, bridge, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func linkExists(name string) bool {
	return exec.Command("ip", "link", "show", name).Run() == nil
}

func runIP(args ...string) error {
	out, err := exec.Command("ip", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("ip %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// DebugfsRootfsPreparer is the real cloud.RootfsPreparer implementation: it
// copies the base rootfs image and injects the SSH public key with debugfs,
// avoiding the need to mount the image (and therefore root) on the host.
type DebugfsRootfsPreparer struct {
	// Nameservers, when set, are the box's /etc/resolv.conf in place of
	// its image's (which names public servers): fc.network.nameservers.
	Nameservers []string
}

// NewRootfsPreparer returns a cloud.RootfsPreparer backed by `debugfs`.
func NewRootfsPreparer() cloud.RootfsPreparer {
	return DebugfsRootfsPreparer{Nameservers: viper.GetStringSlice("fc.network.nameservers")}
}

func (p DebugfsRootfsPreparer) Prepare(baseImage, destPath, hostname, sshPublicKey, username string) error {
	if baseImage == "" {
		return errors.New("fc.rootfsImage is not configured")
	}
	resolv, err := resolvConf(p.Nameservers)
	if err != nil {
		return err
	}
	if err := copyRootfs(baseImage, destPath); err != nil {
		return fmt.Errorf("failed to copy base rootfs %q: %w", baseImage, err)
	}
	if resolv != nil {
		if err := writeRootfsFile(destPath, "/etc/resolv.conf", resolv); err != nil {
			return err
		}
	}
	if hostname != "" {
		if err := injectHostname(destPath, hostname); err != nil {
			return err
		}
	}
	if sshPublicKey == "" {
		return nil
	}
	return injectSSHKey(destPath, sshPublicKey, username)
}

// resolvConf is a resolv.conf naming nameservers, nil for none. Each must
// be an IP address: a name would need DNS to be found.
func resolvConf(nameservers []string) ([]byte, error) {
	var b strings.Builder
	for _, ns := range nameservers {
		ns = strings.TrimSpace(ns)
		if net.ParseIP(ns) == nil {
			return nil, fmt.Errorf("fc.network.nameservers: %q isn't an IP address", ns)
		}
		fmt.Fprintf(&b, "nameserver %s\n", ns)
	}
	if b.Len() == 0 {
		return nil, nil
	}
	return []byte(b.String()), nil
}

// writeRootfsFile writes content to path in the ext4 image rootfsPath,
// replacing what is there: a file, or a symlink (systemd-resolved's
// /etc/resolv.conf is one).
func writeRootfsFile(rootfsPath, path string, content []byte) error {
	f, err := os.CreateTemp("", "onctl-rootfs-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err := f.Write(content); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return runDebugfsScript(rootfsPath, fmt.Sprintf("rm %[1]s\nwrite %[2]s %[1]s\nsif %[1]s mode 0100644\n", path, f.Name()))
}

// GrowRootfs extends rootfsPath to sizeMib with a sparse truncate, then
// grows its ext4 filesystem offline with resize2fs (e2fsprogs, the same
// package debugfs comes from). resize2fs refuses to grow an image that
// hasn't just been checked, hence the e2fsck -f first.
func (DebugfsRootfsPreparer) GrowRootfs(rootfsPath string, sizeMib int64) error {
	info, err := os.Stat(rootfsPath)
	if err != nil {
		return err
	}
	want := sizeMib << 20
	if want < info.Size() {
		return fmt.Errorf("rootfs size %d MiB is smaller than the base image (%d MiB)", sizeMib, info.Size()>>20)
	}
	if want == info.Size() {
		return nil
	}
	if err := os.Truncate(rootfsPath, want); err != nil {
		return err
	}
	// e2fsck exits 1 (or 2) when it corrected something, which is still a
	// usable filesystem; 4 and up means it couldn't.
	out, err := exec.Command("e2fsck", "-f", "-y", rootfsPath).CombinedOutput()
	var exitErr *exec.ExitError
	if err != nil && !(errors.As(err, &exitErr) && exitErr.ExitCode() < 4) {
		return fmt.Errorf("e2fsck %s: %w: %s", rootfsPath, err, strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("resize2fs", rootfsPath).CombinedOutput(); err != nil {
		return fmt.Errorf("resize2fs %s: %w: %s", rootfsPath, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// baseImageSidecarSuffix names the cached-digest sidecar file
// baseImageIdentity maintains next to a base image (baseImage + this
// suffix), holding "<sha256hex> <sizeBytes> <mtimeUnixNano>".
const baseImageSidecarSuffix = ".sha256sum"

func (DebugfsRootfsPreparer) BaseImageIdentity(baseImage string) (sha256Hex string, sizeBytes int64, err error) {
	return baseImageIdentity(baseImage)
}

// baseImageIdentity returns baseImage's sha256 and size, computing and
// caching the digest in a sidecar file next to it -- invalidated by a
// change in baseImage's mtime or size -- so repeated Deploys against the
// same golden image don't re-hash a multi-GB file every time. Safe for
// concurrent callers targeting the same baseImage (mirrors
// ensureCacheImage's locking, reusing the same lockPath helper).
func baseImageIdentity(baseImage string) (string, int64, error) {
	unlock, err := lockPath(baseImage)
	if err != nil {
		return "", 0, err
	}
	defer unlock()

	info, err := os.Stat(baseImage)
	if err != nil {
		return "", 0, err
	}

	sidecarPath := baseImage + baseImageSidecarSuffix
	if hash, size, ok := readBaseImageSidecar(sidecarPath, info); ok {
		return hash, size, nil
	}

	hash, err := hashFile(baseImage)
	if err != nil {
		return "", 0, err
	}
	size := info.Size()
	if err := writeBaseImageSidecar(sidecarPath, hash, size, info.ModTime()); err != nil {
		// The hash just computed is still correct even if it couldn't be
		// cached for next time -- don't fail the caller over this.
		return hash, size, nil
	}
	return hash, size, nil
}

// readBaseImageSidecar reads sidecarPath and reports the cached digest
// only if its recorded size/mtime still match info -- otherwise (missing,
// malformed, or stale) ok is false and the caller must recompute.
func readBaseImageSidecar(sidecarPath string, info os.FileInfo) (hash string, size int64, ok bool) {
	data, err := os.ReadFile(sidecarPath)
	if err != nil {
		return "", 0, false
	}
	fields := strings.Fields(string(data))
	if len(fields) != 3 {
		return "", 0, false
	}
	cachedSize, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		return "", 0, false
	}
	cachedMtimeNano, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil {
		return "", 0, false
	}
	if cachedSize != info.Size() || cachedMtimeNano != info.ModTime().UnixNano() {
		return "", 0, false
	}
	return fields[0], cachedSize, true
}

func writeBaseImageSidecar(sidecarPath, hash string, size int64, mtime time.Time) error {
	line := fmt.Sprintf("%s %d %d\n", hash, size, mtime.UnixNano())
	tmp := sidecarPath + ".tmp"
	if err := os.WriteFile(tmp, []byte(line), 0644); err != nil {
		return err
	}
	return os.Rename(tmp, sidecarPath)
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ReflinkCacheDiskPreparer is the real cloud.CacheDiskPreparer
// implementation. It clones the golden cache image into a per-VM copy via
// a copy-on-write reflink (`cp --reflink=always`), so attaching a multi-GB
// pre-warmed cache costs the same near-zero time regardless of image
// size — a plain byte-for-byte copy here would defeat the point of
// pre-warming (every VM boot would pay the full copy cost up front).
// Requires a CoW-capable host filesystem (btrfs, or XFS with reflink=1) —
// fc-host already relies on btrfs for VM state.
type ReflinkCacheDiskPreparer struct{}

// NewCacheDiskPreparer returns a cloud.CacheDiskPreparer backed by reflink
// copies and mkfs.ext4.
func NewCacheDiskPreparer() cloud.CacheDiskPreparer {
	return ReflinkCacheDiskPreparer{}
}

func (ReflinkCacheDiskPreparer) Prepare(goldenImage, destPath string, sizeMib int64) error {
	if goldenImage == "" {
		return errors.New("golden cache image path is empty")
	}
	if err := ensureCacheImage(goldenImage, sizeMib); err != nil {
		return err
	}
	return reflinkCopy(goldenImage, destPath)
}

func (ReflinkCacheDiskPreparer) MergeBack(vmCachePath, goldenImage string) error {
	if vmCachePath == "" || goldenImage == "" {
		return nil
	}
	if _, err := os.Stat(vmCachePath); os.IsNotExist(err) {
		// Nothing to merge back — the VM never got as far as having its
		// cache drive attached (e.g. it failed to boot).
		return nil
	}
	unlock, err := lockPath(goldenImage)
	if err != nil {
		return err
	}
	defer unlock()

	tmp := goldenImage + ".merging"
	if err := reflinkCopy(vmCachePath, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, goldenImage)
}

// ensureCacheImage creates and formats goldenImage (empty ext4, sizeMib)
// if it doesn't already exist. Safe for concurrent callers racing to
// create the same repo's golden image for the first time — the loser
// blocks on the lock and then finds the image already there.
func ensureCacheImage(goldenImage string, sizeMib int64) error {
	if _, err := os.Stat(goldenImage); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	if sizeMib <= 0 {
		sizeMib = 8192
	}
	if err := os.MkdirAll(filepath.Dir(goldenImage), 0755); err != nil {
		return err
	}
	unlock, err := lockPath(goldenImage)
	if err != nil {
		return err
	}
	defer unlock()

	if _, err := os.Stat(goldenImage); err == nil {
		return nil // another caller won the race while we waited for the lock
	}
	tmp := goldenImage + ".building"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	if err := f.Truncate(sizeMib * 1024 * 1024); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if out, err := exec.Command("mkfs.ext4", "-q", "-F", tmp).CombinedOutput(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("mkfs.ext4 failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return os.Rename(tmp, goldenImage)
}

// lockPath acquires an exclusive advisory lock scoped to path, serializing
// concurrent callers targeting the same file -- originally written for
// ensureCacheImage/MergeBack's create/merge-back races (e.g. Build and
// Lint jobs for the same repo finishing at the same time), and reused
// as-is by baseImageIdentity for the same reason. Returns an unlock func;
// callers must defer it.
func lockPath(path string) (unlock func(), err error) {
	lockFilePath := path + ".lock"
	f, err := os.OpenFile(lockFilePath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("failed to open lock file %q: %w", lockFilePath, err)
	}
	if err := tools.Flock(f); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("failed to lock %q: %w", lockFilePath, err)
	}
	return func() {
		_ = tools.Funlock(f)
		_ = f.Close()
	}, nil
}

func reflinkCopy(src, dst string) error {
	out, err := exec.Command("cp", "--reflink=always", src, dst).CombinedOutput()
	if err != nil {
		return fmt.Errorf("cp --reflink=always %s %s failed (requires a CoW filesystem like btrfs): %w: %s", src, dst, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// copyRootfs creates dst as a copy of src, preferring a copy-on-write
// reflink (near-instant and disk-space-free regardless of image size) and
// falling back to a full byte-for-byte copy when the host filesystem
// doesn't support reflinks (e.g. plain ext4, or non-Linux). Every Deploy
// calls this once per microVM, so on a CoW filesystem (btrfs, or XFS with
// reflink=1) it turns what was previously a multi-second copy of the whole
// base rootfs image into a near-zero-cost metadata operation.
func copyRootfs(src, dst string) error {
	if err := reflinkCopy(src, dst); err == nil {
		// `cp --reflink` preserves src's mode (typically a world/group-readable
		// base image), but dst is a per-VM writable rootfs holding guest
		// secrets under the shared, world-traversable StateDir — lock it down
		// to match copyFile's fallback below, which os.OpenFile's it 0600.
		return os.Chmod(dst, 0600)
	}
	return copyFile(src, dst)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = out.Close() }()

	_, err = io.Copy(out, in)
	return err
}

// injectSSHKey writes publicKey to <home>/.ssh/authorized_keys inside the
// ext-family image at rootfsPath using debugfs, without mounting the image.
func injectSSHKey(rootfsPath, publicKey, username string) error {
	homeDir := "/root"
	if username != "root" {
		homeDir = "/home/" + username
	}
	sshDir := homeDir + "/.ssh"

	keyFile, err := os.CreateTemp("", "onctl-authorized-keys-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(keyFile.Name()) }()
	if _, err := keyFile.WriteString(publicKey + "\n"); err != nil {
		_ = keyFile.Close()
		return err
	}
	if err := keyFile.Close(); err != nil {
		return err
	}

	script := fmt.Sprintf(
		"mkdir %s\nrm %s/authorized_keys\nwrite %s %s/authorized_keys\nsif %s/authorized_keys mode 0100600\nsif %s mode 040700\n",
		sshDir, sshDir, keyFile.Name(), sshDir, sshDir, sshDir,
	)
	return runDebugfsScript(rootfsPath, script)
}

// injectHostname writes hostname to /etc/hostname, and updates /etc/hosts'
// 127.0.1.1 entry to match, inside the ext-family image at rootfsPath using
// debugfs, without mounting the image. 127.0.1.1 (not 127.0.0.1, which
// stays reserved for "localhost" itself) is the Debian/Ubuntu convention
// for a machine's own hostname-to-loopback mapping. The baked base image
// always carries the same placeholder hostname, in both files (
// bake-fc-image.sh runs debootstrap in a chroot, which can't isolate the
// UTS namespace, so it bakes in a fixed value) — this gives each VM's
// per-VM rootfs copy its own of both, matching the name onctl created it
// with. Leaving /etc/hosts stale (as a prior version of this function did,
// touching only /etc/hostname) breaks anything that resolves its own FQDN
// via getaddrinfo once the live hostname no longer matches any /etc/hosts
// entry — e.g. the desktop image's TigerVNC vncserver script, which
// refuses to start ("Could not acquire fully qualified host name of this
// machine") in exactly that state.
func injectHostname(rootfsPath, hostname string) error {
	hostnameFile, err := os.CreateTemp("", "onctl-hostname-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(hostnameFile.Name()) }()
	if _, err := hostnameFile.WriteString(hostname + "\n"); err != nil {
		_ = hostnameFile.Close()
		return err
	}
	if err := hostnameFile.Close(); err != nil {
		return err
	}

	hostsContent, err := readDebugfsFile(rootfsPath, "/etc/hosts")
	if err != nil {
		return fmt.Errorf("failed to read /etc/hosts: %w", err)
	}

	hostsFile, err := os.CreateTemp("", "onctl-hosts-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(hostsFile.Name()) }()
	if _, err := hostsFile.Write(rewriteEtcHosts(hostsContent, hostname)); err != nil {
		_ = hostsFile.Close()
		return err
	}
	if err := hostsFile.Close(); err != nil {
		return err
	}

	script := fmt.Sprintf(
		"rm /etc/hostname\nwrite %s /etc/hostname\nsif /etc/hostname mode 0100644\n"+
			"rm /etc/hosts\nwrite %s /etc/hosts\nsif /etc/hosts mode 0100644\n",
		hostnameFile.Name(), hostsFile.Name(),
	)
	return runDebugfsScript(rootfsPath, script)
}

// rewriteEtcHosts replaces hosts' 127.0.1.1 line (see injectHostname's doc
// comment) with one pointing at hostname, or appends that line if none
// exists (some base images may not carry one at all).
func rewriteEtcHosts(hosts []byte, hostname string) []byte {
	lines := strings.Split(strings.TrimRight(string(hosts), "\n"), "\n")
	replaced := false
	for i, line := range lines {
		if fields := strings.Fields(line); len(fields) > 0 && fields[0] == "127.0.1.1" {
			lines[i] = "127.0.1.1\t" + hostname
			replaced = true
		}
	}
	if !replaced {
		lines = append(lines, "127.0.1.1\t"+hostname)
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

// readDebugfsFile reads path's content out of the ext-family image at
// rootfsPath via debugfs's "dump" request -- unlike the write/rm/sif
// requests runDebugfsScript issues, this never modifies the image, so it
// doesn't need -w.
//
// It first checks path's type via a "stat" request, rather than trying to
// infer that from how "dump" itself behaves: dump doesn't fail (nonzero
// exit) on a missing path, it just leaves the output empty; and on a
// symlink, debugfs 1.47 doesn't follow it either, silently leaving a
// short/empty read instead of erroring. Both look identical to a
// legitimately empty regular file after the fact, so there's no reliable
// way to tell them apart from dump's own output -- but a caller like
// injectHostname, which uses this to read-then-rewrite, needs to for the
// symlink case: rewriting a symlinked /etc/hosts as if it read empty
// would silently replace the symlink with a plain file, discarding
// whatever it pointed to. A confirmed-missing path is different: unlike a
// symlink, there's nothing there to accidentally clobber, and a minimal
// rootfs with no /etc/hosts at all worked fine before injectHostname ever
// touched this file, so that case returns (nil, nil) -- empty content,
// not an error -- letting the caller's write/sif commands create it fresh
// exactly as they've always created /etc/hostname.
func readDebugfsFile(rootfsPath, path string) ([]byte, error) {
	statOut, err := exec.Command("debugfs", "-R", "stat "+path, rootfsPath).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("debugfs failed (stat): %w: %s", err, strings.TrimSpace(string(statOut)))
	}
	lowerStat := strings.ToLower(string(statOut))
	if strings.Contains(lowerStat, "not found") {
		return nil, nil
	}
	if !strings.Contains(lowerStat, "type: regular") {
		return nil, fmt.Errorf("%s is not a plain regular file in this image, refusing to read/rewrite it: %s", path, strings.TrimSpace(string(statOut)))
	}

	dumpFile, err := os.CreateTemp("", "onctl-debugfs-dump-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(dumpFile.Name()) }()
	if err := dumpFile.Close(); err != nil {
		return nil, err
	}

	req := fmt.Sprintf("dump %s %s", path, dumpFile.Name())
	if out, err := exec.Command("debugfs", "-R", req, rootfsPath).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("debugfs failed (dump): %w: %s", err, strings.TrimSpace(string(out)))
	}
	return os.ReadFile(dumpFile.Name())
}

// runDebugfsScript writes script to a temp file and runs `debugfs -w` with
// it against rootfsPath, shared by injectSSHKey and injectHostname.
func runDebugfsScript(rootfsPath, script string) error {
	scriptFile, err := os.CreateTemp("", "onctl-debugfs-*.script")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(scriptFile.Name()) }()
	if _, err := scriptFile.WriteString(script); err != nil {
		_ = scriptFile.Close()
		return err
	}
	if err := scriptFile.Close(); err != nil {
		return err
	}

	out, err := exec.Command("debugfs", "-w", "-f", scriptFile.Name(), rootfsPath).CombinedOutput()
	if err != nil {
		return fmt.Errorf("debugfs failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
