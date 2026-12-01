#!/usr/bin/env bash
# Builds agentping for every platform the installers support into apps/web/public/dl/, with SHA256SUMS and VERSION,
# so the next `npx wrangler deploy` of apps/web serves them at agent-ping.com/dl/ (docs/PLAN.md §5). The desktop app
# (apps/desktop) goes there too: the macOS one is built here (universal, so Intel Macs get it as well), the Windows
# installer is taken from the "Desktop on Windows" GitHub workflow, which must have passed on this code.
#
#   cli/release.sh [version]     # version defaults to the short commit
#
# WINDOWS_DESKTOP=published keeps the Windows desktop installer that's published now, for when the workflow can't run
# (GitHub Actions out of budget): Macs get the new desktop app, Windows apps stay where they are, because latest.json
# leaves Windows out (their update check fails and tries again later). A normal release once CI has passed brings Windows up.
# WINDOWS_DESKTOP_RUN=<run id> takes the installer from that "Desktop on Windows" run instead of the newest passing one,
# for releasing a commit that isn't main's newest (a later commit's run would otherwise be picked, and refused).
#
# The desktop app's version is the one in apps/desktop/src-tauri/Cargo.toml. Raise it whenever the app's code changes:
# installed apps update themselves from dl/latest.json only to a higher version, signed with the updater key
# (~/.config/agent-ping-release/updater.key; without it installed apps can't take updates, so keep a backup).
#
# SHA256SUMS is signed with ~/.config/agent-ping-release/release-signing.key, which installed CLIs check: without that
# key nobody can update, so keep a backup. Each release gets a serial that only goes up, and CLIs install only a higher
# one. To roll back, check out the older code and release it again.
#
# Needs rustup (for the Intel target), gh signed in to the repo, and the Developer ID certificate: everything for
# macOS is signed and notarized (macsign.sh). The Windows CLI is signed by Superbullet, LLC through Azure Artifact
# Signing with jsign (brew install jsign) and your Azure CLI sign-in (az login; needs the profile's Signer role).
set -euo pipefail

cd "$(dirname "$0")"
. ./macsign.sh
# Everything here gets published, and installed CLIs refuse updates not signed with the Developer ID (update.go).
[ "$mac_identity" != - ] || { echo "release.sh publishes, so it can't run with MACSIGN=adhoc" >&2; exit 1; }
# The binaries are built from what's on disk, so edits nobody committed would ship with no record of them.
if [ -n "$(git status --porcelain -- .)" ]; then
  echo "Uncommitted changes in cli/; commit them first:" >&2
  git status --short -- . >&2
  exit 1
fi
command -v jsign >/dev/null || { echo "jsign isn't installed (brew install jsign)" >&2; exit 1; }
azure_token="$(az account get-access-token --resource https://codesigning.azure.net --query accessToken -o tsv)" ||
  { echo "Sign in to Azure first (az login) to sign the Windows CLI" >&2; exit 1; }
version="${1:-$(git rev-parse --short HEAD)}"
serial="$(date +%s)"
release_key="${AGENT_PING_RELEASE_KEY:-$HOME/.config/agent-ping-release/release-signing.key}"
[ -f "$release_key" ] || { echo "No release key at $release_key; restore it from your backup" >&2; exit 1; }
release_public_key="$(sed -n 's/^var releasePublicKey = "\(.*\)"$/\1/p' manifest.go)"

