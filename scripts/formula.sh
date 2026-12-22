#!/usr/bin/env bash
# Prints the Homebrew formula for a release, from its SHA256SUMS. The release
# workflow writes it to Formula/kooper8.rb in kooper8/homebrew-tap.
#
#   VERSION=v0.1.0 scripts/formula.sh dist/SHA256SUMS
#   BASE_URL=file://$PWD/dist VERSION=v0.1.0 scripts/formula.sh dist/SHA256SUMS   # to test a local build
set -euo pipefail

: "${VERSION:?set VERSION, e.g. v0.1.0}"
sums=${1:?usage: VERSION=v0.1.0 scripts/formula.sh SHA256SUMS}
BASE_URL=${BASE_URL:-https://github.com/kooper8/kooper8-cli/releases/download/$VERSION}

# entry OS ARCH: the url and sha256 lines of one archive
entry() {
  local file="kooper8_${VERSION#v}_$1_$2.tar.gz" sum
  sum=$(awk -v f="$file" '$2 == f { print $1 }' "$sums")
  [[ $sum =~ ^[0-9a-f]{64}$ ]] || { echo "no checksum for $file in $sums" >&2; exit 1; }
  printf '      url "%s/%s"\n      sha256 "%s"' "$BASE_URL" "$file" "$sum"
}
darwin_arm64=$(entry darwin arm64)
darwin_amd64=$(entry darwin amd64)
linux_arm64=$(entry linux arm64)
linux_amd64=$(entry linux amd64)

cat <<RUBY
# Written by kooper8-cli's release workflow (scripts/formula.sh). Changes
# made here are lost at the next release.
class Kooper8 < Formula
  desc "Operate Kubernetes clusters through kooper8, from a terminal or over MCP"
  homepage "https://kooper8.dev"
  version "${VERSION#v}"
  license "Apache-2.0"

  on_macos do
    on_arm do
$darwin_arm64
    end
    on_intel do
$darwin_amd64
    end
  end

  on_linux do
    on_arm do
$linux_arm64
    end
    on_intel do
$linux_amd64
    end
  end

  def install
    bin.install "kooper8"
  end

  test do
    assert_match "v#{version}", shell_output("#{bin}/kooper8 version")
  end
end
RUBY
