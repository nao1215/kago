#!/usr/bin/env bash
# Records doc/img/demo.webp: the terminal running
# `kago run --parallel 4 doc/demo/rosier.kago.yaml` (vhs, demo.tape) next to
# a 2x2 grid of the rosier windows inside kago's headless compositors
# (wf-recorder, one recording per scenario), at real speed.
#
#   doc/demo/record.sh
#
# Run doc/demo/prepare.sh first. Needs vhs, wf-recorder, ffmpeg and Pillow.
set -euo pipefail

repo=$(cd "$(dirname "$0")/../.." && pwd)
root=/tmp/kago-demo
rt=$root/rt
rec=$root/rec
[ -x "$root/rosier" ] || { echo "run doc/demo/prepare.sh first" >&2; exit 1; }
# The terminal runs in $root, a short path, so kago's last line (the path of
# its report) stays short. The spec and approved images are the
# repository's.
(cd "$repo" && go build -o "$root/bin/kago" ./cmd/kago)
rm -rf "$rt" "$rec" "$root/.kago" "$root/doc"
mkdir -p "$rt" "$rec" "$root/doc/demo"
chmod 700 "$rt"
cp -R "$repo/doc/demo/rosier.kago.yaml" "$repo/doc/demo/__screens__" "$root/doc/demo/"
# labwc draws its own pointer where the display started, and XTest moves do
# not move it, so wf-recorder would show a pointer that never moves. A
# cursor theme whose pointer is one transparent pixel hides it (demo.tape
# sets XCURSOR_PATH and XCURSOR_THEME); kago's screenshots never show it.
python3 - "$root/cursors/blank/cursors" <<'PY'
import os, struct, sys
os.makedirs(sys.argv[1], exist_ok=True)
image = struct.pack("<9I", 36, 0xFFFD0002, 24, 1, 1, 1, 0, 0, 0) + struct.pack("<I", 0)
data = b"Xcur" + struct.pack("<3I", 16, 0x10000, 1) + struct.pack("<3I", 0xFFFD0002, 24, 28) + image
for name in ("default", "left_ptr"):
    with open(os.path.join(sys.argv[1], name), "wb") as f:
        f.write(data)
PY
cd "$root"

# Every scenario gets its own display under TMPDIR (demo.tape points TMPDIR
# at $rt). Each time a new Wayland socket appears there, note the wall clock
# and record that compositor's only output until it goes away; compose.py
# puts each recording in a grid cell at that time.
watch_displays() {
  local n=0 seen=' ' sock
  while [ ! -e "$rec/stop" ]; do
    for sock in $(find "$rt" -maxdepth 2 -name 'wayland-*' -type s 2>/dev/null); do
      case "$seen" in *" $sock "*) continue ;; esac
      seen="$seen$sock "
      n=$((n + 1))
      date +%s.%N > "$rec/app-$n.started"
      XDG_RUNTIME_DIR=$(dirname "$sock") WAYLAND_DISPLAY=$(basename "$sock") \
        wf-recorder -y -c libx264 -p crf=12 -p preset=ultrafast -f "$rec/app-$n.mkv" > "$rec/wf-recorder-$n.log" 2>&1 &
    done
    sleep 0.02
  done
  wait
}
watch_displays &
watcher=$!
trap 'touch "$rec/stop"; kill "$watcher" 2>/dev/null || true' EXIT

vhs "$repo/doc/demo/demo.tape"
touch "$rec/stop"
wait "$watcher"
trap - EXIT
ls "$rec"/app-*.mkv > /dev/null || { echo "no display was recorded" >&2; exit 1; }

python3 "$repo/doc/demo/compose.py" "$rec" "$repo/doc/img/demo.webp"
