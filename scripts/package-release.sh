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
    MARKETING_VERSION="${tag#v}" CURRENT_PROJECT_VERSION="${tag#v}" build
  app="$pkg/Ripsaw.app"
  ditto "$tmp/DerivedData/Build/Products/Release/Ripsaw.app" "$app"
  plist="$app/Contents/Info.plist"
  # Sparkle compares the appcast's sparkle:version with CFBundleVersion.
  [[ $(plutil -extract CFBundleShortVersionString raw "$plist") == "${tag#v}" &&
     $(plutil -extract CFBundleVersion raw "$plist") == "${tag#v}" ]] ||
    fail "app version mismatch"
  [[ -d "$app/Contents/Frameworks/Sparkle.framework" ]] || fail "Sparkle.framework missing"
  plutil -insert RipsawCommit -string "$rev" "$plist"
  # A tag build must have the Developer ID: Homebrew marks the app as a
  # download, and Gatekeeper then refuses one that is not notarized.
  [[ ${GITHUB_REF:-} != refs/tags/* || -n ${DEVELOPER_ID_P12:-} ]] ||
    fail "DEVELOPER_ID_P12 is required to publish the Mac app"
  scripts/sign-app.sh "$app"
  unset DEVELOPER_ID_P12 DEVELOPER_ID_P12_PASSWORD NOTARY_APPLE_ID NOTARY_PASSWORD
  codesign --verify --strict --deep --all-architectures -R='identifier "com.shreeve.ripsaw"' "$app"
  if [[ -n ${CI:-} ]]; then
    # A bad signature can pass every check and still kill the app at launch.
    "$app/Contents/MacOS/Ripsaw" > "$tmp/launch.log" 2>&1 &
    viewer=$!
    sleep 8
    kill -0 "$viewer" 2>/dev/null || { cat "$tmp/launch.log" >&2; fail "the signed app does not stay open"; }
    kill "$viewer"
    wait "$viewer" || true
  fi
  # Sparkle: the Apple-silicon build (the app is universal) publishes the update
  # archive and appcast.xml, signed with the release key. A tag build must have it.
  if [[ $platform == osx-arm64 ]]; then
    if [[ -n ${SPARKLE_ED_PRIVATE_KEY:-} ]]; then
      zip="Ripsaw-$tag.zip"
      ditto -c -k --sequesterRsrc --keepParent "$app" "dist/$zip"
      sign="$tmp/DerivedData/SourcePackages/artifacts/sparkle/Sparkle/bin/sign_update"
      [[ -x $sign ]] || fail "Sparkle sign_update missing"
      enclosure=$(printf '%s' "$SPARKLE_ED_PRIVATE_KEY" | "$sign" --ed-key-file - "dist/$zip")
      [[ $enclosure == *'sparkle:edSignature="'*'length="'* ]] || fail "Sparkle signing failed"
      repo=${GITHUB_REPOSITORY:-shreeve/ripsaw}
      # The changelog section goes in Sparkle's update window and on the
      # GitHub release page.
      scripts/release-notes.sh "$tag" > dist/release-notes.md
      notes=$(scripts/release-notes.sh "$tag" --html)
      cat > dist/appcast.xml <<APPCAST
<?xml version="1.0" encoding="utf-8"?>
<rss version="2.0" xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle">
  <channel>
    <title>Ripsaw</title>
    <item>
      <title>Ripsaw ${tag#v}</title>
      <pubDate>$(LC_ALL=C date -u '+%a, %d %b %Y %H:%M:%S +0000')</pubDate>
      <sparkle:version>${tag#v}</sparkle:version>
      <sparkle:shortVersionString>${tag#v}</sparkle:shortVersionString>
      <sparkle:minimumSystemVersion>14.0</sparkle:minimumSystemVersion>
      <description><![CDATA[$notes<p>After the app restarts it brings the command-line tool and the pool to the same release.</p><p><a href="https://github.com/$repo/releases/tag/$tag">Release notes</a></p>]]></description>
      <enclosure url="https://github.com/$repo/releases/download/$tag/$zip" type="application/octet-stream" $enclosure />
    </item>
  </channel>
</rss>
APPCAST
      xmllint --noout dist/appcast.xml || fail "invalid appcast.xml"
    elif [[ ${GITHUB_REF:-} == refs/tags/* ]]; then
      fail "SPARKLE_ED_PRIVATE_KEY is required to publish the Mac update"
    fi
  fi
fi
info=$(RIPSAW_HOME="$tmp/pool" "$pkg/ripsaw" version)
[[ $info == "$(printf 'Client %s\nPool   not running\nRelease %s' "$rev" "$tag")" ]] ||
  fail "unexpected build identity: $info"
printf '%s %s\n' "$tag" "$rev" > "$pkg/RELEASE"
install -m 0755 scripts/release-install.sh "$pkg/install.sh"
cp LICENSE README.md RUNNERS.md PLATFORMS.md WATCH.md DESIGN.md "$pkg/"
cp contrib/systemd/ripsaw.service "$pkg/contrib/systemd/"
COPYFILE_DISABLE=1 tar -czf "$tmp/$name.tar.gz" -C "$tmp" "$name"
mv -f "$tmp/$name.tar.gz" "dist/$name.tar.gz"
printf 'Packaged dist/%s.tar.gz at %s\n' "$name" "$rev"
