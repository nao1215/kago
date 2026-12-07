#!/usr/bin/env bash
# Puts what doc/demo/rosier.kago.yaml expects in place:
#
#   /tmp/Pictures          rosier's README sample library (rosier's
#                          scripts/screens/readme/library.py), without the
#                          portraits and oneshots-4k folders
#   /tmp/kago-demo/rosier     the rosier binary (built with --features devtools)
#   /tmp/kago-demo/rosier.db  a database indexed over /tmp/Pictures
#
#   doc/demo/prepare.sh <rosier binary> <rosier checkout> <readme library>
#
# <readme library> is the folder rosier's scripts/screens/readme/README.md
# collects (e.g. ~/rosier-bench/readme-library). The paths are fixed because
# rosier stores and shows absolute library paths.
set -euo pipefail

if [ "$#" -ne 3 ]; then
  echo "usage: $0 <rosier binary> <rosier checkout> <readme library>" >&2
  exit 2
fi
root=/tmp/kago-demo
lib=/tmp/Pictures
python3 "$2/scripts/screens/readme/library.py" "$3" "$lib"
# The demo is for a public README: people and the 4K illustrations stay out.
rm -rf "$lib/portraits" "$lib/oneshots-4k"
rm -rf "$root"
mkdir -p "$root/index/home" "$root/index/share" "$root/index/config" "$root/index/cache"
install -m 0755 "$1" "$root/rosier"
HOME="$root/index/home" XDG_DATA_HOME="$root/index/share" XDG_CONFIG_HOME="$root/index/config" \
  XDG_CACHE_HOME="$root/index/cache" ROSIER_DB="$root/rosier.db" \
  "$root/rosier" index "$lib" > /dev/null
echo "Prepared $root and $lib"
