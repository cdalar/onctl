package cloud

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// FCEgressProxy configures sandbox-proxy (github.com/cdalar/sandbox-proxy)
// for microVMs deployed with Vm.EgressProxy. Such a VM can reach nothing but
// the proxy, which listens on the bridge address and applies the VM's
// policy, adding credentials the VM never holds.
type FCEgressProxy struct {
	// Port is the proxy's port on the bridge address (default 3128).
	Port int
	// CACert is the proxy's CA certificate (public part only), installed in
	// every egress VM's trust store.
	CACert string
	// SandboxesDir is the proxy's sandboxes_dir: onctl writes one sandbox
	// file per egress VM there on Deploy and removes it on Destroy
	// (default /run/sandbox-proxy/sandboxes.d).
	SandboxesDir string
	// Allow is the allow list (sandbox-proxy's rule format) given to every
	// egress VM's sandbox.
	Allow []map[string]any
}

// EgressFirewall is implemented by a NetworkManager that can confine a
// microVM's TAP device to the proxy (see internal/providerfc's nftables
// rules). Optional, like BaseImageIdentifier: only Deploy with
// Vm.EgressProxy needs it.
type EgressFirewall interface {
	// RestrictEgress lets the VM on tap (with this MAC and IP) reach only
	// gateway:proxyPort, replacing any rules it already has.
	RestrictEgress(tap, mac, ip, gateway string, proxyPort int) error
	// RemoveEgressRestriction drops tap's rules; none is not an error.
	RemoveEgressRestriction(tap string) error
}

// EgressConfigurer is implemented by a RootfsPreparer that can make a guest
// image trust the proxy CA and use the proxy.
type EgressConfigurer interface {
	ConfigureEgress(rootfsPath string, caPEM []byte, proxyURL string) error
}

func (c FCEgressProxy) port() int {
	if c.Port == 0 {
		return 3128
	}
	return c.Port
}

func (c FCEgressProxy) sandboxesDir() string {
	if c.SandboxesDir == "" {
		return "/run/sandbox-proxy/sandboxes.d"
	}
	return c.SandboxesDir
}

// egressSupport returns the provider's egress implementations, or an error
// naming what is missing, before Deploy does any work.
func (p ProviderFC) egressSupport() (EgressFirewall, EgressConfigurer, []byte, error) {
	fw, ok := p.Net.(EgressFirewall)
	if !ok {
		return nil, nil, nil, errors.New("egress proxy: this network manager can't restrict egress")
	}
	cfg, ok := p.Rootfs.(EgressConfigurer)
	if !ok {
		return nil, nil, nil, errors.New("egress proxy: this rootfs preparer can't configure a guest for it")
	}
	if p.Config.EgressProxy.CACert == "" {
		return nil, nil, nil, errors.New("egress proxy: fc.egressProxy.caCert is not configured")
	}
	ca, err := os.ReadFile(p.Config.EgressProxy.CACert)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("egress proxy: %w", err)
	}
	return fw, cfg, ca, nil
}

// setUpEgress confines a new VM to the proxy: guest trust and proxy
// settings in its (not yet booted) rootfs, its sandbox file for the proxy,
// and the firewall rules on its TAP device. On error, nothing it did is
// left behind.
func (p ProviderFC) setUpEgress(name, rootfsPath, tap, ip, gateway string) error {
	fw, cfg, ca, err := p.egressSupport()
	if err != nil {
		return err
	}
	token, err := randomToken()
	if err != nil {
		return err
	}
	url := fmt.Sprintf("http://%s:%s@%s:%d", name, token, gateway, p.Config.EgressProxy.port())
	if err := cfg.ConfigureEgress(rootfsPath, ca, url); err != nil {
		return fmt.Errorf("egress proxy: configure guest: %w", err)
	}
	if err := p.writeSandbox(name, ip, token); err != nil {
		return err
	}
	if err := fw.RestrictEgress(tap, fcMAC(name), ip, gateway, p.Config.EgressProxy.port()); err != nil {
		p.removeSandbox(name)
		return fmt.Errorf("egress proxy: firewall: %w", err)
	}
	return nil
}

// restrictEgress re-applies a VM's firewall rules after its TAP device was
// recreated (Resume, Restart).
func (p ProviderFC) restrictEgress(name, tap, ip string) error {
	fw, ok := p.Net.(EgressFirewall)
	if !ok {
		return errors.New("egress proxy: this network manager can't restrict egress")
	}
	gateway, _, err := bridgeGatewayAndMask(p.cidr())
	if err != nil {
		return err
	}
	if err := fw.RestrictEgress(tap, fcMAC(name), ip, gateway, p.Config.EgressProxy.port()); err != nil {
		return fmt.Errorf("egress proxy: firewall: %w", err)
	}
	return nil
}

// tearDownEgress removes a VM's firewall rules and, with sandbox, its
// sandbox file. Best effort: it runs while destroying or pausing a VM.
func (p ProviderFC) tearDownEgress(name, tap string, sandbox bool) {
	if fw, ok := p.Net.(EgressFirewall); ok && tap != "" {
		if err := fw.RemoveEgressRestriction(tap); err != nil {
			fmt.Fprintf(os.Stderr, "warning: egress proxy: removing firewall rules for %s: %v\n", name, err)
		}
	}
	if sandbox {
		p.removeSandbox(name)
	}
}

// sandboxFile is one sandbox in sandbox-proxy's sandboxes_dir format.
type sandboxFile struct {
	ID       string           `yaml:"id"`
	SourceIP string           `yaml:"source_ip"`
	Token    map[string]any   `yaml:"token"`
	Allow    []map[string]any `yaml:"allow"`
}

// writeSandbox registers the VM with the proxy: identified by its IP and a
// token (the password in the guest's proxy URL), with the configured allow
// list. The token file is written first and the sandbox file renamed into
// place, so the proxy never reads a half-written sandbox.
func (p ProviderFC) writeSandbox(name, ip, token string) error {
	dir := p.Config.EgressProxy.sandboxesDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("egress proxy: %w", err)
	}
	tokenPath := filepath.Join(dir, name+".token")
	if err := os.WriteFile(tokenPath, []byte(token+"\n"), 0o600); err != nil {
		return fmt.Errorf("egress proxy: %w", err)
	}
	b, err := yaml.Marshal(sandboxFile{
		ID: name, SourceIP: ip,
		Token: map[string]any{"from_file": tokenPath},
		Allow: p.Config.EgressProxy.Allow,
	})
	if err != nil {
		p.removeSandbox(name)
		return err
	}
	tmp := filepath.Join(dir, "."+name+".yaml.tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		p.removeSandbox(name)
		return fmt.Errorf("egress proxy: %w", err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, name+".yaml")); err != nil {
		_ = os.Remove(tmp)
		p.removeSandbox(name)
		return fmt.Errorf("egress proxy: %w", err)
	}
	return nil
}

func (p ProviderFC) removeSandbox(name string) {
	dir := p.Config.EgressProxy.sandboxesDir()
	for _, f := range []string{name + ".yaml", name + ".token"} {
		if err := os.Remove(filepath.Join(dir, f)); err != nil && !os.IsNotExist(err) {
			fmt.Fprintf(os.Stderr, "warning: egress proxy: %v\n", err)
		}
	}
}

func (p ProviderFC) cidr() string {
	if p.Config.CIDR == "" {
		return "172.16.0.1/24"
	}
	return p.Config.CIDR
}

func randomToken() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
