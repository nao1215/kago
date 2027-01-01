---
name: kago
description: Write, fix, or debug screenshot regression tests for a desktop GUI application with kago, whose tests are *.kago.yaml specs. Use it when you add or change a kago spec, read a failing kago run, or approve new screenshots.
---

# Testing a GUI application with kago

kago launches a real desktop application, sends keys, text, clicks, drags and wheel scrolls, and compares the window with approved screenshots. A test is a YAML spec named `*.kago.yaml`. You write YAML, not test code. On Linux every scenario gets its own headless compositor, so a run never touches your desktop.

## The loop

1. Look up the keys you need: https://nao1215.github.io/kago/reference/. Do not guess a key. Specs are decoded strictly, so an unknown key is an error (`KGO2002`).
2. Write the spec. Start from the one below or from references/minimal.md.
3. Approve the screenshots with `kago snapshot update`, then open every approved image and check that it shows what the scenario is about. An approved image of the wrong screen makes a test that passes for the wrong reason.
4. Run the spec with `kago run`. Fix the spec or the application and run it again. Stop only when it exits 0.
5. When the screen changed on purpose, approve again and review the changed images before you commit them.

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
      - type: "12*30="
      - shot: result
```

```shell
kago snapshot update calc.kago.yaml
kago run calc.kago.yaml
```

```text
.

PASSED  1 scenario: 1 passed, 0 failed, 0 errored, 0 skipped (2.251s)
Trace: .kago/report.html
```

The approved image is written next to the spec, at `__screens__/linux-x11-720x720/add/result.png`. Commit it with the spec.

If `kago` is not installed: `go install github.com/nao1215/kago/cmd/kago@latest`. On Linux it also needs labwc, Xwayland, wlr-randr and Mesa's software Vulkan driver (`sudo apt install labwc xwayland wlr-randr mesa-vulkan-drivers` on Ubuntu). `KGO4004` names a missing one.

## What every spec needs

- `version: "1"`, an `app` with `command` and `size`, and `scenarios`. Each scenario has a `name` and `steps`.
- A step does one thing: `key`, `type`, `click`, `move`, `drag`, `wheel`, `wait`, `resize`, `shot`, `remember`, `same_as`, `clipboard`, `exec`, `restart`, `repeat`, or `burst`.
- Each scenario starts a fresh copy of the application in its own temporary working directory, `${workdir}`. `HOME` and the XDG directories point inside it and start empty, so the application starts with no saved settings. Ship input files with `app.fixtures`.
- Positions are window coordinates: pixels from the top-left corner of the window's content, at its current logical size.
- `kago fmt calc.kago.yaml` prints the spec in canonical form, and `kago fmt --resolved` shows each scenario with the defaults written out.

The input steps, positions that differ by display, and fixtures are in references/minimal.md.

## Waiting

GUI applications draw asynchronously. After launch and after every input, kago waits until the window stops changing before the next step, so most specs need no explicit wait. A blinking caret, a clock or an animation never stops changing: mask it. When the application can say when it is busy, `app.idle` waits for that instead of the pixels. All of this is in references/waiting.md.

Never add `wait: {delay: ...}` to make a flaky step pass. Wait for something you can observe: a `screen`, a `file`, `pixels: unchanged`, or `output`.

## Reading a failure

| Exit code | Meaning |
|------|---------|
| `0` | every scenario passed |
| `1` | a screenshot did not match, an `exec` command failed, the application exited with an error, or a scenario was flaky |
| `2` | spec error: YAML syntax or an invalid key or value |
| `3` | configuration error: a bad flag, no spec files, an unset environment variable |
| `4` | execution error: the application or its window did not appear, a wait timed out, a dependency is missing |
| `5` | internal error: a bug in kago |

- The console names the scenario, the step and why it failed. For a failed comparison it lists the approved or reference image, the actual capture and the diff under `.kago/<scenario>/`. Look at all three before you change anything.
- An error carries a code such as `KGO2002`. `kago explain KGO2002` says what it means and what to change. All codes: https://nao1215.github.io/kago/diagnostics/.
- `.kago/report.html` shows every step with the screen before and after it.
- A failed step leaves a flight recording in `.kago/<scenario>/NNN-flight/`: the driver calls, the changes the driver reported and every changed frame, from the start of the step before. It shows whether an input reached the window and when the screen moved.

Worked examples are in references/failures.md.

## Do not

- Do not approve screenshots without opening them, and do not commit changed images without reviewing each one.
- Do not loosen `threshold` or add a mask to make a failing shot pass. Find what changed first. Mask only a region that changes on its own, such as a clock.
- Do not add a fixed `delay` to hide a timing problem. Wait for an observable condition.
- Do not retry until green. `--retry-failed N` reports a recovered scenario as flaky and still fails the run.
- Do not point a spec at files in your home directory or the repository checkout. Use `app.fixtures` and `${specdir}`.
- Do not say the tests pass while `kago run` exits non-zero.
