#!/usr/bin/env bash
# Renders og.html to ../public/og.png (1200x630) and, at Google Play's feature graphic size, to
# apps/mobile/store/android/images/featureGraphic.png (1024x500) with headless Chrome. Usage: ./render.sh
set -euo pipefail
cd "$(dirname "$0")"
CHROME="${CHROME:-/Applications/Google Chrome.app/Contents/MacOS/Google Chrome}"
"$CHROME" --headless=new --disable-gpu --hide-scrollbars --force-device-scale-factor=1 \
  --window-size=1200,630 --screenshot="$PWD/../public/og.png" "file://$PWD/og.html" >/dev/null 2>&1
sips -g pixelWidth -g pixelHeight ../public/og.png | tail -2
# Feature graphic: the same page 1200x586 (Play's 1024:500), scaled down.
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
sed 's/height: 630px/height: 586px/' og.html > "$tmp/fg.html"
"$CHROME" --headless=new --disable-gpu --hide-scrollbars --force-device-scale-factor=1 \
  --window-size=1200,586 --screenshot="$tmp/fg.png" "file://$tmp/fg.html" >/dev/null 2>&1
fg=../../mobile/store/android/images/featureGraphic.png
sips -z 500 1024 "$tmp/fg.png" --out "$fg" >/dev/null
sips -g pixelWidth -g pixelHeight "$fg" | tail -2
