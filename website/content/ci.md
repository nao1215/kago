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
          version: v0.12.1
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

kago writes every screenshot it captures, passed or failed, to `.kago/__screens__/` in the same layout as the approved images. To approve a change:

1. Push the change and let the job fail.
2. Download the `screens` artifact.
3. Copy its `__screens__` directory over the one next to your specs.
4. Review the changed images in the diff, and commit them.

## Reading a failure

`.kago/report.html` lists every step with its duration. `.kago/<scenario>/application.log` holds what the application wrote to its standard output and error, with a line where each step started, for passed scenarios too. For a failed screenshot it shows the approved image, the actual capture and the difference. `--debug-steps` also records the application's windows and kago's state at each step. `kago explain CODE` describes the diagnostic code printed with the failure.

## Flaky scenarios

A GUI test can fail once in many runs on timing. `--retry-failed N` runs a failed scenario up to N more times, each on a fresh display, and reports one that then passes as flaky; kago does not retry silently. A flaky scenario still fails the run unless you pass `--allow-flaky`, and every report agrees with the exit code. `--repeat N` runs each scenario N times to find flakiness before it reaches CI.

```shell
kago run --retry-failed 2 tests/screens                 # retry, report instability, still fail
kago run --retry-failed 2 --allow-flaky tests/screens   # ...and keep CI green when that is accepted
kago run --repeat 20 tests/screens/library.kago.yaml    # flake detection
```

Every run but the last keeps its trace in `.kago/<scenario>.attempt-N`, so the failure a retry recovered from keeps its frames and flight recording. A failed step leaves a flight recording in `.kago/<scenario>/NNN-flight/`: the driver calls, the changes the driver reported and every changed frame at full size, from the start of the step before, listed in time order in its `index.html`.

## Parallel runs

`--parallel N` runs N scenarios at once, each in its own compositor. On the 4-core GitHub runner, 4 is a good start. `--metrics-out` forces serial execution, because concurrent scenarios would disturb the timings.
