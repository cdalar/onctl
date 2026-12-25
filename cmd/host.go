//go:build !js

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/cdalar/onctl/internal/offlinebundle"
	"github.com/cdalar/onctl/internal/providerfc"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var (
	bundleOut     string
	bundleImages  []string
	bundleOnctl   string
	bundleProxy   string
	bundleNoAgent bool
)

// hostImage is the box image a host gets when it has none.
const hostImage = "claude-agent"

var hostCmd = &cobra.Command{
	Use:   hostCmdName,
	Short: "Set up and check the machine that runs boxes (-p fc)",
	Long: `Sets up and checks a Firecracker (-p fc) host: this machine.

  sudo onctl host install    # get what is missing
  sudo onctl host check      # say what is there and what isn't

A host without internet access is set up from one file. Make it on a machine
that has internet access, copy it to the host, and install it there with the
onctl inside it:

  onctl host bundle
  scp onctl-offline-x86_64.tar host:

  tar -xf onctl-offline-x86_64.tar onctl
  sudo ./onctl host install onctl-offline-x86_64.tar`,
}

var hostBundleCmd = &cobra.Command{
	Use:   "bundle",
	Short: "Download everything a host without internet needs into one file",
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
			Out: bundleOut, Sources: hostSources(), Images: bundleImages,
			Onctl: bundleOnctl, OnctlVersion: Version, SandboxProxy: bundleProxy,
			Harnesses: *harnesses, Progress: progress,
		}
		if bundleOnctl != "" {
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
		if !bundleNoAgent {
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
		info, err := os.Stat(bundleOut)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s is ready (%d MiB). Copy it to the host, then there:\n\n  tar -xf %[3]s onctl\n  sudo ./onctl host install %[3]s\n", bundleOut, info.Size()>>20, filepath.Base(bundleOut))
		return nil
	},
}

var hostInstallCmd = &cobra.Command{
	Use:   "install [bundle]",
	Short: "Get this host what it lacks to run boxes and agents",
	Long: `Sets this host up to run boxes (-p fc) and agents, then checks it as onctl
host check does. Run it as root.

Without a bundle it downloads what the host lacks, checked against its
checksum, and leaves what is there alone: Firecracker and the egress proxy
(a systemd service) in /usr/local/bin, and the kernel and the ` + hostImage + `
image in /opt/fc/images. Boxes get this host's internet access (forwarding
and NAT, the systemd service onctl-nat), unless firewalld is running.

With a bundle made by onctl host bundle it downloads nothing, installs
everything in the bundle (onctl too), and checks the host and the whole
bundle before it changes anything. Run it again with a newer bundle to
upgrade.

Either way an onctl.yaml and an ssh key are made when there is none, and
firewalld, when it runs, is opened for boxes to the egress proxy only. Your
onctl.yaml, the proxy's configuration and images of your own are kept. KVM
and the packages are yours to turn on and install: the check says which.`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		machine := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
		if runtime.GOOS != "linux" {
			return errors.New("a -p fc host is a Linux machine: run it there")
		}
		if os.Geteuid() != 0 {
			return errors.New("run it as root: it installs system-wide, and -p fc needs root too")
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		ctx, dir, out := cmd.Context(), filepath.Join(home, onctlDirName), cmd.OutOrStdout()
		installer := offlinebundle.NewInstaller(filepath.Join(dir, "cache"), filepath.Join(dir, "harness-cache"), out)
		if len(args) == 1 {
			if _, err := installer.Install(ctx, args[0], machine); err != nil {
				return err
			}
		} else {
			if machine != offlinebundle.Arch {
				return fmt.Errorf("this host is %s: the published kernel and images are for %s only", machine, offlinebundle.Arch)
			}
			if err := installer.InstallMissing(ctx, hostSources(), hostImage); err != nil {
				return err
			}
		}
		if _, err := os.Stat(filepath.Join(dir, onctlYamlFile)); os.IsNotExist(err) {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return err
			}
			if err := populateOnctlEnv(dir); err != nil {
				return err
			}
		}
		if err := makeSSHKey(ctx, home, out); err != nil {
			return err
		}
		return reportHostChecks(out, hostChecks(ctx, home, runtime.GOARCH))
	},
}

