#!/usr/bin/env bash
# Makes the landing page's copies of the ads (smaller files plus poster frames) in ../public/video/: the player's three
# tabs. Run after rendering them (`node render.mjs [--landscape] [--hook=X]`, or `npm run render:all`). Usage: ./web.sh
set -euo pipefail
cd "$(dirname "$0")"
mkdir -p ../public/video
# name on the page, rendered file's stem, poster time (s)
while read -r name stem t; do
  for f in vertical landscape; do
    src=out/$stem.mp4; [ "$f" = landscape ] && src=out/$stem-landscape.mp4
    ffmpeg -nostdin -v error -y -i "$src" -c:v libx264 -preset slow -crf 25 -pix_fmt yuv420p -c:a aac -b:a 128k \
      -movflags +faststart "../public/video/$name-$f.mp4"
    ffmpeg -nostdin -v error -y -ss "$t" -i "$src" -frames:v 1 -q:v 3 "../public/video/$name-$f.jpg"
  done
done <<'LIST'
demo agent-ping-ad 13.6
checklist agent-ping-ad-checklist-monday 15.5
names agent-ping-ad-names-sidebar 10.5
LIST
ls -lh ../public/video
