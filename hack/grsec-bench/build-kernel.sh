#!/usr/bin/env bash
# Runs inside the build VM. Usage: build-kernel.sh <version> [patch]
# Without a patch it builds the same kernel unpatched, as the control.
set -euo pipefail
VERSION="$1" PATCH="${2:-}"
BASE="https://cdn.kernel.org/pub/linux/kernel/v${VERSION%%.*}.x"
TAR="linux-$VERSION.tar.xz"
cd "$HOME"

curl -fsSL --retry 3 -o "$TAR" "$BASE/$TAR"
want="$(curl -fsSL --retry 3 "$BASE/sha256sums.asc" | awk -v f="$TAR" '$2 == f {print $1}')"
[ -n "$want" ] || { echo "no published checksum for $TAR" >&2; exit 1; }
echo "$want  $TAR" | sha256sum -c -
tar -xf "$TAR"
cd "linux-$VERSION"

fragments=(../base.config)
if [ -n "$PATCH" ]; then
    case "$PATCH" in
    *.gz) gzip -dc "../$PATCH" ;;
    *.xz) xz -dc "../$PATCH" ;;
    *) cat "../$PATCH" ;;
    esac | patch -p1 -s -f
    fragments+=(../grsec.config)
fi

m=(make CC=gcc-10 HOSTCC=gcc-10 HOSTCXX=g++-10)
"${m[@]}" x86_64_defconfig
"${m[@]}" kvm_guest.config
KCONFIG_CONFIG=.config scripts/kconfig/merge_config.sh -m .config "${fragments[@]}"
"${m[@]}" olddefconfig
missing="$(grep -E '^CONFIG_' ../base.config | grep -vxFf .config || true)"
[ -z "$missing" ] || printf 'warning: not available in this kernel:\n%s\n' "$missing"
if [ -n "$PATCH" ]; then
    missing="$(grep -E '^CONFIG_' ../grsec.config | grep -vxFf .config || true)"
    [ -z "$missing" ] || { printf 'the patch dropped these options:\n%s\n' "$missing" >&2; exit 1; }
fi
"${m[@]}" -j"$(nproc)" bzImage
cp arch/x86/boot/bzImage "$HOME/bzImage"
cp .config "$HOME/kernel.config"
