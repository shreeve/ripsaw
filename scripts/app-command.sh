#!/usr/bin/env bash
# Build the ripsaw command into Ripsaw.app, for both kinds of Mac.
# usage: scripts/app-command.sh Ripsaw.app [vX.Y.Z]
# Run it before scripts/sign-app.sh, which signs the command and then the app.
set -euo pipefail
fail() { printf 'app-command: %s\n' "$*" >&2; exit 1; }
[[ -d ${1:-}/Contents ]] || fail "usage: app-command.sh Ripsaw.app [vX.Y.Z]"
app=$(cd "$1" && pwd)
tag=${2:-}
[[ -z $tag || $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail "expected vX.Y.Z, not $tag"
cd "$(dirname "$0")/.."

tmp=$(mktemp -d /tmp/ripsaw-command.XXXXXXXX)
trap 'rm -rf "$tmp"' EXIT
export GOWORK=off GOOS=darwin CGO_ENABLED=1
# Without it the command would need the macOS it was built on.
export MACOSX_DEPLOYMENT_TARGET
MACOSX_DEPLOYMENT_TARGET=$(plutil -extract LSMinimumSystemVersion raw "$app/Contents/Info.plist")
for arch in arm64 amd64; do
  GOARCH=$arch CC="clang -arch ${arch/amd64/x86_64}" go build -trimpath -buildvcs=true \
    ${tag:+-ldflags "-X main.releaseTag=$tag"} -o "$tmp/$arch" ./cmd/ripsaw
done
mkdir -p "$app/Contents/Helpers"
lipo -create "$tmp/arm64" "$tmp/amd64" -output "$app/Contents/Helpers/ripsaw"
chmod 0755 "$app/Contents/Helpers/ripsaw"