desktop_paths=(.github/workflows/desktop-windows.yml apps/desktop apps/mobile/src apps/mobile/assets apps/mobile/app.json apps/mobile/package.json apps/mobile/package-lock.json)
desktop_version="$(sed -n 's/^version = "\(.*\)"/\1/p' ../apps/desktop/src-tauri/Cargo.toml | head -1)"
updater_key="${AGENT_PING_UPDATER_KEY:-$HOME/.config/agent-ping-release/updater.key}"
[ -f "$updater_key" ] || { echo "No updater key at $updater_key; restore it from your backup" >&2; exit 1; }
# Changed app code under a version already published would reach nobody, because installed apps wouldn't see an update.
# (The workflow file is left out: changing how it's built doesn't change the app.)
desktop_sources="$(git -C .. ls-tree -r HEAD -- "${desktop_paths[@]:1}" | shasum -a 256 | cut -d' ' -f1)"
live_version="$(curl -fsSL https://agent-ping.com/dl/latest.json 2>/dev/null | node -e 'let s="";process.stdin.on("data",d=>s+=d).on("end",()=>{try{console.log(JSON.parse(s).version)}catch{}})' || true)"
live_sources="$(curl -fsSL https://agent-ping.com/dl/desktop-sources 2>/dev/null || true)"
if [ "$live_version" = "$desktop_version" ] && [ "$live_sources" != "$desktop_sources" ]; then
  echo "The desktop app's code changed but its version is still $desktop_version; raise it in apps/desktop/src-tauri/Cargo.toml, push, and wait for CI" >&2
  exit 1
fi

out="../apps/web/public/dl"
rm -rf "$out"
mkdir -p "$out"

# The macOS notifier app the darwin builds embed (desktop_darwin.go).
macnotify/build.sh

for target in darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64 windows/arm64; do
  os="${target%/*}" arch="${target#*/}"
  name="agentping-$os-$arch"
  [ "$os" = windows ] && name="$name.exe"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags "-s -w -X main.version=$version -X main.releaseSerial=$serial" -o "$out/$name" .
done
jsign --storetype TRUSTEDSIGNING --keystore eus.codesigning.azure.net --storepass "$azure_token" \
  --alias SuperbulletAI-sgining/AgentPing --tsaurl http://timestamp.acs.microsoft.com --tsmode RFC3161 \
  "$out"/agentping-windows-*.exe
mac_sign "$out"/agentping-darwin-*
mac_notarize "$out"/agentping-darwin-*

# ---- Desktop app ----
windows_desktop="${WINDOWS_DESKTOP:-ci}"
if [ "$windows_desktop" = published ]; then
  # The installer that's live, checked against the live SHA256SUMS (which installed CLIs have already checked is ours).
  curl -fsSL https://agent-ping.com/dl/agent-ping-desktop-windows-x64-setup.exe -o "$out/agent-ping-desktop-windows-x64-setup.exe"
  want="$(curl -fsSL https://agent-ping.com/dl/SHA256SUMS | awk '$2 == "agent-ping-desktop-windows-x64-setup.exe" {print $1}')"
  got="$(shasum -a 256 "$out/agent-ping-desktop-windows-x64-setup.exe" | cut -d' ' -f1)"
  [ -n "$want" ] && [ "$want" = "$got" ] || { echo "The published Windows installer doesn't match the published SHA256SUMS" >&2; exit 1; }
else
# Windows: the newest passing CI build whose desktop sources match this commit (not just any older one). The
# workflow file counts too, so a build from before it signed is never taken; that run already refused an unsigned one.
if [ -n "${WINDOWS_DESKTOP_RUN:-}" ]; then
  run_json="[$(gh run view "$WINDOWS_DESKTOP_RUN" --json databaseId,headSha,conclusion,workflowName)]"
  run_json="$(node -e 'const r=JSON.parse(process.argv[1]); console.log(JSON.stringify(r.filter((x) => x.conclusion === "success" && x.workflowName === "Desktop on Windows")))' "$run_json")"
else
  run_json="$(gh run list --workflow desktop-windows.yml --branch main --status success --limit 1 --json databaseId,headSha)"
fi
run_id="$(node -e 'const r=JSON.parse(process.argv[1]); if (r[0]) console.log(r[0].databaseId, r[0].headSha)' "$run_json")"
[ -n "$run_id" ] || { echo "No passing Desktop on Windows run on main; push and wait for it" >&2; exit 1; }
read -r run_id run_sha <<<"$run_id"
if ! git -C .. diff --quiet "$run_sha" HEAD -- "${desktop_paths[@]}"; then
  echo "The last passing Desktop on Windows run ($run_sha) is older than the desktop code at HEAD; push and wait for CI" >&2
  exit 1
