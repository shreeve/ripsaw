#!/usr/bin/env bash
# Runs from inside an extracted release archive. No network access required.
set -euo pipefail
export LC_ALL=C
umask 077
fail() { printf 'ripsaw installer: %s\n' "$*" >&2; exit 1; }

[[ $# == 0 ]] || fail "usage: BIN=/absolute/directory ./install.sh"
src=$(CDPATH='' cd "$(dirname "$0")" && pwd -P)
BIN=${BIN:-"$HOME/.local/bin"}
[[ $BIN == /* ]] || fail "BIN must be an absolute directory"
dest="$BIN/ripsaw"
[[ -f "$src/ripsaw" && ! -L "$src/ripsaw" && -f "$src/RELEASE" ]] || fail "incomplete archive"
read -r tag rev < "$src/RELEASE"
[[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ && $rev =~ ^[0-9a-f]{40}$ ]] || fail "invalid release identity"
mkdir -p "$BIN"
[[ ! -L $dest && ( ! -e $dest || -f $dest ) ]] || fail "refusing to replace a link or special file at $dest"
if [[ -e $dest ]]; then
  grep -aFq 'github.com/shreeve/ripsaw/cmd/ripsaw' "$dest" || fail "unrecognized executable at $dest"
fi

# Test the actual staged file, using a short private socket path. Never run
# a start, stop or settings command against a live pool during installation.
stage=$(mktemp -d "$BIN/.ripsaw.XXXXXXXX")
trap 'rm -rf "$stage"' EXIT
check=$(mktemp -d /tmp/ripsaw-install.XXXXXXXX)
trap 'rm -rf "$stage" "$check"' EXIT
install -m 0755 "$src/ripsaw" "$stage/ripsaw"
cmp -s "$src/ripsaw" "$stage/ripsaw" || fail "copy failed"
info=$(RIPSAW_HOME="$check" "$stage/ripsaw" version) || fail "cannot run the new executable"
[[ "$info" == "$(printf 'Client %s\nPool   not running\nRelease %s' "$rev" "$tag")" ]] ||
  fail "executable does not match $tag at $rev"
if [[ -x $dest ]] && cmp -s "$stage/ripsaw" "$dest"; then
  printf 'Already installed %s at %s\n' "$tag" "$dest"
else
  # Stage and destination share a filesystem. A running pool retains its
  # original executable. The next pool opens the complete new binary.
  mv -f "$stage/ripsaw" "$dest"
  printf 'Installed %s at %s\n' "$tag" "$dest"
fi
printf 'Commit %s\n' "$rev"
printf 'Check client and pool with "%s" version. An existing pool keeps its build until it exits.\n' "$dest"
case ":$PATH:" in
  *":$BIN:"*) ;;
  *) printf 'To use this command from your shell, add %s to PATH.\n' "$BIN" ;;
esac
