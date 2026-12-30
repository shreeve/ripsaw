#!/usr/bin/env bash
# Exercise both installers with the native release archive, a throwaway HOME,
# an actual running pool and local stand-ins for the GitHub endpoints.
set -euo pipefail
cd "$(dirname "$0")/.."
fail() { printf 'test-install: %s\n' "$*" >&2; exit 1; }
reject() { if "$@" > "$tmp/rejected" 2>&1; then fail "accepted $*"; fi; }

[[ $# == 1 && -f "$1" ]] || fail "pass one local release archive"
tmp=$(mktemp -d /tmp/rs-test.XXXXXXXX)
trap 'rm -rf "$tmp"' EXIT
export files="$tmp/downloads"
mkdir -p "$tmp/tools" "$files"
archive=${1##*/}
archive_dir=$(cd "$(dirname "$1")" && pwd)
name=${archive%.tar.gz}
tag=${name#ripsaw-}
tag=${tag%%-*}
export MOCK_TAG="$tag" MOCK_SOURCE="$PWD"
# Without an argument a Mac gets the app, which the end of this file tests.
newest=()
[[ $name != *-osx-* ]] || newest=(--cli-only)
install_newest() { bash install.sh ${newest[@]+"${newest[@]}"}; }
cp "$1" "$files/$archive"
tar -xzf "$1" -C "$tmp"
if command -v sha256sum >/dev/null; then
  (cd "$files"; sha256sum "$archive") > "$tmp/checksum"
else
  (cd "$files"; shasum -a 256 "$archive") > "$tmp/checksum"
fi
sums="$files/ripsaw-$tag-checksums.txt"
cp "$tmp/checksum" "$sums"
cat > "$tmp/tools/curl" <<'CURL'
#!/usr/bin/env bash
set -eu
while [[ $# -gt 0 ]]; do
  case $1 in
    -o) shift; output=$1 ;;
    https://*|file://*) url=$1 ;;
  esac
  shift
done
case $url in
  https://raw.githubusercontent.com/shreeve/ripsaw/main/app/install.sh)
    cp "$MOCK_SOURCE/app/install.sh" "$output" ;;
  https://github.com/shreeve/ripsaw/releases/latest/download/Ripsaw.dmg)
    cp "$files/Ripsaw.dmg" "$output" ;;
  file://*) cp "${url#file://}" "$output" ;;
  https://github.com/shreeve/ripsaw/releases/latest)
    printf 'https://github.com/shreeve/ripsaw/releases/tag/%s' "$MOCK_TAG" ;;
  https://github.com/shreeve/ripsaw/releases/download/"$MOCK_TAG"/*)
    cp "$files/${url##*/}" "$output" ;;
  *) exit 22 ;;
esac
CURL
cat > "$tmp/tools/gh" <<'GH'
#!/usr/bin/env bash
set -eu
case "$*" in
  'auth status --hostname github.com') [[ ${provenance:-} != unavailable ]] ;;
  'attestation verify --help') echo --source-ref ;;
  "attestation verify "*" -R shreeve/ripsaw --signer-workflow shreeve/ripsaw/.github/workflows/release.yml --source-ref refs/tags/$MOCK_TAG --deny-self-hosted-runners")
    [[ ${provenance:-} != failed ]] ;;
  *) exit 1 ;;
esac
GH
chmod +x "$tmp/tools/"*
export PATH="$tmp/tools:$PATH"
# Build a genuine older CLI without a release stamp before isolating HOME.
go build -trimpath -buildvcs=true -o "$tmp/source" ./cmd/ripsaw
go build -trimpath -buildvcs=true -ldflags '-X main.releaseTag=v0.0.0' -o "$tmp/older" ./cmd/ripsaw
unset BIN DEST DMG_URL RIPSAW_HOME RIPSAW_ACTIVE RIPSAW_REQUIRE_PROVENANCE
export HOME="$tmp/home with spaces" XDG_CONFIG_HOME="$tmp/config" XDG_CACHE_HOME="$tmp/cache" TMPDIR="$tmp"
export RIPSAW_APPLICATIONS_DIR="$tmp/Test Applications"
mkdir "$RIPSAW_APPLICATIONS_DIR"
app="$RIPSAW_APPLICATIONS_DIR/Ripsaw.app"
dest="$HOME/.local/bin/ripsaw"
mkdir -p "$HOME/.local/bin" "$XDG_CONFIG_HOME/ripsaw"
printf 'keep\n' > "$XDG_CONFIG_HOME/ripsaw/example"
reject bash install.sh '../bad'
reject bash install.sh "$tag" extra
reject env BIN=relative bash install.sh "$tag"
reject env BIN="$tmp/missing" bash install.sh v9.9.99999
ln -s "$tmp/source" "$dest"
reject bash install.sh "$tag"
[[ -L $dest ]]
rm "$dest"
printf 'unrelated\n' > "$dest"
reject bash install.sh "$tag"
reject bash install.sh --uninstall
[[ $(<"$dest") == unrelated ]]
cp "$tmp/source" "$dest"
chmod 0755 "$dest"

