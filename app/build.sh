#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")"
xcodebuild -project Ripsaw.xcodeproj -scheme Ripsaw -configuration Release \
  -destination 'platform=macOS' -derivedDataPath "$PWD/DerivedData" build
product="$PWD/DerivedData/Build/Products/Release/Ripsaw.app"
test -x "$product/Contents/MacOS/Ripsaw"
codesign --verify --strict "$product"
mkdir -p dist
ditto -c -k --keepParent "$product" dist/Ripsaw-macOS.zip
printf 'Built %s\n' "$product"
if [[ "${1:-}" == "--open" ]]; then
  shift
  open "$product" --args "$@"
fi
