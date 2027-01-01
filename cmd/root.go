package cmd

import (
	"fmt"
	"log"
	"os"
	"strings"
	"sync/atomic"

	"github.com/cdalar/onctl/internal/tools"
	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/cloud"

	"github.com/spf13/cobra"
)

var (
	rootCmd = &cobra.Command{
		Use:   "onctl",
		Short: "onctl is a tool to manage cross platform resources in cloud",
		// A command that fails at run time ("needs Apple's container CLI")
		// gets its error once, from main, not cobra's "Error:" plus the
		// whole usage text as if it were a typo. Flag errors keep a hint
		// (flagError).
		SilenceUsage:  true,
		SilenceErrors: true,
		Long:          `onctl is a tool to manage cross platform resources in cloud`,
		Example: `  # Browse and manage your VMs in the k9s-style terminal UI
  onctl

  # List all VMs
  onctl ls

  # Create a VM with docker installed
  onctl create -n test -a docker/docker.sh

  # SSH into a VM
  onctl ssh test

  # Destroy a VM
  onctl destroy test`,
		// PersistentPreRunE runs after cobra parses flags, so flag→viper
		// bindings (set in each command's init) are in effect before we build
		// the provider config. init/version/help and the bare root need no
		// provider, so they are skipped.
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			// Bare root (no subcommand) and commands that need no provider.
			if cmd.Parent() == nil {
				return nil
			}
			switch cmd.Name() {
			case "init", "version", "update", "help", "import", "login", "logout", "host-agent", "capabilities", "__complete", "__completeNoDesc":
				return nil
			}
			// `onctl completion <shell>` only prints a script; the install
			// scripts (docs/static/get*.sh) run it before `onctl init`.
			if cmd.Parent().Name() == "completion" {
				return nil
			}
			// onctl host sets up and checks a host that may have no
			// provider or onctl.yaml yet.
			if cmd.Parent().Name() == hostCmdName {
				return nil
			}
			// The Board is a file here: only start, open and restart, which
			// start or attach to an agent, need a provider -- onctl agent's.
			if isBoardCommand(cmd) && cmd.Name() != "open" && cmd.Name() != "start" && cmd.Name() != "restart" {
				return nil
			}
			// onctl project lists GitHub's repositories and keeps a file here.
			if cmd == projectCmd || cmd.Parent() == projectCmd {
				return nil
			}
			// onctl harness lists this machine's directories and a public
			// repository.
			if cmd == harnessCmd || cmd.Parent() == harnessCmd {
				return nil
			}
			useSavedProvider()
			if err := applyProviderFlag(); err != nil {
				return err
			}
			if err := initState(); err != nil {
				return err
			}
			// The images command initializes its own provider lazily.
			if cmd.Name() != "images" {
				initProvider(cloudProvider)
			}
			return nil
		},
	}
	cloudProvider     string
	cloudProviderList = box.Providers
	provider          cloud.CloudProviderInterface
	providerFlag      string
)

func checkCloudProvider() string {
	cloudProvider = os.Getenv("ONCTL_CLOUD")
	// ONCTL_CLOUD is set
	if cloudProvider != "" {
		if !tools.Contains(cloudProviderList, cloudProvider) {
			log.Println("Cloud Platform (" + cloudProvider + ") is not Supported\nPlease use one of the following: " + strings.Join(cloudProviderList, ","))
			os.Exit(1)
		}
	} else { // ONCTL_CLOUD is not set
		fmt.Println("No Cloud Provider Set.\nPlease set the ONCTL_CLOUD environment variable to one of the following: " + strings.Join(cloudProviderList, ","))
		os.Exit(1)
	}
	return cloudProvider
}

// Execute executes the root command. Provider selection and config loading now
// happen in rootCmd.PersistentPreRunE (after flag parsing) so CLI flags can
// override config values.
// interruptHandled is set while the running command answers Ctrl-C
// itself, as onctl exec does: main lets the first one through.
var interruptHandled atomic.Bool

// InterruptHandled reports whether the running command answers Ctrl-C
// itself, finishing what it was doing; a second Ctrl-C still exits.
func InterruptHandled() bool { return interruptHandled.Load() }

func Execute() error {
	log.Println("[DEBUG] Args: " + strings.Join(os.Args, ","))
	notice := startUpdateNotice(os.Args[1:])
	cleanOnctlDir(os.Stderr)
	err := rootCmd.Execute()
	notice(os.Stderr)
	return err
}

