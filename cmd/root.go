package cmd

import (
	"fmt"
	"log"
	"os"
	"strings"
	"sync/atomic"

	"github.com/cdalar/onctl/internal/providerazure"
	"github.com/cdalar/onctl/internal/providergcp"
	"github.com/cdalar/onctl/internal/tools"
	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/cloud"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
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
			// onctl offline-bundle makes or installs a file; installing is
			// what sets the provider up.
			if cmd.Parent().Name() == offlineBundleName {
				return nil
			}
			// The backlog is a file here: it needs no provider.
			if isBacklogCommand(cmd) {
				return resolveBacklogProject(cmd.Context())
			}
			// The Board is a file here: only open, which starts or attaches
			// to an agent, needs a provider -- onctl agent's.
			if isBoardCommand(cmd) && cmd.Name() != "open" {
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
			if isClaudeCommand(cmd) || isBoardCommand(cmd) {
				providerFlag = claudeProvider(providerFlag, os.Getenv("ONCTL_CLOUD"))
			} else {
				useSavedProvider()
			}
			if err := applyProviderFlag(); err != nil {
				return err
			}
			if err := initState(); err != nil {
				return err
			}
			if isClaudeCommand(cmd) && cloudProvider == "openshell" {
				return errClaudeOnOpenShell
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
		cloudProvider = tools.WhichCloudProvider()
		if cloudProvider != "none" {
			err := os.Setenv("ONCTL_CLOUD", cloudProvider)
			if err != nil {
				log.Println(err)
			}
			return cloudProvider
		} else {
			fmt.Println("No Cloud Provider Set.\nPlease set the ONCTL_CLOUD environment variable to one of the following: " + strings.Join(cloudProviderList, ","))
			os.Exit(1)
		}
	}
	return cloudProvider
}

// Execute executes the root command. Provider selection and config loading now
// happen in rootCmd.PersistentPreRunE (after flag parsing) so CLI flags can
// override config values.
// interruptHandled is set while the running command answers Ctrl-C
// itself, as onctl agent --task does: main lets the first one through.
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
// A missing file is fatal. For gcp (and later azure) we additionally resolve
// account-specific placeholders using the cloud CLIs after loading.
func initState() error {
	cloudProvider = checkCloudProvider()
	log.Println("[DEBUG] Cloud: " + cloudProvider)
	if err := ReadConfig(); err != nil {
		// boxes and openshell need no onctl.yaml: their defaults are
		// built in, and their credentials come from `onctl login` and the
		// openshell CLI's gateway registration.
		if !configOptional(cloudProvider) {
			return err
		}
		log.Println("[DEBUG] "+cloudProvider+": no onctl.yaml, using defaults:", err)
	}
	if cloudProvider == "gcp" {
		if err := resolveGCPProject(); err != nil {
			return err
		}
	}
	if cloudProvider == "azure" {
		if err := resolveAzureIdentifiers(); err != nil {
			return err
		}
	}
	if cloudProvider == "ovh" {
		if err := resolveOvhServiceName(); err != nil {
			return err
		}
	}
	return nil
}

// resolveOvhServiceName just validates ovh.serviceName is set. Unlike GCP/
// Azure, OVH has no local CLI (gcloud/az) already configured with a default
// project to fall back to, so there's nothing to auto-resolve here.
func resolveOvhServiceName() error {
	name := viper.GetString("ovh.serviceName")
	if name == "" || name == "<service-name>" {
		return fmt.Errorf(`ovh.serviceName is required: set --service-name or edit .onctl/onctl.yaml`)
	}
	return nil
}

// resolveGCPProject fills gcp.project from the gcloud CLI's active project
// when the value loaded from onctl.yaml is still the placeholder
// ("<project-id>") or empty. This keeps the single onctl.yaml usable out of
// the box for users who have gcloud configured. If still unset it returns a
// clear actionable error.
func resolveGCPProject() error {
	proj := viper.GetString("gcp.project")
	if proj != "" && proj != "<project-id>" {
		return nil
	}
	if project := providergcp.GCloudDefaultProject(); project != "" {
		viper.Set("gcp.project", project)
		log.Printf("[DEBUG] resolved gcp.project from gcloud: %s", project)
		return nil
	}
	return fmt.Errorf(`gcp.project is required: set --gcp-project, edit .onctl/onctl.yaml, or run "gcloud config set project <id>"`)
}

// resolveAzureIdentifiers fills azure.subscriptionId and azure.resourceGroup
// from az CLI when the onctl.yaml still has the placeholders. Both are
// required to talk to Azure; the resource group one may legitimately stay
// empty for users who always pass it or set it in az defaults.
func resolveAzureIdentifiers() error {
	sub := viper.GetString("azure.subscriptionId")
	if sub == "" || sub == "<subscription-id>" {
		if id := providerazure.AzureCLISubscriptionID(); id != "" {
			viper.Set("azure.subscriptionId", id)
			log.Printf("[DEBUG] resolved azure.subscriptionId from az: %s", id)
		} else {
			return fmt.Errorf(`azure.subscriptionId is required: set --subscription-id, edit .onctl/onctl.yaml, or run "az login"`)
		}
	}

	rg := viper.GetString("azure.resourceGroup")
	if rg == "" {
		// Only fill from az default if no value was provided in onctl.yaml
		// (respect an explicit "test" or other name the user may have set).
		if group := providerazure.AzureCLIDefaultResourceGroup(); group != "" {
			viper.Set("azure.resourceGroup", group)
			log.Printf("[DEBUG] resolved azure.resourceGroup from az: %s", group)
		}
	}
	return nil
}

// configOptional reports whether provider works without an onctl.yaml.
func configOptional(provider string) bool {
	return provider == "boxes" || provider == "openshell"
}

// claudeProvider is the provider flag for onctl agent: boxes, which need
// nothing set up, when neither -p nor ONCTL_CLOUD picks one. Either of
// those runs Claude on a VM of that provider instead (cmd/claudevm.go);
// ONCTL_CLOUD=ac onctl agent stays on this machine, in an Apple
// container, and never touches the boxes service.
func claudeProvider(flag, env string) string {
	if flag == "" && env == "" {
		return "boxes"
	}
	return flag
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

// isBacklogCommand reports whether cmd is onctl backlog or one of its
// subcommands.
func isBacklogCommand(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		if c == backlogCmd {
			return true
		}
	}
	return false
}

// useSavedProvider makes the provider last picked in the tui the one a
// command uses when neither -p nor ONCTL_CLOUD names one, ahead of
// guessing one from credentials (tools.WhichCloudProvider). onctl agent
// doesn't call it: it keeps boxes as its default (claudeProvider).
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
	// GCP project and Azure account-specific settings are needed for many
	// commands (ls, ssh, destroy...), not just create. Register as persistent
	// so resolve runs and flags are available everywhere.
	rootCmd.PersistentFlags().StringVar(&flagGCPProject, "gcp-project", "", "GCP: project ID (falls back to `gcloud config get-value project` when the onctl.yaml placeholder is present)")
	rootCmd.SetFlagErrorFunc(flagError)
	rootCmd.PersistentFlags().StringVar(&flagAzureSubscriptionID, "subscription-id", "", "Azure: subscription ID (required for the azure provider; falls back to `az account show`)")
	rootCmd.PersistentFlags().StringVar(&flagAzureResourceGroup, "resource-group", "", "Azure: resource group (required for the azure provider; falls back to the az CLI's configured default group, if any)")
	rootCmd.PersistentFlags().StringVar(&flagOvhServiceName, "service-name", "", "OVH: Public Cloud project service name (required for the ovh provider)")

	// Bind the account-specific global flags early (persistent on root) so
	// viper sees the CLI values in initState/resolve for all commands.
	_ = viper.BindPFlag("gcp.project", rootCmd.PersistentFlags().Lookup("gcp-project"))
	_ = viper.BindPFlag("azure.subscriptionId", rootCmd.PersistentFlags().Lookup("subscription-id"))
	_ = viper.BindPFlag("azure.resourceGroup", rootCmd.PersistentFlags().Lookup("resource-group"))
	_ = viper.BindPFlag("ovh.serviceName", rootCmd.PersistentFlags().Lookup("service-name"))

	rootCmd.AddCommand(versionCmd)
	rootCmd.AddCommand(initCmd)
}
