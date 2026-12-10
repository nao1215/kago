---
title: kago
---

kago tests desktop GUI applications from plain YAML. It launches your real application in a headless compositor, sends keys, text, clicks, drags and wheel scrolls, and compares the window with approved screenshots. Tests never take over your desktop, and scenarios run in parallel.

kago is the GUI counterpart of [atago](https://nao1215.github.io/atago/), which tests command-line programs, and shares its spec vocabulary. It runs on Linux: X11 applications under Xwayland by default, and native Wayland applications under sway with [`--display wayland`](/install/#native-wayland). On [Windows](/install/#windows) and [macOS](/install/#macos) it drives the interactive desktop with real input, one scenario at a time.

![kago running 16 rosier scenarios four at a time, next to the four displays it drives](/img/demo.webp)

This spec, shortened from [doc/demo/rosier.kago.yaml](https://github.com/nao1215/kago/blob/main/doc/demo/rosier.kago.yaml), tests [rosier](https://github.com/nao1215/rosier), an image and video viewer. It opens the library, moves the selection to the barn owl, opens it and shows its info panel, taking a screenshot at three points. rosier writes `busy` or `idle` to the file named by `ROSIER_BUSY_FILE`; `idle` makes every input and screenshot wait for `idle`, and `quit` creates the file rosier exits on.

<!-- verify: spec -->
```yaml
version: "1"
app:
  command: rosier
  size: [1280, 800]
  env:
    ROSIER_BUSY_FILE: ${workdir}/busy
  idle:
    file: busy
    equals: idle
  quit:
    file: busy.quit
scenarios:
  - name: open-a-photo
    steps:
      - shot: library
      - key: right
      - key: right
      - key: down
      - key: enter
      - shot: photo
      - key: i
      - shot: info
```

The first run, `kago snapshot update`, approves the screenshots. kago writes them next to the spec under `__screens__/linux-x11-1280x800/open-a-photo/`, and you commit them:

| `library` | `photo` | `info` |
|---|---|---|
| ![the library grid](/demo/__screens__/linux-x11-1280x800/open-a-photo/library.png) | ![the barn owl opened](/demo/__screens__/linux-x11-1280x800/open-a-photo/photo.png) | ![the info panel](/demo/__screens__/linux-x11-1280x800/open-a-photo/info.png) |

Later runs with `kago run` compare the window with these images and fail when more than 0.05% of the pixels differ. Here one extra `key: right` moved the selection to the lotus next to the owl, so the `photo` shot failed:

| Approved `photo` | Actual |
|---|---|
| ![approved: the barn owl](/img/failed-shot/photo-approved.png) | ![actual: the lotus](/img/failed-shot/photo-actual.png) |

The HTML trace in `.kago/report.html` lists every step and shows the approved image, the actual one and their difference. The pictures come from rosier's sample library ([credits](https://github.com/nao1215/rosier/blob/main/docs/images/CREDITS.md)).

[Install](/install/) kago, then follow [Getting started](/getting-started/).

## Why kago?

| You are testing | Use |
|---|---|
| A web page in a browser | [Playwright](https://playwright.dev/) |
| A whole operating system, from installation to the desktop, in a VM | [openQA](https://open.qa/) |
| A GTK or Qt application through its accessibility tree, in Python | [dogtail](https://gitlab.com/dogtail/dogtail) |
| What a desktop application shows after each input, from YAML, in CI | kago |

kago compares pixels, so it works the same for GTK, Qt, Electron, Tk, Java, SDL and custom renderers. It cannot read text or widget state: every check is a screenshot compared with an approved image, with masks for clocks and animations.

## What else it does

- `app.idle` lets an application that reports when it is busy hold back every input and screenshot until it is idle.
- `app.quit` asks the application to exit cleanly when a scenario ends, so coverage data and saved state are written.
- `record` on an input times how long the window takes to settle (or until a condition you name holds) and records the memory of the process tree, in the format [himorime](https://github.com/nao1215/himorime) compares between commits.
- `kago explain CODE` describes every [diagnostic](/diagnostics/) and how to fix it.

The [applications](/applications/) page lists the real programs whose specs run in CI.
