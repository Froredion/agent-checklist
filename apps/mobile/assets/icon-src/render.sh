#!/usr/bin/env bash
# Renders icon.html into the app's icon and splash PNGs (1024x1024) with headless Chrome. Usage: ./render.sh
set -euo pipefail
cd "$(dirname "$0")"
CHROME="${CHROME:-/Applications/Google Chrome.app/Contents/MacOS/Google Chrome}"
for v in ios-light ios-dark ios-tinted android-foreground android-monochrome android-notification splash; do
  "$CHROME" --headless=new --disable-gpu --hide-scrollbars --force-device-scale-factor=1 \
    --default-background-color=00000000 --window-size=1024,1024 --virtual-time-budget=2000 \
    --screenshot="$PWD/../$v.png" "file://$PWD/icon.html?v=$v" >/dev/null 2>&1
  echo "$v.png $(sips -g pixelWidth -g pixelHeight -g hasAlpha "../$v.png" | awk 'NR>1{printf "%s ", $2}')"
done
