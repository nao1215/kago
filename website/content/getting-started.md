---
title: "Getting started"
description: "Write a first kago spec, approve its screenshots, and run it."
toc: true
---

This page tests GNOME Calculator. Any application that opens an X11 window works the same way.

## Write a spec

Save this as `calc.kago.yaml`:

<!-- verify: spec -->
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

`app` says what to launch and the size of its window. Each scenario starts a fresh copy of the application in its own compositor and its own working directory, then runs the steps in order. `type` types text, and `shot` takes a screenshot named `result`.

## Approve the screenshots

```shell
kago snapshot update calc.kago.yaml
```

This runs the spec and writes each `shot` next to it, under `__screens__/<platform>/<scenario>/<shot>.png`:

```text
__screens__/linux-x11-720x720/add/result.png
```

Open the image, check that it shows what you expect, and commit it. The platform directory carries the window size, so specs for different sizes keep separate images.

## Run it

```shell
kago run calc.kago.yaml
```

```text
.

PASSED  1 scenario: 1 passed, 0 failed, 0 errored, 0 skipped (1.19s)
Trace: .kago/report.html
```

A screenshot passes when at most 0.05% of its pixels differ from the approved image by more than 40 in any RGB channel. Both limits can be changed with `threshold`, for the whole spec or for one shot.

When a screenshot does not match, the run fails and the trace in `.kago/report.html` shows the approved image, the actual capture and the pixels that differ.

If the change is intended, run `kago snapshot update` again and commit the new image.

## Input

<!-- verify: part -->
```yaml
steps:
  - key: ctrl-a             # a key or a chord
  - type: "hello"           # literal text
  - click: [120, 40]        # a position inside the window
  - click: [120, 40]
    button: right
  - drag: [10, 10, 200, 10]
  - wheel: [300, 200, -3]   # x, y and signed wheel notches
  - move: [640, 400]
```

Positions are window coordinates, in pixels from the top-left corner of the window's content.

kago settles after every input, so each input reaches a window that has caught up. To test what the application does when input arrives faster than it draws, as when a key is held down, put the inputs in a `burst`. kago waits for `app.idle` once before the first input, sends the others without waiting, and settles once after the last:

<!-- verify: part -->
```yaml
steps:
  - burst:
      - key: right
      - key: right
      - key: right
  - shot: third-item
```

A burst holds only `key`, `type`, `click`, `move`, `drag` and `wheel` inputs, with their `button`, `times` and `mods`.

## Resize the main window

Start a viewer at 960 by 720, type a search and check its narrow layout. Then restore the launch size and compare the view with the results captured before the change.

<!-- verify: spec -->
```yaml
version: "1"
app:
  command: myviewer
  size: [960, 720]
scenarios:
  - name: narrow-search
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

`resize` takes the width and height of the subject's client area in logical pixels, excluding the title bar. Both must be positive and within the corresponding dimensions of `app.size`. A later resize can enlarge the window again. A replacement subject gets the current size, and `restart` restores the launch size.

kago waits for the application to read outstanding input and for `app.idle` when configured. It allows `app.timeout` for the size change and waits for `settling` afterwards. A window that refuses the size fails that step with KGO4005. The step applies only to the subject and takes no `window: active`, `record`, `after_input` or `stable_for`. Keep it outside a `burst`.

Positions must fit the current client area on every pass through a `repeat`. A repeated subject `shot` must always have the same dimensions. The approved image directory uses the launch size throughout. On X11 the narrow image above measures 420 by 620 and lives at `__screens__/linux-x11-960x720/narrow-search/narrow-results.png`.

## Compare two views in one run

When the contents of a list change between runs, capture a reference with `remember`. Check that the detail view actually opened before comparing the restored list. Otherwise a missed Enter could leave both captures identical.

<!-- verify: part -->
```yaml
steps:
  - wheel: [300, 400, 5]
  - remember:
      name: scrolled
      masks: [[700, 0, 100, 24]]
      threshold: {channel: 0, percent: 0}
  - key: enter
  - shot: preview
  - key: esc
  - same_as: scrolled
