#!/usr/bin/env bash
# Print a release's section of CHANGELOG.md: Markdown by default, or an HTML
# list for Sparkle's update window with --html. Prints nothing when the
# changelog has no section for the tag.
set -euo pipefail

tag=${1:?usage: release-notes.sh TAG [--html]}
changelog="$(dirname "$0")/../CHANGELOG.md"
section=$(awk -v head="## $tag " '
  index($0, head) == 1 { on = 1; next }
  on && /^## / { exit }
  on && NF
' "$changelog")
[[ -n $section ]] || exit 0

if [[ ${2:-} != --html ]]; then
  printf '%s\n' "$section"
  exit 0
fi
printf '%s\n' "$section" | sed -n 's/^- //p' | sed \
  -e 's/&/\&amp;/g' -e 's/</\&lt;/g' -e 's/>/\&gt;/g' \
  -e 's/`\([^`]*\)`/<code>\1<\/code>/g' \
  -e 's/\*\*\([^*]*\)\*\*/<b>\1<\/b>/g' \
  -e 's/^/<li>/' -e 's/$/<\/li>/' |
  { printf '<ul>'; tr -d '\n'; printf '</ul>\n'; }
