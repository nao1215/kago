#!/usr/bin/env bash
set -u
here=$(cd "$(dirname "$0")" && pwd)
osascript -l JavaScript "$here/app.js" std 2>/dev/null &
app=$!
sleep 4
osascript -l JavaScript "$here/count.js" 2>&1
kill "$app"
