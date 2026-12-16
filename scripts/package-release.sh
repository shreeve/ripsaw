#!/usr/bin/env bash
# Build on the target machine from a clean checkout. Never copy bin/ripsaw
# from a developer's checkout into the release.
set -euo pipefail
cd "$(dirname "$0")/.."
fail() { printf 'package: %s\n' "$*" >&2; exit 1; }
tag=${1:-}
[[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail "expected vX.Y.Z"
export GOWORK=off
case "$(uname -s)-$(uname -m)" in
  Darwin-arm64) platform=osx-arm64 ;;
  Darwin-x86_64) platform=osx-amd64 ;;
  Linux-x86_64) platform=linux-amd64 ;;
  Linux-aarch64|Linux-arm64) platform=linux-arm64 ;;
  *) fail "unsupported build host" ;;
esac
[[ "$platform" == "${2:-$platform}" ]] || fail "expected $2, running on $platform"
[[ $(go env GOOS)-$(go env GOARCH) == "${platform/osx/darwin}" ]] || fail "native build required"
[[ -z $(git status --porcelain) ]] || fail "commit or move local changes before building"
rev=$(git rev-parse HEAD)
if [[ ${GITHUB_REF:-} == refs/tags/* ]]; then
  [[ $GITHUB_REF == "refs/tags/$tag" && $rev == "$GITHUB_SHA" && $rev == "$(git rev-parse "$GITHUB_REF^{commit}")" ]] ||
    fail "tag, checkout and workflow commit must agree"
fi

name="ripsaw-$tag-$platform"
tmp=$(mktemp -d /tmp/ripsaw-release.XXXXXXXX)
trap 'rm -rf "$tmp"' EXIT
pkg="$tmp/$name"
mkdir -p "$pkg/contrib/systemd" "$tmp/pool" dist
chmod 0700 "$tmp/pool"
case "$platform" in
  osx-*) export CGO_ENABLED=1 ;;
  linux-*) export CGO_ENABLED=0 ;;
esac
go build -trimpath -buildvcs=true -ldflags "-X main.releaseTag=$tag" -o "$pkg/ripsaw" ./cmd/ripsaw
if [[ $platform == osx-* ]]; then
  codesign --force --sign - --identifier com.github.shreeve.ripsaw "$pkg/ripsaw"
  codesign --verify --strict "$pkg/ripsaw"
  xcodebuild -quiet -project app/Ripsaw.xcodeproj -scheme Ripsaw -configuration Release \
    -destination 'generic/platform=macOS' -derivedDataPath "$tmp/DerivedData" \
    MARKETING_VERSION="${tag#v}" build
  app="$pkg/Ripsaw.app"
  ditto "$tmp/DerivedData/Build/Products/Release/Ripsaw.app" "$app"
  plist="$app/Contents/Info.plist"
  [[ $(plutil -extract CFBundleShortVersionString raw "$plist") == "${tag#v}" ]] ||
    fail "app version mismatch"
  plutil -insert RipsawCommit -string "$rev" "$plist"
  codesign --force --sign - --identifier com.shreeve.ripsaw "$app"
  codesign --verify --strict --deep --all-architectures -R='identifier "com.shreeve.ripsaw"' "$app"
fi
info=$(RIPSAW_HOME="$tmp/pool" "$pkg/ripsaw" version)
[[ $info == "$(printf 'Client %s\nPool   not running\nRelease %s' "$rev" "$tag")" ]] ||
  fail "unexpected build identity: $info"
printf '%s %s\n' "$tag" "$rev" > "$pkg/RELEASE"
install -m 0755 scripts/release-install.sh "$pkg/install.sh"
cp README.md RUNNERS.md PLATFORMS.md WATCH.md DESIGN.md "$pkg/"
cp contrib/systemd/ripsaw.service "$pkg/contrib/systemd/"
COPYFILE_DISABLE=1 tar -czf "$tmp/$name.tar.gz" -C "$tmp" "$name"
mv -f "$tmp/$name.tar.gz" "dist/$name.tar.gz"
printf 'Packaged dist/%s.tar.gz at %s\n' "$name" "$rev"
