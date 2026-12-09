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
osascript -l JavaScript "$here/sample.js" "$id" 2>&1
kill "$app"
