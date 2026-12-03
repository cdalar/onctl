package box

import (
	"testing"

	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pkg/box reads the matrix by provider id; a provider New builds with no
// row would fall back to the undeclared behavior, and a row with no
// provider is a declaration nothing uses.
func TestMatrix_CoversProviders(t *testing.T) {
	var ids []string
	for _, c := range cloud.Matrix() {
		ids = append(ids, c.Provider)
	}
	assert.ElementsMatch(t, Providers, ids)
}

// concrete is the provider type build returns for each id, as a zero
// value: building the real ones needs credentials, and the optional
// interfaces are a property of the type.
var concrete = map[string]cloud.CloudProviderInterface{
	"ac":        &cloud.ProviderAC{},
	"aws":       &cloud.ProviderAws{},
	"azure":     &cloud.ProviderAzure{},
	"boxes":     &cloud.ProviderBoxes{},
	"ch":        &cloud.ProviderCH{},
	"fc":        &cloud.ProviderFC{},
	"gcp":       &cloud.ProviderGcp{},
	"hetzner":   &cloud.ProviderHetzner{},
	"openshell": &cloud.ProviderOpenShell{},
	"ovh":       &cloud.ProviderOvh{},
	"static":    &cloud.ProviderStatic{},
}

// Callers decide what to offer (images, sizes, restart, tunneling, key
// authorization, snapshot deletion) from the declared presence cells,
// while this package acts on type assertions: the two must say the same
// thing, or a caller offers what fails or hides what works.
func TestMatrix_InterfacesMatchTheProviders(t *testing.T) {
	for _, id := range Providers {
		p, ok := concrete[id]
		require.True(t, ok, "no concrete type for %s", id)
		caps, err := cloud.CapabilitiesOf(id)
		require.NoError(t, err)
		_, imageLister := p.(cloud.ImageLister)
		_, sizeLister := p.(cloud.SizeLister)
		_, restarter := p.(cloud.Restarter)
		_, dialer := p.(cloud.Dialer)
		_, keyAuthorizer := p.(cloud.KeyAuthorizer)
		_, snapshotDestroyer := p.(cloud.SnapshotDestroyer)
		assert.Equal(t, caps.ListImages.Value, imageLister, "%s ImageLister", id)
		assert.Equal(t, caps.ListSizes.Value, sizeLister, "%s SizeLister", id)
		assert.Equal(t, caps.Restart.Value, restarter, "%s Restarter", id)
		assert.Equal(t, caps.Dial.Value, dialer, "%s Dialer", id)
		assert.Equal(t, caps.AuthorizeKey.Value, keyAuthorizer, "%s KeyAuthorizer", id)
		assert.Equal(t, caps.DestroySnapshot.Value, snapshotDestroyer, "%s SnapshotDestroyer", id)
	}
}

// CheckSetup refuses an image by imageProviders, and WithSizeAndImage by
// the declared Image source; if they disagree, one path rejects an image
// the other would deliver. fc and ch honor a requested image (as the
// rootfs) but stay out of imageProviders on purpose: a known divergence.
func TestMatrix_ImageProvidersMatchTheDeclaredImageSource(t *testing.T) {
	divergent := map[string]bool{"fc": true, "ch": true}
	for _, id := range Providers {
		caps, err := cloud.CapabilitiesOf(id)
		require.NoError(t, err)
		takesImage := caps.Image.Value.Kind != cloud.Unsupported
		if divergent[id] {
			assert.True(t, takesImage, "%s is declared to take an image", id)
			assert.False(t, imageProviders[id], "%s is left out of imageProviders", id)
			continue
		}
		assert.Equal(t, takesImage, imageProviders[id], id)
	}
}
