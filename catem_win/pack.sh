#!/bin/sh
# Packs a self-contained apps/catem_win.zip on the Mac: the catem_win sources
# plus copies of run.c/run.h (apps/catem_core) and store.c/store.h
# (apps/catem_pico), so the zip builds on a PC on its own with build.sh.
# The originals stay the only source; re-run this after changing them.
set -e
cd "$(dirname "$0")/.."

# Gather the files into a fresh catem_win folder in a temporary directory
STAGING_DIRECTORY="$(mktemp -d)"
PACKED_FOLDER="$STAGING_DIRECTORY/catem_win"
mkdir "$PACKED_FOLDER"
cp catem_win/catem.c catem_win/build.sh catem_win/readme.txt "$PACKED_FOLDER/"
cp catem_core/run.c catem_core/run.h "$PACKED_FOLDER/"
cp catem_pico/store.c catem_pico/store.h "$PACKED_FOLDER/"

# Zip the folder, then move the zip next to catem_win, replacing an older one
(cd "$STAGING_DIRECTORY" && zip -q -r -X catem_win.zip catem_win)
mv -f "$STAGING_DIRECTORY/catem_win.zip" catem_win.zip
echo "Wrote $(pwd)/catem_win.zip"
