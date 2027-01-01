<p align="center">
  <img src="./doc/img/kago-logo.png" alt="kago logo" width="400" />
</p>

[![CI](https://github.com/nao1215/kago/actions/workflows/ci.yml/badge.svg)](https://github.com/nao1215/kago/actions/workflows/ci.yml)
[![Third-party applications](https://github.com/nao1215/kago/actions/workflows/thirdparty.yml/badge.svg)](https://github.com/nao1215/kago/actions/workflows/thirdparty.yml)
![Coverage](https://raw.githubusercontent.com/nao1215/octocovs-central-repo/main/badges/nao1215/kago/coverage.svg)
[![Gitleaks](https://github.com/nao1215/kago/actions/workflows/gitleaks.yml/badge.svg)](https://github.com/nao1215/kago/actions/workflows/gitleaks.yml)
[![Trivy](https://github.com/nao1215/kago/actions/workflows/trivy.yml/badge.svg)](https://github.com/nao1215/kago/actions/workflows/trivy.yml)
[![govulncheck](https://github.com/nao1215/kago/actions/workflows/govulncheck.yml/badge.svg)](https://github.com/nao1215/kago/actions/workflows/govulncheck.yml)
[![Gosec](https://github.com/nao1215/kago/actions/workflows/gosec.yml/badge.svg)](https://github.com/nao1215/kago/actions/workflows/gosec.yml)
[![reviewdog](https://github.com/nao1215/kago/actions/workflows/reviewdog.yml/badge.svg)](https://github.com/nao1215/kago/actions/workflows/reviewdog.yml)
[![tested with atago](https://img.shields.io/badge/tested%20with-atago-7c3aed?logo=data:image/svg%2Bxml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgMCAyNCAyNCI%2BPHBhdGggZmlsbD0iI2ZmZiIgZD0iTTMuNiA0LjIgMTEuOSAxMmwtOC4zIDcuOC0xLjktMi4yTDcuOSAxMiAxLjcgNi40eiIvPjxyZWN0IGZpbGw9IiNmZmYiIHg9IjEyLjYiIHk9IjE3LjIiIHdpZHRoPSI5LjciIGhlaWdodD0iMi44IiByeD0iMS40Ii8%2BPC9zdmc%2B&logoColor=white)](https://github.com/nao1215/atago)
[![GitHub Downloads (all assets, all releases)](https://img.shields.io/github/downloads/nao1215/kago/total)](https://github.com/nao1215/kago/releases)
[![License](https://img.shields.io/github/license/nao1215/kago)](./LICENSE)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/nao1215/kago/badge)](https://scorecard.dev/viewer/?uri=github.com/nao1215/kago)

kago tests desktop GUI applications from plain YAML. It launches your real application, sends keys, text, clicks, drags and wheel scrolls, and compares the window with approved screenshots. kago is the GUI counterpart of [atago](https://github.com/nao1215/atago) and shares its spec vocabulary.

It runs on Linux, Windows and macOS. On Linux each scenario gets its own headless compositor, so tests never take over your desktop and scenarios run in parallel: X11 applications under Xwayland by default, and native Wayland applications under sway with `--display wayland`. On Windows and macOS kago drives the interactive desktop with real input, one scenario at a time (details for [Windows](https://nao1215.github.io/kago/install/#windows) and [macOS](https://nao1215.github.io/kago/install/#macos)).

Documentation: https://nao1215.github.io/kago/

![kago running 16 rosier scenarios four at a time, next to the four displays it drives](./doc/img/demo.webp)

## What a spec looks like

This spec, shortened from [doc/demo/rosier.kago.yaml](./doc/demo/rosier.kago.yaml), tests [rosier](https://github.com/nao1215/rosier), an image and video viewer. It opens the library, moves the selection to the barn owl, opens it and shows its info panel, taking a screenshot at three points. rosier writes `busy` or `idle` to the file named by `ROSIER_BUSY_FILE`; `idle` makes every input and screenshot wait for `idle`, and `quit` creates the file rosier exits on.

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
| <img src="./doc/demo/__screens__/linux-x11-1280x800/open-a-photo/library.png" alt="the library grid" width="260"> | <img src="./doc/demo/__screens__/linux-x11-1280x800/open-a-photo/photo.png" alt="the barn owl opened" width="260"> | <img src="./doc/demo/__screens__/linux-x11-1280x800/open-a-photo/info.png" alt="the info panel" width="260"> |

Later runs with `kago run` compare the window with these images and fail when more than 0.05% of the pixels differ. Here one extra `key: right` moved the selection to the lotus next to the owl, so the `photo` shot failed:

| Approved `photo` | Actual |
|---|---|
| <img src="./doc/img/failed-shot/photo-approved.png" alt="approved: the barn owl" width="380"> | <img src="./doc/img/failed-shot/photo-actual.png" alt="actual: the lotus" width="380"> |

The HTML trace in `.kago/report.html` lists every step and shows the approved image, the actual one and their difference. The pictures come from rosier's sample library ([credits](https://github.com/nao1215/rosier/blob/main/docs/images/CREDITS.md)).

## Install

kago needs Go, labwc, Xwayland, wlr-randr and Mesa's software Vulkan driver, which kago gives every application so it renders the same on every machine. On Ubuntu:

```shell
sudo apt install labwc xwayland wlr-randr mesa-vulkan-drivers
```

```shell
go install github.com/nao1215/kago/cmd/kago@latest
```

Prebuilt binaries for Linux, macOS and Windows, and a .deb package that installs the packages above, are on the [release page](https://github.com/nao1215/kago/releases).

`--display wayland` also needs sway, which the .deb package does not install:

```shell
sudo apt install sway
```

In GitHub Actions, [setup-kago](https://github.com/nao1215/setup-kago) installs kago on Linux, macOS and Windows runners, and on Linux the packages above as well (add `packages: sway` for `--display wayland`):

<!-- verify: none: GitHub Actions steps, not a kago spec -->
```yaml
- uses: nao1215/setup-kago@v0
- run: kago run tests/screens
```

[Getting started](https://nao1215.github.io/kago/getting-started/) walks through a first spec for GNOME Calculator.

## Waiting for your application

GUI applications draw asynchronously, so kago waits after launch and after every input until the window stops changing. An application that can say when it is busy, as rosier does with its busy file, tells kago more precisely through `app.idle`. A step can also change what the application sees while it runs: `exec` runs a host command in the scenario workdir, `restart` starts the application again in the same workdir, and `wait: {output: ...}` waits for text the application prints. `quit` asks the application to exit cleanly when the scenario ends, which keeps coverage data and saved state; without it kago closes the windows, then sends SIGTERM, then SIGKILL, and reports the forced stop.

## Check what survives a resize

Shrink the main window after a search, then restore it and check that the results look as they did before. Here the application starts at `app.size: [960, 720]`.

<!-- verify: part -->
```yaml
app: {size: [960, 720]}
steps:
  - key: cmdorctrl-f
  - type: sunset
  - wait: {screen: results}
  - shot: results
  - resize: [420, 620]
  - shot: narrow-results
  - resize: [960, 720]
  - same_as: results
```

`resize` sets the client size in logical pixels and waits for the screen to settle. Each dimension can grow back up to its launch value. `same_as` compares with the actual capture from this run, even during `snapshot update`. Use `remember: results` in place of the first shot when the contents vary between runs and you need no approved image. In that case, use another readiness signal in place of `wait.screen`, which needs a shot.

See the [guide to comparing views](https://nao1215.github.io/kago/getting-started/#compare-two-views-in-one-run) and the [wxPython example](./e2e/crossplatform/wx-resize.kago.yaml).

## Positions that differ by display

When the application's content sits at another position on one display, for example because sway draws the window frame that the application draws itself under X11, define the offset once in `vars` (or in a file shared by `vars_from`) and use it in `click`, `move`, `drag`, `wheel` and `masks`:

<!-- verify: part -->
```yaml
vars:
  top: {x11: 36, wayland: 0, windows: 0, macos: 0}
steps:
  - click: [640, "${top} + 12"]
```

`kago run --display wayland` uses the `wayland` values, and fails before the first scenario when a var has no value for that display.

## Tested applications

CI runs specs against these applications on every pull request. Each spec opens dialogs and menus, types, clicks and scrolls, and compares the screens.

| Toolkit | Applications |
|---|---|
| GTK 3 / GTK 4 | gedit, GNOME Calculator, GNOME Text Editor, gtk3-demo, gtk4-demo |
| Qt 6 | FeatherPad, Qt standard dialogs, a widget gallery |
| Electron / Chromium | Visual Studio Code, Google Chrome |
| Rust | egui, iced |
| Others | GIMP, Tk, wxPython, Java Swing, SDL2, xeyes |

The specs are in [e2e/thirdparty](./e2e/thirdparty). [rosier.yml](./.github/workflows/rosier.yml) also runs the screen specs of [rosier](https://github.com/nao1215/rosier), an image and video viewer, from its own [tests/screens](https://github.com/nao1215/rosier/tree/main/tests/screens) and against the images rosier approved.

## Testing

| Technique | The bugs it catches here |
|---|---|
| [Unit tests](./internal/engine/wait_test.go) | Wrong wait conditions, thresholds, defaults and diagnostics in the spec parser, the engine and the CLI |
| Property-based tests with rapid ([compare_test.go](./internal/engine/compare_test.go), [format_test.go](./internal/spec/format_test.go)) | A pixel comparison that depends on argument order or prints a nonzero share as 0, and a spec that changes after `kago fmt` |
| Fuzzing ([FuzzParse](./internal/spec/spec_test.go), [FuzzDecodePNG](./internal/engine/compare_test.go)) | Specs and PNG files that crash the parser or load as an empty result. [fuzz.yml](./.github/workflows/fuzz.yml) searches longer every night |
| Golden files ([reports](./internal/cli/testdata/report), [CLI contracts](./e2e/atago/cli.atago.yaml)) | Unreviewed changes to the JSON, JUnit, TAP and GitHub Actions reports, the help text and the error messages |
| E2E ([make e2e](./internal/dev/integration/integration_test.go), [GUI contracts](./e2e/atago/gui.atago.yaml), [third-party apps](./e2e/thirdparty), [rosier](./.github/workflows/rosier.yml)) | Input that never reaches the window, and shots taken before the window settles or of the wrong window. They run under a headless compositor and against real toolkits |
| [Mutation testing](./.github/workflows/mutation.yml) | Comparisons and conditions that no test checks, in the spec, engine, CLI and diagnostic packages. It runs weekly, and on the changed lines of each pull request ([baseline](./doc/testing.md)) |
| [Hygiene rules](./internal/dev/hygiene) | Code that breaks a rule of this repository, such as a fixed sleep in the engine or a spec key that drifts from atago |

## Commands

| Command | What it does |
|---|---|
| `kago run [paths]` | Run `*.kago.yaml` files; directories are searched recursively |
| `kago snapshot update [paths]` | Run and approve each `shot`. A failed `same_as` still fails the run |
| `kago fmt [paths]` | Print specs in canonical form |
| `kago explain CODE` | Describe a diagnostic such as `KGO4002` and how to fix it |

`kago run` takes `--parallel N`, `--keep-shots`, `--debug-steps`, `--report console|json|junit|gha|tap`, `--artifacts-dir DIR`, `--metrics-out FILE`, `--display x11|wayland`, and `--retry-failed N`, `--repeat N` and `--allow-flaky` for flaky scenarios; options may come before or after the paths. `--display wayland` keeps its approved images under `linux-wayland-<width>x<height>`. A failed step leaves a flight recording beside the report: the driver calls, the changes the driver reported and every changed frame at full size, from the start of the step before. `--metrics-out` writes input latency and memory measurements in the format [himorime](https://github.com/nao1215/himorime) compares between two commits. The [reference](https://nao1215.github.io/kago/reference/) lists every spec key, and [schema/kago.schema.json](./schema/kago.schema.json) is the JSON Schema for editors.

Use `kago run --retry-failed stale-frame tests/screens` to retry a scenario once when a shot differs and kago saw no visible change after input (KGO1001). A recovery is flaky and still fails the run unless you pass `--allow-flaky`. A second failure stays failed. [CI guide](https://nao1215.github.io/kago/ci/#flaky-scenarios)

An [Agent Skill](./skills/kago/SKILL.md) for Claude Code and Codex is in `skills/kago`: copy it to `~/.claude/skills/kago` or `~/.codex/skills/kago`.

## License

[MIT](./LICENSE)