// makeSSHKey makes home an ssh key, which onctl reaches boxes with, when
// it has none.
func makeSSHKey(ctx context.Context, home string, out io.Writer) error {
	if keys, _ := filepath.Glob(filepath.Join(home, ".ssh", "id_*.pub")); len(keys) > 0 {
		return nil
	}
	key := filepath.Join(home, ".ssh", "id_ed25519")
	if err := os.MkdirAll(filepath.Dir(key), 0o700); err != nil {
		return err
	}
	if b, err := exec.CommandContext(ctx, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key).CombinedOutput(); err != nil {
		return fmt.Errorf("ssh-keygen: %w: %s", err, b)
	}
	_, _ = fmt.Fprintf(out, "Made the ssh key %s\n", key)
	return nil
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

// hostSources are the public sources, with the image catalog
// ONCTL_FC_CATALOG_URL or fc.catalogURL names, when one does.
func hostSources() offlinebundle.Sources {
	s := offlinebundle.DefaultSources()
	s.Catalog = providerfc.CatalogURL()
	return s
}

var hostCheckCmd = &cobra.Command{
	Use:   "check",
	Short: "Say what this host has and lacks to run boxes and agents",
	Long: `Goes through everything a Firecracker (-p fc) host needs to run boxes and
agents, and says for each whether it is there and, when it isn't, what to do
about it: root, KVM, Firecracker, the kernel and the box image, the packages,
onctl.yaml, an ssh key, and the egress proxy with its firewall rule. Whether
boxes outside the proxy reach the internet is said too, and isn't required.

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
		config.Problem = "no onctl.yaml in " + filepath.Join(home, onctlDirName) + ": `sudo onctl host install` writes one."
	}
	key := providerfc.HostCheck{Name: "ssh key"}
	if keys, _ := filepath.Glob(filepath.Join(home, ".ssh", "id_*.pub")); len(keys) == 0 {
		key.Problem = home + " has no ssh key, which onctl reaches boxes with: `sudo onctl host install` makes one."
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

// reportHostChecks prints a line per check, with what to do under one
// that failed, and fails when the host lacks something, so that a script
// can tell; an optional check that failed is said and doesn't count. A
// terminal gets colours, and long lines wrapped to its width.
func reportHostChecks(w io.Writer, checks []providerfc.HostCheck) error {
	ok, bad, off, dim, bold, width := "✔", "✘", "–", "%s", "%s", 0
	if f, isFile := w.(*os.File); isFile && term.IsTerminal(int(f.Fd())) {
		ok, bad, off, dim, bold = "\033[32m✔\033[0m", "\033[31m✘\033[0m", "\033[33m–\033[0m", "\033[2m%s\033[0m", "\033[1m%s\033[0m"
		width, _, _ = term.GetSize(int(f.Fd()))
	}
	missing := 0
	_, _ = fmt.Fprintf(w, "\n  "+bold+"\n\n", "Firecracker host (-p fc)")
	for _, c := range checks {
		if c.Problem == "" {
			_, _ = fmt.Fprintf(w, "  %s %s\n", ok, c.Name)
			continue
		}
		mark := off
		if !c.Optional {
			missing++
			mark = bad
		}
		_, _ = fmt.Fprintf(w, "  %s %s\n", mark, c.Name)
		lines := []string{c.Problem}
		if width > 20 {
			lines = wrapWords(c.Problem, width-8)
		}
		for _, l := range lines {
			_, _ = fmt.Fprintf(w, "      "+dim+"\n", l)
		}
	}
	_, _ = fmt.Fprintln(w)
	if missing > 0 {
		_, _ = fmt.Fprintf(w, "  %s %d of %d ready. `sudo onctl host install` gets what it can of the rest.\n\n", bad, len(checks)-missing, len(checks))
		return errors.New("this host isn't ready to run boxes and agents")
	}
	_, _ = fmt.Fprintf(w, "  %s This host is ready: onctl -p fc create -n test\n\n", ok)
	return nil
}

// wrapWords breaks s into lines of at most width columns, at spaces only:
// a command in it stays whole.
func wrapWords(s string, width int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(s) {
		if line != "" && utf8.RuneCountInString(line)+1+utf8.RuneCountInString(word) > width {
			lines, line = append(lines, line), ""
		}
		if line != "" {
			line += " "
		}
		line += word
	}
	return append(lines, line)
}

func init() {
	f := hostBundleCmd.Flags()
	f.StringVarP(&bundleOut, "output", "o", "onctl-offline-"+offlinebundle.Arch+".tar", "the file to write")
	f.StringSliceVar(&bundleImages, "image", []string{hostImage}, "box images to include, the first being the default one (onctl images -p fc lists them)")
	f.StringVar(&bundleProxy, "sandbox-proxy", "", "Linux binary of sandbox-proxy to include, instead of the released one")
	f.StringVar(&bundleOnctl, "onctl", "", "Linux binary of onctl to include (default: this version's)")
	f.BoolVar(&bundleNoAgent, "no-opencode", false, "leave OpenCode out (Claude Code is in the claude-agent image)")
	hostCmd.AddCommand(hostCheckCmd, hostInstallCmd, hostBundleCmd)
	rootCmd.AddCommand(hostCmd)
}
