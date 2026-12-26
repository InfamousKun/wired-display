# Wired Display

Use an iPad as an extra Windows monitor over a USB cable. Nothing is sent over Wi-Fi.

It picks the iPad's own resolution, up to 120 Hz, and the best video encoder on the PC (NVIDIA, AMD, Intel, then the processor). Fingers and Apple Pencil work as Windows touch and pen, with pressure and tilt.

## PC

1. Install iTunes from https://www.apple.com/itunes/download/win64 (not the Microsoft Store version). It contains Apple's USB driver.
2. Open `WiredDisplay.exe` and choose Yes. The app isn't signed, so Windows may first show a warning: More info, then Run anyway.
3. Click **Set up this PC**. This downloads about 200 MB once.

Needs 64-bit Windows 10 version 1809 or later. Files go in `C:\Program Files\Wired Display` and `C:\VirtualDisplayDriver`.

## iPad app

Works on any iPad with iPadOS 15 or later.

1. Get `WiredDisplay.ipa` from this repository's Actions tab: open the newest build and download `WiredDisplay-iPad`, then unzip it.
2. Install it with Sideloadly (https://sideloadly.io) over the cable.
3. On the iPad, turn on Settings > Privacy & Security > Developer Mode, then trust your Apple ID in Settings > General > VPN & Device Management.
4. Open Wired Display on the iPad.

With a free Apple ID, the app has to be installed again every 7 days. A paid developer account lasts a year.

## Web version

For Wi-Fi + Cellular iPads only, because Safari can reach the PC over USB only through Personal Hotspot.

1. Turn on Personal Hotspot and plug in the cable.
2. Open the address shown in the PC window in Safari, then Share > Add to Home Screen.

It has more delay than the app, and Auto-Lock may dim the screen. While the hotspot is on, the PC may use the iPad's mobile data for its internet.

## If something goes wrong

The PC window says what to do next. **Show log** has the details. To undo setup, use **Remove monitor driver**, then delete the two folders above.

## Build

`cd pc && go test . && GOOS=windows go build -ldflags "-H windowsgui" -o WiredDisplay.exe .`
The iPad app builds with `ipad/build.sh` on a Mac, or by itself on GitHub.

Uses [Virtual Display Driver](https://github.com/VirtualDrivers/Virtual-Display-Driver), [nefcon](https://github.com/nefarius/nefcon) and [FFmpeg](https://ffmpeg.org), downloaded during setup.
