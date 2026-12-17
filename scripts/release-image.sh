#!/usr/bin/env bash
# Pushes the release archives in dist/ as one multi-platform image:
#
#   scripts/release-image.sh v0.1.43 docker.io/cdalar/onctl          :v0.1.43
#   scripts/release-image.sh v0.1.43 docker.io/cdalar/onctl latest   and :latest
#   scripts/release-image.sh v0.1.44-edge docker.io/cdalar/onctl edge   and :edge
#
# dist/ is what scripts/release-build.sh made, or the release's assets
# downloaded again; checksums.txt is checked first. `onctl update` reads the
# version label to know which release :latest is, so keep it.
# Needs docker buildx with a docker-container builder, logged in.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"

[[ "${1:-}" =~ ^v[0-9] && -n "${2:-}" ]] || { echo "usage: $0 vX.Y.Z <repository> [latest|edge]" >&2; exit 2; }
version=$1 repo=$2
tags=(--tag "$repo:$version")
[ -n "${3:-}" ] && tags+=(--tag "$repo:$3")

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
  --label "org.opencontainers.image.source=https://github.com/cdalar/onctl" \
  --label "org.opencontainers.image.licenses=Apache-2.0" \
  -f scripts/image/Dockerfile "$stage"
