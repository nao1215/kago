#!/usr/bin/env bash
set -u
here=$(cd "$(dirname "$0")" && pwd)
out=${RUNNER_TEMP:-/tmp}/probe
mkdir -p "$out"
osascript -l JavaScript "$here/app.js" std 2>"$out/std.log" &
app=$!
sleep 4
id=$(osascript -l JavaScript -e 'ObjC.import("CoreGraphics"); var l = ObjC.deepUnwrap(ObjC.castRefToObject($.CGWindowListCopyWindowInfo(1|16, 0))); var w = l.filter(function (w) { return w.kCGWindowName === "kago probe"; }); w.length ? String(w[0].kCGWindowNumber) : "none"')
echo "window $id"
{
  echo "{\"id\":1,\"op\":\"sample\",\"ids\":[$id]}"
  sleep 1
  echo "{\"id\":2,\"op\":\"shoot\",\"id2\":0,\"id\":$id}"
  sleep 3
} | osascript -l JavaScript "$here/kbridge.js" > "$out/bridge.out" 2> "$out/bridge.err" &
b=$!
sleep 8
echo "bridge alive: $(kill -0 $b 2>/dev/null && echo yes || echo no)"
wc -c "$out/bridge.out"; cut -c1-200 "$out/bridge.out"; cat "$out/bridge.err"
kill "$app" "$b" 2>/dev/null
