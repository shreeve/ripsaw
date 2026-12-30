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
# Xcode's own ad hoc signature would stop the app at launch. This one is ad hoc
# too, unless SIGN names a Developer ID.
../scripts/sign-app.sh "$product"
mkdir -p dist
ditto -c -k --keepParent "$product" dist/Ripsaw-macOS.zip
printf 'Built %s\n' "$product"
if [[ "${1:-}" == "--open" ]]; then
  shift
  open "$product" --args "$@"
fi
