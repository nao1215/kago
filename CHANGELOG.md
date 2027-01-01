# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/)
and this project follows [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.18.0] - 2027-01-02

### Added

- `resize` changes the main window's client size during a scenario and waits for the new layout to settle. Each dimension can grow back up to its launch value.
- `remember` captures a view without an approved image. `same_as` compares the current view with an earlier `remember` or `shot` from the same run, including during `snapshot update`.

### Fixed

- File waits now recover if a notification is missed or another file in the same folder disappears during setup.

## [0.17.1] - 2026-12-31

### Fixed

- On Linux X11 and Wayland, a `\r` in a `type` step presses the enter key, as it already did on Windows and macOS. X11 sent a key that applications ignore, and Wayland pressed a spare key in place of enter.
- On Wayland, a `key` chord with a character outside the US layout, such as `ctrl-é`, keeps its modifiers. kago changed the keymap after it pressed Control, and a Qt application could read é without Control.
- A shot right after input waits for an application that reacts late, up to the step's settling timeout, before it fails with KGO1001. On a slow machine, a shortcut such as `ctrl-a` could fail when the application redrew after the quiet interval ended.

### Changed

- On Wayland, scenarios run about 2% faster on a desktop with 700 processes. After each input kago reads the stat file of every process to find the application's connections, and that read now takes half as long.

## [0.17.0] - 2026-12-29

### Added

- A `clipboard` step puts text, a PNG picture or files on the clipboard, so a spec can test what the application does with a paste. It works on Linux X11 and Wayland, Windows and macOS. On Windows and macOS it replaces what your desktop's clipboard holds.

## [0.16.2] - 2026-12-24

### Fixed

- On Windows, a wait for a file (`app.idle`, `wait: {file}`, `record.until.file`) keeps its timeout while the application writes files. It could hang for good, or fail with "Windows system assumed buffer larger than it is".
- On Windows, a shot no longer fails because the system returned a frame that is white at the top. kago compares each shot with the screen and takes it again when they differ.
- On Windows, a step fails when the application's window has stopped responding. kago waited until the window answered.
- On Windows, using your mouse or keyboard at the moment a scenario ends no longer crashes kago.
- On Linux, an application that quits in a container without an init process counts as stopped. The scenario took up to 3 seconds longer and was reported as a forced stop, or failed when it set `app.quit`.

## [0.16.1] - 2026-12-22

### Fixed

- On Linux, an `exec` step runs with the environment of the application, as documented. It had the display, D-Bus session, locale and time zone of the desktop kago was started from. A command that relied on those now sees kago's private display, `LANG=C.UTF-8` and `TZ=UTC`.
- An `exec` step that exceeds its timeout ends every process the command started. Before, only the command itself was stopped.
- An unset `${env:NAME}` in an `exec` command fails with KGO3004 before the first scenario. The command used to receive the literal text.
- Interrupting kago during an `exec` step is reported as an error of the run, not as a failed command.
- Reports name `exec` and `restart` steps instead of calling them `step`.
- Spec directories with `[`, `]`, `*` or `?` in their path work. `app[wip` stopped the run with a pattern error, and under `[id]` leftover approved images and duplicate scenario names went unnoticed.
- `kago run` finds the specs in a directory given as a symbolic link.
- A `--metrics-out` file that kago would refuse to overwrite is rejected before the scenarios run, not after them.
- Spec and vars files may start with a UTF-8 byte order mark, which Windows PowerShell 5 writes.

## [0.16.0] - 2026-12-21

### Added

- `cmdorctrl` holds Command on macOS and Control on Windows and Linux. Use it in key chords and in `mods` for pointer actions.

### Changed

- A key chord or `mods` list that names the same modifier twice is an error. This rejects `ctrl-ctrl-a`, which was accepted before.

## [0.15.0] - 2026-12-20

### Added

- `kago run --retry-failed stale-frame` retries a scenario once for KGO1001, a shot mismatch with no visible change after input. The report keeps the diagnostic if the retry passes.

### Changed

- Comparing two equal screenshots takes about 0.1 ms instead of 5 ms for a 1280 × 800 frame, with or without masks. On Wayland, a sway window tree that has not changed since the last lookup is no longer parsed again. Trace thumbnails are written with far fewer allocations. The same pixels are judged as before.

## [0.14.0] - 2026-12-19

### Changed

- Debug steps use faster lossless PNG compression, settling stops comparing at the first visible pixel change, and overlapping flight recordings reuse recently encoded frames.
- `--parallel` defaults to half the CPU count, at least 1 and at most 4, instead of the CPU count. On a 16-CPU machine `kago run` started up to 16 compositors, X servers and applications at once, and the software Vulkan driver spread each application's drawing over every CPU, so they slowed each other down. Pass `--parallel N` to choose.

### Fixed

- setup-kago no longer fails when an Ubuntu mirror is slow and its package cache already holds everything. On an exact cache hit for the runner image and package list it now installs from the cached .deb files, checked against the SHA-256 list saved with them, without fetching the apt indexes. A slow archive.ubuntu.com had taken more than 60 seconds for the universe index on each of three attempts. When the cache is older, incomplete or not enough on its own, setup-kago fetches the indexes as before. The cache key starts over at v2, so the first run on each image downloads once.

## [0.13.0] - 2026-12-16

### Added

- `--run REGEXP` keeps only the scenarios whose names match, as `go test -run` selects tests. It works with `kago run` and `kago snapshot update`, so one scenario of a long spec can be fixed or rerun with `--debug-steps` alone.

### Changed

