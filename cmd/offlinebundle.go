//go:build !js

package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/cdalar/onctl/internal/offlinebundle"
	"github.com/cdalar/onctl/internal/providerfc"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/spf13/cobra"
)

var (
	offlineOut     string
	offlineImages  []string
	offlineOnctl   string
	offlineProxy   string
	offlineNoAgent bool
)

var offlineBundleCmd = &cobra.Command{
	Use:   offlineBundleName,
	Short: "Set up a KVM host that has no internet access",
	Long: `Sets up a KVM host that has no internet access, from one file.

Make the file on a machine with internet access, copy it to the host, and
install it there with the onctl inside it:

  onctl offline-bundle build
  scp onctl-offline-x86_64.tar host:

  tar -xf onctl-offline-x86_64.tar onctl
  sudo ./onctl offline-bundle install onctl-offline-x86_64.tar`,
}

var offlineBundleBuildCmd = &cobra.Command{
	Use:   "build",
	Short: "Download everything a host needs into one file",
	Long: `Downloads everything a Firecracker (-p fc) host needs into one file: onctl,
Firecracker, the egress proxy (sandbox-proxy), the guest kernel, the box
images, OpenCode and the harnesses. Binaries and images are checked against
their checksums. Bundles are for x86_64 hosts.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		ctx, progress := cmd.Context(), cmd.ErrOrStderr()
		harnesses, err := harnessStore(nil)
		if err != nil {
			return err
		}
		o := offlinebundle.BuildOptions{
			Out: offlineOut, Sources: offlineSources(), Images: offlineImages,
			Onctl: offlineOnctl, OnctlVersion: Version, SandboxProxy: offlineProxy,
			Harnesses: *harnesses, Progress: progress,
		}
		if offlineOnctl != "" {
			o.OnctlVersion = "(your own build)"
		} else if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
			self, err := os.Executable()
			if err != nil {
				return err
			}
			o.Onctl = self
		} else if o.OnctlRelease = onctlRelease(Version); o.OnctlRelease == "" {
			return errors.New("this onctl isn't a released one, so its Linux build can't be downloaded: give one with --onctl")
		}
		if !offlineNoAgent {
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			if o.Agent, err = openCodeBinary(ctx, filepath.Join(home, boxrun.CLI.Dir, "cache"), offlinebundle.Arch, progress); err != nil {
				return err
			}
			o.AgentName = filepath.Base(o.Agent)
		}
		if _, err := offlinebundle.Build(ctx, o); err != nil {
			return err
		}
		info, err := os.Stat(offlineOut)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s is ready (%d MiB). Copy it to the host, then there:\n\n  tar -xf %[3]s onctl\n  sudo ./onctl offline-bundle install %[3]s\n", offlineOut, info.Size()>>20, filepath.Base(offlineOut))
		return nil
	},
}

var offlineBundleInstallCmd = &cobra.Command{
	Use:   "install <bundle>",
	Short: "Set this host up from a bundle, without internet access",
	Long: `Sets this host up to run boxes (-p fc) from a bundle made with onctl
offline-bundle build. Run it as root. It downloads nothing, and checks the
host and the whole bundle before it changes anything.

Installed are onctl, Firecracker and the egress proxy (a systemd service) in
/usr/local/bin, the kernel and images in /opt/fc/images, and ~/.onctl. Run it
again with a newer bundle to upgrade: your onctl.yaml, the proxy's
configuration and images of your own are kept.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		machine := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
		if runtime.GOOS != "linux" {
			return errors.New("a bundle is installed on the Linux host it is for")
		}
		if os.Geteuid() != 0 {
			return errors.New("run it as root: it installs system-wide, and -p fc needs root too")
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		dir, out := filepath.Join(home, onctlDirName), cmd.OutOrStdout()
		m, err := offlinebundle.NewInstaller(filepath.Join(dir, "cache"), filepath.Join(dir, "harness-cache"), out).Install(cmd.Context(), args[0], machine)
		if err != nil {
			return err
		}
		if _, err := os.Stat(filepath.Join(dir, onctlYamlFile)); os.IsNotExist(err) {
			if err := populateOnctlEnv(dir); err != nil {
				return err
			}
		}
		if _, err := os.Stat("/dev/kvm"); err != nil {
			_, _ = fmt.Fprintln(out, "warning: there is no /dev/kvm: turn on virtualization in the BIOS (or nested virtualization, on a VM), or boxes won't boot.")
		}
		if keys, _ := filepath.Glob(filepath.Join(home, ".ssh", "id_*.pub")); len(keys) == 0 {
			_, _ = fmt.Fprintf(out, "%s has no ssh key, which onctl reaches boxes with. Make one: ssh-keygen -t ed25519\n", home)
		}
		_, _ = fmt.Fprintf(out, "Installed onctl %s. Try it, as root: /usr/local/bin/onctl -p fc create -n test\n", strings.TrimSpace(m.Onctl))
		return nil
	},
}

var releasedVersion = regexp.MustCompile(`^(v\d+\.\d+\.\d+)(-edge)?-[0-9a-f]{7}$`)

// onctlRelease is the release an onctl of this version came from (see
// scripts/release-build.sh), or "" for one built from source.
func onctlRelease(version string) string {
	m := releasedVersion.FindStringSubmatch(version)
	switch {
	case m == nil:
		return ""
	case m[2] != "":
		return "edge"
	}
	return m[1]
}

// offlineSources are the public sources, with the image catalog
// ONCTL_FC_CATALOG_URL or fc.catalogURL names, when one does.
func offlineSources() offlinebundle.Sources {
	s := offlinebundle.DefaultSources()
	s.Catalog = providerfc.CatalogURL()
	return s
}

func init() {
	f := offlineBundleBuildCmd.Flags()
	f.StringVarP(&offlineOut, "output", "o", "onctl-offline-"+offlinebundle.Arch+".tar", "the file to write")
	f.StringSliceVar(&offlineImages, "image", []string{"claude-agent"}, "box images to include, the first being the default one (onctl images -p fc lists them)")
	f.StringVar(&offlineProxy, "sandbox-proxy", "", "Linux binary of sandbox-proxy to include, instead of the released one")
	f.StringVar(&offlineOnctl, "onctl", "", "Linux binary of onctl to include (default: this version's)")
	f.BoolVar(&offlineNoAgent, "no-opencode", false, "leave OpenCode out (Claude Code is in the claude-agent image)")
	offlineBundleCmd.AddCommand(offlineBundleBuildCmd, offlineBundleInstallCmd)
	rootCmd.AddCommand(offlineBundleCmd)
}
