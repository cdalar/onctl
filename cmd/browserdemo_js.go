//go:build js

package cmd

import (
	"fmt"
	"math/rand/v2"
	"sort"
	"sync"
	"syscall/js"
	"time"

	"github.com/cdalar/onctl/pkg/cloud"
)

// demo is the browser build's in-memory provider: a handful of made-up
// VMs to try the tui on without a cloud account, each of them a Linux in
// the user's browser tab (a shell boots Alpine there, linux.js). Create, pause, resume
// and destroy change them, with a short wait so the tui's spinners show,
// and nothing outlives the page. Its addresses are from 203.0.113.0/24,
// the documentation range, so none of them is anyone's.
type demo struct {
	mu  sync.Mutex
	vms map[string]cloud.Vm
	n   int
}

var (
	_ cloud.CloudProviderInterface = (*demo)(nil)
	_ cloud.ImageLister            = (*demo)(nil)
	_ cloud.SizeLister             = (*demo)(nil)
)

var demoSizes = []cloud.CloudSize{
	{Name: "small", VCPU: 1, MemoryMiB: 2048, DiskGiB: 20, Arch: "x86", HourlyPrice: "€0.006", MonthlyPrice: "€3.50"},
	{Name: "medium", VCPU: 2, MemoryMiB: 4096, DiskGiB: 40, Arch: "x86", HourlyPrice: "€0.012", MonthlyPrice: "€7.00", Default: true},
	{Name: "large", VCPU: 4, MemoryMiB: 8192, DiskGiB: 80, Arch: "x86", HourlyPrice: "€0.024", MonthlyPrice: "€14.00"},
	{Name: "arm-medium", VCPU: 2, MemoryMiB: 4096, DiskGiB: 40, Arch: "arm", HourlyPrice: "€0.010", MonthlyPrice: "€6.00"},
}

// demoImages is the one image a demo VM's shell really boots: Alpine, in
// the browser tab (docs/static/play/linux.js, web/linux/fetch.sh).
var demoImages = []cloud.CloudImage{
	{Name: "alpine-in-browser", Description: "Alpine Linux, run in your browser tab", Type: "system", OSFlavor: "alpine", OSVersion: "3.24"},
}

func newDemoProvider() *demo {
	d := &demo{vms: map[string]cloud.Vm{}}
	now := time.Now()
	for _, v := range []struct {
		name, size, image, status string
		age                       time.Duration
	}{
		{"web-1", "medium", "alpine-in-browser", "running", 72 * time.Hour},
		{"api-1", "large", "alpine-in-browser", "running", 30 * time.Hour},
		{"k3s-server", "medium", "alpine-in-browser", "running", 5 * time.Hour},
		{"build-cache", "small", "alpine-in-browser", "paused", 240 * time.Hour},
	} {
		d.add(cloud.Vm{Name: v.name, Type: v.size, Image: v.image, Status: v.status, CreatedAt: now.Add(-v.age)})
	}
	return d
}

// add files vm under its name with the rest made up: ID, address,
// location and what it has cost so far.
func (d *demo) add(vm cloud.Vm) cloud.Vm {
	d.n++
	vm.ID = fmt.Sprintf("%d", 1000+d.n)
	vm.Provider = "demo"
	vm.Location = "your-browser"
	vm.IP = fmt.Sprintf("203.0.113.%d", 10+d.n)
	vm.PrivateIP = fmt.Sprintf("10.0.0.%d", 10+d.n)
	vm.SSHPort = 22
	vm.SSHReady = vm.Status == "running"
	if vm.CreatedAt.IsZero() {
		vm.CreatedAt = time.Now()
	}
	for _, s := range demoSizes {
		if s.Name == vm.Type {
			var hourly float64
			_, _ = fmt.Sscanf(s.HourlyPrice, "€%f", &hourly)
			vm.Cost = cloud.CostStruct{Currency: "EUR", CostPerHour: hourly, CostPerMonth: hourly * 730,
				AccumulatedCost: hourly * time.Since(vm.CreatedAt).Hours()}
		}
	}
	d.vms[vm.Name] = vm
	return vm
}

