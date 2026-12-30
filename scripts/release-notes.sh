#!/usr/bin/env bash
# Print a release's section of CHANGELOG.md: Markdown by default, an HTML list
# for Sparkle's update window with --html, or with --page the whole text of the
# release page, which goes on to say how to install it. Without --page it
# prints nothing when the changelog has no section for the tag.
set -euo pipefail

tag=${1:?usage: release-notes.sh TAG [--html | --page]}
changelog="$(dirname "$0")/../CHANGELOG.md"
section=$(awk -v head="## $tag " '
  index($0, head) == 1 { on = 1; next }
  on && /^## / { exit }
  on && NF
' "$changelog")
if [[ ${2:-} == --page ]]; then
  [[ -z $section ]] || printf '%s\n\n' "$section"
  cat <<PAGE
### Install

    curl -fsSL https://raw.githubusercontent.com/shreeve/ripsaw/main/install.sh | bash

On a Mac this installs the app and the \`ripsaw\` command. So does \`brew install --cask shreeve/tap/ripsaw-app\`, or open Ripsaw.dmg below and drag Ripsaw to Applications. The app needs macOS 14 or later.

On Linux it installs the command. So does \`brew install shreeve/tap/ripsaw\`.

Installed copies of the app update themselves: choose Check for Updates… in Ripsaw. Elsewhere, run \`ripsaw update\`. [All the ways to install](https://github.com/shreeve/ripsaw/blob/$tag/README.md#install-or-update)
PAGE
  exit 0
fi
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
printf '<p>After it restarts, Ripsaw moves the pool to this version. Your runs keep going.</p>\n'
