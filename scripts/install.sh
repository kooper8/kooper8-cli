#!/bin/sh
# Installs the kooper8 CLI on macOS or Linux, without Go or sudo:
#
#   curl -fsSL https://kooper8.dev/install.sh | sh
#
# It downloads the archive for this machine from the GitHub release, checks
# it against the release's SHA256SUMS and puts kooper8 in ~/.local/bin. Run
# it again to upgrade. Settings, all optional:
#
#   KOOPER8_VERSION       a version, e.g. v0.1.0 (default: the latest release)
#   KOOPER8_INSTALL_DIR   where to put the binary (default: ~/.local/bin)
#   KOOPER8_DOWNLOAD_URL  a directory with the archives and SHA256SUMS, e.g.
#                         a mirror; needs KOOPER8_VERSION
#
# kooper8.dev/install.sh redirects to this file on main, so a change here is
# live as soon as it is merged.
set -eu

REPO=https://github.com/kooper8/kooper8-cli

fail() {
  echo "kooper8 install: $*" >&2
  exit 1
}

need() { command -v "$1" >/dev/null 2>&1 || fail "$1 is needed, and was not found"; }

# fetch URL FILE
fetch() {
  if [ -n "${KOOPER8_DOWNLOAD_URL:-}" ]; then
    curl -fsSL --retry 2 -o "$2" "$1"
  else
    curl -fsSL --retry 2 --proto '=https' --tlsv1.2 -o "$2" "$1"
  fi || fail "could not download $1"
}

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1"
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1"
  else
    fail "sha256sum or shasum is needed to check the download"
  fi | awk '{ print $1 }'
}

# The body is a function called on the last line, so that a download cut off
# half way runs nothing.
main() {
  need curl
  need tar
  need awk

  case $(uname -s) in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    *) fail "no build for $(uname -s); see $REPO/releases" ;;
  esac
  case $(uname -m) in
    x86_64 | amd64) arch=amd64 ;;
    arm64 | aarch64) arch=arm64 ;;
    *) fail "no build for $(uname -m); see $REPO/releases" ;;
  esac
  # A shell under Rosetta says x86_64 on an Apple silicon Mac.
  if [ "$os" = darwin ] && [ "$(sysctl -n hw.optional.arm64 2>/dev/null || true)" = 1 ]; then
    arch=arm64
  fi

  version=${KOOPER8_VERSION:-}
  if [ -z "$version" ]; then
    [ -z "${KOOPER8_DOWNLOAD_URL:-}" ] || fail "set KOOPER8_VERSION with KOOPER8_DOWNLOAD_URL"
    # /releases/latest redirects to /releases/tag/vX.Y.Z, never a pre-release.
    latest=$(curl -fsSLI --proto '=https' --tlsv1.2 -o /dev/null -w '%{url_effective}' "$REPO/releases/latest") ||
      fail "could not find the latest release at $REPO/releases"
    version=${latest##*/}
  fi
  version=v${version#v}
  case $version in
    v[0-9]*.[0-9]*.[0-9]*) ;;
    *) fail "could not find a release at $REPO/releases (got $version)" ;;
  esac

  if [ -n "${KOOPER8_INSTALL_DIR:-}" ]; then
    dir=$KOOPER8_INSTALL_DIR
  else
    dir=${HOME:?set HOME or KOOPER8_INSTALL_DIR}/.local/bin
  fi
  base=${KOOPER8_DOWNLOAD_URL:-$REPO/releases/download/$version}
  base=${base%/}
  name=kooper8_${version#v}_${os}_${arch}

  tmp=$(mktemp -d)
  staged=
  trap 'rm -rf "$tmp"; [ -z "$staged" ] || rm -f "$staged"' EXIT
  trap 'exit 1' HUP INT TERM

  echo "Downloading kooper8 $version for $os/$arch"
  fetch "$base/SHA256SUMS" "$tmp/SHA256SUMS"
  fetch "$base/$name.tar.gz" "$tmp/$name.tar.gz"
  want=$(awk -v f="$name.tar.gz" '$2 == f || $2 == "*" f { print $1; exit }' "$tmp/SHA256SUMS")
  [ -n "$want" ] || fail "SHA256SUMS does not list $name.tar.gz; nothing was installed"
  got=$(sha256 "$tmp/$name.tar.gz")
  [ "$got" = "$want" ] || fail "checksum mismatch for $name.tar.gz (want $want, got $got); nothing was installed"

  tar -xzf "$tmp/$name.tar.gz" -C "$tmp"
  mkdir -p "$dir" || fail "could not create $dir; set KOOPER8_INSTALL_DIR to a directory you can write to"
  # Copy next to the target, then rename: a running kooper8 (an MCP server)
  # keeps its old file, and nobody sees half a binary.
  staged=$dir/.kooper8.$$
  cp "$tmp/$name/kooper8" "$staged" || fail "could not write to $dir; set KOOPER8_INSTALL_DIR to a directory you can write to"
  chmod 755 "$staged"
  "$staged" version >/dev/null || fail "the downloaded kooper8 does not run on this machine; nothing was installed"
  mv -f "$staged" "$dir/kooper8"
  staged=
  echo "Installed kooper8 $version to $dir/kooper8"

  case ":${PATH:-}:" in
    *":$dir:"*)
      found=$(command -v kooper8 || true)
      [ "$found" = "$dir/kooper8" ] || echo "Note: $found comes first on your PATH, so that is the one that runs."
      echo "Next: kooper8 login --url https://console.kooper8.dev/api"
      ;;
    *)
      echo
      echo "$dir is not on your PATH. Add this line to your shell profile (e.g. ~/.zshrc or ~/.bashrc), then open a new terminal:"
      echo "  export PATH=\"$dir:\$PATH\""
      ;;
  esac
}

main "$@"
