package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/cloud"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/viper"
)

// Settings' "Start at boot": a systemd service on the fc host that runs
// `onctl restart --dead` when the host boots, since no microVM survives
// its host going down. systemd has the setting -- the service is enabled
// or not -- so it isn't in onctl.yaml.

const bootUnitName = "onctl-fc-boot.service"

// For tests.
var (
	systemdDir = "/etc/systemd/system"
	// systemdRunning is there when the host runs systemd (sd_booted(3)).
	systemdRunning = "/run/systemd/system"
	hostUID        = os.Geteuid
	systemctl      = func(args ...string) error {
		out, err := exec.Command("systemctl", args...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
		return nil
	}
)

// bootUnit is the service. KillMode=process and RemainAfterExit: the
// firecracker processes are children of this service, and systemd would
// otherwise kill them as soon as onctl is done, or the service stops.
func bootUnit(exe, config, home, path, stateDir string) string {
	return fmt.Sprintf(`# Written by onctl: Settings (,) in the tui, "Start at boot".
[Unit]
Description=Start onctl's Firecracker VMs again after a boot
After=network.target sandbox-proxy.service
RequiresMountsFor=%s

[Service]
Type=oneshot
RemainAfterExit=yes
KillMode=process
Environment=%s
Environment=%s
ExecStart=%s -p fc --config %s restart --dead --force

[Install]
WantedBy=multi-user.target
`, unitQuote(stateDir), unitQuote("HOME="+home), unitQuote("PATH="+path),
		unitQuote(exe), strings.ReplaceAll(unitQuote(config), "$", "$$"))
}

// unitQuote is s as one word in a unit file, its specifiers (%) escaped.
func unitQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`).Replace(s) + `"`
}

// startsAtBoot reports whether the service is enabled.
func startsAtBoot() bool {
	_, err := os.Lstat(filepath.Join(systemdDir, "multi-user.target.wants", bootUnitName))
	return err == nil
}

// setStartAtBoot enables the service, with this onctl and the onctl.yaml
// it uses now, or removes it. Running VMs are left as they are either way.
func setStartAtBoot(on bool) error {
	if _, err := os.Stat(systemdRunning); err != nil {
		return errors.New("this host doesn't run systemd, which would start them")
	}
	if hostUID() != 0 {
		return errors.New("this needs root: run onctl with sudo")
	}
	unit := filepath.Join(systemdDir, bootUnitName)
	if !on {
		if err := systemctl("disable", bootUnitName); err != nil {
			return err
		}
		if err := os.Remove(unit); err != nil {
			return err
		}
		return systemctl("daemon-reload")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	config, err := agentConfigPath()
	if err != nil {
		return err
	}
	if config, err = filepath.Abs(config); err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	stateDir := viper.GetString("fc.stateDir")
	if stateDir == "" {
		stateDir = "/opt/fc"
	} else if rest, ok := strings.CutPrefix(stateDir, "~/"); ok {
		stateDir = filepath.Join(home, rest)
	}
	if err := os.WriteFile(unit, []byte(bootUnit(exe, config, home, os.Getenv("PATH"), stateDir)), 0o644); err != nil {
		return err
	}
	if err := systemctl("daemon-reload"); err != nil {
		return err
	}
	return systemctl("enable", bootUnitName)
}

// bootRow is Settings' "Start at boot".
var bootRow = settingRow{key: "boot", label: "Start at boot",
	value: func(*tuiModel) (string, string) {
		switch {
		case cloudProvider != "fc":
			return "- (fc only)", ""
		case startsAtBoot():
			return "on", bootUnitName
		}
		return "off", "default"
	},
	change: func(m tuiModel) (tea.Model, tea.Cmd) {
		if cloudProvider != "fc" {
			return m, m.say("Start at boot is for Firecracker VMs: pick the fc provider first")
		}
		set := func(on bool, done string) func(m tuiModel) (tea.Model, tea.Cmd) {
			return func(m tuiModel) (tea.Model, tea.Cmd) {
				if !on && !startsAtBoot() {
					return m, m.say("%s", done)
				}
				return m, func() tea.Msg {
					if err := setStartAtBoot(on); err != nil {
						return tuiFlashMsg{text: fmt.Sprintf("Start at boot: %v", err), isErr: true}
					}
					return tuiFlashMsg{text: done}
				}
			}
		}
		m.choose("Start at boot", []string{
			"Start this host's dead VMs again when it boots? They boot from their",
			"own disks; paused ones stay paused.", "", "1  on", "2  off"},
			tuiChoice{key: "1", label: "on", do: set(true, "VMs start again when this host boots")},
			tuiChoice{key: "2", label: "off", do: set(false, "VMs stay dead after a reboot, until onctl restart")})
		return m, nil
	}}

// restartDead restarts every dead VM. One that fails doesn't keep the
// others down, but the command fails.
func restartDead(out io.Writer, c *box.Client) error {
	vms, _, err := c.List()
	if err != nil {
		return err
	}
	var failed []string
	dead := 0
	for _, vm := range vms.List {
		if !c.IsDead(vm) {
			continue
		}
		dead++
		if _, err := c.Restart(vm.Name, cloud.RestartOptions{}); err != nil {
			failed = append(failed, vm.Name)
			_, _ = fmt.Fprintf(out, "\033[31m✘\033[0m Could not restart VM: %s: %v\n", vm.Name, err)
			continue
		}
		_, _ = fmt.Fprintf(out, "\033[32m✔\033[0m VM Restarted: %s (%s)\n", vm.Name, vm.IP)
	}
	if dead == 0 {
		_, _ = fmt.Fprintln(out, "No dead VMs.")
	}
	if len(failed) > 0 {
		return fmt.Errorf("could not restart %s", strings.Join(failed, ", "))
	}
	return nil
}
