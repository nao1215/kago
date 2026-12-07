# Demo media

The README and the website show kago testing [rosier](https://github.com/nao1215/rosier), a picture and video viewer, over the sample library of rosier's own README. The scripts here make every picture again.

| File | What it is | Made by |
|:--|:--|:--|
| `rosier.kago.yaml` | The spec: 16 short scenarios over the library. `open-a-photo` moves the selection to the barn owl, opens it and shows its info panel; the others open other photos, zoom, split into 2 and 4 panes, go back to the library, open folders and change the sort order | |
| `__screens__/` | Its approved images | `kago snapshot update doc/demo/rosier.kago.yaml` |
| `../img/failed-shot/photo-*.png` | Approved, actual and difference of a failed `photo` shot | `failure.sh` |
| `../img/demo.webp` | The terminal running the spec with `--parallel 4` next to the four rosier windows running at once, at real speed | `record.sh` |

## 1. Prepare rosier and the library

You need a rosier binary built with `cargo build --release --features devtools`, a rosier checkout with `scripts/screens/readme/library.py`, and the sample library that `scripts/screens/readme/README.md` in rosier collects. Pictures and credits: rosier's [docs/images/CREDITS.md](https://github.com/nao1215/rosier/blob/main/docs/images/CREDITS.md).

```sh
doc/demo/prepare.sh <rosier binary> <rosier checkout> ~/rosier-bench/readme-library
```

This makes `/tmp/Pictures` (the library without the `portraits` and `oneshots-4k` folders) and `/tmp/kago-demo` (rosier and a database indexed over `/tmp/Pictures`). The spec names these paths because rosier stores and shows absolute paths.

## 2. Approve the images

```sh
kago snapshot update doc/demo/rosier.kago.yaml
```

Look at every image before committing them.

## 3. The failed shot

```sh
doc/demo/failure.sh
```

It runs a copy of the spec with one more `key: right` before the first `key: down`, so rosier opens the lotus instead of the barn owl and the `photo` shot fails. The three images kago writes for that shot are reduced to 256 colours and saved in `doc/img/failed-shot/`.

## 4. The animation

Needs [vhs](https://github.com/charmbracelet/vhs), wf-recorder, ffmpeg and Pillow.

```sh
doc/demo/record.sh
```

vhs plays `demo.tape`, which types `kago run --parallel 4 doc/demo/rosier.kago.yaml` in `/tmp/kago-demo` (a short path, so the report path stays short). Every scenario gets its own display under `TMPDIR`; record.sh watches for each new Wayland socket there and records that display with wf-recorder until kago closes it. `compose.py` lines up the terminal with the wall clock (the shell writes down when the command started and when the prompt came back) and puts each display's recording, from when its window shows to when it closes, in the first free cell of a 2x2 grid beside the terminal; a cell keeps its last picture until the next scenario takes it. Nothing is sped up.
