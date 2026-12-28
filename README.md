![Wired Display: your iPad as a real Windows monitor](docs/images/banner.png)

[![Build](https://github.com/InfamousKun/wired-display/actions/workflows/build.yml/badge.svg)](https://github.com/InfamousKun/wired-display/actions/workflows/build.yml)
[![Release](https://img.shields.io/github/v/release/InfamousKun/wired-display)](https://github.com/InfamousKun/wired-display/releases/latest)
[![License: MIT](https://img.shields.io/badge/license-MIT-0b7a4b)](LICENSE)

Wired Display turns an iPad into an extra Windows monitor over a USB cable or Wi-Fi. It is free, open source, and never sends your screen over the internet.

**Created by [infamouskun](https://linktr.ee/infamouskun)**

**[Download](https://github.com/InfamousKun/wired-display/releases/latest)** · [Install](#install) · [Troubleshooting](docs/troubleshooting.md) · [How it works](docs/how-it-works.md)

## Features

- **A real monitor.** Windows sees a separate display, so you can extend, arrange and scale it like any other.
- **Your iPad's native size, up to 120 Hz.** Both are detected and turned on for you.
- **Hardware video.** Uses HEVC or H.264 on NVIDIA, AMD or Intel graphics, with a processor fallback.
- **Touch and Apple Pencil.** Fingers act as Windows touch. The Pencil acts as a pen with pressure and tilt.
- **Cable or Wi-Fi.** Plug in once to pair. After that it also works wirelessly, encrypted, and switches to the cable whenever you plug it in.
- **Starts with Windows**, if you want. It waits quietly and connects when the iPad app opens.
- **Recovers by itself** after unplugging, rotating, locking or an admin prompt.

<p align="center"><img src="docs/images/status.png" width="400" alt="The PC window showing a live connection at 2388 by 1668 and 120 Hz"></p>

## Requirements

| | |
|---|---|
| **PC** | 64-bit Windows 10 version 1809 or later, or Windows 11 |
| **iPad** | iPadOS 15 or later. 120 Hz needs an iPad with ProMotion |
| **Cable** | Any USB cable that carries data, not only power. Wi-Fi needs it once, to pair |
| **Wi-Fi** (optional) | 5 GHz or 6 GHz, with the PC and iPad on the same network |
| **Apple's USB driver** | Comes with [iTunes from Apple](https://www.apple.com/itunes/download/win64) |

## Install

### 1. PC

1. Install [iTunes from Apple](https://www.apple.com/itunes/download/win64), not the Microsoft Store version.
2. Download `WiredDisplay.exe` from the [latest release](https://github.com/InfamousKun/wired-display/releases/latest) and open it. Choose **Yes** when Windows asks for permission.
3. Click **Set up this PC**. This downloads about 200 MB once.

> [!NOTE]
> The app isn't code-signed, so Windows may warn you the first time. The app needs administrator permission to add a monitor. You can [build it yourself](CONTRIBUTING.md#build) instead.

### 2. iPad

The iPad app isn't on the App Store, so you install it over the cable with your own Apple ID.

1. Download `WiredDisplay.ipa` from the [latest release](https://github.com/InfamousKun/wired-display/releases/latest).
2. Open it in [Sideloadly](https://sideloadly.io), enter your Apple ID and click **Start**.
3. On the iPad, trust your Apple ID in **Settings > General > VPN & Device Management**.
4. Turn on **Settings > Privacy & Security > Developer Mode** and let the iPad restart.

With a free Apple ID, you need to repeat step 2 every 7 days. That is Apple's limit.

**Stuck on `device error 13.0` or `Invalid HostID (-21)`?** See the [fix](docs/troubleshooting.md#sideloadly-device-error-130).

### 3. Connect

Plug in the cable, open Wired Display on both devices, and the iPad becomes a monitor. Drag it into place in **Windows Settings > System > Display**.

### 4. Go wireless (optional)

1. Connect once with the cable, as above. This pairs the two devices.
2. Allow **Local Network** access when the iPad asks.
3. Unplug. The picture comes back over Wi-Fi in a few seconds.

The PC window shows which connection is in use and its delay. The cable always has the least delay and the steadiest picture. To get Wi-Fi as close as possible, see [Wi-Fi isn't smooth](docs/troubleshooting.md#wi-fi-isnt-smooth).

### 5. Make it automatic (optional)

**On the PC,** tick **Start with Windows** in the app's window. From the next sign-in it runs without a window or a permission prompt. Click its icon beside the clock whenever you want to see the window, or right-click the icon to quit. Windows may keep the icon under the **^** arrow.

**On the iPad,** Apple doesn't let apps open themselves, but Shortcuts can do it. Create a personal automation with the **Charger** trigger set to **Is Connected**, let it run without asking, and add the action **Open App > Wired Display**. It also opens the app when you plug in a normal charger.

## What has been tested

| Setup | Result |
|---|---|
| iPad Pro 11-inch (2018), iPadOS 26.6.2, RTX 4070 laptop | Connects at 2388 × 1668 and 120 Hz with HEVC |
| Wi-Fi | Not tested on real hardware yet |
| AMD and Intel graphics | Not tested on real hardware yet |
| Web version | Tested in a desktop browser only |

Tried another setup? Please [report it](https://github.com/InfamousKun/wired-display/issues/new?template=device_report.yml), even if it just worked.

## Limits

- No sound, HDR or iPad keyboard input.
- One iPad at a time.
- No Mac or Linux version. On a Mac, use Apple's Sidecar.

<details>
<summary><b>Web version, without installing the iPad app</b></summary>

This works only on Wi-Fi + Cellular iPads, because Safari can reach the PC over USB only through Personal Hotspot.

1. Turn on Personal Hotspot and plug in the cable.
2. Open the address shown in the PC window in Safari.

It has more delay than the app. While the hotspot is on, the PC may use the iPad's mobile data.

</details>

## Uninstall

1. In the PC window, untick **Start with Windows**, click **Remove monitor driver**, then **Quit**. Close the iPad app first.
2. Delete `C:\Program Files\Wired Display` and `C:\VirtualDisplayDriver`.

If you used Virtual Display Driver before, your old settings are saved next to the current ones as `vdd_settings.xml.before-wired-display`.

## Contributing

Bug reports, device reports and pull requests are welcome. Start with [CONTRIBUTING.md](CONTRIBUTING.md). Please report security problems [privately](SECURITY.md).

## Credits

Setup downloads these projects from their own releases:

- [Virtual Display Driver](https://github.com/VirtualDrivers/Virtual-Display-Driver) (MIT) adds the monitor to Windows.
- [nefcon](https://github.com/nefarius/nefcon) (MIT) installs the driver.
- [FFmpeg](https://ffmpeg.org) (GPL build by [BtbN](https://github.com/BtbN/FFmpeg-Builds)) captures and encodes the screen.

## License

[MIT](LICENSE). This is an independent project, not affiliated with or endorsed by Apple or Microsoft.

More from the creator: [linktr.ee/infamouskun](https://linktr.ee/infamouskun)