# Failure before rename must leave both the command and configuration intact.
printf '%064d  %s\n' 0 "$archive" > "$sums"
reject install_newest
cat "$tmp/checksum" "$tmp/checksum" > "$sums"
reject install_newest
cp "$tmp/checksum" "$sums"
export provenance=failed
reject install_newest
export provenance=unavailable RIPSAW_REQUIRE_PROVENANCE=1
reject install_newest
unset provenance RIPSAW_REQUIRE_PROVENANCE
cp "$tmp/$name/RELEASE" "$tmp/identity"
printf '%s %040d\n' "$tag" 0 > "$tmp/$name/RELEASE"
reject bash "$tmp/$name/install.sh"
cp "$tmp/identity" "$tmp/$name/RELEASE"
cmp "$dest" "$tmp/source"
[[ $("$dest" version) == *'Pool   not running'* ]]

# Keep one real client connected while installing. The guard in stop must
# still recognize that client and the new executable must join the old pool.
cleanup() {
  touch "$tmp/finish"
  wait "$job" || true
  "$tmp/source" stop >/dev/null 2>&1 || true
  rm -rf "$tmp"
}
"$dest" run -t 30s -- sh -c 'touch "$1/ready"; while [ ! -f "$1/finish" ]; do sleep 0.05; done' sh "$tmp" &
job=$!
trap cleanup EXIT
for ((i=0; i<100; i++)); do [[ ! -e "$tmp/ready" ]] || break; sleep 0.05; done
[[ -f "$tmp/ready" ]] || fail "test client never started"
before=$("$dest" version | grep '^Pool ')
install_newest
cmp "$tmp/$name/ripsaw" "$dest"
[[ $("$dest" version | grep '^Pool ') == "$before" ]]
[[ $("$dest" version | tail -1) == "Release $tag" ]]
reject "$dest" stop
reject bash install.sh --uninstall
touch "$tmp/finish"
wait "$job"
"$dest" stop
trap 'rm -rf "$tmp"' EXIT

# Repeating the pinned install is a no-op. Also exercise the piped form.
provenance=unavailable bash -s -- "$tag" < install.sh | grep 'Already installed'
BIN="$tmp/other bin" "$tmp/$name/install.sh"
cmp "$tmp/other bin/ripsaw" "$dest"
touch "$XDG_CONFIG_HOME/ripsaw/autostart"
reject bash install.sh --uninstall
rm "$XDG_CONFIG_HOME/ripsaw/autostart"
bash install.sh --uninstall
[[ ! -e $dest && $(<"$XDG_CONFIG_HOME/ripsaw/example") == keep ]]

