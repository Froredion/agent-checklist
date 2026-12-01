#!/usr/bin/env bash
# Renders og.html to ../public/og.png (1200x630) with headless Chrome. Usage: ./render.sh
set -euo pipefail
cd "$(dirname "$0")"
CHROME="${CHROME:-/Applications/Google Chrome.app/Contents/MacOS/Google Chrome}"
"$CHROME" --headless=new --disable-gpu --hide-scrollbars --force-device-scale-factor=1 \
  --window-size=1200,630 --screenshot="$PWD/../public/og.png" "file://$PWD/og.html" >/dev/null 2>&1
sips -g pixelWidth -g pixelHeight ../public/og.png | tail -2
