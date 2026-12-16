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
rm -f "${SOCK_DIR}/helper.sock"
# The helper made this directory; rmdir refuses one that is not empty, and a
# symbolic link is left alone: never a recursive removal of what we did not make.
if [[ -d "$SOCK_DIR" && ! -L "$SOCK_DIR" ]]; then
  rmdir "$SOCK_DIR" 2>/dev/null || echo "left ${SOCK_DIR} (not empty)" >&2
fi
echo "Uninstalled ${LABEL}."
