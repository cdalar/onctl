#!/usr/bin/env bash
# Fetches what onctl.sh/play needs to boot Linux in the page, into the
# directory given (default web/linux/dist/): ssh on a demo VM boots Alpine
# Linux in v86, an x86 emulator compiled to WebAssembly
# (docs/static/play/linux.js). docs/static/play/linux/ serves them.
#
#   libv86.mjs, v86.wasm        v86, from its npm package
#   seabios.bin, vgabios.bin    the BIOS v86 ships, from its repository
#   vmlinuz-virt, initramfs-virt  Alpine's virt kernel and initramfs, taken
#                               out of its ISO so the page can boot them
#                               with console=ttyS0 (the ISO's own boot
#                               menu doesn't put a console on serial)
#   alpine-virt.iso             the ISO itself, a CD-ROM the initramfs
#                               finds its modloop and packages on; the
#                               page reads it in parts (range requests)
#
# Every download is pinned and checked against its sha256.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
out=${1:-$here/dist}
mkdir -p "$out"
out=$(cd "$out" && pwd)

V86_VERSION=0.5.494
V86_SHA256=dca62ce13eed80cb3733251103c3770d3ef6e778bdff73cde429b885efef95d4
V86_BIOS_COMMIT=3d290f2fcdde31e41a70374fc87fc6ba19bc6849
SEABIOS_SHA256=73e3f359102e3a9982c35fce98eb7cd08f18303ac7f1ba6ebfbe6cdc1c244d98
VGABIOS_SHA256=a4bc0d80cc3ca028c73dafa8fee396b8d054ce87ebd8abfbd31b06b437607880
ALPINE_VERSION=3.24.4
ALPINE_SHA256=cccf118b601128c81007b98260b9778be077c586c1fd12e04023cb975cc7f4a1
# Where the kernel and initramfs sit in that ISO (byte offset, length):
# cut out with tail and head rather than an ISO reader the runner may not
# have, and checked like the downloads.
KERNEL="41752576 8102400 23279c8c4a1fff85a06a297c07bcb47fd176af68fc068048a36a2c78032fe613"
INITRD="15718400 7773986 26ebbfbb021afd9b1e0bde33fc7bef58c6fa937d3bdfe03bb94bd9b89c6e12e6"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

check() { # file, sha256, what
  local sum
  sum=$( (command -v sha256sum >/dev/null && sha256sum "$1" || shasum -a 256 "$1") | cut -d' ' -f1)
  if [ "$sum" != "$2" ]; then
    echo "fetch.sh: $3 doesn't match its sha256 ($sum)" >&2
    exit 1
  fi
}
get() { # url, file, sha256
  curl -fsSL --retry 3 -o "$2" "$1"
  check "$2" "$3" "$1"
}
cut_out() { # name, "offset length sha256"
  set -- "$1" $2
  # Whole 2048-byte sectors (both start on one), then the exact length:
  # no pipe whose reader quits early (SIGPIPE, under pipefail).
  dd if="$out/alpine-virt.iso" of="$work/$1" bs=2048 skip=$(($2 / 2048)) count=$((($3 + 2047) / 2048)) 2>/dev/null
  head -c "$3" "$work/$1" > "$out/$1"
  check "$out/$1" "$4" "$1"
}

get "https://registry.npmjs.org/v86/-/v86-$V86_VERSION.tgz" "$work/v86.tgz" "$V86_SHA256"
tar xzf "$work/v86.tgz" -C "$work" package/build/libv86.mjs package/build/v86.wasm package/LICENSE
cp "$work/package/build/libv86.mjs" "$work/package/build/v86.wasm" "$out/"
cp "$work/package/LICENSE" "$out/LICENSE-v86"

bios=https://raw.githubusercontent.com/copy/v86/$V86_BIOS_COMMIT/bios
get "$bios/seabios.bin" "$out/seabios.bin" "$SEABIOS_SHA256"
get "$bios/vgabios.bin" "$out/vgabios.bin" "$VGABIOS_SHA256"

minor=${ALPINE_VERSION%.*}
get "https://dl-cdn.alpinelinux.org/alpine/v$minor/releases/x86/alpine-virt-$ALPINE_VERSION-x86.iso" \
  "$out/alpine-virt.iso" "$ALPINE_SHA256"
cut_out vmlinuz-virt "$KERNEL"
cut_out initramfs-virt "$INITRD"
chmod 644 "$out"/*
ls -lh "$out"
