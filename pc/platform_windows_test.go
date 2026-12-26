package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"
)

// Windows reads these structures directly, so their sizes must match its headers.
func TestLayouts(t *testing.T) {
	for name, s := range map[string][2]uintptr{
		"DEVMODEW":          {unsafe.Sizeof(devMode{}), 220},
		"DEVMODEW freq":     {unsafe.Offsetof(devMode{}.Freq), 184},
		"DISPLAY_DEVICEW":   {unsafe.Sizeof(displayDevice{}), 840},
		"POINTER_INFO":      {unsafe.Sizeof(pointerInfo{}), 96},
		"POINTER_TYPE_INFO": {unsafe.Sizeof(pointerRecord{}), 152},
		"WNDCLASSEXW":       {unsafe.Sizeof(wndClass{}), 80},
		"NOTIFYICONDATAW":   {unsafe.Sizeof(notifyIcon{}), 976},
		"MSG":               {unsafe.Sizeof(winMsg{}), 48},
	} {
		if s[0] != s[1] {
			t.Errorf("%s is %d, want %d", name, s[0], s[1])
		}
	}
}

func TestWindowsCalls(t *testing.T) {
	d, ok := enumDevices(nil, 0, 0)
	if !ok {
		t.Skip("no display here")
	}
	name := strings.TrimRight(string(utf16Runes(d.DeviceName[:])), "\x00")
	m, ok := currentMode(name)
	if !ok || m.Width == 0 || len(modes(name)) == 0 {
		t.Fatalf("no mode for %q", name)
	}
	t.Logf("%s is %dx%d at %d Hz", name, m.Width, m.Height, m.Freq)
	o, ok := findOutput(name)
	t.Logf("capture output: %+v %v", o, ok)
	t.Logf("USB network: %q, virtual monitor: %v", usbNetworkIP(), func() string { n, _ := findDisplay(); return n }())
}

func utf16Runes(u []uint16) (r []rune) {
	for _, c := range u {
		r = append(r, rune(c))
	}
	return r
}

func TestSettingsFile(t *testing.T) {
	src := os.Getenv("VDD_SETTINGS")
	if src == "" {
		t.Skip("set VDD_SETTINGS to the driver's vdd_settings.xml")
	}
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(vddDir, 0o755)
	p := filepath.Join(vddDir, "vdd_settings.xml")
	os.WriteFile(p, b, 0o644)
	if ch, err := addMode(2752, 2064, 120); !ch || err != nil {
		t.Fatal(ch, err)
	}
	if ch, _ := addMode(2064, 2752, 120); ch {
		t.Fatal("the rotated size should already be there")
	}
	b, _ = os.ReadFile(p)
	if !strings.Contains(string(b), "<width>2752</width>") || strings.Contains(string(b), "<HardwareCursor>true") || strings.Count(string(b), "<resolution>") != 4 || !strings.Contains(string(b), "g_refresh_rate>120<") {
		t.Fatalf("%s", b)
	}
}
