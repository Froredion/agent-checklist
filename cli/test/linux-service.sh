#!/bin/sh
# Checks `agentping watch --install` / `--uninstall` against a real systemd user manager: the unit is written, started,
# answers on the watcher's port, and is gone afterwards. Uses the real ~/.config/systemd/user, so it only runs in CI
# (.github/workflows/cli-linux.yml), on a runner that's thrown away.
#   ./test/linux-service.sh /path/to/agentping
set -eu

[ "${CI:-}" = "true" ] || { echo "only for CI: it installs a real systemd user unit" >&2; exit 1; }
bin=$1
unit="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user/agentping-watch.service"
unset AGENTPING_HOME

out=$("$bin" watch --install)
echo "$out"
case $out in *"systemd user unit"*) ;; *) echo "install didn't use systemd" >&2; exit 1 ;; esac
grep -q "ExecStart=\"$bin\" watch" "$unit"

for i in $(seq 20); do
  systemctl --user is-active --quiet agentping-watch.service && "$bin" doctor 2>&1 | grep -q "watch is running and starts at login" && break
  [ "$i" = 20 ] && { systemctl --user status agentping-watch.service || true; "$bin" doctor || true; exit 1; }
  sleep 1
done
echo "✓ watcher running under systemd"

"$bin" watch --uninstall
[ ! -e "$unit" ] || { echo "unit still there" >&2; exit 1; }
! systemctl --user is-active --quiet agentping-watch.service || { echo "still running" >&2; exit 1; }
echo "✓ watcher removed"
