#!/bin/sh
# Agent Checklist installer for macOS and Linux (docs/PLAN.md §5). Read it first if you like:
#
#   curl -fsSL https://agent-checklist.com/install.sh -o install.sh && less install.sh && sh install.sh
#   curl -fsSL https://agent-checklist.com/install.sh | sh
#   curl -fsSL https://agent-checklist.com/install.sh | sh -s -- ABCD-2345    (a code from agent-checklist.com/add: no approval)
#
# Downloads the agentping binary for this computer, checks its SHA-256 against the published list, puts it in
# ~/.local/bin (or $AGENTPING_INSTALL_DIR), then runs `agentping login` and `agentping install` when there's a terminal.
# On macOS it then offers the desktop app (yes by default); AGENTPING_DESKTOP_APP=1 or 0 answers that for you.
# Set AGENTPING_NO_SETUP=1 to only install the binary.
set -eu

base="${AGENTPING_DOWNLOAD_URL:-https://agent-ping.com/dl}"
dir="${AGENTPING_INSTALL_DIR:-$HOME/.local/bin}"
pair="${1:-}"

say() { printf '%s\n' "$*"; }
fail() { printf 'agentping install: %s\n' "$*" >&2; exit 1; }

case "$(uname -s)" in
  Darwin) os=darwin ;;
  Linux) os=linux ;;
  *) fail "this installer is for macOS and Linux; on Windows run: irm https://agent-checklist.com/install.ps1 | iex" ;;
esac
case "$(uname -m)" in
  arm64 | aarch64) arch=arm64 ;;
  x86_64 | amd64) arch=amd64 ;;
  *) fail "unsupported CPU: $(uname -m)" ;;
esac
# A shell running under Rosetta reports x86_64 on Apple silicon; the native build is the one to use.
if [ "$os" = darwin ] && [ "$arch" = amd64 ] && [ "$(sysctl -n hw.optional.arm64 2>/dev/null)" = 1 ]; then
  arch=arm64
fi

if command -v curl >/dev/null 2>&1; then
  fetch() { curl -fsSL "$1" -o "$2"; }
elif command -v wget >/dev/null 2>&1; then
  fetch() { wget -q "$1" -O "$2"; }
else
  fail "needs curl or wget"
fi
if command -v sha256sum >/dev/null 2>&1; then
  sha256() { sha256sum "$1" | cut -d' ' -f1; }
elif command -v shasum >/dev/null 2>&1; then
  sha256() { shasum -a 256 "$1" | cut -d' ' -f1; }
else
  fail "needs sha256sum or shasum to check the download"
fi

name="agentping-$os-$arch"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

say "Downloading agentping for $os/$arch..."
fetch "$base/$name" "$tmp/agentping" || fail "couldn't download $base/$name"
fetch "$base/SHA256SUMS" "$tmp/SHA256SUMS" || fail "couldn't download $base/SHA256SUMS"
want="$(grep " $name\$" "$tmp/SHA256SUMS" | cut -d' ' -f1)"
[ -n "$want" ] || fail "$name isn't in SHA256SUMS"
got="$(sha256 "$tmp/agentping")"
[ "$got" = "$want" ] || fail "checksum mismatch for $name (got $got, want $want); not installing"

mkdir -p "$dir"
chmod 0755 "$tmp/agentping"
mv -f "$tmp/agentping" "$dir/agentping"
say "✓ Installed $("$dir/agentping" version) to $dir/agentping"

case ":$PATH:" in
  *":$dir:"*) ;;
  *)
    case "${SHELL:-}" in */bash) rc="~/.bashrc" ;; */fish) rc="" ;; *) rc="~/.zshrc" ;; esac
    if [ -n "$rc" ]; then
      say "! $dir isn't on your PATH. Add it: echo 'export PATH=\"$dir:\$PATH\"' >> $rc"
    else
      say "! $dir isn't on your PATH. Add it: fish_add_path $dir"
    fi ;;
esac

# Piped into sh, stdin is this script, so login and install read from the terminal directly.
if [ -n "${AGENTPING_NO_SETUP:-}" ] || ! { true </dev/tty; } 2>/dev/null; then
  say "Next: agentping login${pair:+ --pair $pair}, then agentping install"
  exit 0
fi
if [ -n "$pair" ]; then
  "$dir/agentping" login --pair "$pair" </dev/tty
elif "$dir/agentping" status 2>/dev/null | grep -q "not signed in"; then
  "$dir/agentping" login </dev/tty
fi
"$dir/agentping" install </dev/tty
# The CLI was called pingback until November 2026. install just moved its hooks to agentping, so the old binary goes.
[ -f "$dir/pingback" ] && rm -f "$dir/pingback" && say "✓ Removed the old pingback binary"

# The desktop app: your alerts in a window and the menu bar. macOS only here; there's no Linux build yet. Already
# installed means update it; otherwise ask, yes by default.
if [ "$os" = darwin ]; then
  answer="${AGENTPING_DESKTOP_APP:-}"
  if [ -z "$answer" ] && "$dir/agentping" desktop-app status >/dev/null 2>&1; then
    answer=y
  elif [ -z "$answer" ]; then
    printf 'Also install the Agent Checklist desktop app (your alerts in a window and the menu bar)? [Y/n] '
    read -r answer </dev/tty || answer=
  fi
  case "$answer" in
    [Nn]* | 0) say "Skipped the desktop app. Later: agentping desktop-app install" ;;
    *) "$dir/agentping" desktop-app install || say "! The desktop app didn't install. Try again: agentping desktop-app install" ;;
  esac
fi
true
