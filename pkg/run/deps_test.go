package run

import (
	"os/exec"
	"strings"
	"testing"
)

// pkg/run is what boxctl-cli imports to run agents on boxes service
// boxes: it mustn't link every provider's SDK (pkg/cloud, pkg/box), which
// a program that only talks to the service has no use for. A VM's Boxes
// is in pkg/run/vm for that reason.
func TestRunDoesNotLinkTheProviders(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go toolchain")
	}
	out, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, dep := range strings.Fields(string(out)) {
		for _, banned := range []string{"github.com/cdalar/onctl/pkg/cloud", "github.com/cdalar/onctl/pkg/box", "github.com/aws/", "github.com/Azure/", "github.com/hetznercloud/", "google.golang.org/api"} {
			// A package and what's under it, not every path that starts the
			// same (pkg/boxesapi isn't pkg/box).
			if dep == banned || strings.HasPrefix(dep, strings.TrimSuffix(banned, "/")+"/") {
				t.Errorf("pkg/run depends on %s", dep)
			}
		}
	}
}