// wait stands in for the cloud API's latency.
func (d *demo) wait() { time.Sleep(600*time.Millisecond + rand.N(900*time.Millisecond)) }

func (d *demo) list(paused bool) cloud.VmList {
	d.mu.Lock()
	defer d.mu.Unlock()
	var l cloud.VmList
	for _, vm := range d.vms {
		if (vm.Status == "paused") == paused {
			l.List = append(l.List, vm)
		}
	}
	sort.Slice(l.List, func(i, j int) bool { return l.List[i].Name < l.List[j].Name })
	return l
}

func (d *demo) List() (cloud.VmList, error)       { return d.list(false), nil }
func (d *demo) ListPaused() (cloud.VmList, error) { return d.list(true), nil }

func (d *demo) Deploy(vm cloud.Vm) (cloud.Vm, error) {
	d.wait()
	d.mu.Lock()
	defer d.mu.Unlock()
	if vm.Name == "" {
		vm.Name = fmt.Sprintf("demo-%d", 1000+d.n+1)
	}
	if _, ok := d.vms[vm.Name]; ok {
		return cloud.Vm{}, fmt.Errorf("a VM named %s exists", vm.Name)
	}
	if vm.Type == "" {
		vm.Type = "medium"
	}
	if vm.Image == "" {
		vm.Image = "alpine-in-browser"
	}
	vm.Status = "running"
	vm.CreatedAt = time.Time{}
	return d.add(vm), nil
}

func (d *demo) change(name string, f func(*cloud.Vm) error) (cloud.Vm, error) {
	d.wait()
	d.mu.Lock()
	defer d.mu.Unlock()
	vm, ok := d.vms[name]
	if !ok {
		return cloud.Vm{}, fmt.Errorf("no VM named %s", name)
	}
	if err := f(&vm); err != nil {
		return cloud.Vm{}, err
	}
	vm.SSHReady = vm.Status == "running"
	d.vms[name] = vm
	return vm, nil
}

func (d *demo) Pause(vm cloud.Vm, _ bool) error {
	_, err := d.change(vm.Name, func(v *cloud.Vm) error {
		if v.Status == "paused" {
			return fmt.Errorf("%s is paused already", v.Name)
		}
		v.Status = "paused"
		return nil
	})
	return err
}

func (d *demo) Resume(vm cloud.Vm) (cloud.Vm, error) {
	return d.change(vm.Name, func(v *cloud.Vm) error {
		if v.Status != "paused" {
			return fmt.Errorf("%s isn't paused", v.Name)
		}
		v.Status = "running"
		return nil
	})
}

func (d *demo) Destroy(vm cloud.Vm) error {
	d.wait()
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.vms[vm.Name]; !ok {
		return fmt.Errorf("no VM named %s", vm.Name)
	}
	delete(d.vms, vm.Name)
	// The Linux the page booted for its shell, if any, goes with it.
	if linux := js.Global().Get("onctlLinux"); linux.Truthy() {
		linux.Call("forget", vm.Name)
	}
	return nil
}

func (d *demo) GetByName(name string) (cloud.Vm, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	vm, ok := d.vms[name]
	if !ok {
		return cloud.Vm{}, fmt.Errorf("no VM named %s", name)
	}
	return vm, nil
}

func (d *demo) CreateSSHKey(string) (string, error) { return "demo-key", nil }

func (d *demo) SSHInto(string, int, string, []string, cloud.Stdio) error { return errNeedsOnctl }

func (d *demo) ListImages() ([]cloud.CloudImage, error) { return demoImages, nil }
func (d *demo) ListSizes() ([]cloud.CloudSize, error)   { return demoSizes, nil }
