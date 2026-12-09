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
  echo "{\"op\":\"ax\",\"pid\":$te}"
  sleep 1
  echo "{\"op\":\"ax\",\"pid\":$calc}"
  sleep 1
  echo "{\"op\":\"windows\",\"pid\":$te}"
  sleep 0.3
  echo "{\"op\":\"windows\",\"pid\":$std}"
  sleep 0.3
  echo "{\"op\":\"windows\",\"pid\":$full}"
  sleep 0.3
  echo "{\"op\":\"ax\",\"pid\":$std}"
  sleep 0.5
  echo "{\"op\":\"ax\",\"pid\":$full}"
  sleep 0.5
  # The title bar strip, away from the buttons, and the middle of the content.
  echo "{\"op\":\"hit\",\"pid\":$std,\"x\":360,\"y\":305}"
  sleep 0.3
  echo "{\"op\":\"hit\",\"pid\":$full,\"x\":760,\"y\":333}"
  sleep 0.3
  echo "{\"op\":\"hit\",\"pid\":$std,\"x\":360,\"y\":420}"
  sleep 0.3
  echo "{\"op\":\"hit\",\"pid\":$full,\"x\":760,\"y\":420}"
  sleep 0.3
  echo "{\"op\":\"place\",\"pid\":$std,\"x\":40,\"y\":60,\"w\":400,\"h\":328}"
  sleep 1
  echo "{\"op\":\"windows\",\"pid\":$std}"
  sleep 0.3
  echo "{\"op\":\"front\"}"
  sleep 0.3
  echo "{\"op\":\"raise\",\"pid\":$std}"
  sleep 0.5
  echo "{\"op\":\"front\"}"
  sleep 0.3
  echo "{\"op\":\"idle\"}"
  sleep 1.5
  echo "{\"op\":\"idle\"}"
  echo "{\"op\":\"pclick\",\"x\":200,\"y\":250}"
  sleep 0.5
  echo "{\"op\":\"idle\"}"
  sleep 1.5
  echo "{\"op\":\"idle\"}"
  echo "{\"op\":\"click\",\"x\":210,\"y\":260}"
  sleep 0.5
  echo "{\"op\":\"idle\"}"
  echo "{\"op\":\"front\"}"
  sleep 0.3
} | osascript -l JavaScript "$here/bridge.js" >"$out/bridge.out" 2>"$out/bridge.err"
echo "--- bridge"
cat "$out/bridge.out"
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
