package cloud

import (
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cdalar/onctl/internal/tools"
	"golang.org/x/crypto/ssh"
)

// defaultFCKernelArgs are the boot args used when
// fc.kernelArgs is not set. The ip= parameter is appended at deploy
// time once the guest IP is known.
const defaultFCKernelArgs = "console=ttyS0 reboot=k panic=1 pci=off"

const (
	fcStatusRunning = "running"
	fcStatusPaused  = "paused"
	// fcStatusDead marks a microVM whose firecracker process is no longer
	// alive even though its persisted metadata was last written as "running"
	// or "paused" (e.g. the host rebooted, or the process crashed).
	// Firecracker VMMs don't survive that; Restart cold-boots the microVM
	// again from its disk (Resume can't: there is no snapshot). Deliberately not
	// "stopped" or "paused" — those mean paused/resumable (box.IsPaused,
	// from the capability matrix), which "dead" is not: there is nothing to
	// resume.
	fcStatusDead = "dead"
)

// FCConfig holds configuration for the local Firecracker microVM provider.
type FCConfig struct {
	// KernelImage is the path to the uncompressed Linux kernel image (vmlinux).
	KernelImage string
	// RootfsImage is the path to the base rootfs image used as a template for
	// new microVMs (copied per-VM, never modified in place).
	RootfsImage string
	// KernelArgs are extra kernel boot arguments (network config is appended
	// automatically).
	KernelArgs string
	// VCPUCount is the default vCPU count for new microVMs.
	VCPUCount int64
	// MemSizeMib is the default memory size (in MiB) for new microVMs.
	MemSizeMib int64
	// RootfsSizeMib, when non-zero, grows each new microVM's rootfs (and
	// the ext4 filesystem on it) to this size (MiB) after it's copied from
	// RootfsImage, so one small base image can back microVMs with much
	// bigger disks. The extension is sparse: it costs no host disk until
	// the guest writes there. 0 (default) keeps the base image's size;
	// smaller than the base image is an error.
	RootfsSizeMib int64
	// Bridge is the name of the host bridge device microVM TAP devices attach to.
	Bridge string
	// CIDR is the bridge's address and subnet (e.g. "172.16.0.1/24"). The
	// bridge address is used as the gateway for microVMs.
	CIDR string
	// Username is the SSH user configured in the rootfs image.
	Username string
	// BinPath is the path to the firecracker binary.
	BinPath string
	// StateDir is the directory onctl stores microVM state under
	// (default /opt/fc).
	StateDir string
	// CacheImage is the path to a persistent, host-owned cache disk image
	// (ext4) attached as a second drive to every microVM, alongside the
	// rootfs — e.g. a per-repo Go build cache that survives across many
	// short-lived microVMs, so job N+1 reuses whatever job N compiled
	// instead of starting cold. Empty (default) disables the feature
	// entirely; onctl has no opinion on what the image represents or how
	// its path is chosen — that's the caller's policy (e.g. onctl-runners'
	// controller keys one golden image per GitHub repo, mirroring how
	// GitHub's own actions/cache is itself scoped per-repo, not per-org).
	CacheImage string
	// CacheSizeMib formats CacheImage at this size (MiB) the first time
	// it's used. Ignored once CacheImage already exists.
	CacheSizeMib int64
	// EgressProxy configures sandbox-proxy for VMs deployed with
	// Vm.EgressProxy (see fc_egress.go).
	EgressProxy FCEgressProxy
	// PrivateKey is the SSH private key path used to flush the guest's
	// filesystem buffers before merging cache-disk changes back into
	// CacheImage at Destroy time. Only read when CacheImage is set.
	PrivateKey string
}

// FCVMConfig describes a microVM to be configured and booted by a
// FCProcess.
type FCVMConfig struct {
	// CPUSet, when set, pins the firecracker process to these host CPUs
	// before it boots, so its vCPU threads start there (taskset -c's list
	// form).
	CPUSet      string
	KernelImage string
	KernelArgs  string
	RootfsPath  string
	// CachePath is the per-VM writable clone of FCConfig.CacheImage,
	// attached as a second, non-root drive. Empty if the cache feature
	// isn't in use for this microVM.
	CachePath  string
	VCPUCount  int64
	MemSizeMib int64
	TapDevice  string
	MacAddress string
	// VsockPath, if set, gives the microVM a virtio-vsock device (guest
	// CID FCGuestCID) whose host side is this Unix socket path: a guest
	// connection to CID 2, port N arrives at VsockPath_N, where host
	// software must be listening. Empty for no vsock device.
	VsockPath string
}

// FCGuestCID is every microVM's vsock CID. Each vsock device is private to
// its microVM (its host side is that VM's own VsockPath), so CIDs needn't
// be unique on a host; 3 is the lowest a guest may have.
const FCGuestCID = 3

// fcVsockSocketMax is the longest Unix socket path Linux accepts
// (sun_path is 108 bytes, NUL included).
const fcVsockSocketMax = 107

// fcVsockPath is the vsock socket path for a microVM in dir, or "" when
// dir is too deep for it: the host listens on <path>_<port>, and a port is
// up to 10 digits.
func fcVsockPath(dir string) string {
	path := filepath.Join(dir, "v.sock")
	if len(path)+len("_4294967295") > fcVsockSocketMax {
		log.Println("[DEBUG] no vsock device: " + path + " is too long for a Unix socket path")
		return ""
	}
	return path
}

// removeStaleVsock removes a vsock socket left by a microVM's previous
// firecracker process, which would otherwise refuse to bind it ("address
// in use") on the next boot or snapshot restore.
func removeStaleVsock(path string) {
	if path == "" {
		return
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		log.Println("[DEBUG] failed to remove stale vsock socket " + path + ": " + err.Error())
	}
}

// FCProcess starts and stops firecracker VMM processes.
type FCProcess interface {
	// Start launches a firecracker process bound to socketPath, configures it
	// per cfg and boots it. It returns the PID of the running process.
	Start(socketPath string, cfg FCVMConfig, logFile string) (pid int, err error)
	// Stop terminates the firecracker process with the given PID.
	Stop(pid int) error
	// IsRunning reports whether a process with the given PID is alive.
	IsRunning(pid int) bool
	// Owns reports whether the process with the given PID is the firecracker
	// VMM bound to socketPath, guarding against a persisted PID having been
	// reused by an unrelated process after a VMM exit or host reboot.
	Owns(pid int, socketPath string) bool
	// StartBare launches a firecracker process bound to socketPath without
	// configuring or booting it — used for snapshot restore, where the full
	// device configuration comes from the snapshot itself via
	// FCAPI.LoadSnapshot rather than from an FCVMConfig. Returns the PID of
	// the running process. mounts, if any, are bind mounts for this process
	// alone, made in a mount namespace of its own (see Resume).
	StartBare(socketPath, logFile string, mounts []FCBindMount) (pid int, err error)
}

// FCBindMount makes Source visible at Target to one firecracker process.
type FCBindMount struct {
	Source string
	Target string
}

// FCAPI issues runtime control requests to a running firecracker
// process over its API socket.
type FCAPI interface {
	// SetState transitions the microVM's state (e.g. "Paused" or "Resumed").
	SetState(socketPath, state string) error
	// CreateSnapshot writes a full snapshot of the VM's device state
	// (snapshotPath) and guest memory (memFilePath). The VM must already be
	// Paused via SetState. Together with the VM's rootfs image, these two
	// files fully describe the microVM and can be copied to another host
	// for LoadSnapshot there.
	CreateSnapshot(socketPath, snapshotPath, memFilePath string) error
	// LoadSnapshot restores a microVM from a snapshot previously written by
	// CreateSnapshot into the freshly started (but unconfigured) process at
	// socketPath. overrides re-maps snapshotted network interfaces to
	// host-local TAP devices, which never survive a snapshot/restore since
	// they're host-side only. If resume is true the VM's vCPUs are resumed
	// immediately after load. vsockPath, if not empty, replaces the
	// snapshotted vsock device's socket path.
	LoadSnapshot(socketPath, snapshotPath, memFilePath string, resume bool, overrides []FCNetworkOverride, vsockPath string) error
	// UpdateDrive points a loaded microVM's drive driveID at pathOnHost.
	UpdateDrive(socketPath, driveID, pathOnHost string) error
}

