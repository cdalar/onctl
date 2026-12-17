package cmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// restartFake is an fc host whose dead VMs can be restarted, but for broken.
type restartFake struct {
	tuiFakeProvider
	broken string
	cut    bool // VMs come back with no network
}

func (f *restartFake) Restart(v cloud.Vm, _ cloud.RestartOptions) (cloud.Vm, error) {
	f.calls = append(f.calls, "restart "+v.Name)
	if v.Name == f.broken {
		return cloud.Vm{}, errors.New("no rootfs")
	}
	v.EgressCut = f.cut
	return v, nil
}

// After a host reboot every VM that can come back has to: one with a lost
// disk must not keep the ones after it down, nor go unnoticed. A running
// VM would lose its memory to a restart, so it is never touched.
func TestRestartDead(t *testing.T) {
	f := &restartFake{broken: "b"}
	f.vms = []cloud.Vm{
		{Name: "a", Provider: "fc", Status: "dead"},
		{Name: "up", Provider: "fc", Status: "running"},
		{Name: "b", Provider: "fc", Status: "dead"},
		{Name: "c", Provider: "fc", Status: "dead"},
	}
	f.paused = []cloud.Vm{{Name: "asleep", Provider: "fc", Status: "paused"}}
	var out bytes.Buffer
	err := restartDead(&out, box.Wrap("fc", f))
	require.ErrorContains(t, err, "b")
	assert.Equal(t, "restart a,restart b,restart c", strings.Join(f.calls, ","))
	assert.Contains(t, out.String(), "no rootfs")
}

// withSystemd is a host with systemd whose units go to a temp directory;
// enable and disable do what systemctl does to the link.
func withSystemd(t *testing.T, uid int) (dir string, calls *[]string) {
	t.Helper()
	dir, calls = t.TempDir(), &[]string{}
	oldDir, oldRun, oldUID, oldCtl, oldProvider := systemdDir, systemdRunning, hostUID, systemctl, cloudProvider
	t.Cleanup(func() {
		systemdDir, systemdRunning, hostUID, systemctl, cloudProvider = oldDir, oldRun, oldUID, oldCtl, oldProvider
	})
	systemdDir, systemdRunning, cloudProvider = dir, dir, "fc"
	hostUID = func() int { return uid }
	wants := filepath.Join(dir, "multi-user.target.wants")
	require.NoError(t, os.Mkdir(wants, 0o755))
	systemctl = func(args ...string) error {
		*calls = append(*calls, strings.Join(args, " "))
		switch args[0] {
		case "enable":
			return os.Symlink(filepath.Join(dir, args[1]), filepath.Join(wants, args[1]))
		case "disable":
			return os.Remove(filepath.Join(wants, args[1]))
		}
		return nil
	}
	return dir, calls
}

func bootSetting(t *testing.T, m tuiModel, choice string) tuiModel {
	t.Helper()
	m.top().selected = "boot"
	m, _ = press(t, m, "enter")
	require.NotNil(t, m.dialog)
	m, cmd := press(t, m, choice)
	require.NotNil(t, cmd)
	next, _ := m.Update(cmd())
	return next.(tuiModel)
}

func openTestSettings(t *testing.T) tuiModel {
	t.Helper()
	m := listed(t, tuiFixture(), 160, 40)
	m, _ = press(t, m, ",")
	require.Equal(t, settingsView, m.top().view)
	return m
}

// Turned on, the service has to bring the VMs back with this onctl.yaml,
// and leave them alive: systemd kills what a service started once its
// command ends, unless told not to.
func TestTUIStartAtBoot(t *testing.T) {
	config := withAgentConfig(t)
	dir, calls := withSystemd(t, 0)
	m := openTestSettings(t)
	assert.Regexp(t, `Start at boot\s+off`, m.View())

	m = bootSetting(t, m, "1")
	assert.False(t, m.flashErr, m.flash)
	assert.Regexp(t, `Start at boot\s+on`, m.View())
	assert.Equal(t, []string{"daemon-reload", "enable " + bootUnitName}, *calls)
	unit, err := os.ReadFile(filepath.Join(dir, bootUnitName))
	require.NoError(t, err)
	assert.Contains(t, string(unit), `-p fc --config "`+config+`" restart --dead --force`)
	assert.Contains(t, string(unit), "\nKillMode=process\n")
	assert.Contains(t, string(unit), "\nRemainAfterExit=yes\n")

	m = bootSetting(t, m, "2")
	assert.Regexp(t, `Start at boot\s+off`, m.View())
	assert.NoFileExists(t, filepath.Join(dir, bootUnitName))
}

// Without root it can't be turned on, and must not look as if it was.
func TestTUIStartAtBoot_NeedsRoot(t *testing.T) {
	withAgentConfig(t)
	dir, calls := withSystemd(t, 1000)
	m := bootSetting(t, openTestSettings(t), "1")
	assert.True(t, m.flashErr)
	m = ack(t, m)
	assert.Regexp(t, `Start at boot\s+off`, m.View())
	assert.Empty(t, *calls)
	assert.NoFileExists(t, filepath.Join(dir, bootUnitName))
}

func TestUnitQuote(t *testing.T) {
	assert.Equal(t, `"/srv/my vms/50%%"`, unitQuote("/srv/my vms/50%"))
}
