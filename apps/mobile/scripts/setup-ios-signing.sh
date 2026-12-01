#!/bin/sh
# Sets up a Mac to sign Agent Ping App Store builds (TestFlight / App Review), once per Mac:
#   1. imports the shared Apple Distribution certificate (Infisical prod: APPLE_DISTRIBUTION_P12_*) into the login keychain
#   2. downloads and installs the "Agent Ping App Store (shared cert)" provisioning profile with the App Store Connect key
# Run it as is: apps/mobile/scripts/setup-ios-signing.sh  (it re-runs itself under `INF_ENV=prod inf`).
# Safe to re-run: it skips what is already in place. Prints no secret values.
set -eu

PROFILE_NAME="Agent Ping App Store (shared cert)"
CERT_SHA1_EXPECTED_NAME="Apple Distribution"

if [ -z "${APPLE_DISTRIBUTION_P12_BASE64:-}" ] || [ -z "${ASC_PRIVATE_KEY_P8:-}" ]; then
  [ -z "${AGENT_PING_SIGNING_REEXEC:-}" ] || { echo "Infisical prod didn't provide the signing secrets." >&2; exit 1; }
  command -v inf >/dev/null 2>&1 || PATH="$HOME/.local/bin:$PATH"
  export AGENT_PING_SIGNING_REEXEC=1 INF_ENV=prod
  exec inf "$0" "$@"
fi
: "${APPLE_DISTRIBUTION_P12_PASSWORD:?missing}" "${ASC_KEY_ID:?missing}" "${ASC_ISSUER_ID:?missing}"

KEYCHAIN="$HOME/Library/Keychains/login.keychain-db"
TMP=$(mktemp -d)
chmod 700 "$TMP"
trap 'rm -rf "$TMP"' EXIT

# Apple WWDR G3 intermediate: without it the distribution identity shows as not valid.
if ! security find-certificate -c "Apple Worldwide Developer Relations Certification Authority" -Z -a 2>/dev/null \
    | grep -q 06EC06599F4ED0027CC58956B4D3AC1255114F35; then
  echo "Installing the Apple WWDR G3 intermediate certificate"
  curl -fsSL https://www.apple.com/certificateauthority/AppleWWDRCAG3.cer -o "$TMP/wwdr.cer"
  security import "$TMP/wwdr.cer" -k "$KEYCHAIN" >/dev/null 2>&1 || true
fi

# 1. Certificate
printf '%s' "$APPLE_DISTRIBUTION_P12_BASE64" | base64 -D > "$TMP/d.p12"
CERT_SHA1=$(openssl pkcs12 -in "$TMP/d.p12" -passin env:APPLE_DISTRIBUTION_P12_PASSWORD -nokeys -clcerts 2>/dev/null \
  | openssl x509 -noout -fingerprint -sha1 2>/dev/null | sed 's/.*=//; s/://g') || CERT_SHA1=""
[ -n "$CERT_SHA1" ] || CERT_SHA1=$(openssl pkcs12 -legacy -in "$TMP/d.p12" -passin env:APPLE_DISTRIBUTION_P12_PASSWORD \
  -nokeys -clcerts | openssl x509 -noout -fingerprint -sha1 | sed 's/.*=//; s/://g')
if security find-identity -v -p codesigning | grep -q "$CERT_SHA1"; then
  echo "Certificate already in the keychain ($CERT_SHA1)"
else
  echo "Importing the Apple Distribution certificate"
  security import "$TMP/d.p12" -k "$KEYCHAIN" -P "$APPLE_DISTRIBUTION_P12_PASSWORD" \
    -T /usr/bin/codesign -T /usr/bin/security -T /usr/bin/productbuild >/dev/null
fi
rm -f "$TMP/d.p12"
# Let codesign/xcodebuild use the key without a keychain prompt (a prompt hangs unattended builds).
# This needs the Mac's login password, typed by a person; it is passed to `security` only.
if [ -t 0 ]; then
  printf 'Login password of this Mac (lets codesign use the key without asking; Enter to skip): '
  stty -echo; read -r KC_PW || KC_PW=""; stty echo; echo
  if [ -n "$KC_PW" ]; then
    security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$KC_PW" "$KEYCHAIN" >/dev/null \
      && echo "codesign can use the key without asking" || echo "Wrong password? The key will ask before each signing." >&2
  fi
  KC_PW=""
else
  echo "Not run in a terminal: the first signing will ask for keychain access (click Always Allow)," \
    "or run this script again in Terminal to allow it ahead of time."
fi
security find-identity -v -p codesigning | grep "$CERT_SHA1" | grep -q "$CERT_SHA1_EXPECTED_NAME" \
  || { echo "The certificate is imported but isn't a valid signing identity:" >&2; security find-identity -v -p codesigning >&2; exit 1; }

# 2. Provisioning profile, from the App Store Connect API
node - "$TMP/profile.mobileprovision" "$PROFILE_NAME" <<'EOF'
const crypto = require('crypto'), fs = require('fs');
const [out, name] = process.argv.slice(2);
const b64u = (b) => Buffer.from(b).toString('base64url');
const now = Math.floor(Date.now() / 1000);
const head = b64u(JSON.stringify({ alg: 'ES256', kid: process.env.ASC_KEY_ID, typ: 'JWT' }));
const body = b64u(JSON.stringify({ iss: process.env.ASC_ISSUER_ID, iat: now, exp: now + 600, aud: 'appstoreconnect-v1' }));
const sig = crypto.sign('sha256', Buffer.from(`${head}.${body}`),
  { key: process.env.ASC_PRIVATE_KEY_P8, dsaEncoding: 'ieee-p1363' });
const url = 'https://api.appstoreconnect.apple.com/v1/profiles?filter[name]=' + encodeURIComponent(name)
  + '&fields[profiles]=name,profileState,profileContent,expirationDate,uuid';
fetch(url, { headers: { Authorization: `Bearer ${head}.${body}.${b64u(sig)}` } }).then(async (r) => {
  const j = await r.json();
  if (!r.ok) { console.error(`App Store Connect: HTTP ${r.status}`, JSON.stringify(j.errors || j)); process.exit(1); }
  const p = (j.data || []).find((d) => d.attributes.name === name && d.attributes.profileState === 'ACTIVE');
  if (!p) { console.error(`No active profile named "${name}"`); process.exit(1); }
  fs.writeFileSync(out, Buffer.from(p.attributes.profileContent, 'base64'));
  console.log(`Downloaded profile ${p.attributes.uuid} (expires ${p.attributes.expirationDate.slice(0, 10)})`);
});
EOF
security cms -D -i "$TMP/profile.mobileprovision" > "$TMP/profile.plist"
UUID=$(/usr/libexec/PlistBuddy -c 'Print :UUID' "$TMP/profile.plist")
# The profile must carry this certificate.
python3 -I - "$TMP/profile.plist" "$CERT_SHA1" <<'EOF'
import hashlib, plistlib, sys
p = plistlib.load(open(sys.argv[1], 'rb'))
if sys.argv[2].upper() not in [hashlib.sha1(c).hexdigest().upper() for c in p['DeveloperCertificates']]:
    sys.exit('The profile does not include the shared certificate')
EOF
for d in "$HOME/Library/Developer/Xcode/UserData/Provisioning Profiles" "$HOME/Library/MobileDevice/Provisioning Profiles"; do
  mkdir -p "$d"
  cp "$TMP/profile.mobileprovision" "$d/$UUID.mobileprovision"
done
echo "Installed profile \"$PROFILE_NAME\" ($UUID)"
echo "Done: this Mac can sign App Store builds of Agent Ping."
