package cmd

import (
	"fmt"
	"os"

	"github.com/cdalar/onctl/pkg/cloud"

	"github.com/spf13/cobra"
)

var (
	restartForce       bool
	restartKernelImage string
	restartAllDead     bool
)

func init() {
	restartCmd.Flags().BoolVarP(&restartForce, "force", "f", false, "restart without confirmation")
	restartCmd.Flags().StringVar(&restartKernelImage, "kernel-image", "", "Firecracker: boot this kernel (vmlinux) from now on instead of the VM's current one")
	restartCmd.Flags().BoolVar(&restartAllDead, "dead", false, "restart every dead VM, instead of one by name")
	restartCmd.MarkFlagsMutuallyExclusive("dead", "kernel-image")
	rootCmd.AddCommand(restartCmd)
}

var restartCmd = &cobra.Command{
	Use:   "restart <name>",
	Short: "Cold-boot a VM again from its own disk, optionally on a new kernel (fc)",
	Long: `Restart stops a VM and boots it again from its existing disk -- a reboot that
keeps all its data, unlike destroy + create. Guest memory is not kept.

With --kernel-image the VM boots that kernel from now on, which is the only way
to move an existing Firecracker VM to a new kernel without losing its disk.
Also brings back a VM whose process died (e.g. after a host reboot), and a
paused VM (its snapshot is discarded).

--dead restarts every VM whose process died, as after a host reboot. To have
that done at every boot, turn on "Start at boot" in the tui's Settings (,).

Only the Firecracker (fc) provider supports restart.`,
	Args: func(cmd *cobra.Command, args []string) error {
		if restartAllDead {
			return cobra.NoArgs(cmd, args)
		}
		return cobra.ExactArgs(1)(cmd, args)
	},
	Run: func(cmd *cobra.Command, args []string) {
		c := boxClient()
		if !c.CanRestart() {
			fmt.Println("\033[31m✘\033[0m The current provider does not support restart (only fc does).")
			os.Exit(1)
		}

		if restartAllDead {
			if !restartForce {
				fmt.Println("This will boot every dead VM from its disk.")
				if !yesNo() {
					os.Exit(0)
				}
			}
			if err := restartDead(os.Stdout, c); err != nil {
				fmt.Println(err)
				os.Exit(1)
			}
			return
		}

		serverName := args[0]
		if !restartForce {
			fmt.Printf("This will reboot VM %q from its disk; anything only in its memory is lost.\n", serverName)
			if !yesNo() {
				os.Exit(0)
			}
		}

		fmt.Println("\033[32m✔\033[0m Restarting VM " + serverName + "...")
		vm, err := c.Restart(serverName, cloud.RestartOptions{KernelImage: restartKernelImage})
		if err != nil {
			fmt.Println("\033[31m✘\033[0m Could not restart VM: " + serverName)
			fmt.Println(err)
			os.Exit(1)
		}
		fmt.Println("\033[32m✔\033[0m VM Restarted: " + vm.Name + " (" + vm.IP + ")")
	},
}
