package providerfc

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// realImage builds a small ext4 image holding the given files.
func realImage(t *testing.T, files map[string]string) string {
	t.Helper()
	for _, tool := range []string{"mkfs.ext4", "debugfs"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not available")
		}
	}
	root := t.TempDir()
	for path, content := range files {
		p := filepath.Join(root, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	}
	img := filepath.Join(t.TempDir(), "rootfs.ext4")
	require.NoError(t, os.WriteFile(img, nil, 0o600))
	require.NoError(t, os.Truncate(img, 16<<20))
	out, err := exec.Command("mkfs.ext4", "-q", "-F", "-d", root, img).CombinedOutput()
	require.NoError(t, err, string(out))
	return img
}

const proxyCA = "-----BEGIN CERTIFICATE-----\nPROXYCA\n-----END CERTIFICATE-----\n"

// The guest must trust the proxy CA in addition to, not instead of, the
// public roots (or every non-intercepted site breaks), and every SSH
// session must get the proxy settings.
func TestConfigureEgressRealExt4(t *testing.T) {
	img := realImage(t, map[string]string{
		"etc/ssl/certs/ca-certificates.crt": "PUBLIC ROOTS",
		"etc/environment":                   "LANG=C.UTF-8\n",
	})
	url := "http://vm1:tok@172.16.0.1:3128"
	require.NoError(t, DebugfsRootfsPreparer{}.ConfigureEgress(img, []byte(proxyCA), url))

	bundle, err := readDebugfsFile(img, guestCABundle)
	require.NoError(t, err)
	assert.Equal(t, "PUBLIC ROOTS\n"+proxyCA, string(bundle))

	ca, err := readDebugfsFile(img, "/usr/local/share/ca-certificates/sandbox-proxy.crt")
	require.NoError(t, err)
	assert.Equal(t, proxyCA, string(ca), "kept for update-ca-certificates runs in the guest")

	env, err := readDebugfsFile(img, "/etc/environment")
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(env), "LANG=C.UTF-8\n"), "existing settings are kept: %q", env)
	for _, line := range []string{
		"HTTPS_PROXY=" + url, "https_proxy=" + url,
		"NODE_EXTRA_CA_CERTS=" + guestCABundle, "REQUESTS_CA_BUNDLE=" + guestCABundle,
	} {
		assert.Contains(t, string(env), line+"\n")
	}
	out, err := exec.Command("e2fsck", "-f", "-n", img).CombinedOutput()
	assert.NoError(t, err, "image should check clean: %s", out)
}

// Without a CA bundle the guest would end up trusting only the proxy CA.
func TestConfigureEgressRefusesImageWithoutCABundle(t *testing.T) {
	img := realImage(t, map[string]string{"etc/hostname": "x\n"})
	err := DebugfsRootfsPreparer{}.ConfigureEgress(img, []byte(proxyCA), "http://x@y:1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no CA bundle")
}

func TestEgressRulesetNamesOnlyItsTap(t *testing.T) {
	rs := egressRuleset("fcabc", "02:FC:AA:BB:CC:DD", "172.16.0.5", "172.16.0.1", 3128)
	assert.Contains(t, rs, "table bridge onctl_egress_fcabc {")
	assert.Contains(t, rs, `ether saddr != 02:fc:aa:bb:cc:dd drop`, "MACs are compared lower-case")
	assert.NotContains(t, rs, "iifname \"fcabc\" accept", "nothing from the VM may be accepted wholesale")
}
