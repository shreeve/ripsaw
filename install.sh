#!/usr/bin/env bash
# curl -fsSL https://raw.githubusercontent.com/shreeve/ripsaw/main/install.sh | bash
#
# On a Mac with macOS 14 or later this installs Ripsaw.app, which holds the
# ripsaw command (app/install.sh does it). Elsewhere it installs the command.
# With "bash -s -- --cli-only" a Mac gets the command alone, and with
# "bash -s -- vX.Y.Z" that version of it. "ripsaw update" runs this file too,
# from inside the command. All work starts after main is defined.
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

supports_app() {
  [[ $(uname -s) == Darwin ]] || return 1
  local version
  version=$(sw_vers -productVersion)
  [[ ${version%%.*} -ge 14 ]]
}

# The Mac app, by the installer all the Mac apps share. DEST names the folder.
mac_app() {
  local tag
  fetch -o "$tmp/app-install.sh" "https://raw.githubusercontent.com/$repo/main/app/install.sh"
  if [[ ${1:-} != --uninstall && ${RIPSAW_REQUIRE_PROVENANCE:-0} == 1 ]]; then
    tag=$(latest)
    fetch -o "$tmp/checksums" "https://github.com/$repo/releases/download/$tag/ripsaw-$tag-checksums.txt"
    fetch -o "$tmp/Ripsaw.dmg" "https://github.com/$repo/releases/download/$tag/Ripsaw.dmg"
    verify "$tmp/Ripsaw.dmg" "$tmp/checksums" "$tag"
    export DMG_URL="file://$tmp/Ripsaw.dmg"
  fi
  # Everyone may read what goes into Applications, as with any other app.
  (umask 022; bash "$tmp/app-install.sh" "$@")
}

latest() {
  local url
  url=$(fetch -I -o /dev/null -w '%{url_effective}' "https://github.com/$repo/releases/latest")
  [[ $url == "https://github.com/$repo/releases/tag/"* ]] || fail "could not resolve the latest release"
  printf '%s' "${url##*/}"
}

# The default pool runs from this command, so it must have exited.
idle_pool() {
  local info
  info=$(env -u RIPSAW_HOME "$1" version) || fail "cannot check the default pool"
  grep -Fxq 'Pool   not running' <<<"$info" || fail "wait for the default pool to exit first"
}

uninstall() {
  local file="$BIN/ripsaw" config="${XDG_CONFIG_HOME:-$HOME/.config}" folder app='' inside
  if [[ $(uname -s) == Darwin ]]; then
    for folder in "${DEST:-/Applications}" "${DEST:-$HOME/Applications}"; do
      [[ -n $app || ! -d "$folder/Ripsaw.app" ]] || app="$folder/Ripsaw.app"
    done
  fi
  if [[ -n $app ]]; then
    inside="$app/Contents/Helpers/ripsaw"
    [[ ! -x $inside ]] || idle_pool "$inside"
  fi
  # The app's installer removes the app and a link to its command. A separate
  # command is ours. Every check comes before anything is removed.
  if [[ -n $app && ( ! -e $file || -L $file ) ]]; then
    mac_app --uninstall
    return
  fi
  [[ -f $file && ! -L $file && -x $file ]] || fail "expected a regular executable at $file"
  grep -aFq 'github.com/shreeve/ripsaw/cmd/ripsaw' "$file" || fail "unrecognized executable at $file"
  [[ ! -e "$config/systemd/user/ripsaw.service" && ! -e "$config/ripsaw/autostart" ]] ||
    fail "retire the managed service and autostart setting first (see PLATFORMS.md)"
  idle_pool "$file"
  [[ -z $app ]] || mac_app --uninstall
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
  local usage='usage: install.sh [--cli-only | vX.Y.Z | --uninstall]' tag name base
  [[ $# -le 1 ]] || fail "$usage"
  BIN=${BIN:-"$HOME/.local/bin"}
  [[ $BIN == /* ]] || fail "BIN must be an absolute directory"
  export BIN
  if [[ -z ${DEST:-} && -n ${RIPSAW_APPLICATIONS_DIR:-} ]]; then export DEST="$RIPSAW_APPLICATIONS_DIR"; fi
  tmp=$(mktemp -d "${TMPDIR:-/tmp}/ripsaw.XXXXXXXX")
  trap 'rm -rf "$tmp"' EXIT
  case ${1:-} in
    -h|--help) printf '%s\n' "$usage"; return ;;
    --uninstall) uninstall; return ;;
    ''|--cli-only)
        # "ripsaw update" sets RIPSAW_UPDATE_APP, and wants only files to check.
        if [[ -z ${1:-} && -z ${RIPSAW_UPDATE_APP+set} ]] && supports_app; then
          mac_app
          return
        fi
        tag=$(latest) ;;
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
    # Everyone may read what goes into Applications, as with any other app.
    (umask 022; tar -xzf "$tmp/$name.tar.gz" -C "$tmp" "$name/Ripsaw.app") || fail "missing Ripsaw.app"
    [[ -d "$tmp/$name/Ripsaw.app" && ! -L "$tmp/$name/Ripsaw.app" ]] || fail "invalid app"
    mv "$tmp/$name/Ripsaw.app" "$BIN/Ripsaw.app"
  fi
  # An archive's own installer replaces no link. The app's link to its command
  # is ours to replace, and goes back if the install fails.
  if [[ -L "$BIN/ripsaw" && $(readlink "$BIN/ripsaw") == */Ripsaw.app/Contents/Helpers/ripsaw ]]; then
    link=$(readlink "$BIN/ripsaw")
    trap '[[ -e $BIN/ripsaw ]] || ln -s "$link" "$BIN/ripsaw"; rm -rf "$tmp"' EXIT
    trap 'exit 130' INT TERM HUP
    rm "$BIN/ripsaw"
  fi
  BIN="$BIN" bash "$tmp/$name/install.sh"
}

main "$@"
