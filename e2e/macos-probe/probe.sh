#!/usr/bin/env bash
# Probe what a GitHub macOS runner allows: a JXA Cocoa window, CGEventPost
# into it, screencapture of one window, and the TCC grants behind them.
set -u
here=$(cd "$(dirname "$0")" && pwd)
out=${RUNNER_TEMP:-/tmp}/probe
mkdir -p "$out"
sw_vers
uname -m
echo "--- TCC (user)"
sqlite3 "$HOME/Library/Application Support/com.apple.TCC/TCC.db" "select service, client, auth_value from access" || true
echo "--- TCC (system)"
sudo sqlite3 "/Library/Application Support/com.apple.TCC/TCC.db" "select service, client, auth_value from access" || true
echo "--- csrutil"
csrutil status || true
osascript -l JavaScript "$here/app.js" 2>"$out/app.log" &
app=$!
sleep 4
cat "$out/app.log"
screencapture -x "$out/screen-before.png" || echo "screencapture full failed: $?"
result=$(osascript -l JavaScript "$here/driver.js" "$app" 2>&1)
echo "$result"
id=$(echo "$result" | sed -n 's/^window \([0-9]*\)$/\1/p')
sleep 1
if [ -n "$id" ]; then
  time screencapture -x -o -l"$id" "$out/window.png" || echo "screencapture -l failed: $?"
  sips -g pixelWidth -g pixelHeight "$out/window.png" || true
fi
screencapture -x "$out/screen-after.png" || true
echo "--- app log"
cat "$out/app.log"
echo "--- second driver run timing"
time osascript -l JavaScript -e 'ObjC.import("CoreGraphics"); $.CGEventPost(0, $.CGEventCreateMouseEvent(null, 5, $.CGPointMake(10, 10), 0)); "ok"'
kill "$app"
