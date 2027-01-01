# Waiting for the application

GUI applications draw asynchronously. A step that runs before the window has caught up types into the wrong field or captures the wrong screen. kago waits on its own in three places, and a spec adds waits only where these are not enough.

## Settling

After launch and after every input, kago waits until the window stops changing for `settling.stable_for` (100ms by default), up to `settling.timeout`. A shot is taken from a settled window.

A region that changes on its own never settles: a blinking caret, a clock, a spinner, a video. Mask it for settling, and in the shot so it does not fail the comparison:

<!-- verify: part -->
```yaml
settling:
  masks: [[0, 0, 200, 30]]     # x, y, width, height
steps:
  - type: "hello"
  - shot:
      name: typed
      masks: [[40, 60, 2, 18]] # the caret after the text
```

## Explicit waits

When an input starts something slow, wait for it. `wait` takes exactly one condition:

<!-- verify: part -->
```yaml
steps:
  - key: enter
  - wait:
      screen: loaded           # until the window matches the approved image of shot loaded
  - shot: loaded
  - key: f5
  - wait:
      pixels: unchanged        # until nothing changes for one second
      stable_for: 1s
  - wait:
      file: export.csv         # until the file in the workdir exists and is not empty
  - wait:
      output: "saved \\d+ items" # until the application prints a match
```

`wait: {delay: 500ms}` waits a fixed time. Use it only when nothing can be observed. A delay long enough on your machine is too short on a loaded CI runner.

## Let the application say when it is busy

An application you can change can write its state to a file. With `app.idle`, kago waits for the file before the first step, before every input, resize, shot, remember and same_as, which is more precise than watching pixels:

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

`quit` creates `busy.quit` when the scenario ends and waits for the application to exit, so it can write coverage data and save its state. Without `quit`, kago closes the windows, waits a second, then sends SIGTERM and SIGKILL, and reports the forced stop.

## Changing things underneath the application

`exec` runs a host command in the scenario workdir while the application keeps running. `restart` ends the application the way the scenario end does and starts it again in the same workdir:

<!-- verify: part -->
```yaml
steps:
  - exec: rm photos/owl.png
  - wait:
      pixels: unchanged
  - shot: owl-removed
  - restart: {}
  - shot: after-restart
```

`exec` does not settle. Follow it with a wait or a shot that observes the application's reaction.
