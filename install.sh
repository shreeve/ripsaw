#!/usr/bin/env bash
# curl -fsSL https://raw.githubusercontent.com/shreeve/ripsaw/main/install.sh | bash
# Pass a tag with "bash -s -- vX.Y.Z". All work starts after main is defined.
set -euo pipefail
export LC_ALL=C
umask 077
repo=shreeve/ripsaw

fail() { printf 'ripsaw installer: %s\n' "$*" >&2; exit 1; }
fetch() {
  curl -q -fsSL --proto '=https' --proto-redir '=https' --retry 3 \
    --connect-timeout 15 --max-time 180 "$@"
}

platform() {
  case "$(uname -s)-$(uname -m)" in
    Darwin-arm64) echo osx-arm64 ;;
    Darwin-x86_64)
      # A translated shell can still run the native Apple Silicon binary.
      if [[ $(/usr/sbin/sysctl -n hw.optional.arm64 2>/dev/null || true) == 1 ]]; then
        echo osx-arm64
      else
        echo osx-amd64
      fi ;;
    Linux-x86_64|Linux-amd64) echo linux-amd64 ;;
    Linux-arm64|Linux-aarch64) echo linux-arm64 ;;
    *) fail "no release for $(uname -s) $(uname -m)" ;;
  esac
}

uninstall() {
  local file="$BIN/ripsaw" config="${XDG_CONFIG_HOME:-$HOME/.config}" info
  [[ -f $file && ! -L $file && -x $file ]] || fail "expected a regular executable at $file"
  grep -aFq 'github.com/shreeve/ripsaw/cmd/ripsaw' "$file" || fail "unrecognized executable at $file"
  [[ ! -e "$config/systemd/user/ripsaw.service" && ! -e "$config/ripsaw/autostart" ]] ||
    fail "retire the managed service and autostart setting first (see PLATFORMS.md)"
  info=$(env -u RIPSAW_HOME "$file" version) || fail "cannot check the default pool"
  grep -Fxq 'Pool   not running' <<<"$info" || fail "wait for the default pool to exit first"
  rm "$file"
  printf 'Removed %s. Configuration and job data were left in place.\n' "$file"
}

verify() {
  local target=$1 sums=$2 tag=$3 asset expected actual
  asset=${target##*/}
  expected=$(awk -v name="$asset" '$2==name {n++; hash=$1} END {if(n!=1)exit 1; print hash}' "$sums") ||
    fail "expected one checksum for $asset"
  [[ $expected =~ ^[0-9a-f]{64}$ ]] || fail "invalid checksum for $asset"
  if command -v sha256sum >/dev/null; then
    actual=$(sha256sum < "$target")
  else
    actual=$(shasum -a 256 < "$target")
  fi
  [[ ${actual%% *} == "$expected" ]] || fail "SHA-256 mismatch for $asset"
  printf 'Verified SHA-256 for %s\n' "$asset"
  if command -v gh >/dev/null && gh auth status --hostname github.com >/dev/null 2>&1 &&
      gh attestation verify --help 2>&1 | grep -- '--source-ref' >/dev/null; then
    GH_HOST=github.com gh attestation verify "$target" -R "$repo" \
      --signer-workflow "$repo/.github/workflows/release.yml" \
      --source-ref "refs/tags/$tag" --deny-self-hosted-runners >/dev/null ||
      fail "could not verify build provenance"
    printf 'Verified release workflow and source tag %s\n' "$tag"
  elif [[ ${RIPSAW_REQUIRE_PROVENANCE:-0} == 1 ]]; then
    fail "provenance verification requires a recent gh signed in to github.com"
  else
    printf 'SHA-256 only. Sign in with a recent gh to verify build provenance too.\n'
  fi
}

main() {
  local usage='usage: install.sh [vX.Y.Z | --uninstall]' url tag name base
  [[ $# -le 1 ]] || fail "$usage"
  BIN=${BIN:-"$HOME/.local/bin"}
  [[ $BIN == /* ]] || fail "BIN must be an absolute directory"
  case ${1:-} in
    -h|--help) printf '%s\n' "$usage"; return ;;
    --uninstall) uninstall; return ;;
    '') url=$(fetch -I -o /dev/null -w '%{url_effective}' "https://github.com/$repo/releases/latest")
        [[ $url == "https://github.com/$repo/releases/tag/"* ]] || fail "could not resolve the latest release"
        tag=${url##*/} ;;
    *) tag=$1 ;;
  esac
  [[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail "$usage"
  # The embedded updater already knows the running CLI's release tag.
  if [[ ${RIPSAW_UPDATE_CURRENT:-} == "$tag" ]]; then
    printf 'Current %s\n' "$tag"
    return
  fi
  name="ripsaw-$tag-$(platform)"
  base="https://github.com/$repo/releases/download/$tag"
  tmp=$(mktemp -d "${TMPDIR:-/tmp}/ripsaw.XXXXXXXX")
  trap 'rm -rf "$tmp"' EXIT
  printf 'Downloading %s\n' "$name"
  fetch -o "$tmp/checksums" "$base/ripsaw-$tag-checksums.txt"
  fetch -o "$tmp/$name.tar.gz" "$base/$name.tar.gz"
  verify "$tmp/$name.tar.gz" "$tmp/checksums" "$tag"
  tar -xzf "$tmp/$name.tar.gz" -C "$tmp" "$name/RELEASE" "$name/ripsaw" "$name/install.sh"
  [[ -d "$tmp/$name" && ! -L "$tmp/$name" ]] || fail "invalid archive root"
  for file in RELEASE ripsaw install.sh; do
    [[ -f "$tmp/$name/$file" && ! -L "$tmp/$name/$file" ]] || fail "invalid $file in archive"
  done
  [[ $(<"$tmp/$name/RELEASE") == "$tag "* ]] || fail "wrong release in archive"
  # Only the embedded updater stages the viewer. It checks the signed
  # bundle and publishes it on the destination filesystem from Go.
  if [[ ${RIPSAW_UPDATE_APP:-} == true ]]; then
    [[ $name == *-osx-* && $BIN == */.ripsaw-update-* && -d $BIN &&
       ! -e "$BIN/Ripsaw.app" && ! -L "$BIN/Ripsaw.app" ]] || fail "invalid app staging directory"
    tar -xzf "$tmp/$name.tar.gz" -C "$tmp" "$name/Ripsaw.app" || fail "missing Ripsaw.app"
    [[ -d "$tmp/$name/Ripsaw.app" && ! -L "$tmp/$name/Ripsaw.app" ]] || fail "invalid app"
    mv "$tmp/$name/Ripsaw.app" "$BIN/Ripsaw.app"
  fi
  BIN="$BIN" bash "$tmp/$name/install.sh"
}

main "$@"
