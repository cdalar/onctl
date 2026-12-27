package box

import (
	"testing"

	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/spf13/viper"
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

// The image pick and `onctl capabilities` ask ListsImages before they
// call Images: fc has no ImageLister, but Images lists its catalog, so a
// "no" for it would hide images that are there.
func TestListsImagesWhereImagesWorks(t *testing.T) {
	assert.True(t, ListsImages("fc"), "fc lists its catalog")
	assert.True(t, ListsImages("hetzner"), "an ImageLister")
	assert.False(t, ListsImages("ch"))
	assert.False(t, ListsImages("nope"))
}

// onctl create checks an image with CheckSetup, and onctl agent and
// pkg/run hand it over with WithSizeAndImage; if the two disagree, one
// path refuses an image the other delivers (fc and ch once did: both take
// one as the rootfs, but create refused it). CheckSetup's other checks
// (KVM for fc/ch) fail the same with or without an image, so an image is
// refused when adding it changes the result.
func TestMatrix_CheckSetupAndWithSizeAndImageAgreeOnImages(t *testing.T) {
	errText := func(err error) string {
		if err == nil {
			return ""
		}
		return err.Error()
	}
	// aws takes the image from aws.vm.image: WithSizeAndImage sets it.
	t.Cleanup(func() { viper.Set("aws.vm.image", nil) })
	for _, id := range Providers {
		c := Wrap(id, concrete[id])
		without := errText(c.CheckSetup(cloud.Vm{Name: "web"}, Setup{}))
		with := errText(c.CheckSetup(cloud.Vm{Name: "web", Image: "debian-12"}, Setup{}))
		_, err := c.WithSizeAndImage(cloud.Vm{Name: "web"}, "", "debian-12")
		assert.Equal(t, err == nil, with == without, "%s: create and WithSizeAndImage disagree on an image", id)
	}
}