- On Linux, applications start with `LANG=C.UTF-8`, `TZ=UTC`, `GDK_SCALE=1` and `QT_SCALE_FACTOR=1`, and the host's `LANGUAGE` and `LC_*` are not passed on. An image approved on a CI runner failed on a desktop in another language or time zone, because menus, dates and clocks read differently. `app.env` sets any of them again. A spec that relied on the host's locale without setting `LANG`, such as one approved on a Japanese desktop, now runs in English and needs `LANG` in `app.env` or a new approval. macOS and Windows are unchanged.

### Fixed

- On macOS, window discovery no longer fails at once with KGO4005 "does not list window N to accessibility: the window is gone" while the window server still shows the window. kago places the window again until the launch deadline. On GitHub's macOS runners this failed about once per long run, in a different scenario each time.
- On macOS, the latency kago measures for an input starts when its events are posted. It included the window listing and activation before them, and a 300 ms stall of the window server there was reported as the application's.
- A scenario whose last step makes the application quit, such as `key: ctrl-q` with `after_input: false`, passes. It failed with KGO4002 on Linux, where the final memory sample and the frame captured after the step found no process; the report now leaves out `rss_end_bytes` and the frame. An unclean exit still fails.
- kago cleans up on SIGTERM and SIGHUP as on Ctrl-C: it writes the report and removes its `kago-display-*` and `kago-scenario-*` directories, and on macOS closes the application. It died at once before.
- A click outside the client area names the axis, the value and `app.size` in its error: `x 320 is not below app.size [320, 240]`.
- On Wayland, applications get Mesa's software Vulkan driver (lavapipe), as under X11, so they render the same on every machine. Under X11 kago passes every lavapipe manifest, not only the first, which on a host with Mesa for both i686 and x86_64 was the 32-bit one.
- On Wayland, after input kago waits until the application stops using the CPU before settling, at most 2 seconds. GTK 4 with software GL read typed text and drew 190 to 550 ms later, after the 400 ms quiet interval, so a shot could show the frame from before the typing.
- Drags on Wayland and X11 select what a hand drag selects. On Wayland the whole drag arrived in one read and iced took it for a click; on X11 egui did not see a pointer warp as a move of the held button. Each press and move now waits until the application read it, and the release waits until the screen stayed unchanged for 100 ms.
- On Linux, after input that opens a window, kago waits for the window manager to activate it before settling, so a shot no longer comes before the activation repaint.
- After input, settling has one deadline for all its rounds. A window whose activation kept changing passed on a later round with a fresh budget; it now fails at the settling timeout.
- On Windows, deleting a scenario's work directory retries for up to 2 seconds while a file in it is still in use. Other errors, and every error on other systems, return at once.
- On Wayland, a launch whose wait for a first paint ran out its settling timeout no longer fails with "wayland write: i/o timeout".
- Holding 1 MB of application output no longer copies the whole megabyte on every write.

## [0.12.2] - 2026-12-13

### Fixed

- On macOS, a `click` with `times: 2` or more could reach a busy application as separate clicks. Before each further click kago waits for the application to read the one before, and that wait had no limit, so the next press could come after the double-click interval. The wait now ends after 200 ms.

## [0.12.1] - 2026-12-12

### Fixed

- The Windows zips of a release have a GitHub build provenance attestation, as the other archives do. The zips of v0.12.0 have none, so `gh attestation verify` finds nothing for them; checksums.txt, signed with cosign, and the SLSA provenance in multiple.intoto.jsonl cover them all the same.

## [0.12.0] - 2026-12-12

### Added

- The release has binaries for macOS (.tar.gz) and Windows (.zip) on amd64 and arm64, beside the Linux ones. They are not code signed.
- kago runs on a Windows display scaled above 100% and on a macOS HiDPI (Retina) display, which it refused before. Captures hold device pixels, and their approved images go under `__screens__/<platform>-<width>x<height>@<scale>/`, such as `windows-800x600@125` and `macos-800x600@200`; images approved at 100% stay where they are. Coordinates and masks in a spec stay unscaled on both systems: pixels at 100% on Windows, points on macOS.

### Fixed

- On macOS, a run no longer hangs when the window server stops answering. A window list or window image that does not come back by the operation's deadline fails the step, and the abandoned calls take at most four threads. On a CI runner, one window list did not return for 11 minutes, and the run hung until the test timeout.

## [0.11.1] - 2026-12-12

### Fixed

- On Linux and Windows, a step that selected a dialog with `window: active` and closed it returns to the subject when the application hides the dialog instead of destroying it, as Swing does. kago waited for the hidden window until the step failed with KGO4002; macOS already returned.
- On Linux under X11, a key or click that opens a modal dialog no longer fails with KGO4002 when the application waits for the dialog without reading its window's events, as SDL's message box does. A dialog mapped since the input over the window ends the wait for the window's answer, as its answer would.

## [0.11.0] - 2026-12-11

### Added

- On Windows, the flight recording holds a `pointer` event after a click and after every part of a drag: where the pointer is, and whether the left button is down on the system and in the application thread's key state.

### Changed

- `shell: true` chooses its shell as atago does. The `KAGO_SHELL` environment variable of kago itself names a shell by its absolute path, as `ATAGO_SHELL` does for atago; otherwise it is `/bin/sh`, and on Windows `%SystemRoot%\System32\cmd.exe /S /C`, then `COMSPEC`. On Windows, v0.10.0 ran the `sh` it found on the application's PATH, so a spec whose commands need a POSIX shell there now sets `KAGO_SHELL`, for example to `C:\Program Files\Git\bin\bash.exe`. kago no longer takes the shell from the PATH, which the program under test could put first.
- On Windows, the private home also sets `HOMEDRIVE` and `HOMEPATH`, as atago's `sandbox_home` does.