# A busy pool hands over to the new image at once. Running, queued and
# detached work, settings and job numbering carry over in the same process.
export RIPSAW_HOME="$tmp/private"
cp "$tmp/older" "$dest"
reject env RIPSAW_ACTIVE=1 "$dest" update
reject "$dest" update --app --cli-only
reject env provenance=failed "$dest" update
cmp "$dest" "$tmp/older"
start_server() {
  "$dest" serve --idle 45s --disk off --cpus 1 --max 1 --sample 50ms > "$tmp/server.log" 2>&1 &
  server=$!
  for ((i=0; i<100; i++)); do [[ ! -S "$RIPSAW_HOME/pool.sock" ]] || return 0; sleep 0.05; done
  cat "$tmp/server.log" >&2
  fail "server startup"
}
finish_server() {
  touch "$tmp/release" "$tmp/second"
  for ((i=0;i<100;i++)); do
    if "$dest" stop >/dev/null 2>&1; then break; fi
    if ! kill -0 "$server" 2>/dev/null; then break; fi
    sleep 0.05
  done
  wait "$server" || true
  cat "$tmp/server.log" >&2
  rm -rf "$tmp"
}
start_server
trap finish_server EXIT
"$dest" run -t 30s -- sh -ec 'touch "$1/first"; while [ ! -f "$1/release" ];do sleep 0.05;done' sh "$tmp" &
job=$!
for ((i=0;i<100;i++)); do [[ ! -f "$tmp/first" ]] || break; sleep 0.05; done
[[ -f "$tmp/first" ]]
receipt=$("$dest" run --detach -t 30s -- sh -ec 'touch "$1/next"; while [ ! -f "$1/second" ]; do sleep 0.05; done; echo once' sh "$tmp")
"$dest" set --sample 80ms >/dev/null
reject "$dest" update --drain=-1s
"$dest" update | grep 'current'
cmp "$dest" "$tmp/$name/ripsaw"
"$dest" version | grep "PID $server)"
state=$("$dest" status --json)
[[ $state == *"\"pool_release\":\"$tag\""* && $state == *'"sample_ms":80'* && $state == *'"max_live":1'* && $state == *'"budget":1'* ]]
# The detached job is still queued behind the attached one (--max 1).
[[ ! -e "$tmp/next" ]]
touch "$tmp/release"
wait "$job"
for ((i=0;i<100;i++)); do [[ ! -f "$tmp/next" ]] || break; sleep 0.05; done
[[ -f "$tmp/next" ]]
touch "$tmp/second"
for ((i=0;i<200;i++)); do [[ ! -f "$receipt/result.json" ]] || break; sleep 0.05; done
[[ $(<"$receipt/stdout") == once && $(<"$receipt/result.json") == *'"code":0'* ]]
"$dest" version | grep "PID $server)"
"$dest" run -- sh -ec 'echo "$RIPSAW_JOB"' | grep -x 3
"$dest" update | grep 'current'
"$dest" stop
wait "$server"
[[ ! -e "$RIPSAW_HOME/pool.sock" ]]
cp "$tmp/older" "$dest"
start_server
"$dest" update | grep 'current'
"$dest" version | grep "PID $server)"
"$dest" stop
wait "$server"
cp "$tmp/older" "$dest"
"$dest" update | grep 'no running pool'
[[ ! -e $app ]]
if [[ $name == *-osx-* ]]; then
  # A CLI-only Mac stays that way unless the user opts in. A current
  # command can install a missing viewer and then skip repeat downloads.
  reject env provenance=failed "$dest" update --app
  [[ ! -e $app ]]
  "$dest" update --app | grep 'Ripsaw.app'
  diff -r "$tmp/$name/Ripsaw.app" "$app"
  "$dest" update | grep 'Ripsaw.app current'
  # Simulate an older local Xcode build and a failed verification.
  plutil -remove RipsawCommit "$app/Contents/Info.plist"
  codesign --force --sign - --identifier com.shreeve.ripsaw "$app"
  cp "$tmp/older" "$dest"
  reject env provenance=failed "$dest" update
  cmp "$dest" "$tmp/older"
  reject plutil -extract RipsawCommit raw "$app/Contents/Info.plist"
  "$dest" update --cli-only | grep 'no running pool'
  reject plutil -extract RipsawCommit raw "$app/Contents/Info.plist"
  "$dest" update | grep 'Ripsaw.app'
  diff -r "$tmp/$name/Ripsaw.app" "$app"
  cp "$tmp/older" "$dest"
  plutil -remove RipsawCommit "$app/Contents/Info.plist"
  codesign --force --sign - --identifier com.shreeve.ripsaw "$app"
  "$dest" update | grep 'no running pool'
  diff -r "$tmp/$name/Ripsaw.app" "$app"
  cmp "$dest" "$tmp/$name/ripsaw"
else
  reject "$dest" update --app
fi

