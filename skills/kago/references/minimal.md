# A spec, step by step

Every key is in the reference: https://nao1215.github.io/kago/reference/. The JSON Schema for editor completion is https://raw.githubusercontent.com/nao1215/kago/main/schema/kago.schema.json.

## The smallest spec

<!-- verify: spec -->
```yaml
version: "1"
app:
  command: gnome-calculator
  size: [720, 720]
scenarios:
  - name: starts
    steps:
      - shot: start
```

- `app.command` is split into words with shell quoting and run directly. Set `app.shell: true` for pipes or redirects.
- `app.size` is the window's content size in logical pixels. kago resizes the window to it, and the approved images are kept per size, under `__screens__/<platform>-<width>x<height>/`.
- A scenario's `app` overrides the spec's key by key, so a scenario can add an `env` value or a different `command`.
- A `shot` name is the file name of its approved image. Use names that say what the screen shows.

## Input

<!-- verify: part -->
```yaml
steps:
  - key: cmdorctrl-a        # select all
  - type: "hello"           # literal text
  - click: [120, 40]        # a position inside the window
  - click: [120, 40]
    button: right
  - click: [120, 40]
    times: 2                # a double click
  - click: [120, 40]
    mods: [cmdorctrl]       # held while clicking
  - drag: [10, 10, 200, 10] # from x1,y1 to x2,y2
  - wheel: [300, 200, -3]   # x, y and signed wheel notches
  - move: [640, 400]
  - repeat:
      count: 5
      steps:
        - key: down
```

Use `cmdorctrl` for Command (`super`) on macOS and Control (`ctrl`) on Windows and Linux. Join modifiers to a key with `-`, as in `cmdorctrl-shift-n`. For a click, move, drag or wheel, put them in `mods`. Each physical modifier can appear only once.

A `clipboard` step puts something on the clipboard, as a copy in another application does. A later key pastes it:

<!-- verify: none: the picture is an example and not in the repository -->
```yaml
steps:
  - clipboard: {image: owl.png} # a PNG beside the spec, as "Copy image" in a browser
  - key: cmdorctrl-v
  - clipboard: {files: [photos/owl.png]} # files in the workdir, as copied in a file manager
  - key: cmdorctrl-v
  - clipboard: {text: hello}
  - key: cmdorctrl-v
```

On Linux each scenario has its own clipboard. On Windows and macOS it is the clipboard of your desktop, and what it held is lost.

kago settles after every input. To send inputs faster than the application draws, as a held key does, put them in a `burst`: kago waits for `app.idle` once, sends them back to back, and settles once after the last. A burst holds only `key`, `type`, `click`, `move`, `drag` and `wheel` inputs.

<!-- verify: part -->
```yaml
steps:
  - burst:
      - key: down
      - key: down
      - key: enter
  - shot: third-item-opened
```

Positions are window coordinates, in pixels from the top-left corner of the window's content. Read the position from a shot of the current layout, accounting for the display scale.

## Resize and compare views

Use `resize: [420, 620]` to change the subject's client size in logical pixels. Each dimension must fit inside `app.size`. The step waits for the new size and for settling. A restart restores the original size. Keep subject inputs inside the current size, including on later iterations of a repeat.

To check that a view returns intact, capture it with `remember`, verify the intermediate screen, then use `same_as`.

<!-- verify: part -->
```yaml
steps:
  - remember: list
  - key: enter
  - shot: preview
  - key: esc
  - same_as: list
```

`same_as` uses the latest actual capture from an earlier `remember` or `shot` in this scenario attempt. They share a namespace and accept the same masks and thresholds. Only a `shot` creates an approved image or supplies `wait.screen`.

## Files the application reads

Each scenario runs in its own empty working directory. `app.fixtures` writes files into it before launch, from inline text or from a file beside the spec. `${workdir}` is the scenario's working directory and `${specdir}` the spec's directory.

<!-- verify: part -->
```yaml
app:
  command: myeditor ${workdir}/notes.txt
  fixtures:
    - path: notes.txt
      content: "first line\n"
    - path: home/.config/myeditor/settings.ini
      content: |
        [view]
        grid=true
```

A binary file such as an image is copied with `from:` instead of `content:`, a path relative to the spec's directory: `{path: photos/owl.png, from: testdata/owl.png}`. The file must exist when the spec loads.

`HOME` is `${workdir}/home`, and the XDG directories point inside it, so the application starts with no saved settings unless a fixture writes them.

## Positions that differ by display

kago drives X11 (the default on Linux), native Wayland (`--display wayland`), Windows and macOS. The same content can sit at another position on another display, for example because sway draws the title bar that the application draws itself under X11. Define the offset once in `vars` and use it in `click`, `move`, `drag`, `wheel` and `masks`:

<!-- verify: part -->
```yaml
vars:
  top: {x11: 36, wayland: 0, windows: 0, macos: 0}   # a value per display
  gap: 12                                             # the same value everywhere
steps:
  - click: [640, "${top} + 12"]
  - shot:
      name: toolbar
      masks: [[0, "${top}", 200, "${gap}"]]
```

`kago run` evaluates every expression for the display it drives before the first scenario starts, and stops when a var has no value for that display. Several specs can share their vars with `vars_from: displays.kago-vars.yaml`. Vars do not expand in text such as `type` or `app.command`.

Each display keeps its own approved images (`linux-x11-*`, `linux-wayland-*`, `windows-*`, `macos-*`). Approve them on the display, and in the environment, where they are compared.

## Another window

Input, waits and shots go to the window kago launched. A dialog or a menu that opens as its own window is reached with `window: active` on the step:

<!-- verify: part -->
```yaml
steps:
  - key: ctrl-o
  - shot:
      name: open-dialog
    window: active
  - key: esc
    window: active
```
