#!/usr/bin/env bash
# Makes doc/img/failed-shot/photo-{approved,actual,diff}.png: kago's own
# images for a failed shot. A copy of rosier.kago.yaml presses Right once
# more before Down, so rosier opens the lotus next to the barn owl and the
# "photo" shot no longer matches the approved image.
#
#   doc/demo/failure.sh
#
# Run doc/demo/prepare.sh and approve doc/demo/__screens__ first.
set -euo pipefail

repo=$(cd "$(dirname "$0")/../.." && pwd)
cd "$repo"
go build -o bin/kago ./cmd/kago
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cp -R doc/demo/__screens__ "$work/"
sed '0,/^  - key: down$/s//  - key: right\n  - key: down/' doc/demo/rosier.kago.yaml > "$work/rosier.kago.yaml"
diff doc/demo/rosier.kago.yaml "$work/rosier.kago.yaml" || true
if ./bin/kago run --artifacts-dir "$work/out" "$work/rosier.kago.yaml"; then
  echo "the changed spec passed; expected the photo shot to fail" >&2
  exit 1
fi
mkdir -p doc/img/failed-shot
# 256 colours keep the pictures readable at a fraction of the size.
python3 - "$work/out/open-a-photo" doc/img/failed-shot <<'PY'
import sys
from PIL import Image
src, dest = sys.argv[1], sys.argv[2]
for kind in ("approved", "actual", "diff"):
    im = Image.open(f"{src}/photo-{kind}.png").convert("RGB")
    im.quantize(256, dither=Image.Dither.FLOYDSTEINBERG).save(f"{dest}/photo-{kind}.png", optimize=True)
PY
ls -l doc/img/failed-shot
