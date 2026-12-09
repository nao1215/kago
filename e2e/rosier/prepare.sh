#!/usr/bin/env bash
# Puts rosier, its sample library and a database indexed over that library
# where the specs in this directory expect them, /tmp/kago-rosier. The specs
# name these paths literally because rosier stores and shows absolute library
# paths, so every machine must use the same ones.
#
#   e2e/rosier/prepare.sh <rosier binary built with --features devtools> <rosier checkout>
set -euo pipefail

if [ "$#" -ne 2 ]; then
  echo "usage: $0 <rosier binary> <rosier checkout>" >&2
  exit 2
fi
root=/tmp/kago-rosier
rm -rf "$root"
mkdir -p "$root/index/home" "$root/index/share" "$root/index/config" "$root/index/cache"
install -m 0755 "$1" "$root/rosier"
cp -R "$2/tests/screens/library" "$root/library"
# Indexing needs the devtools feature. Each scenario copies this database.
HOME="$root/index/home" XDG_DATA_HOME="$root/index/share" XDG_CONFIG_HOME="$root/index/config" \
  XDG_CACHE_HOME="$root/index/cache" ROSIER_DB="$root/rosier.db" \
  "$root/rosier" index "$root/library" > /dev/null
# files.kago.yaml steps through HEIF files rosier has crashed on or shown
# cut short: rotated, mirrored, cropped and tiled. The AVIFs are libavif's
# (BSD 2-Clause, see tests/fixtures/heif in rosier). They get their own
# database so the library the other specs show stays the same.
mkdir -p "$root/files"
cp "$2"/tests/fixtures/heif/*.avif "$2/tests/fixtures/still.heic" "$root/files/"
HOME="$root/index/home" XDG_DATA_HOME="$root/index/share" XDG_CONFIG_HOME="$root/index/config" \
  XDG_CACHE_HOME="$root/index/cache" ROSIER_DB="$root/files.db" \
  "$root/rosier" index "$root/files" > /dev/null
# A session that opens the clip in the player. rosier stores media under
# their resolved paths, which on macOS start with /private/tmp, so the
# session names the library the same way.
library=$(cd "$root/library" && pwd -P)
printf '%s\n' "player 1" "split 1" "focused 0" "pane-folder $library" "file $library/clip.webm" \
  "shuffle 0" "interval 5" "volume 100" "speed 1" > "$root/clip.session"
files=$(cd "$root/files" && pwd -P)
printf '%s\n' "player 1" "split 1" "focused 0" "pane-folder $files" "file $files/abc_color_irot_alpha_irot.avif" \
  "shuffle 0" "interval 5" "volume 100" "speed 1" > "$root/files.session"
echo "Prepared $root"
