#!/usr/bin/env bash
# Sign Ripsaw.app, or the disk image that holds it, in place.
# usage: scripts/sign-app.sh Ripsaw.app | Ripsaw.dmg
#
# With a Developer ID the app is signed with the hardened runtime. It, or the
# disk image, is then notarized and stapled. The identity comes from one of:
#   DEVELOPER_ID_P12 (base64), DEVELOPER_ID_P12_PASSWORD, NOTARY_APPLE_ID and
#     NOTARY_PASSWORD, as the release workflow sets from its secrets;
#   SIGN (an identity in this Mac's keychain) and NOTARY_PROFILE.
# With neither it is signed ad hoc, without the hardened runtime, under which
# an ad hoc app may not load Sparkle.framework and dies at launch.
set -euo pipefail
fail() { printf 'sign-app: %s\n' "$*" >&2; exit 1; }
app=${1:-}
[[ -d $app/Contents || ( $app == *.dmg && -f $app ) ]] || fail "usage: sign-app.sh Ripsaw.app | Ripsaw.dmg"
id=com.shreeve.ripsaw
command="$app/Contents/Helpers/ripsaw"
command_id=com.github.shreeve.ripsaw
[[ $app == *.dmg || -x $command ]] || fail "the app has no command; run scripts/app-command.sh first"
team=SD6N7Z8P9P

if [[ -z ${DEVELOPER_ID_P12:-} && -z ${SIGN:-} ]]; then
  if [[ $app == *.dmg ]]; then
    printf 'No Developer ID, so %s stays unsigned\n' "$app"
    exit 0
  fi
  codesign --force --sign - --identifier "$command_id" "$command"
  codesign --force --sign - --identifier "$id" "$app"
  codesign --verify --strict --deep --all-architectures "$app"
  printf 'Signed %s ad hoc\n' "$app"
  exit 0
fi

tmp=$(mktemp -d /tmp/ripsaw-sign.XXXXXXXX)
keychain=""
old=()
cleanup() {
  if [[ -n $keychain ]]; then
    security list-keychains -d user -s ${old[@]+"${old[@]}"} || true
    security delete-keychain "$keychain" 2>/dev/null || true
  fi
  rm -rf "$tmp"
}
trap cleanup EXIT

if [[ -n ${DEVELOPER_ID_P12:-} ]]; then
  for v in DEVELOPER_ID_P12_PASSWORD NOTARY_APPLE_ID NOTARY_PASSWORD; do
    [[ -n ${!v:-} ]] || fail "$v is not set"
  done
  # A throwaway keychain, so the key never enters the login keychain.
  while IFS= read -r k; do old+=("$k"); done < <(security list-keychains -d user | sed -e 's/^ *"//' -e 's/"$//')
  pass=$(openssl rand -hex 24)
  security create-keychain -p "$pass" "$tmp/sign.keychain-db"
  keychain="$tmp/sign.keychain-db"
  security set-keychain-settings -lut 3600 "$keychain"
  security unlock-keychain -p "$pass" "$keychain"
  (umask 077; printf '%s' "$DEVELOPER_ID_P12" | base64 --decode > "$tmp/id.p12")
  security import "$tmp/id.p12" -k "$keychain" -P "$DEVELOPER_ID_P12_PASSWORD" -T /usr/bin/codesign >/dev/null
  rm -f "$tmp/id.p12"
  security set-key-partition-list -S apple-tool:,apple: -s -k "$pass" "$keychain" >/dev/null
  security list-keychains -d user -s "$keychain" ${old[@]+"${old[@]}"}
  SIGN=$(security find-identity -v -p codesigning "$keychain" | awk '/"Developer ID Application:/ { print $2; exit }')
  [[ -n $SIGN ]] || fail "no valid Developer ID Application identity in DEVELOPER_ID_P12"
  notary=(--apple-id "$NOTARY_APPLE_ID" --password "$NOTARY_PASSWORD" --team-id "$team")
else
  notary=(--keychain-profile "${NOTARY_PROFILE:-notary-tool}")
fi

sign() { codesign --force --options runtime --timestamp --sign "$SIGN" "$@"; }
if [[ $app == *.dmg ]]; then
  codesign --force --timestamp --sign "$SIGN" "$app"
  upload="$app"
else
  # Inside out: the command, Sparkle's helpers, the framework, then the app.
  sparkle="$app/Contents/Frameworks/Sparkle.framework"
  [[ -d $sparkle/Versions/B ]] || fail "Sparkle.framework missing"
  sign --identifier "$command_id" --entitlements "$(dirname "$0")/command.entitlements" "$command"
  sign "$sparkle/Versions/B/XPCServices/Installer.xpc"
  sign --preserve-metadata=entitlements "$sparkle/Versions/B/XPCServices/Downloader.xpc"
  sign "$sparkle/Versions/B/Autoupdate"
  sign "$sparkle/Versions/B/Updater.app"
  sign "$sparkle"
  sign --identifier "$id" "$app"
  codesign --verify --strict --deep --all-architectures \
    -R="identifier \"$id\" and anchor apple generic and certificate leaf[subject.OU] = \"$team\"" "$app"
  upload="$tmp/notarize.zip"
  ditto -c -k --keepParent "$app" "$upload"
fi
xcrun notarytool submit "$upload" "${notary[@]}" --wait --timeout 20m \
  --output-format json > "$tmp/result.json" || { cat "$tmp/result.json" >&2; fail "notarization request failed"; }
status=$(plutil -extract status raw "$tmp/result.json")
if [[ $status != Accepted ]]; then
  xcrun notarytool log "$(plutil -extract id raw "$tmp/result.json")" "${notary[@]}" >&2 || true
  fail "notarization: $status"
fi
xcrun stapler staple "$app"
xcrun stapler validate "$app"
printf 'Signed, notarized and stapled %s\n' "$app"
