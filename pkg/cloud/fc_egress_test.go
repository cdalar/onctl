package cloud

import (
	"encoding/json"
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
	// A host's encryption, as far as a test can tell: not the same bytes.
	seal, open := sealSecrets, openSecrets
	t.Cleanup(func() { sealSecrets, openSecrets = seal, open })
	flip := func(b []byte) ([]byte, error) {
		out := make([]byte, len(b))
		for i := range b {
			out[i] = b[i] ^ 0xff
		}
		return out, nil
	}
	sealSecrets, openSecrets = flip, flip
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

// A VM's own rules follow the configured ones, and a secret they name
// reaches the proxy as a host file -- never the VM's metadata, which
// onctl ls and the state dir show.
func TestProviderFC_Deploy_EgressSecrets(t *testing.T) {
	p, _, _, _ := newTestEgressFCProvider(t)
	_, err := p.Deploy(Vm{Name: "test-vm", EgressProxy: true,
		EgressAllow: []map[string]any{
			{"host": "api.github.com", "github_repos": []any{"o/r"},
				"inject": map[string]any{"header": "Authorization", "prefix": "Bearer ", "from_secret": "github"}},
		},
		EgressSecrets: map[string]string{"github": "ghp_secret"},
	})
	require.NoError(t, err)

	yamlPath, _ := sandboxPaths(p, "test-vm")
	b, err := os.ReadFile(yamlPath)
	require.NoError(t, err)
	var sb sandboxFile
	require.NoError(t, yaml.Unmarshal(b, &sb))
	require.Len(t, sb.Allow, 2)
	assert.Equal(t, "api.anthropic.com", sb.Allow[0]["host"], "configured rules first")
	inject := sb.Allow[1]["inject"].(map[string]any)
	assert.NotContains(t, inject, "from_secret", "the proxy doesn't know from_secret")
	secretPath := inject["from_file"].(string)
	got, err := os.ReadFile(secretPath)
	require.NoError(t, err)
	assert.Equal(t, "ghp_secret", string(got))
	info, err := os.Stat(secretPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	meta, err := os.ReadFile(p.metadataPath("test-vm"))
	require.NoError(t, err)
	assert.NotContains(t, string(meta), "ghp_secret")
	listed, err := p.GetByName("test-vm")
	require.NoError(t, err)
	assert.Nil(t, listed.EgressSecrets)

	require.NoError(t, p.Destroy(Vm{Name: "test-vm"}))
	assert.NoFileExists(t, secretPath, "a destroyed VM's secrets must not stay on the host")
}

func TestProviderFC_Deploy_EgressUnknownSecretFails(t *testing.T) {
	p, proc, _, _ := newTestEgressFCProvider(t)
	_, err := p.Deploy(Vm{Name: "test-vm", EgressProxy: true,
		EgressAllow: []map[string]any{{"host": "api.github.com", "inject": map[string]any{"header": "Authorization", "from_secret": "github"}}},
	})
	require.ErrorContains(t, err, `"github"`)
	assert.Equal(t, 0, proc.startCalls)
	_, statErr := os.Stat(filepath.Join(p.Config.EgressProxy.sandboxesDir(), "test-vm.token"))
	assert.True(t, os.IsNotExist(statErr))
}

// deployWithSecret deploys an egress VM whose rules need a credential.
func deployWithSecret(t *testing.T, p *ProviderFC) {
	t.Helper()
	kernel := filepath.Join(t.TempDir(), "vmlinux")
	require.NoError(t, os.WriteFile(kernel, []byte("k"), 0o644))
	p.Config.KernelImage = kernel
	_, err := p.Deploy(Vm{Name: "test-vm", EgressProxy: true,
		EgressAllow: []map[string]any{{"host": "ado.internal", "azure_devops_repos": []any{"c/p/r"},
			"inject": map[string]any{"basic_user": "pat", "from_secret": "azuredevops"}}},
		EgressSecrets: map[string]string{"azuredevops": "pat_secret"},
	})
	require.NoError(t, err)
}

// A host reboot empties /run, the proxy's sandboxes with it. The VM has to
// come back with the same access, as nobody is there to give it again:
// the token its disk has, its rules and its credential.
func TestProviderFC_EgressSurvivesAHostReboot(t *testing.T) {
	for name, start := range map[string]func(p ProviderFC) (Vm, error){
		"restart": func(p ProviderFC) (Vm, error) { return p.Restart(Vm{Name: "test-vm"}, RestartOptions{}) },
		"resume": func(p ProviderFC) (Vm, error) {
			return p.Resume(Vm{Name: "test-vm"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			p, _, _, _ := newTestEgressFCProvider(t)
			deployWithSecret(t, &p)
			if name == "resume" {
				require.NoError(t, p.Pause(Vm{Name: "test-vm"}, true))
			}
			yamlPath, tokenPath := sandboxPaths(p, "test-vm")
			wantYAML, err := os.ReadFile(yamlPath)
			require.NoError(t, err)
			wantToken, err := os.ReadFile(tokenPath)
			require.NoError(t, err)
			require.NoError(t, os.RemoveAll(p.Config.EgressProxy.sandboxesDir()))

			vm, err := start(p)
			require.NoError(t, err)
			assert.False(t, vm.EgressCut)
			got, err := os.ReadFile(yamlPath)
			require.NoError(t, err)
			assert.YAMLEq(t, string(wantYAML), string(got))
			got, err = os.ReadFile(tokenPath)
			require.NoError(t, err)
			assert.Equal(t, string(wantToken), string(got), "the guest's proxy URL has the old one")
			got, err = os.ReadFile(filepath.Join(p.Config.EgressProxy.sandboxesDir(), "test-vm.secrets", "azuredevops"))
			require.NoError(t, err)
			assert.Equal(t, "pat_secret", string(got))
		})
	}
}

// No credential may be readable in the VM's directory, which is on disk
// and gets copied; and it goes with the VM.
func TestProviderFC_EgressSecretsOnDiskAreEncrypted(t *testing.T) {
	p, _, _, _ := newTestEgressFCProvider(t)
	deployWithSecret(t, &p)
	saved := p.savedSandboxPath("test-vm")
	info, err := os.Stat(saved)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	b, err := os.ReadFile(saved)
	require.NoError(t, err)
	var s savedSandbox
	require.NoError(t, json.Unmarshal(b, &s))
	require.NotEmpty(t, s.Secrets)
	assert.NotContains(t, string(b)+string(s.Secrets), "pat_secret")
	require.NoError(t, p.Destroy(Vm{Name: "test-vm"}))
	assert.NoFileExists(t, saved)
}

// Where they can't be encrypted, credentials aren't kept at all. The VM is
// made, and says after a reboot that it is cut off, rather than come back
// with rules the proxy would apply without their credential.
func TestProviderFC_EgressSecretsNotKept(t *testing.T) {
	p, _, _, _ := newTestEgressFCProvider(t)
	sealSecrets = func([]byte) ([]byte, error) { return nil, errors.New("no systemd-creds") }
	deployWithSecret(t, &p)
	b, err := os.ReadFile(p.savedSandboxPath("test-vm"))
	require.NoError(t, err)
	assert.NotContains(t, string(b), "pat_secret")
	require.NoError(t, os.RemoveAll(p.Config.EgressProxy.sandboxesDir()))

	vm, err := p.Restart(Vm{Name: "test-vm"}, RestartOptions{})
	require.NoError(t, err)
	assert.True(t, vm.EgressCut)
	yamlPath, _ := sandboxPaths(p, "test-vm")
	assert.NoFileExists(t, yamlPath)
}

// One made by an onctl that kept nothing still starts, and says so.
func TestProviderFC_EgressNothingSaved(t *testing.T) {
	p, _, _, _ := newTestEgressFCProvider(t)
	deployWithSecret(t, &p)
	require.NoError(t, os.Remove(p.savedSandboxPath("test-vm")))
	vm, err := p.Restart(Vm{Name: "test-vm"}, RestartOptions{})
	require.NoError(t, err)
	assert.False(t, vm.EgressCut, "its sandbox is still there")
	require.NoError(t, os.RemoveAll(p.Config.EgressProxy.sandboxesDir()))
	vm, err = p.Restart(Vm{Name: "test-vm"}, RestartOptions{})
	require.NoError(t, err)
	assert.True(t, vm.EgressCut)
}
