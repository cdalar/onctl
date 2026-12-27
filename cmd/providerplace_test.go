package cmd

import (
	"testing"

	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/stretchr/testify/assert"
)

// TestProviderPlaces: every provider onctl offers has a place, so a
// create never falls back to the bare short name -- the point of the
// table is that "on ac" read like a cloud region when it is a container
// on the user's own Mac.
func TestProviderPlaces(t *testing.T) {
	for _, name := range cloudProviderList {
		p, ok := providerPlaces[name]
		assert.True(t, ok, "provider %s has no place", name)
		assert.NotEmpty(t, p.name, "provider %s has no long name", name)
	}
}

// TestLocalPlacesAreTheMatrixsLocalProviders: "on this machine" in a
// message and the matrix's host OS are one fact kept in two tables; a
// provider local in one only is either offered on a host that can't run
// it or said to be somewhere it isn't.
func TestLocalPlacesAreTheMatrixsLocalProviders(t *testing.T) {
	for _, caps := range cloud.Matrix() {
		assert.Equal(t, caps.Local(), providerPlaces[caps.Provider].kind == placeLocal, caps.Provider)
	}
}

// TestCreatingMessage: a local provider's message says it is this
// machine and what kind of machine; a cloud's says it is a cloud, by its
// full name; the rest name the place; an unknown name is still usable.
func TestCreatingMessage(t *testing.T) {
	saved := cloudProvider
	t.Cleanup(func() { cloudProvider = saved })
	for _, tc := range []struct{ provider, want string }{
		{"ac", "Creating demo as an Apple container on this machine..."},
		{"fc", "Creating demo as a Firecracker microVM on this machine..."},
		{"hetzner", "Creating demo in the cloud on Hetzner Cloud..."},
		{"aws", "Creating demo in the cloud on Amazon Web Services..."},
		{"boxes", "Creating demo on the boxes service..."},
		{"nope", "Creating demo on nope..."},
	} {
		cloudProvider = tc.provider
		assert.Equal(t, tc.want, creatingMessage("demo"), tc.provider)
	}
}
