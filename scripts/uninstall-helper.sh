#!/usr/bin/env bash
#
# Removes the Claimward privileged helper LaunchDaemon. Run with sudo.
set -euo pipefail

LABEL="com.claimward.helper"
PLIST_DST="/Library/LaunchDaemons/${LABEL}.plist"

if [[ $EUID -ne 0 ]]; then
  echo "error: run with sudo" >&2
  exit 1
fi

launchctl bootout system "$PLIST_DST" 2>/dev/null || true
rm -f "$PLIST_DST"
rm -f /Library/PrivilegedHelperTools/claimward-helper
SOCK_DIR="/var/db/claimward-helper"
# A socket left by a helper up to client v0.12.3 (only if it is a socket).
[[ -S /var/run/claimward-helper.sock ]] && rm -f /var/run/claimward-helper.sock
# The helper made this directory. It is checked BEFORE anything inside it is
# touched: a real directory (not a symbolic link, whose target is someone
# else's) owned by root and not writable by group or others (mode & 022, as the
# installer checks). rmdir refuses one that is not empty: never recursive.
if [[ -d "$SOCK_DIR" && ! -L "$SOCK_DIR" && "$(stat -f %u "$SOCK_DIR")" == "0" \
  && $(( 8#$(stat -f %Lp "$SOCK_DIR") & 8#022 )) -eq 0 ]]; then
  [[ -S "${SOCK_DIR}/helper.sock" ]] && rm -f "${SOCK_DIR}/helper.sock"
  rmdir "$SOCK_DIR" 2>/dev/null || echo "left ${SOCK_DIR} (not empty)" >&2
elif [[ -e "$SOCK_DIR" || -L "$SOCK_DIR" ]]; then
  echo "left ${SOCK_DIR} (not a plain root-owned directory, or writable by group or others)" >&2
fi
echo "Uninstalled ${LABEL}."