fi
win="$(mktemp -d)"
gh run download "$run_id" --name agent-ping-windows --dir "$win"
setup="$(find "$win" -name '*-setup.exe' | head -1)"
[ -n "$setup" ] || { echo "Run $run_id has no NSIS installer" >&2; exit 1; }
case "$setup" in *"_${desktop_version}_"*) ;; *) echo "Run $run_id built another version than $desktop_version: $setup" >&2; exit 1 ;; esac
cp "$setup" "$out/agent-ping-desktop-windows-x64-setup.exe"
rm -rf "$win"
fi

# macOS: one universal build. Uncommitted changes would ship on macOS only, so refuse them.
if [ -n "$(git -C .. status --porcelain -- "${desktop_paths[@]}")" ]; then
  echo "Uncommitted changes in the desktop app's sources; commit them (and let CI build Windows) first" >&2
  exit 1
fi
rustup target add aarch64-apple-darwin x86_64-apple-darwin >/dev/null
# Tauri signs the joined app (hardened runtime); notarizing is left to mac_notarize, once.
app="../apps/desktop/src-tauri/target/universal-apple-darwin/release/bundle/macos/Agent Ping.app"
(cd ../apps/desktop && env -u APPLE_API_KEY -u APPLE_API_ISSUER -u APPLE_API_KEY_PATH \
  APPLE_SIGNING_IDENTITY="$mac_identity" npx tauri build --target universal-apple-darwin --bundles app)
lipo -archs "$app/Contents/MacOS/"* | grep -q x86_64 || { echo "the macOS app isn't universal" >&2; exit 1; }
codesign --verify --strict "$app"
mac_notarize "$app"
spctl --assess --type execute "$app"
ditto -c -k --keepParent "$app" "$out/agent-ping-desktop-macos.zip"

# What installed apps update from: the app as a tarball (it has to go in after stapling, so this isn't Tauri's own),
# the Windows installer, and latest.json with a signature for each. One universal tarball serves both kinds of Mac.
COPYFILE_DISABLE=1 tar -czf "$out/agent-ping-desktop-macos.app.tar.gz" -C "$(dirname "$app")" "$(basename "$app")"
abs_out="$PWD/$out"
updater_sign() {
  (cd ../apps/desktop && npx tauri signer sign -f "$updater_key" -p "" --app-version "$desktop_version" "$abs_out/$1" >/dev/null)
  cat "$abs_out/$1.sig"
  rm -f "$abs_out/$1.sig"
}
mac_sig="$(updater_sign agent-ping-desktop-macos.app.tar.gz)"
win_sig=""
[ "$windows_desktop" = published ] || win_sig="$(updater_sign agent-ping-desktop-windows-x64-setup.exe)"
DESKTOP_VERSION="$desktop_version" MAC_SIG="$mac_sig" WIN_SIG="$win_sig" node -e '
  const dl = "https://agent-ping.com/dl/", e = process.env;
  const mac = { signature: e.MAC_SIG, url: dl + "agent-ping-desktop-macos.app.tar.gz" };
  const platforms = { "darwin-aarch64": mac, "darwin-x86_64": mac };
  // Without WIN_SIG the installer is an older version than this one: Windows apps must not be offered it.
  if (e.WIN_SIG) platforms["windows-x86_64"] = { signature: e.WIN_SIG, url: dl + "agent-ping-desktop-windows-x64-setup.exe" };
  console.log(JSON.stringify({ version: e.DESKTOP_VERSION, pub_date: new Date().toISOString(), platforms }, null, 2));' >"$out/latest.json"
echo "$desktop_sources" >"$out/desktop-sources"

(cd "$out" && shasum -a 256 agentping-* agent-ping-desktop-* >SHA256SUMS &&
  printf '# version %s\n# serial %s\n' "$version" "$serial" >>SHA256SUMS)
go run ./tools/releasekey sign "$release_key" "$out/SHA256SUMS" "$release_public_key"
echo "$version" >"$out/VERSION"
ls -lh "$out"
