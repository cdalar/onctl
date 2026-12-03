#!/usr/bin/env bash
# Builds onctl for the browser into the directory given (default
# web/wasm/dist/):
# onctl.wasm.gz, which the page unpacks itself (DecompressionStream), so
# it doesn't depend on the host compressing it, and wasm_exec.js, Go's
# loader. docs/static/play/ serves them at onctl.sh/play/.
#
# Three dependencies don't compile for GOOS=js (bubbletea, readline,
# clipboard). Rather than fork them, _patches/ holds one file for each: the
# build copies each module out of the module cache, adds its file, and
# points at the copies from a throwaway go.work (GOWORK), so go.mod and
# the native build are untouched.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
out=${1:-$here/dist}
mkdir -p "$out"
out=$(cd "$out" && pwd)
cd "$here"
root=$(cd ../.. && pwd)

work=$(mktemp -d)
trap 'chmod -R u+w "$work"; rm -rf "$work"' EXIT
replaces=""
patch() { # module, file in _patches/
  local src name
  # Download it first: on an empty module cache (a fresh CI runner)
  # go list has no directory to give.
  (cd "$root" && go mod download "$1")
  src=$(cd "$root" && go list -m -f '{{.Dir}}' "$1")
  if [ -z "$src" ] || [ ! -d "$src" ]; then
    echo "build.sh: no source directory for $1" >&2
    exit 1
  fi
  name=$(basename "$src")
  cp -R "$src" "$work/$name" && chmod -R u+w "$work/$name"
  cp "_patches/$2" "$work/$name/zz_onctl_js.go"
  replaces+="replace $1 => $work/$name"$'\n'
}
patch github.com/charmbracelet/bubbletea bubbletea_js.go
patch github.com/chzyer/readline readline_js.go
patch github.com/atotto/clipboard clipboard_js.go
goversion=$(cd "$root" && go list -m -f '{{.GoVersion}}')
printf 'go %s\n\nuse %s\n\n%s' "$goversion" "$root" "$replaces" > "$work/go.work"

version=$(cd "$root" && git rev-parse --short HEAD 2>/dev/null || echo dev)
(cd "$root" && GOWORK="$work/go.work" GOOS=js GOARCH=wasm go build -trimpath \
  -ldflags "-s -w -X github.com/cdalar/onctl/cmd.Version=$version" \
  -o "$out/onctl.wasm" .)
gzip -9 -f "$out/onctl.wasm"
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" "$out/" 2>/dev/null || cp "$(go env GOROOT)/misc/wasm/wasm_exec.js" "$out/"
ls -lh "$out"
