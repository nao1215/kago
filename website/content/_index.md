---
title: kago
---

kago tests desktop GUI applications from plain YAML. It launches your real application in a headless compositor, sends keys, text, clicks, drags and wheel scrolls, and compares the window with approved screenshots. Tests never take over your desktop, and scenarios run in parallel.

kago is the GUI counterpart of [atago](https://nao1215.github.io/atago/), which tests command-line programs, and shares its spec vocabulary. It runs on Linux and drives applications through X11 (Xwayland). Native Wayland clients, Windows and macOS are not supported yet.

```yaml
version: "1"
app:
  command: gnome-calculator
  size: [720, 720]
scenarios:
  - name: add
    steps:
      - type: "12+30="
      - shot: result
```

When a screenshot no longer matches, the trace shows the approved image, the actual capture and the pixels that differ. Here a tooltip that the approved image shows did not appear:

| Approved | Actual | Difference |
|---|---|---|
| ![approved](/img/failed-shot/speed-menu-approved.png) | ![actual](/img/failed-shot/speed-menu-actual.png) | ![difference](/img/failed-shot/speed-menu-diff.png) |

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

- `app.ready` lets an application that reports when it is busy hold back every input and screenshot until it is idle.
- `app.quit` asks the application to exit cleanly when a scenario ends, so coverage data and saved state are written.
- `measure` times how long the window takes to settle after an input and records the memory of the process tree, in the format [himorime](https://github.com/nao1215/himorime) compares between commits.
- `kago explain CODE` describes every [diagnostic](/diagnostics/) and how to fix it.

The [applications](/applications/) page lists the real programs whose specs run in CI.
