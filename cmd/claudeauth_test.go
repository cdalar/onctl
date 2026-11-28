package cmd

import (
	"testing"
)

// TestProviderHint: a hint someone copies from an error has to name the
// provider the box is on, or it targets the wrong cloud.
func TestProviderHint(t *testing.T) {
	saved := cloudProvider
	t.Cleanup(func() { cloudProvider = saved })
	cloudProvider = "hetzner"

	if got, want := providerHint("onctl destroy x"), "onctl -p hetzner destroy x"; got != want {
		t.Errorf("providerHint = %q, want %q", got, want)
	}
	if got, want := destroyHint("box1"), "onctl -p hetzner destroy box1"; got != want {
		t.Errorf("destroyHint = %q, want %q", got, want)
	}
}
