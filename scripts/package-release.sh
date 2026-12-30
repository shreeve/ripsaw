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
  # The oldest macOS the app supports, or the command would need the one it was built on.
  osx-*) export CGO_ENABLED=1 MACOSX_DEPLOYMENT_TARGET=14.0 ;;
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
  [[ $(plutil -extract LSMinimumSystemVersion raw "$plist") == "$MACOSX_DEPLOYMENT_TARGET" ]] ||
    fail "the app and the command support different macOS versions"
  plutil -insert RipsawCommit -string "$rev" "$plist"
  scripts/app-command.sh "$app" "$tag"
  # A tag build must have the Developer ID: Homebrew marks the app as a
  # download, and Gatekeeper then refuses one that is not notarized.
  [[ ${GITHUB_REF:-} != refs/tags/* || -n ${DEVELOPER_ID_P12:-} ]] ||
    fail "DEVELOPER_ID_P12 is required to publish the Mac app"
  scripts/sign-app.sh "$app"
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
  # The Apple-silicon build makes the disk image (the app runs on both kinds of
  # Mac) and the feed that offers it to installed copies.
  if [[ $platform == osx-arm64 ]]; then
    mkdir "$tmp/image" "$tmp/feed"
    dmg="$tmp/feed/Ripsaw.dmg"
    ditto --norsrc --noextattr --noqtn --noacl "$app" "$tmp/image/Ripsaw.app"
    ln -s /Applications "$tmp/image/Applications"
    # hdiutil sometimes finds its own volume busy on GitHub's machines.
    for try in 1 2 3; do
      hdiutil create -quiet -ov -volname Ripsaw -srcfolder "$tmp/image" -fs HFS+ -format UDZO "$dmg" && break
      [[ $try != 3 ]] || fail "cannot make Ripsaw.dmg"
      sleep 5
    done
    scripts/sign-app.sh "$dmg"
    scripts/release-notes.sh "$tag" --page > dist/release-notes.md
    rm -f dist/appcast.xml
    # A tag build must have the key. Without one there is no feed.
    if [[ -n ${SPARKLE_ED_PRIVATE_KEY:-} ]]; then
      feed="$tmp/feed/appcast.xml"
      # Notes named like the archive are the update's notes. The feed carries them itself.
      scripts/release-notes.sh "$tag" --html > "$tmp/feed/Ripsaw.html"
      printf '%s' "$SPARKLE_ED_PRIVATE_KEY" |
        "$tmp/DerivedData/SourcePackages/artifacts/sparkle/Sparkle/bin/generate_appcast" --ed-key-file - \
          --download-url-prefix "https://github.com/shreeve/ripsaw/releases/download/$tag/" \
          --embed-release-notes --link https://github.com/shreeve/ripsaw "$tmp/feed"
      # It leaves out the signature, without failing, when the key is not the one the app trusts.
      enclosure() { xmllint --nonet --xpath "string(/rss/channel/item/enclosure/@$1)" "$feed"; }
      [[ -n $(enclosure "*[local-name()='edSignature']") ]] || fail "the key does not match the app's SUPublicEDKey"
      [[ $(enclosure url) == "https://github.com/shreeve/ripsaw/releases/download/$tag/Ripsaw.dmg" &&
         $(xmllint --nonet --xpath "string(/rss/channel/item/*[local-name()='version'])" "$feed") == "${tag#v}" ]] ||
        fail "the feed does not offer $tag"
      mv -f "$feed" dist/appcast.xml
    elif [[ ${GITHUB_REF:-} == refs/tags/* ]]; then
      fail "SPARKLE_ED_PRIVATE_KEY is required to publish the Mac update"
    fi
    mv -f "$dmg" dist/Ripsaw.dmg
  fi
  unset DEVELOPER_ID_P12 DEVELOPER_ID_P12_PASSWORD NOTARY_APPLE_ID NOTARY_PASSWORD SPARKLE_ED_PRIVATE_KEY
fi
identity="$(printf 'Client %s\nPool   not running\nRelease %s' "$rev" "$tag")"
commands=("$pkg/ripsaw")
[[ $platform != osx-* ]] || commands+=("$pkg/Ripsaw.app/Contents/Helpers/ripsaw")
for command in "${commands[@]}"; do
  info=$(RIPSAW_HOME="$tmp/pool" "$command" version)
  [[ $info == "$identity" ]] || fail "unexpected build identity: $info"
done
printf '%s %s\n' "$tag" "$rev" > "$pkg/RELEASE"
install -m 0755 scripts/release-install.sh "$pkg/install.sh"
cp LICENSE README.md RUNNERS.md PLATFORMS.md WATCH.md DESIGN.md "$pkg/"
cp contrib/systemd/ripsaw.service "$pkg/contrib/systemd/"
COPYFILE_DISABLE=1 tar -czf "$tmp/$name.tar.gz" -C "$tmp" "$name"
mv -f "$tmp/$name.tar.gz" "dist/$name.tar.gz"
printf 'Packaged dist/%s.tar.gz at %s\n' "$name" "$rev"
