#!/usr/bin/env bash
set -u
here=$(cd "$(dirname "$0")" && pwd)
out=${RUNNER_TEMP:-/tmp}/probe
mkdir -p "$out"
osascript -l JavaScript "$here/app.js" std 2>"$out/std.log" &
app=$!
sleep 4
for v in refone reftwo cfptr; do
  echo "== $v"
  osascript -l JavaScript "$here/text.js" "$v" "é日😀" 2>&1
  osascript -l JavaScript "$here/text.js" "$v" "😀" 2>&1
  sleep 0.7
  echo "-- app log so far"
  cat "$out/std.log"
done
kill "$app"