### Fixed

- On Windows, a `shell: true` command keeps its backslashes. Git for Windows' sh globs an argument that holds `?` or `*` and takes a pair of backslashes in it for one, so `printf '\\\\?\\%s'` printed `\?\`; a POSIX shell on Windows now reads the command from `KAGO_SHELL_COMMAND`, and `cmd.exe` receives it as written.
- On Windows, a drag selects in Tk applications such as IDLE: since v0.10.0 it now and then selected nothing. The press and the moves go through one attachment to the application's thread, and the release follows once the application read the moves, so Qt applications still drop what was dragged.
- On macOS, the clicks of a double-click reach the application apart: each further click waits until the application read the one before. Clicks posted 30 ms apart arrived 17 ms apart.
- A recorded input's latency ends at the last change the screen shows. A long gap between the driver's samples, which keeps a frame from settling, moved the end too: on a macOS runner a measurement ran 600 ms past the redraw.

## [0.10.0] - 2026-12-11

### Changed

- On Windows, an application starts with `USERPROFILE`, `APPDATA` and `LOCALAPPDATA` pointing into the scenario workdir (`home`, `home/AppData/Roaming`, `home/AppData/Local`), as `HOME` and the XDG directories already do, unless `app.env` sets them. Windows programs, Python's `expanduser` among them, read their settings there, so they read and wrote the user's own profile. Linux and macOS are unchanged.
- When kago cannot find the application's window at launch, its error quotes the last 500 bytes of the application's output instead of all of it, which could be a megabyte.
- An `app.idle` or `wait.file` that times out quotes the end of the file's value, cut on a whole character, as a timed-out `wait.screen` does. It quoted the first 256 bytes, which could split a multibyte character.

### Fixed

- On Windows, `app.command` and `exec` with `shell: true` run the `sh` on the application's PATH, such as Git for Windows' on the GitHub runners. They ran `/bin/sh`, which Windows does not have, so every such spec failed to start. When the shell is not found, the error says to put a POSIX sh on the application's PATH.
- On Windows, input reaches a window whose modal dialog is open. The window is disabled and Windows keeps the dialog in front, so kago waited for the window to come to the foreground until the step failed with KGO4002; it now sends the input, which the dialog receives as a person's would.
- On Windows, a drag waits for the application to read the press and every move before the next part. Applications that drag with OLE, such as Qt's, dropped what was dragged only at the next click.
- On Windows, a path key such as `app.cwd` may name an environment variable (`${env:DEMO}`). Loading the spec failed with KGO2002, since the reference's colon is not allowed in a Windows path.
- On macOS, kago finds a sheet, such as the dialog Tk shows for its window, and does not set a size a window already has: a window that cannot be resized refused even that, and the launch failed with KGO4005.
- On macOS, a capture taken while a window changed its size, as a dialog does while it zooms open, is taken again instead of failing.

## [0.9.0] - 2026-12-10

### Added

- Every scenario leaves the application's standard output and error in `.kago/<scenario>/application.log`, whether it passed or failed, with a line where each step started and its time on the flight recording's clock (`--- kago: step 3 at 1234ms ---`).
- A `wait.screen` that times out says how close it came, as the smallest share of changed pixels among the captures of the approved size, and what the application last said: the value of the `app.idle` file and the end of its output.

### Fixed

- On macOS, kago waits for an application that is busy on its main thread when it places the window at launch, instead of failing with KGO4005. Setting the window's position and size answered kAXErrorCannotComplete (-25204) while the application could not answer yet, as rosier does while it loads its library once its window is up, and kago stopped at the first such answer; it now asks again until the launch timeout and names the last answer if that runs out.

## [0.8.0] - 2026-12-10

### Added

- A `burst` step sends several inputs back to back: kago waits for `app.idle` once before the first, sends the others without settling between them, and settles once after the last, so a spec can test what an application does when input arrives faster than it draws, as when a key is held down. A burst holds only key, type, click, move, drag and wheel inputs.
- An Agent Skill for coding agents under `skills/kago`: how to write a spec, approve and review its screenshots, wait for the application, and read a failure, from the exit code to the flight recording. Its specs load and its commands run in the unit tests. Copy it to `~/.claude/skills/kago` (Claude Code) or `~/.codex/skills/kago` (Codex).

### Fixed

- The end of an application's output quoted by a failed `wait: {output: ...}` and of a command's output quoted by a failed `exec` starts on a whole character. Cutting by bytes could split a multibyte character, which the message then showed as `\x` escapes.

## [0.7.1] - 2026-12-10

### Added

- The spec reference and the diagnostics page on the website show, for every key in each place and every code, the kago release that introduced it (Since); "unreleased" marks one merged to main but not yet released.

### Fixed

- On macOS, every move of a drag reaches the application as an event of its own, and after an input kago waits until the application has read it. A drag was sent in one go, and macOS joined the moves an application busy with the press had not read into one move to the end of the drag; an application whose element at that end blocks the pointer, such as rosier's filmstrip, saw the press and no motion. The wait for an input to be read now takes two answers from the application, since the first could come before the input was read.

## [0.7.0] - 2026-12-10

### Added

