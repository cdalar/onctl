package box

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

// The user is the provider's configured one, else root, and the port 22.
func TestConnect_Defaults(t *testing.T) {
	key := filepath.Join(t.TempDir(), "id")
	require.NoError(t, os.WriteFile(key, []byte("PRIVATE"), 0o600))
	vm := cloud.Vm{Name: "web", IP: "10.0.0.2"}

	viper.Set("ch.vm.username", "ubuntu")
	t.Cleanup(func() { viper.Set("ch.vm.username", nil) })
	conn, err := Wrap("ch", cloud.ProviderCH{}).Connect(vm, ConnectOptions{KeyFile: key})
	require.NoError(t, err)
	assert.Equal(t, "ubuntu", conn.User())
	assert.Equal(t, 22, conn.r.SSHPort)

	conn, err = Wrap("fc", cloud.ProviderFC{}).Connect(vm, ConnectOptions{KeyFile: key})
	require.NoError(t, err)
	assert.Equal(t, "root", conn.User(), "no configured username is root")
}

// An encrypted key with no Passphrase callback fails with ErrEncryptedKey
// rather than prompting on a terminal a server doesn't have.
func TestConnect_EncryptedKeyWithoutPassphrase(t *testing.T) {
	conn, err := Wrap("fc", cloud.ProviderFC{}).Connect(cloud.Vm{Name: "web", IP: "127.0.0.1"}, ConnectOptions{KeyFile: writeEncryptedKey(t), Port: 1})
	require.NoError(t, err)
	assert.ErrorIs(t, conn.Open(), ErrEncryptedKey)
}

func writeEncryptedKey(t *testing.T) string {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	block, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte("secret"))
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "id_ed25519")
	require.NoError(t, os.WriteFile(path, pem.EncodeToMemory(block), 0o600))
	return path
}