// FCNetworkOverride re-maps a snapshotted network interface to a host-local
// TAP device at LoadSnapshot time.
type FCNetworkOverride struct {
	IfaceID   string
	TapDevice string
}

// NetworkManager creates/destroys the host-side networking for microVMs.
type NetworkManager interface {
	// EnsureBridge creates the bridge device with the given CIDR if it
	// doesn't already exist.
	EnsureBridge(bridge, cidr string) error
	// CreateTap creates a TAP device attached to bridge.
	CreateTap(tapName, bridge string) error
	// DeleteTap removes a TAP device.
	DeleteTap(tapName string) error
	// ForgetNeighbor drops the host's ARP/neighbour cache entry for ip on
	// bridge, if there is one. Deploy calls it for the address it just
	// allocated: addresses are reused (lowest free one first) but each
	// microVM gets its own MAC, so the cache can still map the address to
	// the MAC of a microVM that is gone. The kernel trusts such a stale
	// entry and only re-resolves after delay_first_probe_time (5s) plus
	// ucast_solicit unicast probes (3 x 1s) -- 8s during which the new
	// guest is up but unreachable from the host. A missing entry is not
	// an error.
	ForgetNeighbor(bridge, ip string) error
}

// RootfsPreparer creates a per-VM writable rootfs image from the configured
// base image, gives it its own hostname, and injects the SSH public key for
// the configured user.
type RootfsPreparer interface {
	// Prepare creates destPath as a writable copy of baseImage. If hostname
	// is non-empty, /etc/hostname is rewritten to it — the baked base image
	// otherwise carries a single shared placeholder hostname baked in at
	// image-build time (see bake-fc-image.sh), so every VM would report the
	// same guest hostname without this. If sshPublicKey is non-empty it is
	// added to username's authorized_keys.
	Prepare(baseImage, destPath, hostname, sshPublicKey, username string) error
}

// BaseImageIdentifier is implemented by a RootfsPreparer that can report a
// base image's content identity for diff-based export -- Firecracker
// only (see Service.Pause's existing errUnsupportedForProvider rejection
// of ch/Windows VMs, and boxctl-vms/docs/plans/
// rootfs-diff-export-import.md). A separate, optional interface rather
// than a method on RootfsPreparer itself: RootfsPreparer is also
// implemented by Cloud Hypervisor's own preparer (internal/providerch),
// which has no equivalent export path and so has no reason to implement
// this. ProviderFC.Deploy type-asserts for it rather than requiring it.
type BaseImageIdentifier interface {
	// BaseImageIdentity returns baseImage's sha256 and size, computing and
	// caching the digest in a sidecar file next to it (invalidated by a
	// change in baseImage's mtime or size) so repeated Deploys against the
	// same golden image don't re-hash a multi-GB file every time. Recorded
	// on each VM at Deploy time (see fcVM.BaseImageSHA256).
	BaseImageIdentity(baseImage string) (sha256Hex string, sizeBytes int64, err error)
}

// OCIImagePrefix marks a rootfs image given as a container image in the
// host's podman image store (oci://<name or id>) rather than as a path to
// an ext4 file.
const OCIImagePrefix = "oci://"

// OCIImageResolver is implemented by a RootfsPreparer that can turn a
// container image into an ext4 base image, for an OCIImagePrefix rootfs
// image. Optional for the same reason as BaseImageIdentifier; Deploy
// fails when the image asks for it and the preparer can't.
type OCIImageResolver interface {
	// ResolveOCIImage returns the path of an ext4 base image built from
	// the local container image ref, building it under cacheDir the first
	// time that image is used and reusing it after that.
	ResolveOCIImage(ref, cacheDir string) (string, error)
}

// NamedImageResolver is implemented by a RootfsPreparer that can fetch a
// published image by its name (what `onctl images -p fc` lists). Optional
// for the same reason as BaseImageIdentifier; without it a name is taken
// for a path.
type NamedImageResolver interface {
	// ResolveNamedImage returns the path of the ext4 base image called
	// name in cacheDir, downloading it there when it is missing.
	ResolveNamedImage(name, cacheDir string) (string, error)
}

var fcImageName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// IsFCImageName tells a published image's name from a path to an ext4
// file: it has no slash, and there is no such file.
func IsFCImageName(image string) bool {
	if !fcImageName.MatchString(image) {
		return false
	}
	info, err := os.Stat(image)
	return err != nil || info.IsDir()
}

// RootfsResizer is implemented by a RootfsPreparer that can grow a
// prepared rootfs, for FCConfig.RootfsSizeMib. A separate, optional
// interface for the same reason as BaseImageIdentifier -- Cloud
// Hypervisor's preparer has no use for it -- but unlike that one it isn't
// best-effort: ProviderFC.Deploy fails when RootfsSizeMib is set and the
// preparer can't honor it, rather than booting a VM with a smaller disk
// than asked for.
type RootfsResizer interface {
	// GrowRootfs grows the ext4 image at rootfsPath, and the filesystem on
	// it, to sizeMib. A no-op when it's already that size; an error when
	// it's bigger.
	GrowRootfs(rootfsPath string, sizeMib int64) error
}

// CacheDiskPreparer manages a persistent, host-owned disk image shared
// across a series of microVMs (e.g. one per GitHub repo), so repeated jobs
// reuse compiled build artifacts instead of starting cold every time,
// independent of any CI provider's own cache backend.
type CacheDiskPreparer interface {
	// Prepare returns destPath as a writable CoW clone of goldenImage,
	// creating and formatting goldenImage (ext4, sizeMib) first if it
	// doesn't exist yet. Safe for concurrent callers targeting the same
	// goldenImage (e.g. two jobs for the same repo dispatched at once).
	Prepare(goldenImage, destPath string, sizeMib int64) error
	// MergeBack folds changes from a per-VM cache clone (vmCachePath) back
	// into goldenImage, so future VMs benefit from whatever this job
	// populated. Safe for concurrent callers.
	MergeBack(vmCachePath, goldenImage string) error
}

// ProviderFC manages local Firecracker microVMs as onctl-managed VMs.
// Unlike the other providers, there is no remote API: state is tracked on
// disk under Config.StateDir, and Net/Process/API are local-host operations.
type ProviderFC struct {
	Config  FCConfig
	Process FCProcess
	API     FCAPI
	Net     NetworkManager
	Rootfs  RootfsPreparer
	// Cache prepares/merges back the optional cache disk (see
	// FCConfig.CacheImage). May be nil if the cache feature is never used.
	Cache CacheDiskPreparer
}

