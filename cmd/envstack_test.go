package cmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stackFakeProvider keeps the VMs it deploys, each with its own address,
// and the image its configuration named at the time (as aws reads it).
type stackFakeProvider struct {
	tuiFakeProvider
	images     []string
	failDeploy string
}

func (f *stackFakeProvider) Deploy(v cloud.Vm) (cloud.Vm, error) {
	if v.Name == f.failDeploy {
		return cloud.Vm{}, errors.New("no capacity")
	}
	f.images = append(f.images, viper.GetString("aws.vm.image"))
	f.calls = append(f.calls, "deploy "+v.Name)
	v.IP, v.Status = "10.0.0."+string(rune('1'+len(f.vms))), "running"
	f.vms = append(f.vms, v)
	return v, nil
}

func writeStack(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "env.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

// recordSetups replaces the ssh part of creating an environment.
func recordSetups(t *testing.T, fail string) *[]string {
	t.Helper()
	withViper(t, "vm.cloud-init.timeout", "1s")
	var got []string
	orig := setUpStackVM
	setUpStackVM = func(vm cloud.Vm, _ string, s box.Setup) error {
		got = append(got, vm.Name)
		got = append(got, s.Vars...)
		if vm.Name == fail {
			return errors.New("script failed")
		}
		return nil
	}
	t.Cleanup(func() { setUpStackVM = orig })
	return &got
}

const webAndStore = `
name: demo
vms:
  - name: web
    variables: ["UPSTREAM=http://${store.ip}:9001"]
  - name: store
`

func loadStack(t *testing.T, content string) *envStack {
	t.Helper()
	st, err := loadEnvStack(writeStack(t, content))
	require.NoError(t, err)
	require.NotNil(t, st)
	return st
}

// Environment files from before vms: keep their meaning.
func TestLoadEnvStack_SingleVMFileIsNotAStack(t *testing.T) {
	st, err := loadEnvStack(writeStack(t, "vm:\n  name: web\n"))
	require.NoError(t, err)
	assert.Nil(t, st)
}

// A wrong file has to fail before a VM is made and paid for.
func TestLoadEnvStack_Rejects(t *testing.T) {
	for name, tc := range map[string]struct{ file, want string }{
		"mistyped key":     {"name: a\nvms:\n  - name: b\n    applyFile: [x.sh]\n", "applyFile"},
		"no name":          {"vms:\n  - name: b\n", "name"},
		"no vms":           {"name: a\nvms: []\n", "empty"},
		"same name twice":  {"name: a\nvms:\n  - name: b\n  - name: b\n", "two VMs"},
		"unknown vm":       {"name: a\nvms:\n  - name: b\n    variables: ['X=${c.ip}']\n", "${c.ip}"},
		"unknown property": {"name: a\nvms:\n  - name: b\n    variables: ['X=${b.port}']\n", "${b.port}"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadEnvStack(writeStack(t, tc.file))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

// onctl create -f would otherwise ignore vms: and make one VM with a
// generated name.
func TestParseConfigFile_RefusesAStack(t *testing.T) {
	_, err := parseConfigFile(writeStack(t, webAndStore))
	assert.ErrorIs(t, err, errSeveralVMs)
}

// web is first in the file and still gets store's address: all VMs exist
// before any is set up.
func TestCreateEnvStack_GivesAVMTheAddressOfALaterOne(t *testing.T) {
	p := &stackFakeProvider{}
	useProvider(t, "hetzner", p)
	setups := recordSetups(t, "")
	_, err := createEnvStack(boxClient(), loadStack(t, webAndStore), &bytes.Buffer{})
	require.NoError(t, err)
	assert.Equal(t, []string{"sshkey", "deploy demo-web", "deploy demo-store"}, p.calls)
	assert.Equal(t, []string{"demo-web", "UPSTREAM=http://10.0.0.2:9001", "demo-store"}, *setups)
}

// Running the scripts again on a VM in use could break it.
func TestCreateEnvStack_RefusesWhenAVMExists(t *testing.T) {
	p := &stackFakeProvider{}
	p.vms = []cloud.Vm{{Name: "demo-store", Status: "running"}}
	useProvider(t, "hetzner", p)
	recordSetups(t, "")
	made, err := createEnvStack(boxClient(), loadStack(t, webAndStore), &bytes.Buffer{})
	require.ErrorContains(t, err, "demo-store exists")
	assert.Zero(t, made)
	assert.Empty(t, p.calls)
}

func TestCreateEnvStack_StopsAtTheFirstFailure(t *testing.T) {
	p := &stackFakeProvider{}
	useProvider(t, "hetzner", p)
	setups := recordSetups(t, "demo-web")
	made, err := createEnvStack(boxClient(), loadStack(t, webAndStore), &bytes.Buffer{})
	require.ErrorContains(t, err, "demo-web")
	assert.Equal(t, 2, made)
	assert.NotContains(t, *setups, "demo-store")

	p = &stackFakeProvider{failDeploy: "demo-store"}
	useProvider(t, "hetzner", p)
	setups = recordSetups(t, "")
	made, err = createEnvStack(boxClient(), loadStack(t, webAndStore), &bytes.Buffer{})
	require.ErrorContains(t, err, "no capacity")
	assert.Equal(t, 1, made)
	assert.Empty(t, *setups, "nothing is set up unless every VM was made")
}

// aws takes the image from the process-wide configuration, where one
// VM's choice must not become the next one's.
func TestCreateEnvStack_AnImageIsForItsOwnVMOnly(t *testing.T) {
	withViper(t, "aws.vm.image", "configured")
	p := &stackFakeProvider{}
	useProvider(t, "aws", p)
	recordSetups(t, "")
	st := loadStack(t, "name: demo\nvms:\n  - name: a\n    image: special\n  - name: b\n")
	_, err := createEnvStack(boxClient(), st, &bytes.Buffer{})
	require.NoError(t, err)
	assert.Equal(t, []string{"special", "configured"}, p.images)
}

// Only the file's VMs go, and one already gone doesn't stop the rest.
func TestDestroyEnvStack(t *testing.T) {
	p := &stackFakeProvider{}
	p.vms = []cloud.Vm{{Name: "demo-web", Status: "running"}, {Name: "web", Status: "running"}, {Name: "demo-other", Status: "running"}}
	useProvider(t, "hetzner", p)
	require.NoError(t, destroyEnvStack(boxClient(), loadStack(t, webAndStore), &bytes.Buffer{}))
	assert.Equal(t, []string{"destroy demo-web"}, p.calls)
}

func TestEnvStackStatus_ShowsAMissingVM(t *testing.T) {
	p := &stackFakeProvider{}
	p.vms = []cloud.Vm{{Name: "demo-web", Status: "running", IP: "10.0.0.1"}}
	useProvider(t, "hetzner", p)
	rows, err := envStackStatus(boxClient(), loadStack(t, webAndStore))
	require.NoError(t, err)
	assert.Equal(t, []stackStatus{
		{Name: "web", VM: "demo-web", Status: "running", IP: "10.0.0.1"},
		{Name: "store", VM: "demo-store", Status: "missing"},
	}, rows)
}
