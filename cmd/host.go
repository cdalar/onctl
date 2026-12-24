//go:build !js

package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/cdalar/onctl/internal/offlinebundle"
	"github.com/cdalar/onctl/internal/providerfc"
	"github.com/spf13/cobra"
)

var hostCmd = &cobra.Command{
	Use:   hostCmdName,
	Short: "Check that this machine can run boxes (-p fc)",
}

var hostCheckCmd = &cobra.Command{
	Use:   "check",
	Short: "Say what this host has and lacks to run boxes and agents",
	Long: `Goes through everything a Firecracker (-p fc) host needs to run boxes and
agents, and says for each whether it is there and, when it isn't, what to do
about it: root, KVM, Firecracker, the kernel and the box image, the packages,
onctl.yaml, an ssh key, and the egress proxy with its firewall rule.

It changes nothing, and fails when something is missing. Run it as root, the
user that makes boxes.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if hostOS != "linux" {
			return fmt.Errorf("a -p fc host is a Linux machine, this is %s", hostOS)
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		return reportHostChecks(cmd.OutOrStdout(), hostChecks(cmd.Context(), home, runtime.GOARCH))
	},
}

// hostInstaller is the installer whose checks onctl host check runs; a
// variable for tests.
var hostInstaller = func() offlinebundle.Installer {
	return offlinebundle.NewInstaller("", "", io.Discard)
}

// hostChecks is every check of this host, in the order an operator would
// fix them. home is the directory ~/.onctl and ~/.ssh are in.
func hostChecks(ctx context.Context, home, goarch string) []providerfc.HostCheck {
	arch := providerfc.HostCheck{Name: "x86_64"}
	if goarch != "amd64" {
		arch.Problem = "this machine is " + goarch + ": the published kernel, images and bundle are for x86_64 only."
	}
	config := providerfc.HostCheck{Name: "onctl.yaml"}
	if err := ReadConfig(); err != nil {
		config.Problem = "no onctl.yaml: `onctl init` writes one, in " + filepath.Join(home, onctlDirName) + "."
	}
	key := providerfc.HostCheck{Name: "ssh key"}
	if keys, _ := filepath.Glob(filepath.Join(home, ".ssh", "id_*.pub")); len(keys) == 0 {
		key.Problem = home + " has no ssh key, which onctl reaches boxes with: ssh-keygen -t ed25519"
	}
	cfg := providerfc.GetConfig()
	if config.Problem != "" {
		// What onctl init's onctl.yaml says, and where an install puts them.
		cfg.KernelImage, cfg.RootfsImage = "/opt/fc/images/vmlinux", "/opt/fc/images/rootfs.ext4"
	}
	checks := append([]providerfc.HostCheck{arch}, providerfc.HostChecks(cfg)...)
	checks = append(checks, config, key)
	return append(checks, hostInstaller().Checks(ctx)...)
}

// reportHostChecks prints a line per check, and fails when the host lacks
// something, so that a script can tell.
func reportHostChecks(w io.Writer, checks []providerfc.HostCheck) error {
	missing := 0
	for _, c := range checks {
		if c.Problem == "" {
			_, _ = fmt.Fprintf(w, "ok       %s\n", c.Name)
			continue
		}
		missing++
		_, _ = fmt.Fprintf(w, "missing  %s: %s\n", c.Name, c.Problem)
	}
	if missing > 0 {
		return fmt.Errorf("this host lacks %d of %d things to run boxes and agents", missing, len(checks))
	}
	_, _ = fmt.Fprintln(w, "This host is ready: onctl -p fc create -n test")
	return nil
}

func init() {
	hostCmd.AddCommand(hostCheckCmd)
	rootCmd.AddCommand(hostCmd)
}