- An `exec` step runs a command on the host while the application keeps running: `exec: rm library/a.jpg`, or `exec: {command: ..., shell: true, timeout: 5s}`. It runs in the scenario workdir with the application's environment, so a helper finds the application's files. A non-zero status, or a command that outlives its timeout (10s by default), fails the step and quotes the end of the output. The step does not settle; a later wait or shot sees the application's reaction.
- A `restart: {}` step ends the application as the end of the scenario does (`app.quit`, or the close request and the signals) and starts it again in the same workdir. It removes the files of `app.quit` and `app.idle` before the start and waits as for the first launch.
- `wait: {output: <regexp>}` waits until the application's standard output and error, written since the scenario started, match a Go regular expression (5s by default). A timeout quotes the end of the output.

### Changed

- `kago fmt` prints a list of numbers or coordinates on one line (`size: [320, 240]`, `click: [640, "${top} + 12"]`, each mask row); lists of text stay one item per line.
- `version: 1` is read as `"1"`, as atago reads it; the JSON Schema accepts both.
- A value of the wrong form names its key and the form it takes: `click: {at: [1, 2]}` reports `click: expected [x, y]` and `wait: 1s` lists the keys a wait takes, where the message said only `expected sequence` or `expected Wait mapping`.
- An unknown key at most two edits from a known one gets `did you mean "click"?`. A step with two actions names both, and a step with none lists the actions.
- An invalid name lists the characters a name takes, and a missing `app.size` shows `size: [1280, 800]`.

### Fixed

- A short form's `${...}` references are checked while parsing, as the mapping form's are.
- On macOS, settling no longer ends in the middle of an animation that alternates between two frames: two captures could show the same frame with a change and its reversal between them, and the shot then showed a frame of the animation. Without masks, a change the driver's samples saw between two captures now starts the stable time again.
- On macOS, a wheel of several notches reaches the application as that many events. macOS could join two notches the application had not read yet into one, so an application that counts events, such as one that zooms a step per event, saw fewer notches than the spec sent.

## [0.6.0] - 2026-12-09

### Added

- Retries and repeats for flaky scenarios, with atago's meaning. `kago run --retry-failed N` runs a failed scenario up to N more times, each on a fresh display; one that then passes is flaky. `--repeat N` runs every scenario N times; one that failed some runs and passed others is flaky, and one that failed every run stays failed. A flaky scenario fails the run unless `--allow-flaky`.
  - The trace directory of every run but the last moves to `<scenario>.attempt-N` in the artifacts directory, so the failure a retry recovered from keeps its frames and flight recording.
  - Every report shows flaky scenarios: `f` among the progress markers and a FLAKY block on the console, status `flaky` in json, `<failure>` or, with `--allow-flaky`, `<flakyFailure>` in junit, `::error` or `::warning` in gha, and `not ok` or `ok ... # flaky` in tap.
  - `kago snapshot update` refuses both options, since it approves what one run captures.

### Changed

- The driver state written by `--debug-steps` and the flight recording uses the same keys on every system: the application's processes are `processes` (before: `job_processes` on Windows, `group_processes` on macOS, none on Linux), and the Wayland driver adds `active_window`, `captured_window` and `capture_rule`, the macOS driver `input_focus`.

### Fixed

- `kago fmt --help` and `kago snapshot --help` print the help and exit 0, as `-h` does; before, they failed with KGO3002 and KGO3001.
- Options may follow the paths: `kago run specs --report json` reads `--report` as an option instead of a path that cannot be accessed. `--` still ends the options, and `kago fmt` rejects an unknown option instead of reading it as a path.
- The help says that macOS, like Windows, runs one scenario at a time.

## [0.5.0] - 2026-12-09

### Added

- A macOS driver. On macOS, `kago run` and `kago snapshot update` drive the application on the logged-in desktop with real keyboard and mouse input, as the Windows driver does, and call the system frameworks directly (Accessibility, Core Graphics, AppKit) without a helper process or script.
  - Approved images are under `__screens__/macos-<width>x<height>/`, and `vars` takes `macos` as a display.
  - The desktop is shared, so a run uses one scenario at a time; `--parallel` above 1 is refused. Keyboard or mouse input that kago did not send stops the scenario with KGO4006.
  - kago needs three permissions for the program that starts it (the terminal, the IDE or the CI agent): Accessibility, Screen & System Audio Recording, and Automation for System Events. It checks them before it launches the application and names the missing ones with the new KGO4007.
  - The main display must be at scale 1 (no HiDPI mode), and the window with its title bar must fit it: macOS keeps windows on the screen. On a GitHub-hosted macOS runner, whose display starts at 1024x768, set a larger mode before the run.
- A flight recording for every failed step. kago keeps the driver calls of the last steps (input sent, delivered and read, captures, window selection), every change the driver reported and every captured frame that differed from the one before, and writes them for a failed step to `<scenario>/NNN-flight/`: `timeline.jsonl`, the frames at full size, `index.html` listing both in time order, and the driver's state. report.html links it as "Flight recording". With `--debug-steps` every step writes one. Typed text is recorded by its length only.

### Changed

- On Linux under X11, the application starts with the pointer in the bottom-right corner of the display instead of its centre, where the X server puts it. An application drew a hover under the centre until the first pointer input, and once kept it past that input. Approved images taken before the first pointer input can differ: VS Code, for example, no longer shows the editor's scrollbar, which it shows while the pointer is over the editor.
- With `--debug-steps`, the driver state of the X11 and Wayland drivers holds the end of the display server's output, also when the display no longer answers.

### Fixed

