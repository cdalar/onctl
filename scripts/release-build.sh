#!/usr/bin/env bash
# Builds onctl's release archives into dist/, for both the rolling edge
# build (.github/workflows/edge.yml) and tagged releases (release.yml), so
# the two can't drift apart. get.sh and get-edge.sh depend on what it
# makes; keep it the same:
#
#   dist/onctl-<os>-<arch>.tar.gz   LICENSE, README.md, onctl
#   dist/onctl-windows-<arch>.zip   LICENSE, README.md, onctl.exe
#   dist/checksums.txt              sha256sum's format, one line per archive
#
# for linux, darwin and windows (amd64, arm64). The binary's
# `onctl version` is v<version>-<commit>, and the time it was built:
#
#   scripts/release-build.sh v0.1.36   a tagged release: v0.1.36-1348e0b
#   scripts/release-build.sh edge      the next patch after the latest
#                                      vX.Y.Z tag on HEAD: v0.1.36-edge-1348e0b
#
# Signing and publishing are the workflows' (gpg, gh release).
set -euo pipefail

root=$(git rev-parse --show-toplevel)
cd "$root"

targets="linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64"
out=dist

case "${1:-}" in
edge)
  latest=$(git tag --merged HEAD --list 'v*' --sort=-v:refname | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | head -1 || true)
  [[ "$latest" =~ ^v([0-9]+)\.([0-9]+)\.([0-9]+)$ ]] || { echo "no vX.Y.Z tag on HEAD to build edge from (fetch tags?)" >&2; exit 1; }
  version="v${BASH_REMATCH[1]}.${BASH_REMATCH[2]}.$((BASH_REMATCH[3] + 1))-edge"
  ;;
v[0-9]*)
  version=$1
  ;;
*)
  echo "usage: $0 vX.Y.Z | edge" >&2
  exit 2
  ;;
esac
commit=$(git rev-parse HEAD | cut -c1-7)
# The newest commits, for `onctl version` to list without the network;
# base64 so quotes in subjects survive -ldflags (cmd/version.go decodes it).
commits=$(git log -5 --format='%h%x09%ct%x09%s' | base64 | tr -d '\n')
built=$(date -u +%Y-%m-%dT%H:%M:%SZ)
ldflags="-w -s -X 'github.com/cdalar/onctl/cmd.Version=${version}-${commit}' -X 'github.com/cdalar/onctl/cmd.BuildTime=${built}' -X 'github.com/cdalar/onctl/cmd.Commits=${commits}'"
echo "building onctl ${version}-${commit}"

rm -rf "$out"
mkdir -p "$out"
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

build() {
  local target=$1 os arch name bin dir
  os=${target%/*} arch=${target#*/}
  name="onctl-${os}-${arch}"
  bin=onctl
  [ "$os" = windows ] && bin=onctl.exe
  dir="$stage/$name"
  mkdir -p "$dir"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -ldflags "$ldflags" -o "$dir/$bin" .
  cp LICENSE README.md "$dir/"
  if [ "$os" = windows ]; then
    (cd "$dir" && zip -q -X "$root/$out/$name.zip" LICENSE README.md "$bin")
  else
    tar -czf "$out/$name.tar.gz" -C "$dir" LICENSE README.md "$bin"
  fi
  echo "  $out/$name"
}

# Two at a time. One after another, six builds were most of the minutes
# between a merge and its edge build; all six at once ran GitHub's runner
# out of memory when the build cache was cold, and it killed the script
# (exit 143) on every push.
set -- $targets
while [ $# -gt 0 ]; do
  build "$1" &
  first=$!
  second=
  if [ $# -gt 1 ]; then
    build "$2" &
    second=$!
  fi
  wait "$first"
  [ -z "$second" ] || wait "$second"
  shift
  [ $# -eq 0 ] || shift
done

sha256() { if command -v sha256sum >/dev/null; then sha256sum "$@"; else shasum -a 256 "$@"; fi; }
(cd "$out" && sha256 ./*.tar.gz ./*.zip | sed 's|  \./|  |' > checksums.txt)
cat "$out/checksums.txt"
