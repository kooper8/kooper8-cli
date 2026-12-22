#!/bin/sh
# Tests install.sh against archives built by release.sh, with no network:
#
#   VERSION=v0.0.1 scripts/release.sh && VERSION=v0.0.1 scripts/test-install.sh
#
# DIST is the directory with the archives (default: dist).
set -eu
cd "$(dirname "$0")/.."
: "${VERSION:?set VERSION to the version in dist/}"
dist=$(cd "${DIST:-dist}" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

fail() { echo "FAIL: $*" >&2; [ ! -f "$work/out" ] || cat "$work/out" >&2; exit 1; }
# install DIR [NAME=VALUE...]: run install.sh, output in $work/out
install() {
  d=$1; shift
  env KOOPER8_VERSION="$VERSION" KOOPER8_DOWNLOAD_URL="file://$dist" KOOPER8_INSTALL_DIR="$d" "$@" \
    sh scripts/install.sh >"$work/out" 2>&1
}
says() { grep -qF -- "$1" "$work/out" || fail "output lacks: $1"; }
# stub NAME BODY: a directory for PATH with a fake NAME
stub() { mkdir -p "$work/$1-stub"; printf '#!/bin/sh\n%s\n' "$2" >"$work/$1-stub/$1"; chmod +x "$work/$1-stub/$1"; }

bin="$work/a dir/bin"
install "$bin" || fail "fresh install"
"$bin/kooper8" version | grep -qF "$VERSION" || fail "kooper8 version is not $VERSION"
says "is not on your PATH"
echo "ok: fresh install, directory not on PATH"

echo old >"$bin/kooper8"
install "$bin" "PATH=$bin:$PATH" || fail "upgrade"
"$bin/kooper8" version | grep -qF "$VERSION" || fail "the old binary was not replaced"
says "Next: kooper8 login"
[ "$(ls -A "$bin")" = kooper8 ] || fail "left files behind in the install directory"
echo "ok: upgrade, directory on PATH"

mkdir "$work/home"
install "" "HOME=$work/home" "KOOPER8_VERSION=${VERSION#v}" || fail "default directory"
[ -x "$work/home/.local/bin/kooper8" ] || fail "not in ~/.local/bin"
echo "ok: default directory, version without the v"

mkdir "$work/bad"
cp "$dist"/*.tar.gz "$dist/SHA256SUMS" "$work/bad/"
for f in "$work"/bad/*.tar.gz; do echo tampered >>"$f"; done
echo keep >"$bin/kooper8"
if install "$bin" "KOOPER8_DOWNLOAD_URL=file://$work/bad"; then fail "installed a corrupted archive"; fi
says "checksum mismatch"
[ "$(cat "$bin/kooper8")" = keep ] || fail "a refused install changed the old binary"
echo "ok: corrupted archive refused, old binary kept"

: >"$work/bad/SHA256SUMS"
if install "$work/none" "KOOPER8_DOWNLOAD_URL=file://$work/bad"; then fail "installed an unlisted archive"; fi
says "does not list"
echo "ok: archive missing from SHA256SUMS refused"

if install "$work/none" KOOPER8_VERSION=v9.9.9 "KOOPER8_DOWNLOAD_URL=file://$work/nowhere"; then fail "installed a missing version"; fi
says "could not download"
echo "ok: missing version refused"

# shellcheck disable=SC2016 # $1 is the stub's own
stub uname 'case $1 in -s) echo FreeBSD ;; *) echo x86_64 ;; esac'
if install "$work/none" "PATH=$work/uname-stub:$PATH"; then fail "installed on FreeBSD"; fi
says "no build for FreeBSD"
# shellcheck disable=SC2016
stub uname 'case $1 in -s) echo Linux ;; *) echo riscv64 ;; esac'
if install "$work/none" "PATH=$work/uname-stub:$PATH"; then fail "installed on riscv64"; fi
says "no build for riscv64"
[ ! -e "$work/none" ] || fail "a refused install created its directory"
echo "ok: unsupported platforms refused"
