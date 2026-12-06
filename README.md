<p align="center">
  <img src="./doc/img/kago-logo.png" alt="kago logo" width="400" />
</p>

> [!WARNING]
> kago is in early development. The spec format, the commands and the diagnostics will change without notice, and no release has been published yet. Do not depend on it for anything you need to keep working.

kago tests desktop GUI applications from plain YAML. It launches your real application, sends keys, text, clicks, drags and wheel scrolls, and compares the window with approved screenshots.

Each scenario runs in its own headless compositor (labwc with Xwayland), so tests never take over your desktop, and several scenarios can run in parallel. kago can also time how long the window takes to settle after an input and record the memory of the application's process tree, writing both in the format [himorime](https://github.com/nao1215/himorime) compares between two commits. It is the GUI counterpart of [atago](https://github.com/nao1215/atago), which tests command-line programs.

kago runs on Linux only. Applications are driven through X11, so an application that can only draw on Wayland cannot be tested.

## Install

kago needs Go, labwc, Xwayland, wlr-randr and Mesa's software Vulkan driver (lavapipe), which applications are given so that they render the same way on every machine. On Ubuntu:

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
  size: [640, 480]
scenarios:
  - name: add
    steps:
      - type: "12+30="
      - shot: result
```

The first run approves the screenshot. It writes `__screens__/linux-x11-640x480/add/result.png` next to the spec, which you commit.

```shell
kago run --update-snapshots calc.kago.yaml
```

```text
PASS add (753.213395ms)
Trace: .kago/report.html
```

Later runs compare the window with that image and fail when more than 0.05% of the pixels differ. The HTML trace lists each step, and for a failed screenshot it shows the approved image, the actual one and their difference.

```shell
kago run calc.kago.yaml
```

## Commands

| Command | What it does |
|---|---|
| `kago run [paths]` | Run `*.kago.yaml` files; directories are searched recursively |
| `kago snapshot update [paths]` | Approve the captured screenshots |
| `kago fmt [paths]` | Print specs in canonical form |
| `kago explain CODE` | Describe a diagnostic such as `KGO4002` and how to fix it |

`kago run` takes `--parallel N`, `--update-snapshots`, `--keep-shots`, `--debug-steps`, `--artifacts-dir DIR` and `--metrics-out FILE`. Every key a spec can use is listed in [schema/vocabulary.txt](./schema/vocabulary.txt), and [schema/kago.schema.json](./schema/kago.schema.json) is the JSON Schema for editors.

## License

[MIT](./LICENSE)
