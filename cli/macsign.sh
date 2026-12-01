# Signing and notarizing for the macOS builds (docs/PLAN.md §4.4, §5). Sourced by release.sh and macnotify/build.sh.
#
# Signs with the "Developer ID Application" certificate in the login keychain (make it once in Xcode: Settings →
# Accounts → Manage Certificates → + → Developer ID Application) and notarizes with the App Store Connect API key, so
# Gatekeeper opens what we ship however it was downloaded, and macOS keeps an app's permissions across updates.
#
#   MACSIGN=adhoc   ad hoc signatures and no notarizing, for local builds without the certificate

: "${APPLE_API_KEY:=3G3ACL8475}"
: "${APPLE_API_ISSUER:=9e872249-b543-4986-9376-54bdf6f03321}"
: "${APPLE_API_KEY_PATH:=$HOME/.appstoreconnect/private_keys/AuthKey_$APPLE_API_KEY.p8}"
export APPLE_API_KEY APPLE_API_ISSUER APPLE_API_KEY_PATH

if [ "${MACSIGN:-}" = adhoc ]; then
  mac_identity=-
else
  mac_identity="$(security find-identity -v -p codesigning | sed -n 's/.*"\(Developer ID Application: [^"]*\)".*/\1/p' | head -1)"
  if [ -z "$mac_identity" ]; then
    echo "No Developer ID Application certificate in the keychain. Make one in Xcode (Settings → Accounts → Manage" >&2
    echo "Certificates → + → Developer ID Application), or set MACSIGN=adhoc for a build that isn't for release." >&2
    exit 1
  fi
  [ -f "$APPLE_API_KEY_PATH" ] || { echo "No App Store Connect API key at $APPLE_API_KEY_PATH" >&2; exit 1; }
fi

# mac_sign PATH...: sign with the hardened runtime and a secure timestamp, which notarizing requires.
mac_sign() {
  if [ "$mac_identity" = - ]; then
    codesign --force --sign - "$@"
  else
    codesign --force --options runtime --timestamp --sign "$mac_identity" "$@"
  fi
}

# mac_notarize PATH...: submit to Apple and wait; staple the ticket into each .app so it checks out offline too.
# Bare binaries can't be stapled; Gatekeeper looks their ticket up online.
mac_notarize() {
  [ "$mac_identity" = - ] && return 0
  local dir zip
  dir="$(mktemp -d)"
  zip="$dir/submit.zip"
  if [ $# = 1 ]; then
    ditto -c -k --keepParent "$1" "$zip"
  else
    mkdir "$dir/files" && cp -R "$@" "$dir/files/" && ditto -c -k "$dir/files" "$zip"
  fi
  xcrun notarytool submit "$zip" --key "$APPLE_API_KEY_PATH" --key-id "$APPLE_API_KEY" --issuer "$APPLE_API_ISSUER" \
    --wait --timeout 30m --output-format json >"$dir/result.json"
  if ! grep -q '"status" *: *"Accepted"' "$dir/result.json"; then
    cat "$dir/result.json" >&2
    id="$(sed -n 's/.*"id" *: *"\([^"]*\)".*/\1/p' "$dir/result.json" | head -1)"
    [ -n "$id" ] && xcrun notarytool log "$id" --key "$APPLE_API_KEY_PATH" --key-id "$APPLE_API_KEY" \
      --issuer "$APPLE_API_ISSUER" >&2
    rm -rf "$dir"
    echo "Notarizing was refused" >&2
    return 1
  fi
  rm -rf "$dir"
  local f
  for f in "$@"; do
    case "$f" in *.app) xcrun stapler staple -q "$f" ;; esac
  done
}