- Under `--display wayland`, `key: question`, `plus`, `less` and `greater` hold shift, as under X11; a `wheel` of several notches sends one pointer frame per notch, so gpui applications scroll or zoom by each notch instead of once; and a click on a window the pointer was not over reaches it with a motion first, so toolkits that hover on motion only, such as gpui, show the hover state.
- On Windows, a window could end up away from where kago placed it: kago corrected the frame of a window whose placement had not landed yet, and the correction landed after the placement. It now corrects only after its placement landed.
- On Linux under X11, a run whose Xwayland crashed names the crash, such as `the display server crashed: Xwayland: Caught signal 11 (Segmentation fault)`, instead of failing with a bare `EOF`.

## [0.4.0] - 2026-12-09

### Added

- A Windows driver. On Windows, `kago run` and `kago snapshot update` drive the application on the interactive desktop with real keyboard and mouse input (`SendInput`), capture each window with `PrintWindow`, and own the application's processes in a job object. Build kago with `go install`; the release page still has Linux binaries only.
  - Approved images are under `__screens__/windows-<width>x<height>/`.
  - The desktop is shared, so a run uses one scenario at a time; `--parallel` above 1 is refused with the reason. Run specs in parallel as separate CI jobs instead.
  - Keyboard or mouse input that kago did not send stops the scenario with the new KGO4006, after kago releases the keys and buttons it held. An elevated kago can keep the keyboard and mouse away from every application during the run with `--block-input`.
  - The window must be at 100% scale (96 DPI); another scale is refused.
- Coordinates that differ by display. The new top-level `vars` maps names to an integer, the same on every display, or to integers by display (`x11`, `wayland`, `windows`), and `vars_from` names a file of the same mapping, resolved beside the spec, so several specs share one definition. Every value of `click`, `move`, `drag`, `wheel` and `masks` may be a string of integers and `${name}` vars joined by `+` and `-`, such as `click: [640, "${top} + 12"]`; plain integers work as before.
  - Loading checks the expression syntax and that every name is defined, and names the defined vars otherwise. `kago run` and `kago snapshot update` evaluate every expression for the display they drive before any scenario starts, and fail with KGO2002, naming the file, line, var and display, when a var has no value for that display or a value moves a coordinate out of range.
  - `kago fmt` and `kago fmt --resolved` write `vars`, `vars_from` and the expressions back as written. A var named in text such as `type` or `app.command` is still rejected, now with a message that vars are integers for coordinates and do not expand in text.

### Fixed

- On Linux under X11, a window that never appeared on the private display no longer fails the run with `not active and focused`. Xwayland can send a window's first frame before labwc has matched it to the X11 window, and wlroots 0.19.2 then never shows the window. kago mapped such a window again only once and gave up when that attempt lost the same race; it now maps it again up to four times, one second apart.
- An application that exits cleanly before its window appears is reported with `exit status 0` instead of `%!w(<nil>)`.

## [0.3.0] - 2026-12-08

### Added

- A native Wayland driver. `kago run --display wayland` and `kago snapshot update --display wayland` start a private headless sway with one output of the scenario size, keep every window floating and undecorated, and drive the application as a native Wayland client through a virtual pointer and keyboard. `--display x11`, X11 applications under labwc and Xwayland, stays the default.
  - Approved images for this driver are under `__screens__/linux-wayland-<width>x<height>/`, beside the X11 ones under `linux-x11-<width>x<height>/`.
  - It needs sway (`sudo apt install sway`); without it the run fails with KGO4004 and names the package. The .deb package does not install sway.
  - As under X11, every window on the private display is the application's, `window: active` selects the focused window, text outside the US layout is typed, and the application cannot rearrange its windows behind kago: `SWAYSOCK` and `I3SOCK` are removed from its environment, also when `app.env` sets them. `--debug-steps` records the addressed window, the focused window and where kago put the pointer.
  - Known limits: an application whose minimum size is larger than `app.size` fails with KGO4005 only after `app.timeout`, without its minimum size; sway gives a window that is shown again a new identity, so a window that opens while the main window is hidden becomes the scenario's window; and kago can tell that the application has read a key but not that it has handled it, so it does not wait for a key the application handles slowly after reading it.

### Changed

- Breaking: `app.idle`, `wait.file` and a record's `until.file` hold only on a regular file: a non-empty one, or one that equals `equals`. A symbolic link, a directory or a FIFO at the path does not hold and is not opened; the wait goes on, and its timeout names what is there, such as `<directory, not a regular file>`. Before, a symbolic link was followed, so a link to a file that held counted, and a directory or a FIFO failed the wait at once. This matches `services[].ready.file` of atago v0.33.0, and undoes the change in 0.2.0 that let a relative symbolic link in the workdir hold.
- KGO3003, KGO4004 and KGO4005 no longer name labwc and Xwayland or X11 window hints, since they apply to both drivers; the error of a run still names the missing programs and the apt command for the `--display` in use.
- Development: CI runs the CLI contract specs with the latest atago instead of v0.32.1. New or extended hygiene rules: test names in CamelCase (K006), shared spec, engine and diagnostic text that names no driver's display stack (K033), one stop and exit path for both Linux drivers (K034), and a warning for two shots around an input whose approved images are the same (K035).

### Fixed

- On Linux, the presses of a `click` with `times` reach the X server 30 ms apart however slowly the machine answers. kago waited for the server to acknowledge each press and release before sending the next press, so on a loaded machine the presses could drift beyond the toolkit's double-click interval and a double-click in a Swing text field only placed the caret.

## [0.2.0] - 2026-12-08

### Changed

