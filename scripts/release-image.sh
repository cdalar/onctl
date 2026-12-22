#!/usr/bin/env bash
# Pushes the release archives in dist/ as one multi-platform image:
#
#   scripts/release-image.sh v0.1.43 docker.io/cdalar/onctl          :v0.1.43
#   scripts/release-image.sh v0.1.43 docker.io/cdalar/onctl latest   and :latest
#   scripts/release-image.sh v0.1.44-edge docker.io/cdalar/onctl edge   and :edge
#   ... edge edge-a09b30c                                   and both
#
# dist/ is what scripts/release-build.sh made, or the release's assets
# downloaded again; checksums.txt is checked first. `onctl update` reads the
# version label to know which release :latest is, and `onctl update --edge`
# the revision label to know which commit :edge is, so keep them. Run it
# from the commit dist/ was built from.
# Needs docker buildx with a docker-container builder, logged in.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"

[[ "${1:-}" =~ ^v[0-9] && -n "${2:-}" ]] || { echo "usage: $0 vX.Y.Z <repository> [tag...]" >&2; exit 2; }
version=$1 repo=$2
tags=(--tag "$repo:$version")
for extra in "${@:3}"; do tags+=(--tag "$repo:$extra"); done

if command -v sha256sum >/dev/null; then sum=(sha256sum); else sum=(shasum -a 256); fi
(cd dist && "${sum[@]}" -c checksums.txt)

stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
platforms=""
for archive in dist/onctl-*.tar.gz dist/onctl-*.zip; do
  name=$(basename "$archive")
  name=${name#onctl-} name=${name%.tar.gz} name=${name%.zip}
  mkdir "$stage/$name"
  case "$archive" in
  *.zip) unzip -q "$archive" -d "$stage/$name" ;;
  *) tar -xzf "$archive" -C "$stage/$name" ;;
  esac
  platforms+="${platforms:+,}${name/-//}"
done

docker buildx build --push --provenance=false --platform "$platforms" "${tags[@]}" \
  --label "org.opencontainers.image.version=$version" \
  --label "org.opencontainers.image.revision=$(git rev-parse HEAD)" \
  --label "org.opencontainers.image.source=https://github.com/cdalar/onctl" \
  --label "org.opencontainers.image.licenses=Apache-2.0" \
  -f scripts/image/Dockerfile "$stage"
