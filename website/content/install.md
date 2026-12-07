---
title: "Install"
description: "How to install kago and the Linux display dependencies it drives."
---

kago runs on Linux. It needs Go 1.26.9 or later and four system packages:

| Package | Why kago needs it |
|---|---|
| labwc | The headless Wayland compositor each scenario runs in |
| xwayland | Runs the application as an X11 client inside that compositor |
| wlr-randr | Sets the size of the compositor's output |
| mesa-vulkan-drivers | Gives every application the same software Vulkan driver (lavapipe), so it renders the same on every machine |

On Ubuntu or Debian:

```shell
sudo apt install labwc xwayland wlr-randr mesa-vulkan-drivers
```

Then install kago:

```shell
go install github.com/nao1215/kago/cmd/kago@latest
```

Prebuilt Linux binaries and a .deb package that installs the packages above are on the [release page](https://github.com/nao1215/kago/releases).

Check that it runs:

```shell
kago version
```

kago builds on macOS and Windows, but `kago run` stops there with [KGO3003](/diagnostics/#kgo3003).

Fonts change how text renders, and with it every screenshot. Install the same fonts on every machine that approves or compares screenshots, for example `fonts-noto-cjk` when your application shows Japanese text.