- The spec language changes in four places, and specs written for v0.1 must be migrated; a removed key fails to load with a message naming its replacement.
  - Waits have one grammar: a wait selects `delay`, `pixels: unchanged`, `screen` or `file`, and `stable_for` only says how long `pixels`, `screen` or `file` must hold. `wait: {screen: X, stable_for: D}` is accepted now. A `pixels` wait without `stable_for` holds for `settling.stable_for`. A step's `stable_for` is rejected when settling after its input is off, also when `after_input: false` is inherited from `settling`.
  - `wait.screen: X` compares with the masks and threshold of the `shot: X` of the same scenario and takes no masks of its own; a `wait.screen` that names no shot of its scenario is rejected. Under `kago snapshot update`, until that shot approves the image in the run, the wait waits for the screen to settle with settling's masks plus the shot's, for its `stable_for` or else `settling.stable_for`.
  - `app.ready` is `app.idle`. A measurement is bound to its input: `record: NAME` on the input measures through its automatic settling, and `record: {name: NAME, until: CONDITION}` ends at the condition, a `file`, `screen` or `pixels` wait; the next step no longer completes a measurement. `rss_growth` takes `record` and `lte`.
  - A scenario's `app.env` merges over the suite's name by name; `fixtures` and `masks` still replace the whole list. A scenario writes `idle: false` or `quit: false` to remove the suite's `app.idle` or `app.quit`.
  - `kago fmt --resolved` prints each scenario with its merged `app` and `settling` and the defaults written out, including the private `HOME` and XDG directories.

  | v0.1 | v0.2 |
  |---|---|
  | `app: {ready: {...}}` | `app: {idle: {...}}` |
  | `wait: {stable_for: D}` | `wait: {pixels: unchanged, stable_for: D}` |
  | `wait: {screen: X, masks: [...]}` | `wait: {screen: X}`, the masks on `shot: X` |
  | `- {key: K, measure: N}` | `- {key: K, record: N}` |
  | `- {key: K, measure: N}` followed by `- wait: W` | `- {key: K, record: {name: N, until: W}}` |
  | `rss_growth: {measure: N, at_most: R}` | `rss_growth: {record: N, lte: R}` |
  | scenario `app.env` replaced the suite's map | merged name by name; repeat a key to change it |
  | no way to drop the suite's `ready` or `quit` | scenario `app: {idle: false, quit: false}` |

- Each scenario gets a private environment by default: `HOME` is `${workdir}/home`, and `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_CACHE_HOME` and `XDG_STATE_HOME` are `.config`, `.local/share`, `.cache` and `.local/state` under it; kago creates these directories before it writes the fixtures, so a fixture such as `home/.config/app/settings.ini` seeds a setting. `DBUS_SESSION_BUS_ADDRESS` is no longer inherited. Before, the application inherited the user's home, XDG directories and session bus: a single-instance application could hand its launch to an instance on the user's desktop, so no window appeared on kago's display, and applications read and changed the user's settings and shared them between parallel scenarios. A key set in `app.env` still wins; set `HOME` or `DBUS_SESSION_BUS_ADDRESS` there to use the host's.

### Fixed

