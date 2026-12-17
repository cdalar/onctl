package cloud

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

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
func (p ProviderFC) setUpEgress(server Vm, rootfsPath, tap, ip, gateway string) error {
	name := server.Name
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
	if err := p.writeSandbox(server, ip, token); err != nil {
		return err
	}
	if err := fw.RestrictEgress(tap, fcMAC(name), ip, gateway, p.Config.EgressProxy.port()); err != nil {
		p.removeSandbox(name)
		return fmt.Errorf("egress proxy: firewall: %w", err)
	}
	if err := p.saveSandbox(server, token); err != nil {
		log.Printf("[WARN] egress proxy: a host reboot will cost %s its network: %v", name, err)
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
// list and the VM's own rules. The token and secret files are written
// first and the sandbox file renamed into place, so the proxy never reads
// a half-written sandbox.
func (p ProviderFC) writeSandbox(server Vm, ip, token string) error {
	name := server.Name
	dir := p.Config.EgressProxy.sandboxesDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("egress proxy: %w", err)
	}
	tokenPath := filepath.Join(dir, name+".token")
	if err := os.WriteFile(tokenPath, []byte(token+"\n"), 0o600); err != nil {
		return fmt.Errorf("egress proxy: %w", err)
	}
	own, err := p.writeSecrets(name, server.EgressAllow, server.EgressSecrets)
	if err != nil {
		p.removeSandbox(name)
		return err
	}
	b, err := yaml.Marshal(sandboxFile{
		ID: name, SourceIP: ip,
		Token: map[string]any{"from_file": tokenPath},
		Allow: append(slices.Clone(p.Config.EgressProxy.Allow), own...),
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

// savedSandbox is what of a VM's sandbox is kept in its directory, to give
// it back after a host reboot: the proxy's copy is in /run. The token is on
// the VM's disk as well. Secrets are encrypted for this host, so no
// credential is readable on disk, or in a copy of the directory elsewhere.
type savedSandbox struct {
	Token   string           `json:"token"`
	Allow   []map[string]any `json:"allow,omitempty"` // the VM's own rules
	Secrets []byte           `json:"secrets,omitempty"`
	// Unsaved is why Secrets is missing although the VM has some.
	Unsaved string `json:"unsaved,omitempty"`
}

func (p ProviderFC) savedSandboxPath(name string) string {
	return filepath.Join(p.vmDir(name), "egress.json")
}

// saveSandbox keeps the VM's sandbox for restoreSandbox.
func (p ProviderFC) saveSandbox(server Vm, token string) error {
	s := savedSandbox{Token: token, Allow: server.EgressAllow}
	if len(server.EgressSecrets) > 0 {
		raw, err := json.Marshal(server.EgressSecrets)
		if err != nil {
			return err
		}
		if s.Secrets, err = sealSecrets(raw); err != nil {
			s.Unsaved = err.Error()
			log.Printf("[WARN] egress proxy: %s's credentials can't be kept encrypted on this host, so a host reboot will cost it its network: %v", server.Name, err)
		}
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return os.WriteFile(p.savedSandboxPath(server.Name), b, 0o600)
}

// restoreSandbox gives a VM that starts again its sandbox at the proxy, if
// a host reboot took it.
func (p ProviderFC) restoreSandbox(name, ip string) error {
	if _, err := os.Stat(filepath.Join(p.Config.EgressProxy.sandboxesDir(), name+".yaml")); !os.IsNotExist(err) {
		return err
	}
	b, err := os.ReadFile(p.savedSandboxPath(name))
	if os.IsNotExist(err) {
		return errors.New("it was created before onctl kept what it needs")
	}
	if err != nil {
		return err
	}
	var s savedSandbox
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	if s.Unsaved != "" {
		return fmt.Errorf("its credentials weren't kept: %s", s.Unsaved)
	}
	vm := Vm{Name: name, EgressAllow: s.Allow}
	if len(s.Secrets) > 0 {
		raw, err := openSecrets(s.Secrets)
		if err != nil {
			return fmt.Errorf("decrypting its credentials: %w", err)
		}
		if err := json.Unmarshal(raw, &vm.EgressSecrets); err != nil {
			return err
		}
	}
	return p.writeSandbox(vm, ip, s.Token)
}

// restoredSandbox is restoreSandbox for a VM that runs either way; false
// means that the proxy refuses it.
func (p ProviderFC) restoredSandbox(name, ip string) bool {
	err := p.restoreSandbox(name, ip)
	if err != nil {
		// log, not stderr: the tui restarts VMs too, and owns the screen.
		log.Printf("[WARN] egress proxy: %s has no network: a host reboot removed its sandbox, and %v; create it again to give it one", name, err)
	}
	return err == nil
}

// sealSecrets and openSecrets encrypt for this host and decrypt, with the
// key systemd keeps for it (in the TPM too, if there is one). No PCRs: a
// firmware update mustn't lock the secrets. Variables for tests.
var (
	sealSecrets = func(raw []byte) ([]byte, error) { return systemdCreds(raw, "encrypt", "--tpm2-pcrs=") }
	openSecrets = func(sealed []byte) ([]byte, error) { return systemdCreds(sealed, "decrypt") }
)

func systemdCreds(in []byte, args ...string) ([]byte, error) {
	cmd := exec.Command("systemd-creds", append(args, "--name=onctl-egress", "-", "-")...)
	var stderr bytes.Buffer
	cmd.Stdin, cmd.Stderr = bytes.NewReader(in), &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("systemd-creds (systemd 250 or newer): %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func (p ProviderFC) removeSandbox(name string) {
	dir := p.Config.EgressProxy.sandboxesDir()
	for _, f := range []string{name + ".yaml", name + ".token", name + ".secrets"} {
		if err := os.RemoveAll(filepath.Join(dir, f)); err != nil {
			fmt.Fprintf(os.Stderr, "warning: egress proxy: %v\n", err)
		}
	}
}

// writeSecrets writes the VM's secrets to <sandboxesDir>/<name>.secrets
// and returns its rules with each inject's from_secret replaced by
// from_file naming that secret's file. A from_secret naming no secret is
// an error: the proxy would otherwise send the request without it.
func (p ProviderFC) writeSecrets(name string, rules []map[string]any, secrets map[string]string) ([]map[string]any, error) {
	dir := filepath.Join(p.Config.EgressProxy.sandboxesDir(), name+".secrets")
	if len(secrets) > 0 {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("egress proxy: %w", err)
		}
	}
	for key, value := range secrets {
		if key == "" || strings.ContainsAny(key, `/\`) || key[0] == '.' {
			return nil, fmt.Errorf("egress proxy: bad secret name %q", key)
		}
		if err := os.WriteFile(filepath.Join(dir, key), []byte(value), 0o600); err != nil {
			return nil, fmt.Errorf("egress proxy: %w", err)
		}
	}
	out := make([]map[string]any, 0, len(rules))
	for _, rule := range rules {
		inject, ok := rule["inject"].(map[string]any)
		if !ok {
			out = append(out, rule)
			continue
		}
		key, ok := inject["from_secret"]
		if !ok {
			out = append(out, rule)
			continue
		}
		k, _ := key.(string)
		if _, ok := secrets[k]; !ok {
			return nil, fmt.Errorf("egress proxy: rule for %v names secret %q, which isn't given", rule["host"], key)
		}
		inject = maps.Clone(inject)
		delete(inject, "from_secret")
		inject["from_file"] = filepath.Join(dir, k)
		rule = maps.Clone(rule)
		rule["inject"] = inject
		out = append(out, rule)
	}
	return out, nil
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
