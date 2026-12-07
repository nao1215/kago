<p align="center">
  <img src="./doc/img/kago-logo.png" alt="kago logo" width="400" />
</p>

[![CI](https://github.com/nao1215/kago/actions/workflows/ci.yml/badge.svg)](https://github.com/nao1215/kago/actions/workflows/ci.yml)
[![Third-party applications](https://github.com/nao1215/kago/actions/workflows/thirdparty.yml/badge.svg)](https://github.com/nao1215/kago/actions/workflows/thirdparty.yml)
[![License](https://img.shields.io/github/license/nao1215/kago)](./LICENSE)

> [!WARNING]
> kago is in early development. The spec format, the commands and the diagnostics may still change between releases.

kago tests desktop GUI applications from plain YAML. It launches your real application in a headless compositor, sends keys, text, clicks, drags and wheel scrolls, and compares the window with approved screenshots.

Tests never take over your desktop, and scenarios run in parallel. kago is the GUI counterpart of [atago](https://github.com/nao1215/atago) and shares its spec vocabulary. It runs on Linux through X11 (Xwayland); native Wayland, Windows and macOS are not supported yet.

Documentation: https://nao1215.github.io/kago/

## Install

kago needs Go, labwc, Xwayland, wlr-randr and Mesa's software Vulkan driver, which kago gives every application so it renders the same on every machine. On Ubuntu:

```shell
sudo apt install labwc xwayland wlr-randr mesa-vulkan-drivers
```

```shell
go install github.com/nao1215/kago/cmd/kago@latest
```

## First run

Save this as `calc.kago.yaml`. It types a sum into GNOME Calculator and takes a screenshot of the result.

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

Approve the screenshot once. kago writes it to `__screens__/linux-x11-720x720/add/result.png` next to the spec, and you commit that file.

```shell
kago snapshot update calc.kago.yaml
```

Later runs compare the window with the approved image and fail when more than 0.05% of the pixels differ.

```shell
kago run calc.kago.yaml
```

```text
PASS add (753ms)
Trace: .kago/report.html
```

The HTML trace lists every step. For a failed screenshot it shows the approved image, the actual one and their difference.

| Approved | Actual | Difference |
|---|---|---|
| <img src="./doc/img/failed-shot/speed-menu-approved.png" alt="approved" width="260"> | <img src="./doc/img/failed-shot/speed-menu-actual.png" alt="actual" width="260"> | <img src="./doc/img/failed-shot/speed-menu-diff.png" alt="difference" width="260"> |

## Waiting for your application

GUI applications draw asynchronously, so kago waits after launch and after every input until the window stops changing. An application that can report when it is busy can tell kago more precisely: with `app.ready`, every input and every screenshot waits until a file holds the given value.

```yaml
app:
  command: myviewer
  size: [1280, 800]
  env:
    MYVIEWER_BUSY_FILE: ${workdir}/busy
  ready:
    file: busy
    equals: idle
  quit:
    file: busy.quit
    timeout: 10s
```

`quit` asks the application to exit cleanly when the scenario ends, which keeps coverage data and saved state. Without it kago closes the windows, then sends SIGTERM, then SIGKILL, and reports the forced stop.

## Tested applications

CI runs specs against these applications on every pull request. Each spec opens dialogs and menus, types, clicks and scrolls, and compares the screens.

| Toolkit | Applications |
|---|---|
| GTK 3 / GTK 4 | gedit, GNOME Calculator, GNOME Text Editor, gtk3-demo, gtk4-demo |
| Qt 6 | FeatherPad, Qt standard dialogs, a widget gallery |
| Electron / Chromium | Visual Studio Code, Google Chrome |
| Rust | egui, iced |
| Others | GIMP, Tk, wxPython, Java Swing, SDL2, xeyes |

The specs are in [e2e/thirdparty](./e2e/thirdparty). [e2e/rosier](./e2e/rosier) runs the 13 screen flows of [rosier](https://github.com/nao1215/rosier), an image and video viewer, against 68 approved images.

## Commands

| Command | What it does |
|---|---|
| `kago run [paths]` | Run `*.kago.yaml` files; directories are searched recursively |
| `kago snapshot update [paths]` | Run and approve the captured screenshots |
| `kago fmt [paths]` | Print specs in canonical form |
| `kago explain CODE` | Describe a diagnostic such as `KGO4002` and how to fix it |

`kago run` takes `--parallel N`, `--keep-shots`, `--debug-steps`, `--artifacts-dir DIR` and `--metrics-out FILE`. `--metrics-out` writes input latency and memory measurements in the format [himorime](https://github.com/nao1215/himorime) compares between two commits. The [reference](https://nao1215.github.io/kago/reference/) lists every spec key, and [schema/kago.schema.json](./schema/kago.schema.json) is the JSON Schema for editors.

## License

[MIT](./LICENSE)
