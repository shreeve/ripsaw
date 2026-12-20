#!/usr/bin/env bash
# Render contrib/homebrew/ripsaw.rb for a release from its four archives.
# usage: scripts/homebrew-formula.sh vX.Y.Z DIST > ripsaw.rb
set -euo pipefail
fail() { printf 'homebrew-formula: %s\n' "$*" >&2; exit 1; }
tag=${1:-}
dist=${2:-}
[[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail "expected vX.Y.Z"
[[ -d $dist ]] || fail "expected the directory holding the release archives"
template="$(dirname "$0")/../contrib/homebrew/ripsaw.rb"
sum() {
  local file="$dist/ripsaw-$tag-$1.tar.gz" hash
  [[ -s $file ]] || fail "missing $file"
  if command -v sha256sum >/dev/null; then hash=$(sha256sum < "$file"); else hash=$(shasum -a 256 < "$file"); fi
  hash=${hash%% *}
  [[ $hash =~ ^[0-9a-f]{64}$ ]] || fail "bad checksum for $file"
  printf '%s' "$hash"
}
args=(-e '/^# Template:/d' -e '/^# and attaches/d' -e "s/@VERSION@/${tag#v}/g")
for platform in osx-arm64 osx-amd64 linux-arm64 linux-amd64; do
  hash=$(sum "$platform")
  key=$(tr 'a-z-' 'A-Z_' <<<"$platform")
  args+=(-e "s/@SHA256_${key}@/$hash/")
done
out=$(sed "${args[@]}" "$template")
[[ $out != *@*@* ]] || fail "unfilled placeholder"
printf '%s\n' "$out"