# The app and its command, from the disk image. The build for Apple silicon has one.
image="${archive_dir}/Ripsaw.dmg"
if [[ $name == *-osx-arm64 && -f $image ]]; then
  cp "$image" "$files/Ripsaw.dmg"
  if ! grep -q '^Authority=Developer ID Application' <<<"$(codesign -dvv "$app" 2>&1)"; then
    # A test build is signed ad hoc, which only a Developer ID build improves on.
    printf '#!/bin/sh\necho "source=Notarized Developer ID" >&2\n' > "$tmp/tools/spctl"
    printf '#!/bin/sh\ncase "$*" in *-R=anchor*) exit 0 ;; esac\nexec /usr/bin/codesign "$@"\n' > "$tmp/tools/codesign"
    chmod +x "$tmp/tools/spctl" "$tmp/tools/codesign"
  fi
  rm -rf "$app"
  inside="$app/Contents/Helpers/ripsaw"
  # A separate command, with a busy pool that started from it.
  cp "$tmp/older" "$dest"
  rm -f "$tmp/release" "$tmp/first"
  start_server
  trap finish_server EXIT
  "$dest" run -t 60s -- sh -ec 'touch "$1/first"; while [ ! -f "$1/release" ];do sleep 0.05;done' sh "$tmp" &
  job=$!
  for ((i=0;i<100;i++)); do [[ ! -f "$tmp/first" ]] || break; sleep 0.05; done
  [[ -f "$tmp/first" ]]
  bash install.sh | grep 'Replacing the separate ripsaw command'
  [[ -L $dest && $dest -ef $inside ]]
  [[ $("$dest" version | tail -1) == "Release $tag" ]]
  # The app does this when it opens: the pool moves to the command inside it.
  "$dest" update --cli-only | grep "Client and pool current: $tag"
  "$dest" version | grep "PID $server)"
  [[ $("$dest" status --json) == *"\"pool_release\":\"$tag\""* ]]
  # The pool now runs from inside the app, and that stops neither a repair nor an update.
  bash install.sh | grep 'was installed'
  "$dest" update | grep "Client and pool current: $tag"
  reject bash install.sh --uninstall-everything
  touch "$tmp/release"
  wait "$job"
  "$dest" stop
  wait "$server"

  # An older app updates itself and its command together, with the pool.
  # macOS lets nobody edit a notarized app in place, so the old one is a changed copy.
  previous="$tmp/previous/Ripsaw.app"
  mkdir "$tmp/previous"
  ditto "$tmp/$name/Ripsaw.app" "$previous"
  plutil -replace CFBundleShortVersionString -string 0.0.0 "$previous/Contents/Info.plist"
  cp "$tmp/older" "$previous/Contents/Helpers/ripsaw"
  codesign --force --sign - --identifier com.github.shreeve.ripsaw "$previous/Contents/Helpers/ripsaw"
  codesign --force --sign - --identifier com.shreeve.ripsaw "$previous"
  rm -rf "$app"
  mv "$previous" "$app"
  [[ $("$dest" version | tail -1) == 'Release v0.0.0' ]]
  start_server
  reject env provenance=failed "$dest" update
  [[ $("$dest" version | tail -1) == 'Release v0.0.0' ]]
  "$dest" update | grep "Client and pool current: $tag"
  "$dest" version | grep "PID $server)"
  diff -r "$tmp/$name/Ripsaw.app" "$app"
  [[ -L $dest && -z $(find "$RIPSAW_APPLICATIONS_DIR" -maxdepth 1 -name '.ripsaw*') ]]
  "$dest" stop
  wait "$server"
  trap 'rm -rf "$tmp"' EXIT

  # A failed install of the command alone puts the app's link back.
  mv "$files/$archive" "$files/kept"
  mkdir "$tmp/bad" && tar -xzf "$files/kept" -C "$tmp/bad"
  printf '#!/bin/sh\nexit 1\n' > "$tmp/bad/$name/install.sh"
  tar -czf "$files/$archive" -C "$tmp/bad" "$name"
  cp "$sums" "$tmp/kept-sums"
  if command -v sha256sum >/dev/null; then (cd "$files"; sha256sum "$archive") > "$sums"
  else (cd "$files"; shasum -a 256 "$archive") > "$sums"; fi
  reject bash install.sh --cli-only
  [[ -L $dest && $dest -ef $inside ]]
  mv "$files/kept" "$files/$archive"
  mv "$tmp/kept-sums" "$sums"
  # Everyone may read the app.
  [[ $(stat -f %Lp "$app") == 755 ]]

  # A pinned version is the command alone, and the app takes it over again.
  bash install.sh "$tag" | grep 'Installed'
  [[ ! -L $dest ]]
  cmp "$dest" "$tmp/$name/ripsaw"
  bash install.sh >/dev/null
  [[ -L $dest ]]
  reject env RIPSAW_REQUIRE_PROVENANCE=1 bash install.sh
  if command -v sha256sum >/dev/null; then
    (cd "$files"; sha256sum "$archive" Ripsaw.dmg) > "$sums"
  else
    (cd "$files"; shasum -a 256 "$archive" Ripsaw.dmg) > "$sums"
  fi
  reject env RIPSAW_REQUIRE_PROVENANCE=1 provenance=failed bash install.sh
  RIPSAW_REQUIRE_PROVENANCE=1 bash install.sh | grep 'Verified release workflow'
  # Uninstalling leaves a file that is not ours, and everything outside the app.
  bash install.sh --uninstall | grep 'was removed'
  [[ ! -e $app && ! -L $dest && $(<"$XDG_CONFIG_HOME/ripsaw/example") == keep ]]
  reject bash install.sh --uninstall
  # An app beside a separate command: a running pool stops the uninstall before anything goes.
  bash install.sh >/dev/null
  rm "$dest"
  install_newest >/dev/null
  env -u RIPSAW_HOME "$dest" run -t 30s -- sleep 2 &
  job=$!
  sleep 1
  reject bash install.sh --uninstall
  [[ -d $app && -x $dest ]]
  wait "$job"
  env -u RIPSAW_HOME "$dest" stop
  bash install.sh --uninstall | grep 'Removed'
  [[ ! -e $app && ! -e $dest ]]
fi
[[ ! -e "$RIPSAW_HOME/pool.sock" ]]
trap 'rm -rf "$tmp"' EXIT
printf 'Installer checks passed for %s\n' "$name"
