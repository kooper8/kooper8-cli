#!/usr/bin/env bash
# Builds the release archives into dist/: one per platform, each with the
# binary, LICENSE and README, plus SHA256SUMS over them. The release
# workflow (.github/workflows/release.yml) runs it on a tag, signs
# SHA256SUMS with cosign and publishes everything as a GitHub release.
#
#   VERSION=v0.1.0 scripts/release.sh
#   PLATFORMS="darwin/arm64" VERSION=v0.1.0-rc.1 scripts/release.sh   # a subset
set -euo pipefail
cd "$(dirname "$0")/.."

: "${VERSION:?set VERSION, e.g. v0.1.0}"
[[ $VERSION =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] ||
  { echo "VERSION must look like v1.2.3 or v1.2.3-rc.1, not $VERSION" >&2; exit 1; }
PLATFORMS=${PLATFORMS:-"linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64"}

sha256() { if command -v sha256sum >/dev/null; then sha256sum "$@"; else shasum -a 256 "$@"; fi; }

rm -rf dist
mkdir dist
for p in $PLATFORMS; do
  os=${p%/*} arch=${p#*/}
  name="kooper8_${VERSION#v}_${os}_${arch}"
  bin=kooper8
  [[ $os == windows ]] && bin=kooper8.exe
  mkdir "dist/$name"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch GOWORK=off go build -trimpath \
    -ldflags "-s -w -X main.version=$VERSION" -o "dist/$name/$bin" ./cmd/kooper8
  cp LICENSE README.md "dist/$name/"
  if [[ $os == windows ]]; then
    (cd dist && zip -qr "$name.zip" "$name")
  else
    tar -C dist -czf "dist/$name.tar.gz" "$name"
  fi
  rm -r "dist/$name"
  echo "built $name"
done
shopt -s nullglob
(cd dist && archives=(*.tar.gz *.zip) && sha256 "${archives[@]}" > SHA256SUMS)
echo "== dist/SHA256SUMS"
cat dist/SHA256SUMS