- When `app.command` no longer tokenizes after its `${env:...}` references are expanded, for example because a secret value holds a quote, the error quotes the command as written in the spec; it quoted the expanded command before, so the value appeared in the console, `report.json` and GitHub Actions annotations.
- `--metrics-out` replaces or removes an existing file only when it is empty or holds `himorime-metrics/1` metrics; for any other file, such as a spec passed as the output by mistake, the run ends with `KGO5001` and "is not a himorime-metrics/1 file" and the file is kept. Before, a run without measurements deleted the file, and a run with measurements overwrote it.
- A `record` name that only begins with the same letters as its scenario's name, such as `zoom-in` in the scenario `zoom` or `scroll` in `s`, is accepted. Loading rejected it with `must not start with its scenario name` before; only the scenario name itself, or the name followed by a dot, is rejected, because metric names already start with it.
- When closing the display or removing the scenario workdir fails, the scenario's error keeps its first failure, with its diagnostic code and its exit code, and adds each cleanup failure on a line that starts with `cleanup:`; a passing scenario whose cleanup fails reports `KGO4002:` with the cleanup error. Before, a failed shot comparison became an execution error with exit code 4, a `KGO4003` error was reported as `KGO4002: KGO4003: ...`, and a passing scenario's message began with an empty line or with `; cleanup:`, so JUnit, GitHub Actions and TAP showed only `KGO4002:`.
- `kago snapshot update` approves a scenario that waits with `wait.screen` for an image a later `shot` of the same scenario approves: until that shot has run, the wait waits for the screen to settle, with the wait's `stable_for` (or settling's) and the masks of settling and of the shot, instead of matching the approved image. Before, the wait failed with "no such file or directory" when the image was not approved yet, and timed out against the old image when the screen had changed, so the scenario could not be approved. A `wait.screen` for an image this run already approved still matches the approved image.
- Stopping the application or the display no longer waits for a process that left the application's process group, for example with `setsid`, and still holds the application's standard output or error open; kago stopped there for good before.
- When the X server does not answer a request, for example while an application holds a server grab, the operation fails about 2 seconds after `app.timeout` with "the X11 display did not answer within the operation timeout", and kago ends the display session; the run waited for good before, also during cleanup.
- When the launched command is a launcher that exits after starting the application in its process group, kago waits for that application during the close request or `app.quit` grace and reports the SIGTERM or SIGKILL it had to send; it killed the application at once and reported a clean exit before. A process that leaves the process group, for example with `setsid`, is neither waited for nor signaled.
- `app.idle`, `wait.file` and a fixture's `from` refuse a path that is not a regular file, such as a FIFO, with "is not a regular file"; a FIFO with no writer blocked the run for good before. `app.idle` and `wait.file` also refuse a file larger than 1 MiB.
- An application window that is reparented into a wrapper the application maps later, as Tk does, stays the subject while kago waits for the wrapper; kago chose another of the application's windows before and kept it for the rest of the run.
- `window: active` selects the active window while the application has hidden its main window, for example behind a wizard; the step timed out waiting for the hidden window before.
- A window that reuses the X11 id of a destroyed window is watched for changes, sized and mapped again like a new window; kago treated it as the destroyed window, so a `wait.screen` could miss its repaint.
- After input to a dialog that another process of the application owns, such as a helper's dialog in front of the main window, settling waits until that process has read the input; it waited for the main window only and could take the shot before the dialog changed.
- Unrelated `_NET_WM_PING` replies, for example from another client, no longer make kago drop the application's reply and fail with "did not answer _NET_WM_PING".
- When a click or drag fails because the press is not acknowledged in time, kago still releases the mouse button; it stayed pressed for the rest of the run before.
- Keys and modifiers held during an input are released by the keys that were pressed, also when the application changes the keyboard mapping meanwhile; another key was released before and the pressed key stayed down.
- A popup with a nonrectangular X SHAPE region, such as rounded corners, is captured with the windows below showing outside its shape, and a change of the shape alone counts as a change for settling; the screenshot covered those parts with the popup's rectangle before.
- A capture waits for the repaint kago requests after the window manager removes a window's border, and stopping the session waits for it too; a capture could show the window black before the repaint, or the repaint could fail a later step.
- A scenario's `app.window_title: ""`, `app.cwd: ""` or `app.command: ""` replaces the suite's value, and `kago fmt` keeps it; the empty value was ignored before, so the suite's title filter or working directory stayed in effect. An empty command is reported as missing.
- A scenario that overrides only `app.command` under a suite with `shell: true` may use `${NAME}` references the shell expands; loading rejected them as unknown kago variables before. A scenario's `shell: false` now has the inherited command checked, with the error on the command's line.
- Fixtures, the `app.quit` file, `app.idle` and `wait.file` read and write the scenario workdir through a rooted directory handle, so a symbolic link the application creates there, such as `${workdir}/out` pointing to another directory, no longer leads kago to read or replace files outside the workdir; the scenario fails with "escapes the scenario workdir through a symbolic link". Only relative links that stay inside the workdir are followed.
- `kago run` and `kago snapshot update` refuse (KGO3001) an `--artifacts-dir` that is a spec's directory, a symbolic link to it, or a directory inside its `__screens__`, before any scenario starts. The captured copy of each shot went to the same path as its approved image, so an ordinary run replaced the approved images with its captures, compared each capture with itself and passed, and created missing approved images without `snapshot update`.
- When the launched process crashes or exits with a nonzero status and kago then has to signal a process it left in its process group, the scenario fails with "the application was killed by SIGSEGV after WM_DELETE_WINDOW" or "exited with status N"; the crash was dropped before and the scenario passed with only the forced-stop note.
- In `kago snapshot update`, a `wait.screen` whose image a later shot approves waits, within its timeout, until the application has read input sent with `after_input: false` before it waits for the screen to settle; it could settle on the screen from before the input, and the shot approved it.
- The check that two spec files of one directory do not define the same scenario name also reads a name written as a block scalar, such as `name: |-` on one line and the name on the next, and also covers a spec file passed by a name that does not end in `.kago.yaml` or `.kago.yml`; both escaped the check before.
- A sibling spec file, the `--metrics-out` file, an approved image or a selected spec that is a FIFO no longer blocks the run: a sibling is skipped, and the others fail with "is not a regular file".
- When typing a string with more distinct non-ASCII characters than there are spare keycodes, kago reuses a keycode only after the window that received the typed keys, such as a helper process's dialog, has read them; it waited for the main window only, and a slow dialog could receive wrong characters.
- After the scenario's window, the window chosen with `window: active`, or the window that received the last input is destroyed, kago finds the window again through `app.window_title` and its other rules; a new window that reused the destroyed window's X11 id was taken for it before, and could be resized, captured or sent input.
- `app.idle` and `wait.file` on a relative symbolic link that stays in the scenario workdir, such as `ready` pointing to `state/ready`, see a write to the link's target; the wait timed out before although the file held the expected text.
- A step whose input hides the scenario's main window, such as a key that opens a wizard in its place, records its trace without that window's frame and the next `window: active` step runs; the step waited for the hidden window until `app.timeout` before, also with `after_input: false`. Shots still wait for their window.
- A capture waits for every border repaint that starts while it waits, not only for the one pending when it started, so it no longer captures a window shown black after the window manager removed its border.
- A bare `app.command` is looked up on the `PATH` the application starts with, so `app.env: {PATH: '${specdir}/bin:${env:PATH}'}` launches `${specdir}/bin`'s build; kago looked it up on its own `PATH` before and could launch an older installed binary, or report it missing.
- `equals: ""` in `app.idle` or `wait.file` waits until the file is empty; it accepted any non-empty content before, the same as leaving `equals` out, so it passed while the application was busy and timed out once it was done.
- A pointer step with `window: active` is no longer checked against `app.size` when the spec is loaded, so a click on a dialog larger than the main window is accepted; the driver checks the coordinates against the selected window when the step runs and names both in its error.
- An unset `${env:NAME}` in an `app.command` with `shell: true` is reported (KGO3004, exit 3) before any scenario starts; it was found only when that scenario launched, after other scenarios had run, and the run exited with 4.
- A screenshot, approved image or trace image that cannot be written fails the scenario with KGO5001 and `kago run` exits with 5; it was reported as KGO4002 with exit 4, and `kago explain` pointed at the application instead of the output directory.

