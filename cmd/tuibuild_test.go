package cmd

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/cloud"
)

// b on :images builds one, on fc only. A source that can't be one is
// refused with the form still open, and a finished build lands on the new
// image, so c creates a VM from what was just built.
func TestTUIBuildForm(t *testing.T) {
	tuiFlashFor = time.Millisecond
	withCloudProvider(t, "fc")
	m := listed(t, tuiFixture(), 120, 24)
	m.openView(imagesView)
	if view := m.View(); !strings.Contains(view, "build image") {
		t.Errorf(":images on fc offers no build:\n%s", view)
	}
	m, _ = press(t, m, "b")
	if m.build == nil {
		t.Fatal("b opened no form")
	}
	m = typeIn(t, m, "./no-such-dir/Dockerfile")
	m, _ = press(t, m, "enter")
	if m.build == nil || !strings.Contains(m.flash, "no such file") {
		t.Fatalf("a missing Dockerfile: form open=%v flash=%q", m.build != nil, m.flash)
	}
	m = ack(t, m)
	m.images = []cloud.CloudImage{{Name: "alpine"}}
	m.build.source.SetValue("nginx:1.29")
	m, cmd := press(t, m, "enter")
	if m.build != nil || cmd == nil {
		t.Fatal("enter didn't start the build")
	}

	const image = "oci://localhost/onctl/nginx"
	next, _ := m.Update(tuiChildDoneMsg{verb: "build", name: image})
	m = next.(tuiModel)
	_ = m.View() // drawn before the new list is in, as it always is
	next, _ = m.Update(tuiListMsg{resource: "images", images: []cloud.CloudImage{{Name: "alpine"}, {Name: image}}})
	m = next.(tuiModel)
	if r := m.currentRow(); r == nil || r.key != image {
		t.Errorf("after the build the cursor is on %v, want %s", r, image)
	}
}

func TestTUIBuildOnlyOnFC(t *testing.T) {
	tuiFlashFor = time.Millisecond
	withCloudProvider(t, "test")
	m := listed(t, tuiFixture(), 120, 24)
	m.openView(imagesView)
	if strings.Contains(m.View(), "build image") {
		t.Error(":images offers a build the provider can't do")
	}
	if m, _ = press(t, m, "b"); m.build != nil {
		t.Error("b opened the form")
	}
}

func TestBuildArgs(t *testing.T) {
	withCloudProvider(t, "fc")
	if got, want := buildArgs("./web", "site"), []string{"images", "build", "./web", "-n", "site", "--provider", "fc"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := buildArgs("nginx", ""); slices.Contains(got, "-n") {
		t.Errorf("no name given, yet %q", got)
	}
}

// Without internet the published catalog can't be read; the images built
// on this host are still there to create from.
func TestTUIImages_BuiltOnesWithoutTheCatalog(t *testing.T) {
	tuiFlashFor = time.Millisecond
	withCloudProvider(t, "fc")
	m := listed(t, tuiFixture(), 120, 24)
	m.openView(imagesView)
	next, _ := m.Update(tuiListMsg{resource: "images", err: errors.New("no route to host"),
		images: []cloud.CloudImage{{Name: "oci://localhost/onctl/web"}}})
	m = ack(t, next.(tuiModel))
	if r := m.currentRow(); r == nil || r.key != "oci://localhost/onctl/web" {
		t.Errorf("the built image isn't listed: %v", r)
	}
}
