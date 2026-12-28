//go:build !windows

package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"slices"
)

// Test rig for development off Windows: a generated picture stands in for the
// monitor. SIM_CODEC=hevc switches codec.
func simVideo(name string, hevc bool, opts ...string) Encoder {
	return Encoder{name, hevc, func(d Display, hz, mbps int) []string {
		return slices.Concat([]string{"-re", "-f", "lavfi", "-i", fmt.Sprintf("testsrc2=size=%dx%d:rate=%d", d.W, d.H, hz)}, opts, rate(mbps, hz))
	}}
}

var (
	simH264     = simVideo("simulated h264", false, x264...)
	simHEVC     = simVideo("simulated hevc", true, "-c:v", "libx265", "-preset", "ultrafast", "-tune", "zerolatency", "-x265-params", "log-level=error", "-pix_fmt", "yuv420p")
	simEncoders = []Encoder{simH264}
)

func init() {
	if os.Getenv("SIM_CODEC") == "hevc" {
		simEncoders = []Encoder{simHEVC}
	}
}

var simContacts []Contact

func showDisplay(w, h, hz int) (Display, error) {
	return Display{Name: "sim", X: 1920, W: w, H: h, Hz: hz}, nil
}
func injectContacts(pen bool, cs []Contact) error {
	simContacts = append(simContacts, cs...)
	return nil
}
func hideDisplay()                  {}
func releaseTouch()                 {}
func platformStart() bool           { return false }
func openWindow(string)             {}
func startTray(_, _ func()) func()  { return func() {} }
func startAppleService()            {}
func hideConsole(*exec.Cmd)         {}
func raisePriority(*exec.Cmd)       {}
func dataDir() string               { return os.TempDir() }
func ffmpegPath() string            { return "ffmpeg" }
func driverInstalled() bool         { return true }
func encoderInstalled() bool        { return true }
func installAll(func(string)) error { return nil }
func removeDriver() error           { return nil }
func usbNetworkIP() string          { return os.Getenv("SIM_IP") }

func adminOnly(string) error { return nil }

func fatalBox(msg string) { fmt.Fprintln(os.Stderr, msg) }

func favourWiFi(*net.TCPConn) func() { return func() {} }

var simAutostart bool

func autostartOn() bool          { return simAutostart }
func setAutostart(on bool) error { simAutostart = on; return nil }
