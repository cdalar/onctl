package cmd

import (
	"errors"
	"fmt"
	"os"
	"runtime"

	"github.com/cdalar/onctl/internal/providerfc"
	"github.com/spf13/cobra"
)

var imagesBuildName string

func init() {
	imagesBuildCmd.Flags().StringVarP(&imagesBuildName, "name", "n", "", "the image's name (default: the Dockerfile's directory, or the container image's own name)")
	imagesCmd.AddCommand(imagesBuildCmd)
}

var imagesBuildCmd = &cobra.Command{
	Use:   "build DOCKERFILE|DIRECTORY|IMAGE",
	Short: "Build a Firecracker image from a Dockerfile or a container image (fc only)",
	Long: `Builds an image Firecracker microVMs can boot, from a Dockerfile, a directory
with one, or a container image (pulled when this host doesn't have it).

It runs on the fc host, as root, with podman. systemd and an ssh server are added
when the image has none, which takes a Debian, Ubuntu or RHEL-like base; Alpine
images don't work. The image's own command (ENTRYPOINT, CMD) runs as the service
onctl-container.`,
	Example: `  onctl -p fc images build ./Dockerfile -n web
  onctl -p fc images build nginx:1.29
  onctl -p fc create -n web1 --image oci://localhost/onctl/web`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := canBuildImages(); err != nil {
			return err
		}
		image, err := providerfc.BuildImage(args[0], imagesBuildName, providerfc.GetConfig().StateDir, os.Stderr)
		if err != nil {
			return err
		}
		fmt.Printf("Built %s\nCreate a VM from it: onctl -p fc create --image %s\n", image, image)
		return nil
	},
}

// hostOS is this machine's OS; tests set it.
var hostOS = runtime.GOOS

// canBuildImages says why images can't be built here for the current
// provider, or nil when they can: only fc's are, on the Linux host its
// microVMs run on.
func canBuildImages() error {
	if cloudProvider != "fc" {
		return fmt.Errorf("images are built for Firecracker only, not %s: use the fc provider on a Firecracker host", cloudProvider)
	}
	if hostOS != "linux" {
		return errors.New("images are built on the Firecracker host itself (Linux, with podman): run onctl there")
	}
	return nil
}
