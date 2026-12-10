package cloud

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// egressNet is a fakeNetworkManager that also implements EgressFirewall.
type egressNet struct {
	*fakeNetworkManager
	restricted  map[string]string // tap -> "mac|ip|gateway|port"
	removed     []string
	restrictErr error
}

func (f *egressNet) RestrictEgress(tap, mac, ip, gateway string, port int) error {
	if f.restrictErr != nil {
		return f.restrictErr
	}
	f.restricted[tap] = fmt.Sprintf("%s|%s|%s|%d", mac, ip, gateway, port)
	return nil
}

func (f *egressNet) RemoveEgressRestriction(tap string) error {
	f.removed = append(f.removed, tap)
	delete(f.restricted, tap)
	return nil
}

// egressRootfs is a fakeRootfsPreparer that also implements EgressConfigurer.
type egressRootfs struct {
	*fakeRootfsPreparer
	ca       []byte
	proxyURL string
}

func (f *egressRootfs) ConfigureEgress(_ string, caPEM []byte, proxyURL string) error {
	f.ca, f.proxyURL = caPEM, proxyURL
	return nil
}

func newTestEgressFCProvider(t *testing.T) (ProviderFC, *fakeFCProcess, *egressNet, *egressRootfs) {
	t.Helper()
	p, proc, _, net, rootfs := newTestFCProvider(t)
	en := &egressNet{fakeNetworkManager: net, restricted: map[string]string{}}
	er := &egressRootfs{fakeRootfsPreparer: rootfs}
	p.Net, p.Rootfs = en, er
	ca := filepath.Join(t.TempDir(), "ca.crt")
	require.NoError(t, os.WriteFile(ca, []byte("TEST CA"), 0o600))
	p.Config.EgressProxy = FCEgressProxy{
		CACert:       ca,
		SandboxesDir: filepath.Join(t.TempDir(), "sandboxes.d"),
		Allow:        []map[string]any{{"host": "api.anthropic.com"}},
	}
	return p, proc, en, er
}

func sandboxPaths(p ProviderFC, name string) (string, string) {
	dir := p.Config.EgressProxy.sandboxesDir()
	return filepath.Join(dir, name+".yaml"), filepath.Join(dir, name+".token")
}

