---
title: "CI"
description: "Run kago in GitHub Actions and keep the failure evidence."
toc: true
---

kago needs no display, so it runs on the standard `ubuntu-latest` runner. On `macos-latest` and `windows-latest` it drives the runner's own desktop; see [macOS](/install/#macos) and [Windows](/install/#windows) for what those need.

## GitHub Actions

[setup-kago](https://github.com/nao1215/setup-kago) installs kago on Linux, macOS and Windows runners. On Linux it also installs the compositor packages (labwc, Xwayland, wlr-randr, Mesa's software Vulkan driver), and `packages` adds more apt packages, such as fonts, the application under test, or `sway` for [`--display wayland`](/install/#native-wayland).

<!-- verify: none: a GitHub Actions workflow, not a kago spec -->
```yaml
name: GUI tests
on: [push, pull_request]
permissions:
  contents: read
jobs:
  screens:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - uses: nao1215/setup-kago@v0
        with:
          version: v0.17.1
          packages: fonts-noto-cjk
      - name: Build the application
        run: make build
      - name: Run the specs
        run: kago run --parallel 4 tests/screens
      - name: Keep the screenshots
        if: always()
        uses: actions/upload-artifact@v7
        with:
          name: screens
          path: .kago
          include-hidden-files: true
          if-no-files-found: error
```

`include-hidden-files` is needed because upload-artifact skips directories whose name starts with a dot, and `.kago` is one.

Pin `version` to a release so a new kago release cannot change your results without a commit, and pin the actions by commit SHA. setup-kago checks the archive against the release's `checksums.txt` by default.

`--report gha` turns each failed scenario into an annotation on its spec line.

## Approve in CI, not on your machine

Screenshots depend on fonts, the Mesa version and the toolkit version. Approve them where they are compared: in CI.

kago copies the actual image of each `shot`, passed or failed, to `.kago/__screens__/` in the same layout as the approved images. To approve a change:

1. Push the change and let the job fail.
2. Download the `screens` artifact.
3. Copy its `__screens__` directory over the one next to your specs.
4. Review the changed images in the diff, and commit them.

## Reading a failure

`.kago/report.html` lists every step with its duration. `.kago/<scenario>/application.log` holds what the application wrote to its standard output and error, with a line where each step started, for passed scenarios too. For a failed `shot` it shows the approved image, the actual capture and the difference. For `same_as` the first image is labelled Reference. Neither `remember` nor `same_as` writes to the approval directory. `--debug-steps` also records the application's windows and kago's state at each step. `kago explain CODE` describes the diagnostic code printed with the failure.

## Flaky scenarios

A GUI test can fail once in many runs on timing. `--retry-failed N` runs a failed scenario up to N more times, each on a fresh display, and reports one that then passes as flaky; kago does not retry silently. A flaky scenario still fails the run unless you pass `--allow-flaky`, and every report agrees with the exit code. `--repeat N` runs each scenario N times to find flakiness before it reaches CI.

```shell
kago run --retry-failed 2 tests/screens                 # retry, report instability, still fail
kago run --retry-failed 2 --allow-flaky tests/screens   # ...and keep CI green when that is accepted
kago run --repeat 20 tests/screens/library.kago.yaml    # flake detection
```

Use `kago run --retry-failed stale-frame tests/screens` for one retry of a possible stale frame. KGO1001 means a subject shot exceeded its threshold after input, yet every capture since the previous shot or settled launch showed the same pixels. One differing pixel anywhere rules out the retry, even inside a mask or in a frame that later reverted. A change or sampling gap reported by the driver's frame counter also rules it out. Kago needs a complete set of step boundary captures of the subject window.

An app that ignores a key can produce the same evidence as lost input. A brief change can also escape every sample. Inspect the flight recording if the failure persists. The retry starts the whole scenario again. A second failure stays failed, including with `--allow-flaky`. A recovery follows the usual flaky rules. Selective retries cannot be combined with `--repeat` above one.

In `.kago/report.json`, a classified failure has `"code": "KGO1001"` on the scenario. The step error includes the code and the usual mismatch percentages. If the retry passes, `earlier_codes` still records the diagnostic under attempt `"1"`. With `--report json`, a final classified failure also has `code` in its failure entry. [KGO1001](/diagnostics/#kgo1001)

Every run but the last keeps its trace in `.kago/<scenario>.attempt-N`, so the failure a retry recovered from keeps its frames and flight recording. A failed step leaves a flight recording in `.kago/<scenario>/NNN-flight/`: the driver calls, the changes the driver reported and every changed frame at full size, from the start of the step before, listed in time order in its `index.html`.

## Parallel runs

`--parallel N` runs N scenarios at once, each in its own compositor. On the 4-core GitHub runner, 4 is a good start. `--metrics-out` forces serial execution, because concurrent scenarios would disturb the timings.
