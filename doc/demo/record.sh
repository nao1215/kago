#!/usr/bin/env bash
# Records doc/img/demo.webp: the terminal running
# `kago run doc/demo/rosier.kago.yaml` (vhs, demo.tape) next to the rosier
# window inside kago's headless compositor (wf-recorder), at real speed.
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
# its report) fits on one line. The spec and approved images are the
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

# kago makes its display under TMPDIR (demo.tape points TMPDIR at $rt):
# once its Wayland socket is there, record that compositor's only output
# until the compositor goes away.
watch_display() {
  local sock=''
  for _ in $(seq 1 1200); do
    sock=$(find "$rt" -maxdepth 2 -name 'wayland-*' -type s 2>/dev/null | head -n 1)
    [ -n "$sock" ] && break
    sleep 0.05
  done
  [ -n "$sock" ] || { echo "kago's display did not appear" >&2; return 1; }
  date +%s.%N > "$rec/app-started"
  XDG_RUNTIME_DIR=$(dirname "$sock") WAYLAND_DISPLAY=$(basename "$sock") \
    wf-recorder -y -c libx264 -p crf=10 -p preset=veryfast -f "$rec/app.mkv" > "$rec/wf-recorder.log" 2>&1 || true
}
watch_display &
watcher=$!
trap 'kill "$watcher" 2>/dev/null || true' EXIT

vhs "$repo/doc/demo/demo.tape"
wait "$watcher"
trap - EXIT

python3 "$repo/doc/demo/compose.py" "$rec" "$repo/doc/img/demo.webp"