// The guest's proxy URL, the sandbox file and the firewall must agree: the
// proxy identifies the VM by its IP and the token in its URL, and the
// firewall lets that IP (and MAC) reach only the proxy's port.
func TestProviderFC_Deploy_EgressProxy(t *testing.T) {
	p, _, net, rootfs := newTestEgressFCProvider(t)
	vm, err := p.Deploy(Vm{Name: "test-vm", EgressProxy: true})
	require.NoError(t, err)
	assert.True(t, vm.EgressProxy)

	assert.Equal(t, []byte("TEST CA"), rootfs.ca)
	prefix := "http://test-vm:"
	require.True(t, strings.HasPrefix(rootfs.proxyURL, prefix), rootfs.proxyURL)
	token, hostPort, ok := strings.Cut(strings.TrimPrefix(rootfs.proxyURL, prefix), "@")
	require.True(t, ok)
	assert.Equal(t, "172.16.0.1:3128", hostPort)
	assert.Len(t, token, 48)

	yamlPath, tokenPath := sandboxPaths(p, "test-vm")
	b, err := os.ReadFile(tokenPath)
	require.NoError(t, err)
	assert.Equal(t, token+"\n", string(b), "the proxy must accept exactly the guest's token")
	info, err := os.Stat(tokenPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	b, err = os.ReadFile(yamlPath)
	require.NoError(t, err)
	var sb sandboxFile
	require.NoError(t, yaml.Unmarshal(b, &sb))
	assert.Equal(t, "test-vm", sb.ID)
	assert.Equal(t, vm.IP, sb.SourceIP)
	assert.Equal(t, map[string]any{"from_file": tokenPath}, sb.Token)
	assert.Equal(t, []map[string]any{{"host": "api.anthropic.com"}}, sb.Allow)

	tap := fcTapName("test-vm")
	assert.Equal(t, fmt.Sprintf("%s|%s|172.16.0.1|3128", fcMAC("test-vm"), vm.IP), net.restricted[tap])

	meta, err := loadFCMetadata(p.metadataPath("test-vm"))
	require.NoError(t, err)
	assert.True(t, meta.EgressProxy, "later Pause/Resume/Destroy rely on the record")
}

func TestProviderFC_Deploy_WithoutEgressProxyTouchesNothing(t *testing.T) {
	p, _, net, rootfs := newTestEgressFCProvider(t)
	_, err := p.Deploy(Vm{Name: "test-vm"})
	require.NoError(t, err)
	assert.Empty(t, rootfs.proxyURL)
	assert.Empty(t, net.restricted)
	_, err = os.Stat(p.Config.EgressProxy.sandboxesDir())
	assert.True(t, os.IsNotExist(err))
}

// A VM that asked for the proxy must never boot with open egress: a host
// that can't confine it fails Deploy before anything is created.
func TestProviderFC_Deploy_EgressProxyUnsupportedFailsEarly(t *testing.T) {
	cases := map[string]func(p *ProviderFC){
		"no firewall":   func(p *ProviderFC) { p.Net = p.Net.(*egressNet).fakeNetworkManager },
		"no configurer": func(p *ProviderFC) { p.Rootfs = p.Rootfs.(*egressRootfs).fakeRootfsPreparer },
		"no CA":         func(p *ProviderFC) { p.Config.EgressProxy.CACert = "" },
		"missing CA":    func(p *ProviderFC) { p.Config.EgressProxy.CACert = "/nonexistent/ca.crt" },
	}
	for name, breakIt := range cases {
		t.Run(name, func(t *testing.T) {
			p, proc, _, _ := newTestEgressFCProvider(t)
			breakIt(&p)
			_, err := p.Deploy(Vm{Name: "test-vm", EgressProxy: true})
			require.Error(t, err)
			assert.Equal(t, 0, proc.startCalls)
			_, statErr := os.Stat(p.vmDir("test-vm"))
			assert.True(t, os.IsNotExist(statErr), "no VM state may be left behind")
		})
	}
}

func TestProviderFC_Deploy_EgressFirewallFailureLeavesNothing(t *testing.T) {
	p, proc, net, _ := newTestEgressFCProvider(t)
	net.restrictErr = errors.New("nft failed")
	_, err := p.Deploy(Vm{Name: "test-vm", EgressProxy: true})
	require.ErrorContains(t, err, "nft failed")
	assert.Equal(t, 0, proc.startCalls, "the VM must not boot unconfined")
	yamlPath, tokenPath := sandboxPaths(p, "test-vm")
	assert.NoFileExists(t, yamlPath)
	assert.NoFileExists(t, tokenPath)
	assert.Contains(t, net.deleted, fcTapName("test-vm"))
}

func TestProviderFC_Deploy_StartFailureRemovesEgress(t *testing.T) {
	p, proc, net, _ := newTestEgressFCProvider(t)
	proc.startErr = errors.New("boom")
	_, err := p.Deploy(Vm{Name: "test-vm", EgressProxy: true})
	require.Error(t, err)
	yamlPath, tokenPath := sandboxPaths(p, "test-vm")
	assert.NoFileExists(t, yamlPath)
	assert.NoFileExists(t, tokenPath)
	assert.Empty(t, net.restricted)
}

func TestProviderFC_Destroy_RemovesEgress(t *testing.T) {
	p, _, net, _ := newTestEgressFCProvider(t)
	_, err := p.Deploy(Vm{Name: "test-vm", EgressProxy: true})
	require.NoError(t, err)

	require.NoError(t, p.Destroy(Vm{Name: "test-vm"}))
	assert.Empty(t, net.restricted)
	yamlPath, tokenPath := sandboxPaths(p, "test-vm")
	assert.NoFileExists(t, yamlPath, "a destroyed VM's IP must not keep its policy")
	assert.NoFileExists(t, tokenPath)
}

// Pause deletes the TAP device, so its rules go too; the sandbox stays so
// the resumed guest's token still works. Resume recreates the TAP and must
// confine it again before the guest runs.
func TestProviderFC_PauseResume_EgressProxy(t *testing.T) {
	p, _, net, _ := newTestEgressFCProvider(t)
	vm, err := p.Deploy(Vm{Name: "test-vm", EgressProxy: true})
	require.NoError(t, err)
	tap := fcTapName("test-vm")

	require.NoError(t, p.Pause(Vm{Name: "test-vm"}, true))
	assert.Contains(t, net.removed, tap)
	assert.Empty(t, net.restricted)
	yamlPath, tokenPath := sandboxPaths(p, "test-vm")
	assert.FileExists(t, yamlPath)
	assert.FileExists(t, tokenPath)

	_, err = p.Resume(Vm{Name: "test-vm"})
	require.NoError(t, err)
	assert.Equal(t, fmt.Sprintf("%s|%s|172.16.0.1|3128", fcMAC("test-vm"), vm.IP), net.restricted[tap])
}

func TestProviderFC_Restart_EgressProxyReappliesFirewall(t *testing.T) {
	p, _, net, _ := newTestEgressFCProvider(t)
	kernel := filepath.Join(t.TempDir(), "vmlinux")
	require.NoError(t, os.WriteFile(kernel, []byte("k"), 0o644))
	p.Config.KernelImage = kernel
	_, err := p.Deploy(Vm{Name: "test-vm", EgressProxy: true})
	require.NoError(t, err)
	delete(net.restricted, fcTapName("test-vm")) // as DeleteTap would

	_, err = p.Restart(Vm{Name: "test-vm"}, RestartOptions{})
	require.NoError(t, err)
	assert.Contains(t, net.restricted, fcTapName("test-vm"))
}
