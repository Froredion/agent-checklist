#!/usr/bin/env bash
# Builds "Agent Ping.app", the macOS notifier (main.swift), for Apple Silicon and Intel, signs and notarizes it
# (../macsign.sh; MACSIGN=adhoc to skip) and zips it into dist/, where the darwin builds of agentping embed it
# (desktop_darwin.go). Needs Xcode; release.sh runs it.
set -euo pipefail

cd "$(dirname "$0")"
. ../macsign.sh
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
app="$work/Agent Ping.app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"

for arch in arm64 x86_64; do
  xcrun swiftc -O -target "$arch-apple-macos12" -o "$work/notify-$arch" main.swift
done
lipo -create -output "$app/Contents/MacOS/AgentPingNotify" "$work"/notify-*
cp Info.plist "$app/Contents/"

# The app icon, from the iOS app's.
iconset="$work/AppIcon.iconset"
mkdir "$iconset"
for size in 16 32 128 256 512; do
  sips -z $size $size ../../apps/mobile/assets/ios-light.png --out "$iconset/icon_${size}x${size}.png" >/dev/null
  sips -z $((size * 2)) $((size * 2)) ../../apps/mobile/assets/ios-light.png --out "$iconset/icon_${size}x${size}@2x.png" >/dev/null
done
iconutil -c icns -o "$app/Contents/Resources/AppIcon.icns" "$iconset"

mac_sign "$app"
mac_notarize "$app"
mkdir -p dist
rm -f dist/AgentPing.zip
(cd "$work" && ditto -c -k --norsrc --noextattr --noqtn --keepParent "Agent Ping.app" "$OLDPWD/dist/AgentPing.zip")
ls -lh dist/AgentPing.zip
