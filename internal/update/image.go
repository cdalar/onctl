//go:build !js

package update

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// versionLabel is the release an image holds, and revisionLabel the
// commit it was built from (scripts/release-image.sh).
const (
	versionLabel  = "org.opencontainers.image.version"
	revisionLabel = "org.opencontainers.image.revision"
)

// latestFromImage is the release repo's :latest holds.
func latestFromImage(ctx context.Context, client *http.Client, repo string) (string, error) {
	ctx, cancel := withClientTimeout(ctx, client)
	defer cancel()
	_, cfg, err := pullImage(ctx, repo, "latest")
	if err != nil {
		return "", err
	}
	version := cfg.Config.Labels[versionLabel]
	if !reRelease.MatchString(version) {
		return "", fmt.Errorf("%s:latest has no release in its %s label (%q)", repo, versionLabel, version)
	}
	return version, nil
}

// edgeFromImage is the commit repo's :edge was built from, "" when the
// image doesn't say: those pushed before the revision label was added.
func edgeFromImage(ctx context.Context, client *http.Client, repo string) (string, error) {
	ctx, cancel := withClientTimeout(ctx, client)
	defer cancel()
	_, cfg, err := pullImage(ctx, repo, EdgeTag)
	if err != nil {
		return "", err
	}
	if rev := cfg.Config.Labels[revisionLabel]; reCommit.MatchString(rev) {
		return rev, nil
	}
	return "", nil
}

// binaryFromImage is the onctl binary in repo:tag for this platform.
func binaryFromImage(ctx context.Context, client *http.Client, repo, tag string) ([]byte, error) {
	ctx, cancel := withClientTimeout(ctx, client)
	defer cancel()
	img, _, err := pullImage(ctx, repo, tag)
	if err != nil {
		return nil, err
	}
	layers, err := img.Layers()
	if err != nil {
		return nil, err
	}
	for _, layer := range layers {
		data, err := readLayer(layer)
		if err != nil {
			return nil, err
		}
		bin, err := extractTarGz(data)
		if errors.Is(err, errNoBinary) {
			continue
		}
		return bin, err
	}
	return nil, fmt.Errorf("%s:%s: %w", repo, tag, errNoBinary)
}

// pullImage looks up repo:tag for this platform, with the credentials
// `docker login` or `podman login` stored, if any.
func pullImage(ctx context.Context, repo, tag string) (v1.Image, *v1.ConfigFile, error) {
	r, err := name.NewRepository(repo)
	if err != nil {
		return nil, nil, fmt.Errorf("%s must be an image without a tag, such as registry.example.com/docker/cdalar/onctl: %w", ImageEnv, err)
	}
	img, err := remote.Image(r.Tag(tag), remote.WithContext(ctx),
		remote.WithAuthFromKeychain(authn.DefaultKeychain),
		remote.WithPlatform(v1.Platform{OS: runtime.GOOS, Architecture: runtime.GOARCH}))
	if err != nil {
		return nil, nil, err
	}
	cfg, err := img.ConfigFile()
	if err != nil {
		return nil, nil, err
	}
	// A copy made with docker pull and push has one platform, and the
	// registry hands that out whatever was asked for.
	if cfg.OS != runtime.GOOS || cfg.Architecture != runtime.GOARCH {
		return nil, nil, fmt.Errorf("%s:%s is for %s/%s, not %s/%s", repo, tag, cfg.OS, cfg.Architecture, runtime.GOOS, runtime.GOARCH)
	}
	return img, cfg, nil
}

// readLayer reads the layer to its end before any of it is used: that is
// where it is checked against its digest.
func readLayer(layer v1.Layer) ([]byte, error) {
	rc, err := layer.Compressed()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	size, _ := layer.Size() // unknown is no bar
	data, err := io.ReadAll(io.LimitReader(progress(rc, "onctl", size), maxArchive+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxArchive {
		return nil, errors.New("image layer is larger than expected")
	}
	return data, nil
}

func withClientTimeout(ctx context.Context, client *http.Client) (context.Context, context.CancelFunc) {
	if client.Timeout > 0 {
		return context.WithTimeout(ctx, client.Timeout)
	}
	return context.WithCancel(ctx)
}