// flagError is cobra's error for a bad flag, with where the usage went
// now that it isn't printed: "unknown flag: --keep" alone leaves the
// reader without it.
func flagError(c *cobra.Command, err error) error {
	return fmt.Errorf("%w\nRun '%s --help' for usage.", err, c.CommandPath())
}

// initState resolves the cloud provider and loads its config. The onctl.yaml
// written by `onctl init` is the source of truth (see internal/files/init/onctl.yaml).
// A missing file is fatal.
func initState() error {
	cloudProvider = checkCloudProvider()
	log.Println("[DEBUG] Cloud: " + cloudProvider)
	if err := ReadConfig(); err != nil {
		// boxes needs no onctl.yaml: its defaults are built in, and its
		// credentials come from `onctl login`.
		if !configOptional(cloudProvider) {
			return err
		}
		log.Println("[DEBUG] "+cloudProvider+": no onctl.yaml, using defaults:", err)
	}
	return nil
}

// configOptional reports whether provider works without an onctl.yaml.
func configOptional(provider string) bool {
	return provider == "boxes"
}

// isClaudeCommand reports whether cmd is onctl agent or one of its
// subcommands.
func isClaudeCommand(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		if c == claudeCmd {
			return true
		}
	}
	return false
}

// isBoardCommand reports whether cmd is onctl board or one of its
// subcommands; by name, as board open refers back to rootCmd.
func isBoardCommand(cmd *cobra.Command) bool {
	if p := cmd.Parent(); p != nil && p.Name() == "board" {
		cmd = p
	}
	return cmd.Name() == "board" && cmd.Parent() != nil && !cmd.Parent().HasParent()
}

// useSavedProvider makes the provider last picked in the tui the one a
// command uses when neither -p nor ONCTL_CLOUD names one. onctl agent
// and board open pick theirs the same way: no provider is reached for
// on its own, so a bare onctl agent never makes a box on a service
// (boxes) the user hasn't chosen.
func useSavedProvider() {
	if providerFlag == "" && os.Getenv("ONCTL_CLOUD") == "" {
		providerFlag = loadTUIProvider()
	}
}

// applyProviderFlag makes -p/--provider win over ONCTL_CLOUD, which is what
// checkCloudProvider reads.
func applyProviderFlag() error {
	if providerFlag == "" {
		return nil
	}
	if !tools.Contains(cloudProviderList, providerFlag) {
		return fmt.Errorf("unsupported provider %q; use one of: %s", providerFlag, strings.Join(cloudProviderList, ", "))
	}
	return os.Setenv("ONCTL_CLOUD", providerFlag)
}

// ensureProvider builds the provider client if it hasn't been already.
// Cobra's shell-completion machinery (`__complete`) resolves
// ValidArgsFunction without running PersistentPreRunE
// (https://github.com/spf13/cobra/issues/1291), so completion functions that
// list VMs (destroy, ssh) must invoke this themselves, or they'd
// dereference a nil provider. Cobra does parse flags first, so -p is applied
// here too: `onctl -p ac destroy <TAB>` must list ac's VMs, not ONCTL_CLOUD's.
func ensureProvider() {
	if provider != nil {
		return
	}
	useSavedProvider()
	if err := applyProviderFlag(); err != nil {
		log.Println("[DEBUG] completion: " + err.Error())
		return
	}
	if err := initState(); err != nil {
		log.Println("[DEBUG] completion: " + err.Error())
		return
	}
	initProvider(cloudProvider)
}

// initProvider builds the global provider client for the selected cloud
// (pkg/box picks and builds it). An unknown name leaves it unset.
func initProvider(cloudProvider string) {
	if !tools.Contains(cloudProviderList, cloudProvider) {
		return
	}
	c, err := box.New(box.Options{Provider: cloudProvider})
	if err != nil {
		log.Fatalln(err)
	}
	provider = c.Provider()
}

// boxClient is the global provider as a pkg/box client: what the
// lifecycle commands (create, ls, destroy, pause, resume, ssh) go through.
func boxClient() *box.Client {
	return newBoxClient(provider)
}

func init() {
	rootCmd.PersistentFlags().StringVarP(&providerFlag, "provider", "p", "", "cloud provider: "+strings.Join(cloudProviderList, ", ")+" (overrides ONCTL_CLOUD)")
	rootCmd.PersistentFlags().StringVarP(&flagConfigFile, "config", "c", "", "Path to onctl.yaml configuration file (overrides the .onctl directory lookup)")
	rootCmd.SetFlagErrorFunc(flagError)

	rootCmd.AddCommand(versionCmd)
	rootCmd.AddCommand(initCmd)
}
