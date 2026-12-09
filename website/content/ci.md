---
title: "CI"
description: "Run kago in GitHub Actions and keep the failure evidence."
toc: true
---

kago needs no display, so it runs on the standard `ubuntu-latest` runner.

## GitHub Actions

[setup-kago](https://github.com/nao1215/setup-kago) installs kago and the compositor packages (labwc, Xwayland, wlr-randr, Mesa's software Vulkan driver) on a Linux runner. `packages` adds more apt packages, such as fonts, the application under test, or `sway` for [`--display wayland`](/install/#native-wayland).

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
          version: v0.4.0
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

`.kago/report.html` lists every step with its duration. For a failed screenshot it shows the approved image, the actual capture and the difference. `--debug-steps` also records the application's windows and kago's state at each step. `kago explain CODE` describes the diagnostic code printed with the failure.

## Parallel runs

`--parallel N` runs N scenarios at once, each in its own compositor. On the 4-core GitHub runner, 4 is a good start. `--metrics-out` forces serial execution, because concurrent scenarios would disturb the timings.
