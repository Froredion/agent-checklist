#!/bin/bash
# Checks `agentping desktop-app uninstall` with the real thing on a real Mac: the published app runs, and uninstalling leaves
# nothing it wrote, the sign-in above all. Uses the real ~/Library and ~/Applications and deletes from them, so it only runs in
# CI (.github/workflows/cli-macos.yml), on a runner that's thrown away.
#   ./test/macos-app-data.sh /path/to/agentping /path/to/agent-ping-desktop-macos.zip
set -euo pipefail

[ "${CI:-}" = "true" ] || { echo "only for CI: it removes the real app and its sign-in" >&2; exit 1; }
bin=$1
zip=$2
here=$(cd "$(dirname "$0")" && pwd)
app="$HOME/Applications/Agent Ping.app"
marker=$(mktemp)
token=agent-ping-test-session-token
unset AGENTPING_HOME

fail() { echo "FAILED: $*" >&2; exit 1; }
running() { pgrep -f "$app/Contents/MacOS/" >/dev/null; }

# Android's SDK and Xcode's folders are most of ~/Library on a runner, and neither has anything to do with this.
library() {
  find "$HOME/Library" \( -path "$HOME/Library/Android" -o -path "$HOME/Library/Developer" \) -prune -o "$@" -print 2>/dev/null || true
}
written() { library -type f -newer "$marker"; }
named() { library \( -iname '*com.agentping.desktop*' -o -iname 'Agent Ping.plist' \); }

# Files written since the start that hold the token, as text or as the UTF-16 WebKit keeps localStorage in.
holding_token() {
  written | TOKEN="$token" python3 -I -c '
import os, sys
token = os.environ["TOKEN"]
needles = [token.encode(), token.encode("utf-16-le")]
for line in sys.stdin:
    path = line.rstrip("\n")
    try:
        data = open(path, "rb").read()
    except OSError:
        continue
    if any(n in data for n in needles):
        print(path)
'
}

uninstall_and_check() {
  "$bin" desktop-app uninstall
  [ ! -e "$app" ] || fail "the app is still there"
  ! running || fail "it's still running"
  sleep 5 # anything still shutting down has written by now
  left=$(named)
  [ -z "$left" ] || fail "left behind: $left"
  left=$(holding_token)
  [ -z "$left" ] || fail "the token is still in: $left"
}

echo "== The published app"
# Unpacked as install does. TestDesktopInstallAcceptsARelease takes it through the install itself and its signature check.
ditto -x -k "$zip" "$HOME/Applications"
[ -d "$app" ] || fail "the zip has no $app"
open "$app"
for i in $(seq 60); do
  running && [ -d "$HOME/Library/WebKit/com.agentping.desktop" ] && break
  [ "$i" = 60 ] && fail "it didn't start and open its web view"
  sleep 1
done
sleep 20 # its page loading
running || fail "it exited"
echo "--- what it left in ~/Library by name:"
named
uninstall_and_check
echo "✓ the published app ran and left nothing"

echo "== A sign-in in a real web view"
mkdir -p "$app/Contents/MacOS"
xcrun swiftc -o "$app/Contents/MacOS/agent-ping" "$here/macos-webview.swift"
cat >"$app/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>com.agentping.desktop</string>
<key>CFBundleExecutable</key><string>agent-ping</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>0.0.1</string>
<key>NSPrincipalClass</key><string>NSApplication</string>
</dict></plist>
PLIST
codesign --force --sign - "$app"
open "$app" --args "$token"
found=""
for i in $(seq 90); do
  found=$(holding_token)
  [ -n "$found" ] && break
  [ "$i" = 90 ] && fail "the token never reached the disk, so this checks nothing"
  sleep 1
done
echo "--- the token is in:"
echo "$found"
uninstall_and_check
echo "✓ a real web view's localStorage is gone after uninstalling"
