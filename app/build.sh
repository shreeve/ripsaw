#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")"
# The nearest release tag names the version. Without one, keep the project's.
version=()
if tag=$(git describe --tags --match 'v[0-9]*' --abbrev=0 2>/dev/null); then
  version=(MARKETING_VERSION="${tag#v}" CURRENT_PROJECT_VERSION="${tag#v}")
fi
xcodebuild -project Ripsaw.xcodeproj -scheme Ripsaw -configuration Release \
  -destination 'platform=macOS' -derivedDataPath "$PWD/DerivedData" \
  ${version[@]+"${version[@]}"} build
product="$PWD/DerivedData/Build/Products/Release/Ripsaw.app"
test -x "$product/Contents/MacOS/Ripsaw"
# Xcode signs with the hardened runtime, under which an ad hoc app may not load
# Sparkle.framework and dies at launch. Sign again without it, as
# scripts/package-release.sh does.
codesign --force --sign - --identifier com.shreeve.ripsaw "$product"
codesign --verify --strict --deep "$product"
mkdir -p dist
ditto -c -k --keepParent "$product" dist/Ripsaw-macOS.zip
printf 'Built %s\n' "$product"
if [[ "${1:-}" == "--open" ]]; then
  shift
  open "$product" --args "$@"
fi
