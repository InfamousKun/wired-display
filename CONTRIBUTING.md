# Contributing

Thanks for helping. You don't need to write code: a report from an iPad or graphics card we haven't tried is one of the most useful things you can send.

## Report something

- [Bug report](https://github.com/InfamousKun/IPad-as-second-monitor/issues/new?template=bug_report.yml): include the log from **Show log**. Remove anything private first.
- [Device report](https://github.com/InfamousKun/IPad-as-second-monitor/issues/new?template=device_report.yml): say what worked and what didn't.
- [Feature request](https://github.com/InfamousKun/IPad-as-second-monitor/issues/new?template=feature_request.yml): describe the problem before the solution.

## Build

**PC app.** Needs [Go](https://go.dev/dl/) 1.24 or later. It has no other dependencies.

```sh
cd pc
go test .
GOOS=windows go build -ldflags "-H windowsgui" -o RelayDisplay.exe .
```

In PowerShell, leave out `GOOS=windows`.

**iPad app.** On a Mac with Xcode, run `ipad/build.sh`. Without a Mac, push to your fork and download the app from its **Actions** tab.

## Test without an iPad

The tests on Mac and Linux play the part of the iPad: they connect, decode the video, rotate, unplug, reconnect and switch to Wi-Fi. They need `ffmpeg` with libx264 and libx265. On Windows, `go test .` checks the parts that talk to Windows.

To see the web version with a test picture, run this on Mac or Linux and open <http://127.0.0.1:7346>:

```sh
cd pc && SIM_IP=127.0.0.1 go run .
```

## Find your way around

| Path | What |
|---|---|
| `pc/main.go` | Startup, sessions, status window |
| `pc/usbmux.go` | Talks to Apple's USB service |
| `pc/native.go` | The protocol |
| `pc/wifi.go` | Wi-Fi: finding the iPad, encryption, measuring the network |
| `pc/stream.go` | Capture, encoders, recovery |
| `pc/touch.go` | Touch and Pencil |
| `pc/platform_windows.go` | Everything specific to Windows, including setup |
| `pc/app.rc` | Icon and version of the PC app |
| `ipad/` | The iPad app |

## Pull requests

- Keep each one to a single change, and say what you tested it on.
- Run `gofmt -w .`, `go vet .` and `go test .` in `pc`.
- Add a test for new logic.
- Avoid new dependencies.
- Don't add settings when the app can choose well by itself.

Good places to start: AMD and Intel testing, sound, and iPad keyboard input.
