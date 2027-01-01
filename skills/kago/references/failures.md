# Reading a failure

## A screenshot that does not match

The calculator spec from SKILL.md, approved with `12*30=` and then run after a change:

```text
F

FAILED: add  (calc.kago.yaml)
  step 2 (shot): result: 0.16% changed exceeds 0.05%

Artifacts:
  approved: .kago/add/result-approved.png
  actual: .kago/add/result-actual.png
  diff: .kago/add/result-diff.png

FAILED  1 scenario: 0 passed, 1 failed, 0 errored, 0 skipped (2.378s)
Trace: .kago/report.html
```

kago prints absolute paths; they are shortened here. Open the three images. The diff marks the pixels that differ by more than the threshold's `channel`.

- The actual image is wrong: the application or the input is wrong. Fix it and run again.
- The actual image is right and the change was intended: approve it with `kago snapshot update calc.kago.yaml` and review the new image before you commit it.
- The actual image was captured too early (a half-drawn window, a spinner, the screen before the input): the wait is wrong, not the image. See waiting.md.

For a failed `same_as`, the Reference link opens the earlier capture in this run. Compare it with Actual and the difference. Verify that the application really returned to the same view at the same size. Running `snapshot update` still checks this comparison.

## A change that is too small to fail

A shot passes when at most 0.05% of its pixels differ by more than 40 in any RGB channel. In a 720x720 window that is 259 pixels, and a one-digit change in a result field can stay under it: the calculator spec approved with `12+30=` passes with `12+31=`, because only 0.03% of the pixels differ. When a shot must catch a change that small, lower `percent` for that shot:

<!-- verify: part -->
```yaml
steps:
  - type: "12+30="
  - shot:
      name: result
      threshold:
        percent: 0.01
```

Then check that the shot fails when the value is wrong: change the input, run, and see it fail before you rely on it.

## A spec error

```text
KGO2002: bad.kago.yaml:8: unknown key "press" in Step
```

Exit code 2. The message names the file, the line and the key. Look the key up in the reference instead of guessing another name; the input steps are `key`, `type`, `click`, `move`, `drag` and `wheel`. Every diagnostic has an explanation:

```shell
kago explain KGO2002
```

<!-- verify: output -->
```text
KGO2002: Invalid spec value

A key, value, step or scenario violates the supported vocabulary.

Fix: Correct the named field using the generated schema and reference.
```

`kago explain` without a code lists every diagnostic.

Spec files in one directory share their approved images, so two scenarios with the same name there are an error too:

```text
KGO2002: calc.kago.yaml:6: scenario add is also defined at other.kago.yaml:6; spec files in one directory share the approved images under __screens__/<platform>/<scenario>, so rename one of the scenarios
```

## An input that did nothing, or a step that waited too long

When a key or a click seems to be lost, or a wait times out, read the flight recording of the failed step in `.kago/<scenario>/NNN-flight/`. Open its `index.html`. It lists in time order the driver calls kago made, the changes the driver reported and every frame that changed, from the start of the step before the failed one.

- No frame changed after the input: the input went to another window or arrived before the window could take it. Check `window:` and whether the step before it needed to wait.
- Frames kept changing until the timeout: something on the screen never stops. Mask it.
- The right screen appeared, but later than the timeout: raise that wait's `timeout`, or wait for a better condition.

`.kago/<scenario>/application.log` holds what the application printed, with a `--- kago: step N at Tms ---` line where each step started, on the same clock as the flight recording. A `wait.screen` that times out also says how close the closest capture came and what the application last wrote.

`kago run --debug-steps` keeps the full frames before and after every step, a flight recording for every step, and the windows kago saw, for passing steps too. `kago run --repeat 20` keeps each earlier run's trace in `.kago/<scenario>.attempt-N`, so a passing run can be compared with a failing one.

## Flaky scenarios

A scenario that fails once in many runs has a timing problem. Find it before CI does:

```shell
kago run --repeat 20 calc.kago.yaml
```

`--retry-failed N` runs a failed scenario up to N more times and reports one that then passes as flaky. A flaky scenario still fails the run unless `--allow-flaky` is given. Fix the wait instead.

Use `--retry-failed stale-frame` for one retry of KGO1001. Kago saw input and a shot mismatch, but every captured frame stayed the same. An application that ignored the input can look the same as a lost input.

## In CI

Screenshots depend on fonts, the Mesa version and the toolkit version, so approve them where they are compared. kago copies each `shot` to `.kago/__screens__/` in the same layout as the approved images. Upload `.kago` as an artifact, copy its `__screens__` over the approved ones, and review the diff. Details: https://nao1215.github.io/kago/ci/.
