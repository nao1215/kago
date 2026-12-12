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

Prebuilt binaries for Linux, macOS and Windows, and a .deb package that installs the packages above, are on the [release page](https://github.com/nao1215/kago/releases).

Check that it runs:

```shell
kago version
```

For Windows and macOS, see [Windows](#windows) and [macOS](#macos) below.

Fonts change how text renders, and with it every screenshot. Install the same fonts on every machine that approves or compares screenshots, for example `fonts-noto-cjk` when your application shows Japanese text.

## Native Wayland

By default kago runs the application as an X11 client under Xwayland. `kago run --display wayland` and `kago snapshot update --display wayland` run it as a native Wayland client under a private headless sway instead. This needs sway, which the .deb package does not install:

```shell
sudo apt install sway
```

The approved images of a Wayland run are under `__screens__/linux-wayland-<width>x<height>/`, beside the X11 ones under `linux-x11-<width>x<height>/`, so a spec can keep both.

The Wayland driver has three known limits:

- An application whose minimum size is larger than `app.size` fails with [KGO4005](/diagnostics/#kgo4005) only after `app.timeout`, and the message does not give its minimum size.
- sway gives a window that is shown again a new identity, so a window that opens while the main window is hidden becomes the scenario's window.
- kago can tell that the application has read a key but not that it has handled it, so it does not wait for a key the application handles slowly after reading it.

## Windows

On Windows, take the zip for your architecture from the release page, or install kago with `go install` as above. The binary is not code signed, so SmartScreen may warn before it first runs. There is no private display on Windows, so kago drives the interactive desktop of the logged-in user:

- It sends real keyboard and mouse input and brings the application's window to the front, so run it where nobody uses the desktop: a CI runner such as `windows-2025`, a virtual machine or Windows Sandbox.
- A run uses one scenario at a time. `--parallel` above 1 is refused; run specs in parallel as separate CI jobs.
- Input that kago did not send, such as a mouse you moved, stops the scenario with [KGO4006](/diagnostics/#kgo4006). An elevated kago can keep the keyboard and mouse away from every application during the run with `--block-input`.

The approved images of a Windows run are under `__screens__/windows-<width>x<height>/`. When the display scale is not 100%, kago captures device pixels and keeps the images under `__screens__/windows-<width>x<height>@<scale>/`, such as `windows-800x600@125`. Coordinates and masks in the spec stay unscaled, in pixels at 100%.

## macOS

On macOS, take the tar.gz for your architecture from the release page, or install kago with `go install` as above. The binary is not code signed, so macOS refuses to run one downloaded with a browser until you remove its quarantine attribute with `xattr -d com.apple.quarantine kago`. One downloaded with curl runs as it is. As on Windows there is no private display, so kago drives the desktop of the logged-in user with real input:

- Run it where nobody uses the desktop, such as a CI runner like `macos-15` or a virtual machine.
- A run uses one scenario at a time. `--parallel` above 1 is refused; run specs in parallel as separate CI jobs.
- Input that kago did not send stops the scenario with [KGO4006](/diagnostics/#kgo4006).
- The program that starts kago (the terminal, the IDE or the CI agent) needs three permissions under System Settings, Privacy & Security: Accessibility, Screen & System Audio Recording, and Automation for System Events. kago checks them before it launches the application and names the missing ones with [KGO4007](/diagnostics/#kgo4007).
- The window with its title bar must fit the main display, since macOS keeps windows on the screen. A GitHub-hosted macOS runner starts at 1024x768; choose a larger display mode before the run.

The approved images of a macOS run are under `__screens__/macos-<width>x<height>/`. They hold the window's content without its title bar. On a HiDPI (Retina) display, kago captures device pixels, 2 a point, and keeps the images under `__screens__/macos-<width>x<height>@200/`. Coordinates and masks in the spec stay unscaled, in points.
