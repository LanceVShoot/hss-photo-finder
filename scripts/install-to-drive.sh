#!/bin/bash
# Copy the current build onto a drive that already has the HSS layout (app files only; photos,
# search data, previews and collections are left alone).
#   scripts/install-to-drive.sh "/Volumes/HSS LEGENDS"
set -euo pipefail
cd "$(dirname "$0")/.."
DRIVE="${1:?usage: install-to-drive.sh /Volumes/DRIVE}"
[ -d "$DRIVE/HSS/App" ] || { echo "$DRIVE has no HSS/App folder"; exit 1; }
[ -d build/drive ] || ./scripts/build.sh
rsync -rt --no-perms --no-owner --no-group --exclude '.DS_Store' build/drive/ "$DRIVE/"
echo "Installed Photo Finder $(cat VERSION) onto $DRIVE"
