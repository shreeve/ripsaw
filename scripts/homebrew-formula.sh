#!/usr/bin/env bash
# Render contrib/homebrew/ripsaw.rb for a release from its four archives, or
# with --cask, ripsaw-app.rb from the app's zip.
# usage: scripts/homebrew-formula.sh vX.Y.Z DIST [--cask] > ripsaw.rb
set -euo pipefail
fail() { printf 'homebrew-formula: %s\n' "$*" >&2; exit 1; }
tag=${1:-}
dist=${2:-}
[[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail "expected vX.Y.Z"
[[ -d $dist ]] || fail "expected the directory holding the release archives"
[[ -z ${3:-} || $3 == --cask ]] || fail "unknown option $3"
templates="$(dirname "$0")/../contrib/homebrew"
sum() {
  local file="$dist/$1" hash
  [[ -s $file ]] || fail "missing $file"
  if command -v sha256sum >/dev/null; then hash=$(sha256sum < "$file"); else hash=$(shasum -a 256 < "$file"); fi
  hash=${hash%% *}
  [[ $hash =~ ^[0-9a-f]{64}$ ]] || fail "bad checksum for $file"
  printf '%s' "$hash"
}
args=(-e '/^# Template:/d' -e '/^# and attaches/d' -e "s/@VERSION@/${tag#v}/g")
if [[ ${3:-} == --cask ]]; then
  template="$templates/ripsaw-app.rb"
  hash=$(sum "Ripsaw-$tag.zip")
  args+=(-e "s/@SHA256_APP@/$hash/")
else
  template="$templates/ripsaw.rb"
  for platform in osx-arm64 osx-amd64 linux-arm64 linux-amd64; do
    hash=$(sum "ripsaw-$tag-$platform.tar.gz")
    key=$(tr 'a-z-' 'A-Z_' <<<"$platform")
    args+=(-e "s/@SHA256_${key}@/$hash/")
  done
fi
out=$(sed "${args[@]}" "$template")
[[ $out != *@*@* ]] || fail "unfilled placeholder"
printf '%s\n' "$out"