## [0.1.1] - 2026-12-08

### Changed

- The minimum Go version for building from source is 1.26.9, the first 1.26 patch release without standard-library vulnerabilities that govulncheck finds reachable from kago.
- Release archives and the .deb package include the Go standard library's license under `THIRD_PARTY_LICENSES/go/LICENSE`.

### Fixed

- `kago help`, `kago version`, `kago explain`, and `kago run` and `kago snapshot update` with the console report exit 5 with KGO5001 on stderr when standard output cannot be written (for example `> /dev/full`); they exited 0 before.
- `kago run` reports a signal it failed to send to the application's or the display's process group while stopping them as an execution error (exit 4, KGO4002); the failure was ignored before.
- A shot, input or `wait.file` after an input step with `after_input: false` waits until the application has read that input before it reads `app.ready` or the file; it could accept the value written before the input and capture the frame from before it.
- A measured input waits for its first visible change, or the first write of its `wait.file`, until the timeout; it failed with "no visible change after input" after one quiet interval, or at once when the file already held the expected value.
- `wait.screen` keeps waiting while the capture has another size than the approved image, as a window that is still resizing; it failed at once with "baseline size differs from captured size". On timeout it names both sizes.
- `kago run` and `kago snapshot update` refuse (KGO2002, with both files and lines) a scenario name that another `*.kago.yaml` or `*.kago.yml` file in the same directory also defines, whether or not that file was selected. Such scenarios shared one directory of approved images, so one spec compared with the other's images, overwrote them on approval and deleted the ones it did not take.
- A scenario fails when the application, asked to quit by `app.quit` or by the close request, exits with a nonzero status or is ended by a signal kago did not send; the report says what happened, such as "the application exited with status 1 after kago created the quit file ..." or "the application was killed by SIGSEGV after WM_DELETE_WINDOW". It passed before.

## [0.1.0] - 2026-12-07

Initial release.

- Specs are YAML files named `*.kago.yaml` or `*.kago.yml` (spec `version: "1"`). A spec launches an application at a fixed window size, sends keys, text, clicks, pointer moves, drags and wheel scrolls, and takes screenshots (`shot`) that are compared with approved PNG images. `schema/kago.schema.json` is the JSON Schema for editors.
- Commands: `kago run` compares the screenshots, `kago snapshot update` approves them, `kago fmt` prints specs in canonical form, and `kago explain CODE` describes a diagnostic and its fix.
- `kago run --report` writes `console`, `json`, `junit`, `gha` or `tap`. Every run also writes an HTML trace to `.kago/report.html` with the approved image, the actual one and their difference.
- `app.ready` waits on a file the application writes before input and screenshots, and `app.quit` asks the application to exit by creating a file.
- `measure` records input latency and resident memory, and `kago run --metrics-out FILE` writes them in the format himorime compares between commits.
- Runs on Linux only: X11 applications under a headless labwc and Xwayland. kago builds on macOS and Windows, but `kago run` stops there with KGO3003.
- Release archives for Linux amd64 and arm64 and a .deb package, with a cosign-signed `checksums.txt`, an SPDX SBOM per archive and SLSA build provenance.

[Unreleased]: https://github.com/nao1215/kago/compare/v0.18.0...HEAD
[0.18.0]: https://github.com/nao1215/kago/compare/v0.17.1...v0.18.0
[0.17.1]: https://github.com/nao1215/kago/compare/v0.17.0...v0.17.1
[0.17.0]: https://github.com/nao1215/kago/compare/v0.16.2...v0.17.0
[0.16.2]: https://github.com/nao1215/kago/compare/v0.16.1...v0.16.2
[0.16.1]: https://github.com/nao1215/kago/compare/v0.16.0...v0.16.1
[0.16.0]: https://github.com/nao1215/kago/compare/v0.15.0...v0.16.0
[0.15.0]: https://github.com/nao1215/kago/compare/v0.14.0...v0.15.0
[0.14.0]: https://github.com/nao1215/kago/compare/v0.13.0...v0.14.0
[0.13.0]: https://github.com/nao1215/kago/compare/v0.12.2...v0.13.0
[0.12.2]: https://github.com/nao1215/kago/compare/v0.12.1...v0.12.2
[0.12.1]: https://github.com/nao1215/kago/compare/v0.12.0...v0.12.1
[0.12.0]: https://github.com/nao1215/kago/compare/v0.11.1...v0.12.0
[0.11.1]: https://github.com/nao1215/kago/compare/v0.11.0...v0.11.1
[0.11.0]: https://github.com/nao1215/kago/compare/v0.10.0...v0.11.0
[0.10.0]: https://github.com/nao1215/kago/compare/v0.9.0...v0.10.0
[0.9.0]: https://github.com/nao1215/kago/compare/v0.8.0...v0.9.0
[0.8.0]: https://github.com/nao1215/kago/compare/v0.7.1...v0.8.0
[0.7.1]: https://github.com/nao1215/kago/compare/v0.7.0...v0.7.1
[0.7.0]: https://github.com/nao1215/kago/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/nao1215/kago/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/nao1215/kago/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/nao1215/kago/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/nao1215/kago/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/nao1215/kago/compare/v0.1.1...v0.2.0
[0.1.1]: https://github.com/nao1215/kago/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/nao1215/kago/releases/tag/v0.1.0