```

Only `preview` needs approval. The short form `remember: scrolled` uses the same defaults as `shot`. Both accept `name`, `masks`, `threshold` and `allow_blank`. The two zeros above require an exact match outside the mask. Both `remember` and `same_as` wait for `app.idle` and accept `window: active` for a dialog.

`same_as` takes the name of an earlier `remember` or `shot` in this scenario and uses its most recent actual capture, masks and threshold. Give each definition a unique name. A `repeat` refreshes the reference each time it executes the definition. References survive `restart` and expire with the scenario attempt, so retries and `--repeat` start fresh.

Different image dimensions fail the comparison. The trace links the reference, actual and difference images. Even `snapshot update` checks `same_as`, and neither comparison step creates an approved image. Only `shot` defines an image for `wait.screen`.

## Positions that differ by display

The same application can put its content at different positions on different displays. Under sway the compositor draws the window frame, so an application that draws its own 36 px title bar under X11 leaves it out, and everything near the top of the window moves up 36 px. Define the offset once in `vars` and use it in positions and masks instead of writing a spec per display:

<!-- verify: part -->
```yaml
vars:
  top: {x11: 36, wayland: 0, windows: 0, macos: 0}   # a value per display
  gap: 12                                             # the same value on every display
steps:
  - click: [640, "${top} + 12"]
  - shot:
      name: toolbar
      masks: [[0, "${top}", 200, "${gap}"]]
```

Every value of `click`, `move`, `drag`, `wheel` and `masks` is an integer or a string of integers and `${name}` vars joined by `+` and `-`. `kago run --display wayland` evaluates every expression with the `wayland` values before the first scenario starts, and stops with an error when a var it uses has no value for that display. Specs can share their vars through `vars_from: displays.kago-vars.yaml`, a file of the same mapping beside the spec. Vars do not expand in text such as `type` or `app.command`, and `kago fmt` writes the expressions back as written.

## Waiting

GUI applications draw asynchronously. After launch and after every input, kago waits until the window stops changing for `settling.stable_for` (100ms by default) before the next step. Most specs need no explicit wait.

Use `masks` to keep a clock, a blinking caret or an animation from counting as a change:

<!-- verify: part -->
```yaml
settling:
  masks: [[0, 0, 200, 30]]   # x, y, width, height
```

When an input starts something slow, wait for it explicitly. `wait` takes exactly one condition:

<!-- verify: part -->
```yaml
steps:
  - key: enter
  - wait:
      screen: loaded         # until the window matches the approved image of shot loaded
  - shot: loaded
  - key: f5
  - wait:
      pixels: unchanged      # until nothing changes for one second
      stable_for: 1s
  - wait:
      delay: 500ms           # a fixed time, when nothing else can be observed
```

## Let the application say when it is busy

An application you can change can write its state to a file. With `app.idle`, kago waits for that file before the first step, before every input, resize and screenshot:

<!-- verify: part -->
```yaml
app:
  command: myviewer
  size: [1280, 800]
  env:
    MYVIEWER_BUSY_FILE: ${workdir}/busy
  idle:
    file: busy
    equals: idle
  quit:
    file: busy.quit
    timeout: 10s
```

`${workdir}` is the scenario's working directory. `quit` creates `busy.quit` when the scenario ends and waits for the application to exit, so it can write coverage data and save its state. Without `quit`, kago closes the windows, waits a second, then sends SIGTERM and SIGKILL, and reports the forced stop.

## Coding agents

[skills/kago](https://github.com/nao1215/kago/tree/main/skills/kago) is an Agent Skill: a `SKILL.md` with short references for writing a spec, waiting for the application, and reading a failure. Its rule is the loop: write a spec, approve and review its screenshots, run `kago run`, and fix until it passes. Its specs load and its commands run in CI.

- Claude Code: copy `skills/kago` to `~/.claude/skills/kago`.
- Codex: copy `skills/kago` to `~/.codex/skills/kago`.

## Next

- The [spec reference](/reference/) lists every key.
- `kago explain KGO4002` describes a [diagnostic](/diagnostics/) and how to fix it.
- [CI](/ci/) shows how to run specs in GitHub Actions.
- `kago fmt calc.kago.yaml` prints the spec in canonical form.
