#!/bin/bash
# Build locally. Pages only needs the committed static output.
set -euo pipefail
cd "$(dirname "$0")"
rip="${RIP:-$HOME/Data/Code/rip}"
for file in rip.min.js tailwind.min.js; do
    test -s "$rip/dist/@rip/$file" || { echo "Missing $file. Set RIP to your Rip checkout." >&2; exit 1; }
done
stage="$(mktemp -d ./build.XXXXXX)"
trap 'rm -rf "$stage"' EXIT
mkdir "$stage/@rip"
cp "$rip/dist/@rip/"{rip,tailwind}.min.js "$stage/@rip/"
cp "$rip/LICENSE" "$stage/@rip/rip-license.txt"
cp app/index.{css,html} "$stage/"
cp -R app/assets "$stage/"
cp ../app/Mac/Ripsaw.xcassets/AppIcon.appiconset/icon_256x256.png "$stage/icon.png"
touch "$stage/.nojekyll"
# Rip's browser boot expects a sorted list of source modules and a six-character hash.
python3 - "$stage/bundle.json" <<'PY'
import hashlib, json, sys
from pathlib import Path
root = Path("app")
modules = sorted((p.relative_to(root).as_posix(), p.read_text(encoding="utf-8"))
                 for p in root.rglob("*.rip"))
digest = hashlib.sha256(json.dumps(modules).encode()).hexdigest()[:6]
Path(sys.argv[1]).write_text(json.dumps({"hash": digest, "list": modules}, ensure_ascii=False) + "\n", encoding="utf-8")
PY
rm -rf dist
mv "$stage" dist
echo "$PWD/dist"
