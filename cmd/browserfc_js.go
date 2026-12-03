//go:build js

package cmd

import (
	"fmt"
	"sort"
	"sync"
	"syscall/js"
	"time"

	"github.com/cdalar/onctl/pkg/cloud"
)

// browserFC is the fc provider in the page: `onctl -p fc up -n qwe`, with
// the tab as the host. A browser has no KVM to run firecracker on, so the
// microVM's VMM is v86 (an x86 emulator in WebAssembly,
// docs/static/play/linux.js) and its guest is Alpine Linux, booted from
// its kernel with fc's console and panic args. The lifecycle is fc's:
// create starts the VMM and the guest boots in the background, whether
// or not a terminal is on it; pause stops its vCPUs and resume carries on
// where it was; ssh is its serial console; destroy kills the VMM. A VMM
// that failed to boot is reported "dead", as fc reports a microVM whose
// firecracker process is gone, and restart (or create) boots it again.
// Nothing outlives the page.
type browserFC struct {
	mu  sync.Mutex
	vms map[string]cloud.Vm
	n   int
}

var (
	_ cloud.CloudProviderInterface = (*browserFC)(nil)
	_ cloud.ImageLister            = (*browserFC)(nil)
	_ cloud.SizeLister             = (*browserFC)(nil)
	_ cloud.Restarter              = (*browserFC)(nil)
)

// browserFCArgs are fc's default kernel args (defaultFCKernelArgs) but
// pci=off: v86's disk controller, which the guest finds its CD on, is a
// PCI device. modules= is what Alpine's initramfs loads to find it.
const browserFCArgs = "console=ttyS0 reboot=k panic=1 modules=loop,squashfs,sd-mod,usb-storage"

// The sizes are memory: v86 emulates one CPU.
var browserFCSizes = []cloud.CloudSize{
	{Name: "fc-128", VCPU: 1, MemoryMiB: 128, Arch: "x86"},
	{Name: "fc-256", VCPU: 1, MemoryMiB: 256, Arch: "x86", Default: true},
	{Name: "fc-512", VCPU: 1, MemoryMiB: 512, Arch: "x86"},
}

var browserFCImages = []cloud.CloudImage{
	{Name: "alpine-3.24", Description: "Alpine Linux 3.24 (virt kernel)", Type: "system", OSFlavor: "alpine", OSVersion: "3.24"},
}

func newBrowserFC() *browserFC { return &browserFC{vms: map[string]cloud.Vm{}} }

// fcProvider is the fc provider, kept across switches like demoProvider.
var fcProvider = newBrowserFC()

// linuxCall calls name on the page's globalThis.onctlLinux.
func linuxCall(name string, args ...any) (js.Value, error) {
	linux := js.Global().Get("onctlLinux")
	if !linux.Truthy() || !linux.Get(name).Truthy() {
		return js.Undefined(), errNeedsOnctl
	}
	return linux.Call(name, args...), nil
}

func browserFCMemory(size string) (int, error) {
	for _, s := range browserFCSizes {
		if s.Name == size {
			return s.MemoryMiB, nil
		}
	}
	return 0, fmt.Errorf("no size %s here: one of fc-128, fc-256, fc-512", size)
}

// boot starts vm's VMM in the page.
func (f *browserFC) boot(vm cloud.Vm) error {
	mem, err := browserFCMemory(vm.Type)
	if err != nil {
		return err
	}
	opts := js.Global().Get("Object").New()
	opts.Set("memoryMiB", mem)
	opts.Set("cmdline", browserFCArgs)
	_, err = linuxCall("boot", vm.Name, opts)
	return err
}

func (f *browserFC) Deploy(vm cloud.Vm) (cloud.Vm, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if vm.Name == "" {
		vm.Name = fmt.Sprintf("fc-%d", 1000+f.n+1)
	}
	if old, ok := f.vms[vm.Name]; ok && old.Status != "dead" {
		return cloud.Vm{}, fmt.Errorf("microVM %s already exists", vm.Name)
	}
	if vm.Type == "" {
		vm.Type = "fc-256"
	}
	if vm.Image == "" {
		vm.Image = browserFCImages[0].Name
	}
	if vm.Image != browserFCImages[0].Name {
		return cloud.Vm{}, fmt.Errorf("no image %s here: the page boots %s", vm.Image, browserFCImages[0].Name)
	}
	if err := f.boot(vm); err != nil {
		return cloud.Vm{}, err
	}
	f.n++
	vm.ID = fmt.Sprintf("%d", 1000+f.n)
	vm.Provider = "fc"
	vm.Location = "this tab"
	// fc's addresses: the bridge (172.16.0.1/24) is the gateway.
	vm.IP = fmt.Sprintf("172.16.0.%d", 1+f.n)
	vm.PrivateIP = vm.IP
	vm.SSHPort = 22
	vm.Status = "running"
	vm.SSHReady = false
	vm.CreatedAt = time.Now()
	f.vms[vm.Name] = vm
	return vm, nil
}

