#!/usr/bin/env bash
# Probe what a GitHub macOS runner allows: JXA Cocoa windows (standard and
# full-size content), a long-lived JXA bridge on stdin/stdout, Accessibility
# queries, placing a window, and screencapture of one window.
set -u
here=$(cd "$(dirname "$0")" && pwd)
out=${RUNNER_TEMP:-/tmp}/probe
mkdir -p "$out"
uname -m
osascript -l JavaScript "$here/app.js" std 2>"$out/std.log" &
std=$!
sleep 2
osascript -l JavaScript "$here/app.js" full 2>"$out/full.log" &
full=$!
open -a TextEdit
open -a Calculator
sleep 5
te=$(pgrep -x TextEdit)
calc=$(pgrep -x Calculator)
echo "TextEdit $te Calculator $calc"
{
  echo "{\"op\":\"front\"}"
  sleep 0.6
  echo "{\"op\":\"raise\",\"pid\":$std}"
  sleep 0.6
  echo "{\"op\":\"front\"}"
  sleep 0.3
  echo "{\"op\":\"front\"}"
  sleep 0.3
  echo "{\"op\":\"front\"}"
  sleep 0.3
  echo "{\"op\":\"key\",\"code\":1}"
  sleep 0.6
  echo "{\"op\":\"activate2\",\"pid\":$full}"
  sleep 0.6
  echo "{\"op\":\"front\"}"
  sleep 0.3
  echo "{\"op\":\"front\"}"
  sleep 0.3
  echo "{\"op\":\"front\"}"
  sleep 0.3
  echo "{\"op\":\"key\",\"code\":2}"
  sleep 0.6
  echo "{\"op\":\"sysfront\",\"pid\":$std}"
  sleep 0.6
  echo "{\"op\":\"front\"}"
  sleep 0.3
  echo "{\"op\":\"front\"}"
  sleep 0.3
  echo "{\"op\":\"front\"}"
  sleep 0.3
  echo "{\"op\":\"key\",\"code\":3}"
  sleep 0.6
  echo "{\"op\":\"raise\",\"pid\":$full}"
  sleep 0.6
  echo "{\"op\":\"front\"}"
  sleep 0.3
  echo "{\"op\":\"front\"}"
  sleep 0.3
  echo "{\"op\":\"front\"}"
  sleep 0.3
  echo "{\"op\":\"key\",\"code\":5}"
  sleep 0.6
  echo "{\"op\":\"mode\",\"w\":1920,\"h\":1080}"
  sleep 3
  echo "{\"op\":\"displays\"}"
  sleep 0.6
  echo "{\"op\":\"place\",\"pid\":$full,\"x\":0,\"y\":40,\"w\":1280,\"h\":800}"
  sleep 1
  echo "{\"op\":\"windows\",\"pid\":$full}"
  sleep 0.6
} | osascript -l JavaScript "$here/bridge.js" >"$out/bridge.out" 2>"$out/bridge.err"
echo "--- bridge"
cat "$out/bridge.out"
lsappinfo front || true
echo "--- bridge stderr"
cat "$out/bridge.err"
std_id=$(sed -n 's/.*"kCGWindowNumber":\([0-9]*\).*"kCGWindowOwnerPID":'"$std"'.*/\1/p' "$out/bridge.out" | head -1)
echo "std window id: $std_id"
screencapture -x "$out/screen.png" || true
for pid in $std $full; do
  id=$(grep -o "\"kCGWindowOwnerPID\":$pid,[^}]*\"kCGWindowNumber\":[0-9]*" "$out/bridge.out" | head -1 | sed 's/.*"kCGWindowNumber"://')
  echo "pid $pid window $id"
  if [ -n "$id" ]; then
    screencapture -x -o -l"$id" "$out/window-$pid.png" && sips -g pixelWidth -g pixelHeight "$out/window-$pid.png"
  fi
done
echo "--- std app log"
cat "$out/std.log"
echo "--- full app log"
cat "$out/full.log"
kill "$std" "$full" "$te" "$calc"
