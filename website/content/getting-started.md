---
title: "Getting started"
description: "Write a first kago spec, approve its screenshots, and run it."
toc: true
---

This page tests GNOME Calculator. Any application that opens an X11 window works the same way.

## Write a spec

Save this as `calc.kago.yaml`:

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

This runs the spec and writes every screenshot next to it, under `__screens__/<platform>/<scenario>/<shot>.png`:

```text
__screens__/linux-x11-720x720/add/result.png
```

Open the image, check that it shows what you expect, and commit it. The platform directory carries the window size, so specs for different sizes keep separate images.

## Run it

```shell
kago run calc.kago.yaml
```

```text
PASS add (753ms)
Trace: .kago/report.html
```

A screenshot passes when at most 0.05% of its pixels differ from the approved image by more than 40 in any RGB channel. Both limits can be changed with `threshold`, for the whole spec or for one shot.

When a screenshot does not match, the run fails and the trace in `.kago/report.html` shows the approved image, the actual capture and the difference:

| Approved | Actual | Difference |
|---|---|---|
| ![approved](/img/failed-shot/speed-menu-approved.png) | ![actual](/img/failed-shot/speed-menu-actual.png) | ![difference](/img/failed-shot/speed-menu-diff.png) |

If the change is intended, run `kago snapshot update` again and commit the new image.

## Input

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

## Waiting

GUI applications draw asynchronously. After launch and after every input, kago waits until the window stops changing for `settling.stable_for` (100ms by default) before the next step. Most specs need no explicit wait.

Use `masks` to keep a clock, a blinking caret or an animation from counting as a change:

```yaml
settling:
  masks: [[0, 0, 200, 30]]   # x, y, width, height
```

When an input starts something slow, wait for it explicitly. `wait` takes exactly one condition:

```yaml
- wait:
    screen: loaded           # until the window matches an approved image
- wait:
    stable_for: 1s           # until nothing changes for one second
- wait:
    delay: 500ms             # a fixed time, when nothing else can be observed
```

## Let the application say when it is busy

An application you can change can write its state to a file. With `app.ready`, kago waits for that file before the first step, before every input and before every screenshot:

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

`${workdir}` is the scenario's working directory. `quit` creates `busy.quit` when the scenario ends and waits for the application to exit, so it can write coverage data and save its state. Without `quit`, kago closes the windows, waits a second, then sends SIGTERM and SIGKILL, and reports the forced stop.

## Next

- The [spec reference](/reference/) lists every key.
- `kago explain KGO4002` describes a [diagnostic](/diagnostics/) and how to fix it.
- [CI](/ci/) shows how to run specs in GitHub Actions.
- `kago fmt calc.kago.yaml` prints the spec in canonical form.