// fcVM is the on-disk metadata persisted for each managed microVM.
type fcVM struct {
	Name       string `json:"name"`
	PID        int    `json:"pid"`
	SocketPath string `json:"socketPath"`
	TapDevice  string `json:"tapDevice"`
	IPAddress  string `json:"ipAddress"`
	// EgressProxy records that the VM is confined to sandbox-proxy, so
	// Resume/Restart re-apply its firewall rules and Destroy removes them.
	EgressProxy bool   `json:"egressProxy,omitempty"`
	MacAddress  string `json:"macAddress"`
	VCPUCount   int64  `json:"vcpuCount"`
	MemSizeMib  int64  `json:"memSizeMib"`
	Status      string `json:"status"`
	KernelImage string `json:"kernelImage"`
	// CachePath is this VM's per-VM writable clone of CacheImage, if the
	// cache feature was used at create time. Empty otherwise.
	CachePath string `json:"cachePath,omitempty"`
	// CacheImage is the golden image CachePath was cloned from, and the
	// target for MergeBack at Destroy time.
	CacheImage string `json:"cacheImage,omitempty"`
	RootfsPath string `json:"rootfsPath"`
	// VsockPath is the host side of this VM's vsock device (see
	// FCVMConfig.VsockPath), part of its snapshot too -- empty for a VM
	// without one, i.e. created before onctl added them, until a Restart
	// gives it one.
	VsockPath string    `json:"vsockPath,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	// SnapshotStatePath and SnapshotMemFilePath are the Firecracker
	// snapshot files written by Pause, and consumed by Resume to restart
	// the microVM. Empty unless Status is "paused". Both live under this
	// VM's vmDir alongside its rootfs image, so copying that whole
	// directory to another host's identically-configured StateDir (same
	// VM name) is all "resume elsewhere" needs.
	SnapshotStatePath   string `json:"snapshotStatePath,omitempty"`
	SnapshotMemFilePath string `json:"snapshotMemFilePath,omitempty"`
	// SSHPort is the guest's SSH port, reported as Vm.SSHPort (mapFCVM) --
	// falls back to 22 itself when zero (a legacy record predating this
	// field, or a caller that never set Vm.SSHPort).
	SSHPort int `json:"sshPort,omitempty"`
	// BaseImagePath/BaseImageSHA256/BaseImageSizeBytes identify the exact
	// base image RootfsPath was cloned from at Deploy time (rootfsImage,
	// per the Deploy call to Rootfs.Prepare) -- all empty for a VM created
	// before these fields existed. BaseImagePath is always recorded since
	// then (it's also Vm.BaseImage); the SHA/size are empty if
	// BaseImageIdentity failed (soft error, logged, never fails Deploy
	// itself), and export keys off the SHA, not the path. A later export uses these
	// to tell whether a destination host already has a byte-identical copy
	// of this base image, and can therefore ship only the bytes this VM's
	// rootfs has diverged by instead of the whole file -- see
	// boxctl-vms/docs/plans/rootfs-diff-export-import.md. Deliberately not
	// re-verified here after Deploy: if the base image is later changed on
	// this host, that plan's own hash re-check at export time is what
	// notices and falls back, not anything in onctl.
	BaseImagePath      string `json:"baseImagePath,omitempty"`
	BaseImageSHA256    string `json:"baseImageSha256,omitempty"`
	BaseImageSizeBytes int64  `json:"baseImageSizeBytes,omitempty"`
}

func (p ProviderFC) vmDir(name string) string {
	return filepath.Join(p.Config.StateDir, "vms", name)
}

func (p ProviderFC) metadataPath(name string) string {
	return filepath.Join(p.vmDir(name), "metadata.json")
}

// DialGuest connects to port inside the microVM named name over its
// vsock device, where something in the guest must be listening: no
// network and no ssh. Firecracker's side of it is the Unix socket
// VsockPath, which takes "CONNECT <port>" and answers "OK <port>".
func (p ProviderFC) DialGuest(ctx context.Context, name string, port uint32) (net.Conn, error) {
	vm, err := loadFCMetadata(p.metadataPath(name))
	if err != nil {
		return nil, err
	}
	if vm.VsockPath == "" {
		return nil, fmt.Errorf("%s has no vsock device", name)
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", vm.VsockPath)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := fmt.Fprintf(conn, "CONNECT %d\n", port); err != nil {
		_ = conn.Close()
		return nil, err
	}
	// A byte at a time: what follows the answer is the guest's.
	var answer []byte
	for b := make([]byte, 1); len(answer) < 64; answer = append(answer, b[0]) {
		if _, err := conn.Read(b); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("nothing on %s is listening on vsock port %d: %w", name, port, err)
		}
		if b[0] == '\n' {
			break
		}
	}
	if !strings.HasPrefix(string(answer), "OK ") {
		_ = conn.Close()
		return nil, fmt.Errorf("vsock port %d on %s: %s", port, name, strings.TrimSpace(string(answer)))
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

func (p ProviderFC) snapshotStatePath(name string) string {
	return filepath.Join(p.vmDir(name), "snapshot.snap")
}

func (p ProviderFC) snapshotMemFilePath(name string) string {
	return filepath.Join(p.vmDir(name), "snapshot.mem")
}

func loadFCMetadata(path string) (fcVM, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return fcVM{}, err
	}
	var vm fcVM
	if err := json.Unmarshal(data, &vm); err != nil {
		return fcVM{}, err
	}
	return vm, nil
}

func saveFCMetadata(path string, vm fcVM) error {
	data, err := json.MarshalIndent(vm, "", "  ")
	if err != nil {
		return err
	}
	// 0644: metadata holds no secrets (paths, PID, IP/MAC, status) and must
	// stay readable by other local accounts so `onctl ls` sees VMs deployed
	// by root under the shared StateDir.
	return os.WriteFile(path, data, 0644)
}

// isAlive reports whether vm's firecracker process is actually running and
// still bound to vm's socket, guarding against a persisted PID that is
// either dead or was reused by an unrelated process after a VMM exit or
// host reboot.
func (p ProviderFC) isAlive(vm fcVM) bool {
	return vm.PID > 0 && p.Process.IsRunning(vm.PID) && p.Process.Owns(vm.PID, vm.SocketPath)
}

// loadAndReconcile loads a microVM's on-disk metadata and, if its status
// claims the process is running but the firecracker process is no longer
// alive, rewrites the persisted status to "dead". Without this, status read
// straight off disk (written once at Deploy/Resume time) keeps reporting a
// microVM as live indefinitely after the process dies out-of-band, e.g. a
// host reboot, which every running firecracker process dies to. Paused VMs
// are deliberately excluded: Pause stops the firecracker process on
// purpose (that's the whole point — no compute cost while paused), so
// !isAlive is expected there, not evidence of an unexpected death.
func (p ProviderFC) loadAndReconcile(path string) (fcVM, error) {
	vm, err := loadFCMetadata(path)
	if err != nil {
		return fcVM{}, err
	}
	if vm.Status != fcStatusDead && vm.Status != fcStatusPaused && !p.isAlive(vm) {
		vm.Status = fcStatusDead
		if err := saveFCMetadata(path, vm); err != nil {
			log.Println("[DEBUG] failed to persist reconciled status for " + vm.Name + ": " + err.Error())
		}
	}
	return vm, nil
}

func mapFCVM(vm fcVM) Vm {
	return Vm{
		Provider:    "fc",
		ID:          vm.Name,
		Name:        vm.Name,
		IP:          vm.IPAddress,
		Type:        fmt.Sprintf("%dvcpu-%dmb", vm.VCPUCount, vm.MemSizeMib),
		Image:       vm.RootfsPath,
		BaseImage:   vm.BaseImagePath,
		EgressProxy: vm.EgressProxy,
		Status:      vm.Status,
		SSHPort:     vm.SSHPort,
		// Unlike ch (see ProviderCH.reconcileSSHReady), fc does not
		// TCP-probe to compute this: a Firecracker microVM boots in
		// milliseconds (the whole point of the technology -- see the
		// dashboard's own "boot in milliseconds" copy), so by the time
		// any caller sees this VM at all, Status=="running" is already an
		// accurate-enough proxy for "the guest is reachable." Probing
		// anyway would only add needless latency to List() (and, via
		// boxctl-vms-agent.sh's periodic poll, to every dashboard refresh)
		// for a distinction that isn't real for this provider.
		SSHReady:  vm.Status == fcStatusRunning,
		CreatedAt: vm.CreatedAt,
	}
}

// parseFCType parses a "<vcpu>vcpu-<mem>mb" type string (e.g.
// "2vcpu-1024mb"). If t is empty or doesn't match, the provided defaults are
// returned.
func parseFCType(t string, defaultVCPU, defaultMem int64) (vcpu, mem int64) {
	if t == "" {
		return defaultVCPU, defaultMem
	}
	var v, m int64
	if _, err := fmt.Sscanf(strings.ToLower(t), "%dvcpu-%dmb", &v, &m); err == nil && v > 0 && m > 0 {
		return v, m
	}
	return defaultVCPU, defaultMem
}

// fcTapName derives a deterministic, <=15 char TAP device name from
// the VM name (the Linux interface name length limit).
func fcTapName(vmName string) string {
	sum := md5.Sum([]byte(vmName))
	return "fc" + fmt.Sprintf("%x", sum)[:13]
}

// fcMAC derives a deterministic, locally-administered MAC address
// from the VM name so it stays stable across pause/resume.
func fcMAC(vmName string) string {
	sum := md5.Sum([]byte(vmName))
	return fmt.Sprintf("02:FC:%02x:%02x:%02x:%02x", sum[0], sum[1], sum[2], sum[3])
}

// sanitizeGuestHostname converts an onctl VM name into a Linux-hostname-safe
// string for injection into the guest's /etc/hostname: lowercase
// letters/digits/hyphens only, capped at 63 bytes (the RFC 1123 label
// limit, also under Linux's HOST_NAME_MAX). vmName isn't otherwise
// constrained to hostname-safe characters (see fcTapName/fcMAC hashing it
// for the same reason), and this value is written into a debugfs script
// verbatim — rejecting anything but a fixed safe charset avoids a stray
// space or newline in the name being interpreted as a second debugfs
// command. When the sanitized name overflows 63 bytes, the excess is
// replaced with a hash suffix of the full name (rather than a plain
// truncation) so that two names sharing a long common prefix — e.g. a
// controller-generated run ID appended after a long, identical prefix —
// still get distinct guest hostnames. Returns "" if nothing usable
// survives, telling the caller to leave the guest's baked-in placeholder
// hostname alone.
func sanitizeGuestHostname(vmName string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(vmName) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	s := strings.Trim(b.String(), "-")
	if len(s) <= 63 {
		return s
	}
	sum := md5.Sum([]byte(vmName))
	suffix := fmt.Sprintf("%x", sum)[:8]
	prefix := strings.Trim(s[:63-len(suffix)-1], "-")
	return prefix + "-" + suffix
}

// bridgeGatewayAndMask returns the gateway IP and dotted-decimal netmask for
// a bridge CIDR such as "172.16.0.1/24".
func bridgeGatewayAndMask(cidr string) (gateway, mask string, err error) {
	ip, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		return "", "", fmt.Errorf("invalid network %q: %w", cidr, err)
	}
	if ip.To4() == nil {
		return "", "", fmt.Errorf("only IPv4 networks are supported, got %q", cidr)
	}
	return ip.String(), net.IP(ipNet.Mask).String(), nil
}

// allocateFCIP returns the next free IPv4 address in cidr, skipping
// the network address, the gateway (first usable address), the broadcast
// address and any address in used.
func allocateFCIP(cidr string, used map[string]bool) (string, error) {
	gateway, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		return "", fmt.Errorf("invalid network %q: %w", cidr, err)
	}
	gateway = gateway.To4()
	if gateway == nil {
		return "", fmt.Errorf("only IPv4 networks are supported, got %q", cidr)
	}
	broadcast := make(net.IP, len(ipNet.IP.To4()))
	for i := range broadcast {
		broadcast[i] = ipNet.IP.To4()[i] | ^ipNet.Mask[i]
	}

	candidate := make(net.IP, len(gateway))
	copy(candidate, gateway)
	for ipNet.Contains(candidate) {
		if !candidate.Equal(gateway) && !candidate.Equal(broadcast) && !used[candidate.String()] {
			return candidate.String(), nil
		}
		incIP(candidate)
	}
	return "", fmt.Errorf("no free IP addresses available in %s", cidr)
}

func incIP(ip net.IP) {
	for i := len(ip) - 1; i >= 0; i-- {
		ip[i]++
		if ip[i] != 0 {
			return
		}
	}
}

// usedIPs returns the set of IP addresses already assigned to managed microVMs.
func (p ProviderFC) usedIPs() (map[string]bool, error) {
	all, err := p.listAll()
	if err != nil {
		return nil, err
	}
	used := make(map[string]bool, len(all))
	for _, vm := range all {
		if vm.IPAddress != "" {
			used[vm.IPAddress] = true
		}
	}
	return used, nil
}

// allocateAndReserveIP picks the next free IPv4 address in cidr and
// immediately persists it as a metadata.json stub for name, all under an
// exclusive lock — so a concurrent Deploy racing right behind this one
// (e.g. two jobs dispatched for the same repo at once) sees this address
// as already used via usedIPs, instead of both computing the same "next
// free" address from the same on-disk snapshot and colliding. The stub is
// overwritten by Deploy's normal final saveFCMetadata call once the
// microVM actually boots; if boot fails, the caller's existing cleanup
// (os.RemoveAll(vmDir)) removes it along with everything else.
func (p ProviderFC) allocateAndReserveIP(name, cidr string) (string, error) {
	lockPath := filepath.Join(p.Config.StateDir, "vms", ".ip.lock")
	if err := os.MkdirAll(filepath.Dir(lockPath), 0755); err != nil {
		return "", err
	}
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return "", fmt.Errorf("failed to open IP allocation lock %q: %w", lockPath, err)
	}
	defer func() { _ = lockFile.Close() }()
	if err := tools.Flock(lockFile); err != nil {
		return "", fmt.Errorf("failed to lock %q: %w", lockPath, err)
	}
	defer func() { _ = tools.Funlock(lockFile) }()

	used, err := p.usedIPs()
	if err != nil {
		return "", err
	}
	ip, err := allocateFCIP(cidr, used)
	if err != nil {
		return "", err
	}
	if err := saveFCMetadata(p.metadataPath(name), fcVM{Name: name, IPAddress: ip, CreatedAt: time.Now()}); err != nil {
		return "", fmt.Errorf("failed to reserve IP %s: %w", ip, err)
	}
	return ip, nil
}

// listAll returns the metadata for every managed microVM, regardless of status.
func (p ProviderFC) listAll() ([]fcVM, error) {
	root := filepath.Join(p.Config.StateDir, "vms")
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	vms := make([]fcVM, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		vm, err := p.loadAndReconcile(filepath.Join(root, e.Name(), "metadata.json"))
		if err != nil {
			log.Println("[DEBUG] skipping " + e.Name() + ": " + err.Error())
			continue
		}
		vms = append(vms, vm)
	}
	return vms, nil
}

// Deploy creates and boots a new microVM. If a microVM with the same name
// already exists and is alive, its current state is returned unchanged. If
// its record is stale (the firecracker process is no longer running, e.g.
// after a host reboot), the stale state is cleared and a fresh microVM is
// deployed in its place.
func (p ProviderFC) Deploy(server Vm) (Vm, error) {
	if server.Name == "" {
		return Vm{}, errors.New("vm name is required")
	}

	if existing, err := p.loadAndReconcile(p.metadataPath(server.Name)); err == nil {
		if existing.Status != fcStatusDead {
			log.Println("[DEBUG] microVM " + server.Name + " already exists")
			return mapFCVM(existing), nil
		}
		log.Println("[DEBUG] microVM " + server.Name + " has a stale record (firecracker process is no longer running); recreating")
		if existing.EgressProxy {
			p.tearDownEgress(server.Name, existing.TapDevice, true)
		}
		if existing.TapDevice != "" {
			if err := p.Net.DeleteTap(existing.TapDevice); err != nil {
				log.Println("[DEBUG] failed to delete stale tap device " + existing.TapDevice + ": " + err.Error())
			}
		}
		if err := os.RemoveAll(p.vmDir(server.Name)); err != nil {
			return Vm{}, fmt.Errorf("failed to remove stale microVM state: %w", err)
		}
	}

	kernelImage := p.Config.KernelImage
	if server.KernelImage != "" {
		kernelImage = server.KernelImage
	}
	rootfsImage := p.Config.RootfsImage
	if server.Image != "" {
		rootfsImage = server.Image
	}
	if kernelImage == "" || rootfsImage == "" {
		return Vm{}, errors.New("fc.kernelImage and fc.rootfsImage must be configured (see onctl init)")
	}
	if server.EgressProxy {
		// Fail before any work if the host isn't set up for it.
		if _, _, _, err := p.egressSupport(); err != nil {
			return Vm{}, err
		}
	}
	if ref, ok := strings.CutPrefix(rootfsImage, OCIImagePrefix); ok {
		resolver, ok := p.Rootfs.(OCIImageResolver)
		if !ok {
			return Vm{}, fmt.Errorf("rootfs image %s: this rootfs preparer can't build a rootfs from a container image", rootfsImage)
		}
		path, err := resolver.ResolveOCIImage(ref, filepath.Join(p.Config.StateDir, "images"))
		if err != nil {
			return Vm{}, fmt.Errorf("failed to build a rootfs from %s: %w", rootfsImage, err)
		}
		rootfsImage = path
	} else if resolver, ok := p.Rootfs.(NamedImageResolver); ok && IsFCImageName(rootfsImage) {
		path, err := resolver.ResolveNamedImage(rootfsImage, filepath.Join(p.Config.StateDir, "images"))
		if err != nil {
			return Vm{}, fmt.Errorf("%s isn't a file here, and getting it as a published image failed: %w", rootfsImage, err)
		}
		rootfsImage = path
	}

	dir := p.vmDir(server.Name)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return Vm{}, fmt.Errorf("failed to create vm directory: %w", err)
	}

	vcpu, mem := parseFCType(server.Type, p.Config.VCPUCount, p.Config.MemSizeMib)

	username := p.Config.Username
	if username == "" {
		username = "root"
	}

	var sshPublicKey string
	if server.SSHKeyID != "" {
		data, err := os.ReadFile(server.SSHKeyID)
		if err != nil {
			_ = os.RemoveAll(dir)
			return Vm{}, fmt.Errorf("failed to read SSH public key %q: %w", server.SSHKeyID, err)
		}
		sshPublicKey = strings.TrimSpace(string(data))
	}

	rootfsPath := filepath.Join(dir, "rootfs.ext4")
	if err := p.Rootfs.Prepare(rootfsImage, rootfsPath, sanitizeGuestHostname(server.Name), sshPublicKey, username); err != nil {
		_ = os.RemoveAll(dir)
		return Vm{}, fmt.Errorf("failed to prepare rootfs: %w", err)
	}
	rootfsSize := p.Config.RootfsSizeMib
	if server.DiskMiB > 0 {
		rootfsSize = server.DiskMiB
	}
	// MinDiskMiB only stands in when no size was named, and an image
	// already that big keeps its own.
	if rootfsSize == 0 && server.MinDiskMiB > 0 {
		if info, err := os.Stat(rootfsPath); err == nil && info.Size() < server.MinDiskMiB<<20 {
			rootfsSize = server.MinDiskMiB
		}
	}
	if rootfsSize > 0 {
		resizer, ok := p.Rootfs.(RootfsResizer)
		if !ok {
			_ = os.RemoveAll(dir)
			return Vm{}, errors.New("fc.rootfsSizeMib is set but this rootfs preparer can't grow a rootfs")
		}
		if err := resizer.GrowRootfs(rootfsPath, rootfsSize); err != nil {
			_ = os.RemoveAll(dir)
			return Vm{}, fmt.Errorf("failed to grow rootfs: %w", err)
		}
	}

	// Best-effort: a failure here only means this VM won't be eligible for
	// diff-based export later (see fcVM.BaseImagePath's doc comment) — it
	// must never fail Deploy itself over what's purely an optimization for
	// a later, unrelated feature. p.Rootfs might not implement
	// BaseImageIdentifier at all (see that interface's doc comment).
	baseImagePath := rootfsImage
	var baseImageSHA256 string
	var baseImageSizeBytes int64
	if identifier, ok := p.Rootfs.(BaseImageIdentifier); ok {
		if hash, size, err := identifier.BaseImageIdentity(rootfsImage); err != nil {
			log.Println("[DEBUG] failed to compute base image identity for " + rootfsImage + ": " + err.Error())
		} else {
			baseImageSHA256 = hash
			baseImageSizeBytes = size
		}
	}

	var cachePath string
	if p.Config.CacheImage != "" {
		cachePath = filepath.Join(dir, "cache.ext4")
		if err := p.Cache.Prepare(p.Config.CacheImage, cachePath, p.Config.CacheSizeMib); err != nil {
			_ = os.RemoveAll(dir)
			return Vm{}, fmt.Errorf("failed to prepare cache disk: %w", err)
		}
	}

	bridge := p.Config.Bridge
	if bridge == "" {
		bridge = "fcbr0"
	}
	cidr := p.Config.CIDR
	if cidr == "" {
		cidr = "172.16.0.1/24"
	}
	if err := p.Net.EnsureBridge(bridge, cidr); err != nil {
		_ = os.RemoveAll(dir)
		return Vm{}, fmt.Errorf("failed to set up bridge %q: %w", bridge, err)
	}

	tapDevice := fcTapName(server.Name)
	if err := p.Net.CreateTap(tapDevice, bridge); err != nil {
		_ = os.RemoveAll(dir)
		return Vm{}, fmt.Errorf("failed to create tap device: %w", err)
	}

	ip, err := p.allocateAndReserveIP(server.Name, cidr)
	if err != nil {
		_ = p.Net.DeleteTap(tapDevice)
		_ = os.RemoveAll(dir)
		return Vm{}, err
	}
	gateway, mask, err := bridgeGatewayAndMask(cidr)
	if err != nil {
		_ = p.Net.DeleteTap(tapDevice)
		_ = os.RemoveAll(dir)
		return Vm{}, err
	}

	// Best-effort: a leftover entry only delays the first connection.
	if err := p.Net.ForgetNeighbor(bridge, ip); err != nil {
		log.Println("[DEBUG] failed to drop stale neighbour entry for " + ip + " on " + bridge + ": " + err.Error())
	}

	if server.EgressProxy {
		if err := p.setUpEgress(server, rootfsPath, tapDevice, ip, gateway); err != nil {
			_ = p.Net.DeleteTap(tapDevice)
			_ = os.RemoveAll(dir)
			return Vm{}, err
		}
	}

	kernelArgs := p.kernelArgs(ip, gateway, mask)

	mac := fcMAC(server.Name)
	socketPath := filepath.Join(dir, "fc.sock")
	logFile := filepath.Join(dir, "fc.log")
	vsockPath := fcVsockPath(dir)

	pid, err := p.Process.Start(socketPath, FCVMConfig{
		CPUSet:      server.CPUSet,
		KernelImage: kernelImage,
		KernelArgs:  kernelArgs,
		RootfsPath:  rootfsPath,
		CachePath:   cachePath,
		VCPUCount:   vcpu,
		MemSizeMib:  mem,
		TapDevice:   tapDevice,
		MacAddress:  mac,
		VsockPath:   vsockPath,
	}, logFile)
	if err != nil {
		if server.EgressProxy {
			p.tearDownEgress(server.Name, tapDevice, true)
		}
		_ = p.Net.DeleteTap(tapDevice)
		_ = os.RemoveAll(dir)
		return Vm{}, fmt.Errorf("failed to start microVM: %w", err)
	}

	sshPort := server.SSHPort
	if sshPort == 0 {
		sshPort = 22
	}
	vm := fcVM{
		Name:               server.Name,
		PID:                pid,
		SocketPath:         socketPath,
		TapDevice:          tapDevice,
		IPAddress:          ip,
		EgressProxy:        server.EgressProxy,
		MacAddress:         mac,
		VCPUCount:          vcpu,
		MemSizeMib:         mem,
		Status:             fcStatusRunning,
		KernelImage:        kernelImage,
		RootfsPath:         rootfsPath,
		VsockPath:          vsockPath,
		CachePath:          cachePath,
		CacheImage:         p.Config.CacheImage,
		SSHPort:            sshPort,
		CreatedAt:          time.Now(),
		BaseImagePath:      baseImagePath,
		BaseImageSHA256:    baseImageSHA256,
		BaseImageSizeBytes: baseImageSizeBytes,
	}
	if err := saveFCMetadata(p.metadataPath(server.Name), vm); err != nil {
		return Vm{}, fmt.Errorf("microVM started but failed to persist metadata: %w", err)
	}
	return mapFCVM(vm), nil
}

// kernelArgs is the guest kernel command line: the configured (or default)
// args plus the static IP configuration for eth0. Shared by Deploy and
// Restart so a restarted VM comes back on exactly the network settings it
// was deployed with.
func (p ProviderFC) kernelArgs(ip, gateway, mask string) string {
	args := strings.TrimSpace(p.Config.KernelArgs)
	if args == "" {
		args = defaultFCKernelArgs
	}
	return fmt.Sprintf("%s ip=%s::%s:%s::eth0:off", args, ip, gateway, mask)
}

// Destroy stops the microVM (if running), removes its TAP device and deletes
// its on-disk state.
func (p ProviderFC) Destroy(server Vm) error {
	if server.Name == "" {
		return errors.New("vm name is required")
	}
	vm, err := loadFCMetadata(p.metadataPath(server.Name))
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("no microVM found with name %q", server.Name)
		}
		return err
	}
	if vm.CachePath != "" && vm.CacheImage != "" && p.Cache != nil {
		// Best-effort: flush the guest's dirty pages for the cache drive
		// through virtio-blk before merging its contents back and killing
		// the process. A failure here (unreachable guest, SSH timeout)
		// must not block destroy — worst case the merge picks up a
		// slightly staler cache state, still strictly better than
		// discarding this job's compiled output entirely.
		if p.isAlive(vm) {
			p.flushGuestFilesystem(vm)
		}
		if err := p.Cache.MergeBack(vm.CachePath, vm.CacheImage); err != nil {
			log.Println("[DEBUG] failed to merge cache disk back into " + vm.CacheImage + " for " + server.Name + ": " + err.Error())
		}
	}
	if vm.PID > 0 && p.Process.IsRunning(vm.PID) {
		if !p.Process.Owns(vm.PID, vm.SocketPath) {
			log.Println("[DEBUG] persisted PID " + fmt.Sprint(vm.PID) + " for " + server.Name + " is no longer the firecracker process for this microVM; skipping stop")
		} else if err := p.Process.Stop(vm.PID); err != nil {
			return fmt.Errorf("failed to stop microVM: %w", withRootHint(server.Name, err))
		}
	}
	if vm.EgressProxy {
		p.tearDownEgress(server.Name, vm.TapDevice, true)
	}
	if vm.TapDevice != "" {
		if err := p.Net.DeleteTap(vm.TapDevice); err != nil {
			log.Println("[DEBUG] failed to delete tap device " + vm.TapDevice + ": " + err.Error())
		}
	}
	return os.RemoveAll(p.vmDir(server.Name))
}

// withRootHint appends a "re-run with sudo" hint to err when it is a
// permission error. The firecracker process and its API socket belong to
// whoever created the microVM (root, since Deploy needs CAP_NET_ADMIN), so
// a non-root onctl can see the VM but gets EACCES/EPERM when signalling the
// process or connecting to the socket.
func withRootHint(name string, err error) error {
	if errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("%w (microVM %q is owned by another user, typically root; re-run with sudo)", err, name)
	}
	return err
}

// flushGuestFilesystem asks vm's guest to flush all filesystem write
// buffers (a global sync, not scoped to any particular mountpoint — onctl
// has no visibility into where any given drive was mounted, that's an
// internal convention of whatever apply script attached it). Used before
// Destroy merges cache-disk changes back into the golden image, and before
// a cold (non-hot) Pause snapshot, so the snapshot picks up a consistent
// on-disk state rather than whatever was last flushed by the guest kernel's
// own timers. Best-effort: errors are only logged, never returned, so an
// unreachable guest can't block either caller.
func (p ProviderFC) flushGuestFilesystem(vm fcVM) {
	if p.Config.PrivateKey == "" || vm.IPAddress == "" {
		return
	}
	key, err := os.ReadFile(p.Config.PrivateKey)
	if err != nil {
		log.Println("[DEBUG] failed to read SSH private key for guest filesystem sync: " + err.Error())
		return
	}
	username := p.Config.Username
	if username == "" {
		username = "root"
	}
	r := &tools.Remote{
		Username:    username,
		IPAddress:   vm.IPAddress,
		SSHPort:     22,
		PrivateKey:  string(key),
		DialTimeout: 5 * time.Second,
	}
	if _, err := r.RemoteRun(&tools.RemoteRunConfig{Command: "sync"}); err != nil {
		log.Println("[DEBUG] guest filesystem sync over SSH failed for " + vm.Name + " (proceeding anyway): " + err.Error())
	}
}

// Pause freezes the microVM's vCPUs, writes a full Firecracker snapshot
// (device state + guest memory) to disk under its vmDir, then stops the
// firecracker process and tears down its TAP device — mirroring the other
// providers' Pause (snapshot, then delete the compute so it stops costing
// anything). The VM's rootfs image is left in place; together with the
// snapshot files it fully describes the microVM, so copying the whole
// vmDir to another host's identically-configured StateDir (same VM name)
// and running Resume there restores it — the point of the exercise. hot
// skips a best-effort guest filesystem sync first; the default (cold)
// syncs so the snapshot picks up a consistent on-disk state.
func (p ProviderFC) Pause(server Vm, hot bool) error {
	vm, err := loadFCMetadata(p.metadataPath(server.Name))
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("no microVM found with name %q", server.Name)
		}
		return err
	}
	if vm.Status == fcStatusPaused {
		return nil
	}
	if !p.isAlive(vm) {
		return fmt.Errorf("microVM %q is not running", server.Name)
	}
	if !hot {
		p.flushGuestFilesystem(vm)
	}
	if err := p.API.SetState(vm.SocketPath, "Paused"); err != nil {
		return fmt.Errorf("failed to pause microVM: %w", withRootHint(server.Name, err))
	}
	statePath := p.snapshotStatePath(server.Name)
	memPath := p.snapshotMemFilePath(server.Name)
	if err := p.API.CreateSnapshot(vm.SocketPath, statePath, memPath); err != nil {
		// Don't leave the microVM stuck frozen with nothing to show for it.
		if resumeErr := p.API.SetState(vm.SocketPath, "Resumed"); resumeErr != nil {
			log.Println("[DEBUG] failed to resume " + server.Name + " after a failed snapshot attempt: " + resumeErr.Error())
		}
		return fmt.Errorf("failed to snapshot microVM: %w", err)
	}
	if err := p.Process.Stop(vm.PID); err != nil {
		return fmt.Errorf("microVM %q snapshotted but failed to stop its process (snapshot files at %s are still usable): %w", server.Name, p.vmDir(server.Name), withRootHint(server.Name, err))
	}
	if vm.EgressProxy {
		// The sandbox stays registered: the VM keeps its IP and token.
		p.tearDownEgress(server.Name, vm.TapDevice, false)
	}
	if vm.TapDevice != "" {
		if err := p.Net.DeleteTap(vm.TapDevice); err != nil {
			log.Println("[DEBUG] failed to delete tap device " + vm.TapDevice + " during pause: " + err.Error())
		}
	}
	vm.Status = fcStatusPaused
	vm.PID = 0
	vm.SnapshotStatePath = statePath
	vm.SnapshotMemFilePath = memPath
	if err := saveFCMetadata(p.metadataPath(server.Name), vm); err != nil {
		return fmt.Errorf("microVM %q snapshotted and stopped but failed to save metadata (snapshot files at %s are still usable): %w", server.Name, p.vmDir(server.Name), err)
	}
	return nil
}

// Resume restarts a paused microVM from the snapshot Pause wrote: it starts
// a fresh (unconfigured) firecracker process, recreates the TAP device (TAP
// devices are host-local and never survive a snapshot/restore), and loads
// the snapshot into the new process with that TAP device network-overridden
// in. Works unmodified against a vmDir copied in from another host, which
// is the whole point — the snapshot + rootfs image is a fully portable
// microVM.
//
// A vmDir copied in under another name needs more: a snapshot records its
// drives' and vsock socket's absolute paths, in the VM directory it was
// taken in, and firecracker can override a vsock path at load but not a
// drive's. So when the snapshot names another VM's directory, the process
// is started with this VM's directory bind-mounted over that one -- for it
// alone, so another VM still living there is never touched -- loaded
// paused, its drives pointed at this VM's own files, and only then resumed.
// The next Pause records those, but not the kernel path the boot source
// keeps: a moved VM whose kernel is in its own directory takes this route
// on every resume. Firecracker's drive_overrides (firecracker-microvm/
// firecracker#5774, unreleased as of 1.17) would replace the mount.
func (p ProviderFC) Resume(server Vm) (Vm, error) {
	vm, err := loadFCMetadata(p.metadataPath(server.Name))
	if err != nil {
		if os.IsNotExist(err) {
			return Vm{}, fmt.Errorf("no microVM found with name %q", server.Name)
		}
		return Vm{}, err
	}
	if vm.Status != fcStatusPaused {
		return mapFCVM(vm), nil
	}
	if vm.SnapshotStatePath == "" || vm.SnapshotMemFilePath == "" {
		return Vm{}, fmt.Errorf("microVM %q has no snapshot to resume from", server.Name)
	}
	if _, err := os.Stat(vm.SnapshotStatePath); err != nil {
		return Vm{}, fmt.Errorf("snapshot state file for %q: %w", server.Name, err)
	}
	if _, err := os.Stat(vm.SnapshotMemFilePath); err != nil {
		return Vm{}, fmt.Errorf("snapshot memory file for %q: %w", server.Name, err)
	}

	dir := p.vmDir(server.Name)
	snap, err := os.ReadFile(vm.SnapshotStatePath)
	if err != nil {
		return Vm{}, fmt.Errorf("snapshot state file for %q: %w", server.Name, err)
	}
	from, err := snapshotTakenIn(snap, filepath.Join(p.Config.StateDir, "vms"), dir)
	if err != nil {
		return Vm{}, fmt.Errorf("microVM %q: %w", server.Name, err)
	}
	var mounts []FCBindMount
	if from != "" {
		// The copy's metadata can still name files in from -- boxctl-vms's
		// import rewrites some paths but not the vsock or cache disk's --
		// and none of them may be used, let alone removed: another VM may
		// live there.
		for _, path := range []*string{&vm.RootfsPath, &vm.CachePath, &vm.VsockPath, &vm.SocketPath, &vm.KernelImage} {
			if rel, err := filepath.Rel(from, *path); *path != "" && err == nil && !strings.HasPrefix(rel, "..") {
				*path = filepath.Join(dir, rel)
			}
		}
		// The mount needs a directory to go on. One made here stays empty
		// on the host and goes once the load is done; removing it then
		// detaches the process's mount, which no longer matters -- it
		// holds its files open, and every path it keeps using is this
		// VM's own by then.
		if _, err := os.Stat(from); os.IsNotExist(err) {
			if err := os.Mkdir(from, 0755); err != nil {
				return Vm{}, fmt.Errorf("microVM %q: %w", server.Name, err)
			}
			defer func() { _ = os.Remove(from) }()
		}
		mounts = []FCBindMount{{Source: dir, Target: from}}
	}

	bridge := p.Config.Bridge
	if bridge == "" {
		bridge = "fcbr0"
	}
	cidr := p.Config.CIDR
	if cidr == "" {
		cidr = "172.16.0.1/24"
	}
	if err := p.Net.EnsureBridge(bridge, cidr); err != nil {
		return Vm{}, fmt.Errorf("failed to set up bridge %q: %w", bridge, err)
	}

	tapDevice := vm.TapDevice
	if tapDevice == "" {
		tapDevice = fcTapName(server.Name)
	}
	if err := p.Net.CreateTap(tapDevice, bridge); err != nil {
		return Vm{}, fmt.Errorf("failed to create tap device: %w", err)
	}
	cut := false
	if vm.EgressProxy {
		if err := p.restrictEgress(server.Name, tapDevice, vm.IPAddress); err != nil {
			_ = p.Net.DeleteTap(tapDevice)
			return Vm{}, err
		}
		cut = !p.restoredSandbox(server.Name, vm.IPAddress)
	}

	logFile := filepath.Join(dir, "fc.log")
	// The snapshot brings the vsock device back on the path it was taken
	// with -- this VM's own, unless it moved (above).
	removeStaleVsock(vm.VsockPath)
	pid, err := p.Process.StartBare(vm.SocketPath, logFile, mounts)
	if err != nil {
		_ = p.Net.DeleteTap(tapDevice)
		return Vm{}, fmt.Errorf("failed to start microVM process: %w", err)
	}

	overrides := []FCNetworkOverride{{IfaceID: "eth0", TapDevice: tapDevice}}
	vsockPath := ""
	if from != "" && vm.VsockPath != "" && strings.Contains(string(snap), filepath.Join(from, filepath.Base(vm.VsockPath))) {
		vsockPath = vm.VsockPath
	}
	if err := p.API.LoadSnapshot(vm.SocketPath, vm.SnapshotStatePath, vm.SnapshotMemFilePath, from == "", overrides, vsockPath); err != nil {
		_ = p.Process.Stop(pid)
		_ = p.Net.DeleteTap(tapDevice)
		return Vm{}, fmt.Errorf("failed to load microVM snapshot: %w", err)
	}
	if from != "" {
		if err := p.repointMovedDrives(vm, snap, from); err != nil {
			_ = p.Process.Stop(pid)
			_ = p.Net.DeleteTap(tapDevice)
			return Vm{}, fmt.Errorf("microVM %q: %w", server.Name, err)
		}
	}

	vm.PID = pid
	vm.TapDevice = tapDevice
	vm.Status = fcStatusRunning
	if err := saveFCMetadata(p.metadataPath(server.Name), vm); err != nil {
		// Don't leave an unrecorded VMM running: a retried Resume would
		// start a second process from the same snapshot and fight it for
		// the API socket and TAP device.
		_ = p.Process.Stop(pid)
		_ = p.Net.DeleteTap(tapDevice)
		return Vm{}, fmt.Errorf("microVM %q resumed but failed to save metadata: %w", server.Name, err)
	}
	started := mapFCVM(vm)
	started.EgressCut = cut
	return started, nil
}

// repointMovedDrives points the drives of vm, loaded paused from a
// snapshot taken in directory from, at vm's own files, then resumes it.
func (p ProviderFC) repointMovedDrives(vm fcVM, snap []byte, from string) error {
	drives := map[string]string{"rootfs": vm.RootfsPath}
	if vm.CachePath != "" && strings.Contains(string(snap), filepath.Join(from, filepath.Base(vm.CachePath))) {
		drives["cache"] = vm.CachePath
	}
	for id, path := range drives {
		if err := p.API.UpdateDrive(vm.SocketPath, id, path); err != nil {
			return fmt.Errorf("failed to point drive %s at %s: %w", id, path, err)
		}
	}
	if err := p.API.SetState(vm.SocketPath, "Resumed"); err != nil {
		return fmt.Errorf("failed to resume after loading its snapshot: %w", err)
	}
	return nil
}

// snapshotTakenIn returns the VM directory under vmsRoot that snapshot
// snap was taken in, when that isn't dir, or "" when it is (or names
// none). Firecracker's snapshot format (bitcode) stores strings' bytes back
// to back, so a path's end can't be found -- but a VM directory's name
// always ends at the next "/".
func snapshotTakenIn(snap []byte, vmsRoot, dir string) (string, error) {
	re := regexp.MustCompile(regexp.QuoteMeta(vmsRoot+"/") + `([A-Za-z0-9._-]+)/`)
	var found []string
	for _, m := range re.FindAllSubmatch(snap, -1) {
		d := filepath.Join(vmsRoot, string(m[1]))
		if d != filepath.Clean(dir) && !slices.Contains(found, d) {
			found = append(found, d)
		}
	}
	switch len(found) {
	case 0:
		return "", nil
	case 1:
		return found[0], nil
	default:
		return "", fmt.Errorf("its snapshot names several other VMs' directories (%s), so it can't be resumed; `onctl restart` cold-boots it from its own disk", strings.Join(found, ", "))
	}
}

// Restart cold-boots an existing microVM from its own disk: it stops the
// firecracker process if one is running (after a best-effort guest
// filesystem sync), recreates the TAP device and boots a fresh VMM against
// the VM's existing rootfs (and cache disk, if any) with the same IP, MAC,
// vCPUs and memory. Unlike Resume, guest memory isn't restored -- to the
// guest this is a reboot.
//
// opts.KernelImage, when set, replaces the kernel the VM boots and is
// recorded in its metadata, so later restarts keep it. This is the only way
// to move an existing VM to a new kernel without losing its disk: a
// snapshot carries the kernel it was taken under, and Deploy over a stale
// record starts from a fresh rootfs.
//
// Works on a running, a paused (its snapshot is discarded, so anything only
// in memory at Pause time is lost -- a non-hot Pause synced the disk first)
// and a dead VM, e.g. after a host reboot, which previously could only be
// recovered by destroying and redeploying it.
func (p ProviderFC) Restart(server Vm, opts RestartOptions) (Vm, error) {
	if server.Name == "" {
		return Vm{}, errors.New("vm name is required")
	}
	vm, err := loadFCMetadata(p.metadataPath(server.Name))
	if err != nil {
		if os.IsNotExist(err) {
			return Vm{}, fmt.Errorf("no microVM found with name %q", server.Name)
		}
		return Vm{}, err
	}

	kernelImage := opts.KernelImage
	if kernelImage == "" {
		kernelImage = vm.KernelImage
	}
	if kernelImage == "" {
		kernelImage = p.Config.KernelImage
	}
	if _, err := os.Stat(kernelImage); err != nil {
		return Vm{}, fmt.Errorf("kernel image for %q: %w", server.Name, err)
	}
	if _, err := os.Stat(vm.RootfsPath); err != nil {
		return Vm{}, fmt.Errorf("rootfs of %q: %w", server.Name, err)
	}
	if vm.CachePath != "" {
		if _, err := os.Stat(vm.CachePath); err != nil {
			return Vm{}, fmt.Errorf("cache disk of %q: %w", server.Name, err)
		}
	}

	if p.isAlive(vm) {
		p.flushGuestFilesystem(vm)
		if err := p.Process.Stop(vm.PID); err != nil {
			return Vm{}, fmt.Errorf("failed to stop microVM %q: %w", server.Name, withRootHint(server.Name, err))
		}
	}
	if vm.TapDevice != "" {
		if err := p.Net.DeleteTap(vm.TapDevice); err != nil {
			log.Println("[DEBUG] failed to delete tap device " + vm.TapDevice + " before restart: " + err.Error())
		}
	}

	bridge := p.Config.Bridge
	if bridge == "" {
		bridge = "fcbr0"
	}
	cidr := p.Config.CIDR
	if cidr == "" {
		cidr = "172.16.0.1/24"
	}
	if err := p.Net.EnsureBridge(bridge, cidr); err != nil {
		return Vm{}, fmt.Errorf("failed to set up bridge %q: %w", bridge, err)
	}
	gateway, mask, err := bridgeGatewayAndMask(cidr)
	if err != nil {
		return Vm{}, err
	}
	tapDevice := vm.TapDevice
	if tapDevice == "" {
		tapDevice = fcTapName(server.Name)
	}
	if err := p.Net.CreateTap(tapDevice, bridge); err != nil {
		return Vm{}, fmt.Errorf("failed to create tap device: %w", err)
	}
	cut := false
	if vm.EgressProxy {
		if err := p.restrictEgress(server.Name, tapDevice, vm.IPAddress); err != nil {
			_ = p.Net.DeleteTap(tapDevice)
			return Vm{}, err
		}
		cut = !p.restoredSandbox(server.Name, vm.IPAddress)
	}
	mac := vm.MacAddress
	if mac == "" {
		mac = fcMAC(server.Name)
	}
	socketPath := vm.SocketPath
	if socketPath == "" {
		socketPath = filepath.Join(p.vmDir(server.Name), "fc.sock")
	}
	// A cold boot configures every device afresh, so it's also how a VM
	// created before vsock devices gets one.
	if vm.VsockPath == "" {
		vm.VsockPath = fcVsockPath(p.vmDir(server.Name))
	}
	removeStaleVsock(vm.VsockPath)

	pid, err := p.Process.Start(socketPath, FCVMConfig{
		KernelImage: kernelImage,
		KernelArgs:  p.kernelArgs(vm.IPAddress, gateway, mask),
		RootfsPath:  vm.RootfsPath,
		CachePath:   vm.CachePath,
		VCPUCount:   vm.VCPUCount,
		MemSizeMib:  vm.MemSizeMib,
		TapDevice:   tapDevice,
		MacAddress:  mac,
		VsockPath:   vm.VsockPath,
	}, filepath.Join(p.vmDir(server.Name), "fc.log"))
	if err != nil {
		_ = p.Net.DeleteTap(tapDevice)
		// The old process is gone either way; record that rather than leave
		// metadata claiming a VM that isn't there.
		vm.PID = 0
		vm.Status = fcStatusDead
		if saveErr := saveFCMetadata(p.metadataPath(server.Name), vm); saveErr != nil {
			log.Println("[DEBUG] failed to record failed restart of " + server.Name + ": " + saveErr.Error())
		}
		return Vm{}, fmt.Errorf("failed to start microVM %q: %w", server.Name, err)
	}

	// A cold boot makes any pause snapshot meaningless (and wrong to resume
	// from: it would bring back the old kernel and pre-restart memory).
	for _, f := range []string{vm.SnapshotStatePath, vm.SnapshotMemFilePath} {
		if f != "" {
			_ = os.Remove(f)
		}
	}
	vm.SnapshotStatePath, vm.SnapshotMemFilePath = "", ""
	vm.PID = pid
	vm.Status = fcStatusRunning
	vm.KernelImage = kernelImage
	vm.TapDevice = tapDevice
	vm.MacAddress = mac
	vm.SocketPath = socketPath
	if err := saveFCMetadata(p.metadataPath(server.Name), vm); err != nil {
		// Same reasoning as Resume: never leave an unrecorded VMM running.
		_ = p.Process.Stop(pid)
		_ = p.Net.DeleteTap(tapDevice)
		return Vm{}, fmt.Errorf("microVM %q restarted but failed to save metadata: %w", server.Name, err)
	}
	started := mapFCVM(vm)
	started.EgressCut = cut
	return started, nil
}

// List returns all non-paused managed microVMs (see ListPaused for paused
// ones). A microVM whose firecracker process has died out-of-band (e.g. a
// host reboot, which no firecracker VMM survives) is included with status
// "dead" rather than the stale "running" last written to disk.
func (p ProviderFC) List() (VmList, error) {
	all, err := p.listAll()
	if err != nil {
		return VmList{}, err
	}
	var list VmList
	for _, vm := range all {
		if vm.Status == fcStatusPaused {
			continue
		}
		list.List = append(list.List, mapFCVM(vm))
	}
	return list, nil
}

// ListPaused returns all paused managed microVMs.
func (p ProviderFC) ListPaused() (VmList, error) {
	all, err := p.listAll()
	if err != nil {
		return VmList{}, err
	}
	var list VmList
	for _, vm := range all {
		if vm.Status == fcStatusPaused {
			list.List = append(list.List, mapFCVM(vm))
		}
	}
	return list, nil
}

// GetByName returns the named microVM, or a zero-value Vm if it doesn't exist.
func (p ProviderFC) GetByName(serverName string) (Vm, error) {
	vm, err := p.loadAndReconcile(p.metadataPath(serverName))
	if err != nil {
		if os.IsNotExist(err) {
			return Vm{}, nil
		}
		return Vm{}, err
	}
	return mapFCVM(vm), nil
}

// CreateSSHKey validates the given public key file and returns its absolute
// path. Unlike the remote providers there is no key registry to upload to:
// Deploy reads the key directly from this path and injects it into the
// microVM's rootfs.
func (p ProviderFC) CreateSSHKey(publicKeyFile string) (keyID string, err error) {
	data, err := os.ReadFile(publicKeyFile)
	if err != nil {
		return "", err
	}
	if _, _, _, _, err := ssh.ParseAuthorizedKey(data); err != nil {
		return "", fmt.Errorf("invalid SSH public key %q: %w", publicKeyFile, err)
	}
	return filepath.Abs(publicKeyFile)
}

// SSHInto connects to the microVM over its TAP device IP address.
func (p ProviderFC) SSHInto(serverName string, port int, privateKey string, command []string, stdio Stdio) error {
	vm, err := p.GetByName(serverName)
	if err != nil || vm.Name == "" {
		return errors.New("no microVM found with name " + serverName)
	}
	if vm.Status == fcStatusDead {
		return errors.New("microVM " + serverName + " is not running (its firecracker process is gone, e.g. after a host reboot) — destroy and recreate it")
	}
	username := p.Config.Username
	if username == "" {
		username = "root"
	}
	return tools.SSHIntoVM(tools.SSHIntoVMRequest{
		Stdin:          stdio.In,
		Stdout:         stdio.Out,
		Stderr:         stdio.Err,
		IPAddress:      vm.IP,
		User:           username,
		Port:           port,
		PrivateKeyFile: privateKey,
		Command:        command,
	})
}