// state is what the page says of name's VMM: booting, ready (the guest
// is at its login or shell), paused, failed, or "" (there is none).
func (f *browserFC) state(name string) string {
	v, err := linuxCall("state", name)
	if err != nil || v.Type() != js.TypeString {
		return ""
	}
	return v.String()
}

func (f *browserFC) list(paused bool) cloud.VmList {
	f.mu.Lock()
	defer f.mu.Unlock()
	var l cloud.VmList
	for name, vm := range f.vms {
		switch f.state(name) {
		case "ready":
			vm.SSHReady = vm.Status == "running"
		case "failed", "":
			vm.Status, vm.SSHReady = "dead", false
		}
		f.vms[name] = vm
		if (vm.Status == "paused") == paused {
			l.List = append(l.List, vm)
		}
	}
	sort.Slice(l.List, func(i, j int) bool { return l.List[i].Name < l.List[j].Name })
	return l
}

func (f *browserFC) List() (cloud.VmList, error)       { return f.list(false), nil }
func (f *browserFC) ListPaused() (cloud.VmList, error) { return f.list(true), nil }

func (f *browserFC) get(name string) (cloud.Vm, error) {
	vm, ok := f.vms[name]
	if !ok {
		return cloud.Vm{}, fmt.Errorf("no microVM named %s", name)
	}
	return vm, nil
}

func (f *browserFC) Pause(vm cloud.Vm, _ bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, err := f.get(vm.Name)
	if err != nil {
		return err
	}
	if v.Status != "running" {
		return fmt.Errorf("microVM %s is %s, not running", v.Name, v.Status)
	}
	if _, err := linuxCall("pause", v.Name); err != nil {
		return err
	}
	v.Status, v.SSHReady = "paused", false
	f.vms[v.Name] = v
	return nil
}

func (f *browserFC) Resume(vm cloud.Vm) (cloud.Vm, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, err := f.get(vm.Name)
	if err != nil {
		return cloud.Vm{}, err
	}
	if v.Status != "paused" {
		return cloud.Vm{}, fmt.Errorf("microVM %s isn't paused", v.Name)
	}
	if _, err := linuxCall("resume", v.Name); err != nil {
		return cloud.Vm{}, err
	}
	v.Status = "running"
	f.vms[v.Name] = v
	return v, nil
}

// Restart boots a microVM's guest again, from scratch: the live ISO keeps
// nothing on a disk to come back to.
func (f *browserFC) Restart(vm cloud.Vm, _ cloud.RestartOptions) (cloud.Vm, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, err := f.get(vm.Name)
	if err != nil {
		return cloud.Vm{}, err
	}
	_, _ = linuxCall("forget", v.Name)
	if err := f.boot(v); err != nil {
		return cloud.Vm{}, err
	}
	v.Status, v.SSHReady = "running", false
	f.vms[v.Name] = v
	return v, nil
}

func (f *browserFC) Destroy(vm cloud.Vm) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := f.get(vm.Name); err != nil {
		return err
	}
	delete(f.vms, vm.Name)
	_, _ = linuxCall("forget", vm.Name)
	return nil
}

func (f *browserFC) GetByName(name string) (cloud.Vm, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.get(name)
}

// CreateSSHKey: the console needs no key.
func (f *browserFC) CreateSSHKey(string) (string, error) { return "serial-console", nil }

func (f *browserFC) SSHInto(string, int, string, []string, cloud.Stdio) error { return errNeedsOnctl }

func (f *browserFC) ListImages() ([]cloud.CloudImage, error) { return browserFCImages, nil }
func (f *browserFC) ListSizes() ([]cloud.CloudSize, error)   { return browserFCSizes, nil }
