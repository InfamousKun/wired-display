package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var simEncoders []Encoder // test rig only, see platform_other.go

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	iphlpapi = syscall.NewLazyDLL("iphlpapi.dll")
	dxgi     = syscall.NewLazyDLL("dxgi.dll")
	qwave    = syscall.NewLazyDLL("qwave.dll")
	wlanapi  = syscall.NewLazyDLL("wlanapi.dll")
)

func utf16p(s string) *uint16   { p, _ := syscall.UTF16PtrFromString(s); return p }
func ptr[T any](p *T) uintptr   { return uintptr(unsafe.Pointer(p)) }
func hideConsole(c *exec.Cmd)   { c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }
func raisePriority(c *exec.Cmd) { c.SysProcAttr.CreationFlags = 0x80 } // high, so games don't starve it
func programDir(parts ...string) string {
	return filepath.Join(append([]string{os.Getenv("ProgramFiles")}, parts...)...)
}

// Everything lives in Program Files because this app runs as administrator:
// other programs must not be able to swap the files that it starts.
func dataDir() string        { return programDir("Relay Display") }
func ffmpegPath() string     { return filepath.Join(dataDir(), "ffmpeg.exe") }
func encoderInstalled() bool { _, err := os.Stat(ffmpegPath()); return err == nil }

// platformStart reports true when this copy should exit.
func platformStart() bool {
	user32.NewProc("SetProcessDpiAwarenessContext").Call(^uintptr(3)) // per-monitor v2
	if admin, _, _ := shell32.NewProc("IsUserAnAdmin").Call(); admin == 0 {
		exe, err := os.Executable()
		if err != nil {
			fatalBox(err.Error())
			return true
		}
		r, _, _ := shell32.NewProc("ShellExecuteW").Call(0, ptr(utf16p("runas")), ptr(utf16p(exe)), ptr(utf16p(strings.Join(os.Args[1:], " "))), 0, 1)
		if r <= 32 {
			fatalBox("Relay Display needs administrator permission to add a monitor. Open it again and choose Yes.")
		}
		return true
	}
	// Keep the PC awake while the app runs.
	kernel32.NewProc("SetThreadExecutionState").Call(0x80000001)
	return false
}

func fatalBox(msg string) {
	user32.NewProc("MessageBoxW").Call(0, ptr(utf16p(msg)), ptr(utf16p("Relay Display")), 0x30)
}

func openWindow(url string) {
	for _, base := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles")} {
		edge := filepath.Join(base, `Microsoft\Edge\Application\msedge.exe`)
		if _, err := os.Stat(edge); err == nil {
			if exec.Command(edge, "--app="+url, "--window-size=460,680").Start() == nil {
				return
			}
		}
	}
	shell32.NewProc("ShellExecuteW").Call(0, ptr(utf16p("open")), ptr(utf16p(url)), 0, 0, 1)
}

// --- Tray icon --------------------------------------------------------------

type wndClass struct {
	Size, Style                  uint32
	Proc                         uintptr
	ClsExtra, WndExtra           int32
	Instance, Icon, Cursor, Back uintptr
	Menu, Name                   *uint16
	IconSm                       uintptr
}

type notifyIcon struct {
	Size             uint32
	Window           uintptr
	ID, Flags, Msg   uint32
	Icon             uintptr
	Tip              [128]uint16
	State, StateMask uint32
	Info             [256]uint16
	Version          uint32
	InfoTitle        [64]uint16
	InfoFlags        uint32
	GUID             syscall.GUID
	BalloonIcon      uintptr
}

type winMsg struct {
	Window         uintptr
	Msg            uint32
	WParam, LParam uintptr
	Time           uint32
	X, Y           int32
	_              uint32
}

// startTray shows the icon beside the clock. The function it returns takes the
// icon away again; Windows would otherwise leave it there after the app exits.
func startTray(open, quit func()) (remove func()) {
	var nid notifyIcon
	notify := func(action uintptr) bool {
		r, _, _ := shell32.NewProc("Shell_NotifyIconW").Call(action, uintptr(unsafe.Pointer(&nid)))
		return r != 0
	}
	const add, del, clicked = 0, 2, 0x8001
	ready := make(chan bool)
	go func() {
		runtime.LockOSThread() // a window belongs to the thread that made it
		// Explorer sends this when the taskbar appears, at sign-in or after a crash.
		taskbar, _, _ := user32.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(utf16p("TaskbarCreated"))))
		inst, _, _ := kernel32.NewProc("GetModuleHandleW").Call(0)
		defProc := user32.NewProc("DefWindowProcW")
		wc := wndClass{Instance: inst, Name: utf16p("RelayDisplayTray")}
		wc.Size = uint32(unsafe.Sizeof(wc))
		wc.Proc = syscall.NewCallback(func(w, msg, wp, lp uintptr) uintptr {
			switch {
			case msg == clicked && lp == 0x202: // left button up
				go open()
			case msg == clicked && lp == 0x205: // right button up
				switch trayMenu(w) {
				case menuOpen:
					go open()
				case menuQuit:
					quit()
				}
			case msg == taskbar && taskbar != 0:
				notify(add)
			default:
				r, _, _ := defProc.Call(w, msg, wp, lp)
				return r
			}
			return 0
		})
		user32.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&wc)))
		// Never shown. A message-only window would not hear about the taskbar.
		w, _, err := user32.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(wc.Name)), uintptr(unsafe.Pointer(wc.Name)), 0, 0, 0, 0, 0, 0, 0, inst, 0)
		if w == 0 {
			log.Printf("tray icon: %v", err)
			ready <- false
			return
		}
		// Explorer has fewer rights than this app, so its message must be let in.
		user32.NewProc("ChangeWindowMessageFilterEx").Call(w, taskbar, 1, 0)

		metric := func(n uintptr) uintptr { r, _, _ := user32.NewProc("GetSystemMetrics").Call(n); return r }
		icon, _, _ := user32.NewProc("LoadImageW").Call(inst, 1, 1, metric(49), metric(50), 0) // icon 1 in app.rc
		nid = notifyIcon{Window: w, ID: 1, Flags: 1 | 2 | 4, Msg: clicked, Icon: icon}
		nid.Size = uint32(unsafe.Sizeof(nid))
		copy(nid.Tip[:], syscall.StringToUTF16("Relay Display"))
		if !notify(add) {
			log.Print("tray icon: waiting for the taskbar")
		}
		ready <- true

		get, dispatch := user32.NewProc("GetMessageW"), user32.NewProc("DispatchMessageW")
		for {
			var m winMsg
			if r, _, _ := get.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0); int32(r) <= 0 {
				return
			}
			dispatch.Call(uintptr(unsafe.Pointer(&m)))
		}
	}()
	if !<-ready {
		return func() {}
	}
	return func() { notify(del) }
}

const menuOpen, menuQuit = 1, 2

// trayMenu shows the menu at the mouse and returns the choice, or 0.
func trayMenu(w uintptr) uintptr {
	menu, _, _ := user32.NewProc("CreatePopupMenu").Call()
	defer user32.NewProc("DestroyMenu").Call(menu)
	item := user32.NewProc("AppendMenuW")
	item.Call(menu, 0, menuOpen, uintptr(unsafe.Pointer(utf16p("Open Relay Display"))))
	item.Call(menu, 0x800, 0, 0) // separator
	item.Call(menu, 0, menuQuit, uintptr(unsafe.Pointer(utf16p("Quit"))))
	var at struct{ X, Y int32 }
	user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&at)))
	// Without these two extra calls the menu stays open when you click elsewhere.
	user32.NewProc("SetForegroundWindow").Call(w)
	choice, _, _ := user32.NewProc("TrackPopupMenu").Call(menu, 0x100|0x80|0x2, uintptr(at.X), uintptr(at.Y), 0, w, 0)
	user32.NewProc("PostMessageW").Call(w, 0, 0, 0)
	return choice
}

func startAppleService() {
	c := exec.Command("sc", "start", "Apple Mobile Device Service")
	hideConsole(c)
	c.Run()
}

func powershell(script string) (string, error) {
	c := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", "$ErrorActionPreference='Stop';"+script)
	hideConsole(c)
	b, err := c.CombinedOutput()
	s := strings.TrimSpace(string(b))
	if err != nil {
		return s, fmt.Errorf("%w: %s", err, s)
	}
	return s, nil
}

// --- Virtual monitor -------------------------------------------------------

const (
	vddDir  = `C:\VirtualDisplayDriver`
	findVDD = `$d=@(Get-PnpDevice -Class Display -ErrorAction SilentlyContinue|?{$_.HardwareID -contains 'Root\MttVDD' -and $_.Present});`
)

func driverInstalled() bool {
	s, err := powershell(findVDD + `$d.Count`)
	return err == nil && s != "" && s != "0"
}

type displayDevice struct {
	cb           uint32
	DeviceName   [32]uint16
	DeviceString [128]uint16
	StateFlags   uint32
	DeviceID     [128]uint16
	DeviceKey    [128]uint16
}

type devMode struct {
	DeviceName                              [32]uint16
	SpecVersion, DriverVersion, Size, Extra uint16
	Fields                                  uint32
	X, Y                                    int32
	Orientation, FixedOutput                uint32
	_                                       [5]int16
	FormName                                [32]uint16
	LogPixels                               uint16
	BitsPerPel, Width, Height, Flags, Freq  uint32
	_                                       [8]uint32
}

func enumDevices(name *uint16, i, flags int) (d displayDevice, ok bool) {
	d.cb = uint32(unsafe.Sizeof(d))
	r, _, _ := user32.NewProc("EnumDisplayDevicesW").Call(ptr(name), uintptr(i), ptr(&d), uintptr(flags))
	return d, r != 0
}

// findDisplay returns the Windows name of the virtual monitor, such as \\.\DISPLAY5.
func findDisplay() (name string, attached bool) {
	for i := 0; ; i++ {
		d, ok := enumDevices(nil, i, 0)
		if !ok {
			return name, false
		}
		hit := strings.Contains(syscall.UTF16ToString(d.DeviceString[:]), "Virtual Display Driver")
		for j := 0; !hit; j++ {
			m, ok := enumDevices(&d.DeviceName[0], j, 0)
			if !ok {
				break
			}
			hit = strings.Contains(syscall.UTF16ToString(m.DeviceID[:]), "MTT1337")
		}
		if hit {
			n := syscall.UTF16ToString(d.DeviceName[:])
			if d.StateFlags&1 != 0 {
				return n, true
			}
			if name == "" {
				name = n
			}
		}
	}
}

func modes(name string) (out []devMode) {
	for i := 0; ; i++ {
		var m devMode
		m.Size = uint16(unsafe.Sizeof(m))
		if r, _, _ := user32.NewProc("EnumDisplaySettingsW").Call(ptr(utf16p(name)), uintptr(i), ptr(&m)); r == 0 {
			return out
		}
		out = append(out, m)
	}
}

func currentMode(name string) (m devMode, ok bool) {
	m.Size = uint16(unsafe.Sizeof(m))
	r, _, _ := user32.NewProc("EnumDisplaySettingsW").Call(ptr(utf16p(name)), 0xFFFFFFFF, ptr(&m))
	return m, r != 0
}

// bestHz picks the fastest rate up to hz, or the slowest one above it.
func bestHz(name string, w, h, hz int) int {
	best, above := 0, 0
	for _, m := range modes(name) {
		if f := int(m.Freq); int(m.Width) != w || int(m.Height) != h {
			continue
		} else if f <= hz {
			best = max(best, f)
		} else if above == 0 || f < above {
			above = f
		}
	}
	if best == 0 {
		return above
	}
	return best
}

var (
	resRe    = regexp.MustCompile(`(?s)<resolutions>.*?</resolutions>`)
	cursorRe = regexp.MustCompile(`<HardwareCursor>\s*true\s*</HardwareCursor>`)
)

// addMode writes the iPad's exact size, both ways up, into the driver's settings.
func addMode(w, h, hz int) (changed bool, err error) {
	path := filepath.Join(vddDir, "vdd_settings.xml")
	old, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	var list strings.Builder
	for _, s := range [][2]int{{max(w, h), min(w, h)}, {min(w, h), max(w, h)}} {
		for _, r := range []int{hz, 60} {
			fmt.Fprintf(&list, "<resolution><width>%d</width><height>%d</height><refresh_rate>%d</refresh_rate></resolution>", s[0], s[1], r)
		}
	}
	if !resRe.Match(old) {
		return false, errors.New("the monitor driver's settings file is damaged; remove the driver and run setup again")
	}
	b := resRe.ReplaceAllLiteral(old, []byte("<resolutions>"+list.String()+"</resolutions>"))
	// Draw the cursor into the picture. Otherwise every report from a 1000 Hz
	// mouse counts as a screen update and floods the encoder.
	b = cursorRe.ReplaceAllLiteral(b, []byte("<HardwareCursor>false</HardwareCursor>"))
	if bytes.Equal(b, old) {
		return false, nil
	}
	if backup := path + ".before-wired-display"; !exists(backup) {
		os.WriteFile(backup, old, 0o644)
	}
	return true, os.WriteFile(path, b, 0o644)
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func waitFor(d time.Duration, f func() bool) bool {
	for end := time.Now().Add(d); ; time.Sleep(150 * time.Millisecond) {
		if f() {
			return true
		}
		if time.Now().After(end) {
			return false
		}
	}
}

// showDisplay adds the monitor to the desktop at the requested mode.
func showDisplay(w, h, hz int) (Display, error) {
	changed, err := addMode(w, h, hz)
	if err != nil {
		return Display{}, err
	}
	name, attached := findDisplay()
	if name == "" || changed {
		script := findVDD + `if(!$d){throw 'The monitor driver is missing. Run setup again.'};`
		if changed {
			script += `if($d[0].Status -eq 'OK'){$d|Disable-PnpDevice -Confirm:$false};`
		}
		if _, err := powershell(script + `$d|Enable-PnpDevice -Confirm:$false`); err != nil {
			return Display{}, err
		}
		if !waitFor(8*time.Second, func() bool { name, attached = findDisplay(); return name != "" }) {
			return Display{}, errors.New("the driver started but no monitor appeared; restart the PC once")
		}
	}
	if !attached {
		extend := func() { user32.NewProc("SetDisplayConfig").Call(0, 0, 0, 0, 0x80|0x4) } // apply, extend
		waitFor(2*time.Second, func() bool { name, attached = findDisplay(); return attached })
		if !attached {
			extend()
		}
		if !waitFor(5*time.Second, func() bool { name, attached = findDisplay(); return attached }) {
			return Display{}, errors.New("press Windows + P and choose Extend")
		}
	}
	best := 0
	if !waitFor(4*time.Second, func() bool { best = bestHz(name, w, h, hz); return best > 0 }) {
		seen := map[string]bool{}
		for _, m := range modes(name) {
			seen[fmt.Sprintf("%dx%d@%d", m.Width, m.Height, m.Freq)] = true
		}
		log.Printf("%s offers %v", name, slices.Sorted(maps.Keys(seen)))
		return Display{}, fmt.Errorf("Windows doesn't offer %d × %d on the new monitor", w, h)
	}
	cur, ok := currentMode(name)
	if !ok || int(cur.Width) != w || int(cur.Height) != h || int(cur.Freq) != best {
		m := devMode{Width: uint32(w), Height: uint32(h), Freq: uint32(best), Fields: 0x80000 | 0x100000 | 0x400000}
		m.Size = uint16(unsafe.Sizeof(m))
		r, _, _ := user32.NewProc("ChangeDisplaySettingsExW").Call(ptr(utf16p(name)), ptr(&m), 0, 1, 0)
		if int32(r) != 0 {
			return Display{}, fmt.Errorf("Windows refused %d × %d at %d Hz (code %d)", w, h, best, int32(r))
		}
	}
	var d Display
	if !waitFor(4*time.Second, func() bool { d, ok = findOutput(name); return ok && d.W == w && d.H == h }) {
		return Display{}, errors.New("the graphics driver hasn't picked up the new monitor yet")
	}
	d.Hz = best
	log.Printf("monitor %+v", d)
	return d, nil
}

func hideDisplay() {
	if name, _ := findDisplay(); name == "" {
		return
	}
	if _, err := powershell(findVDD + `$d|Disable-PnpDevice -Confirm:$false`); err != nil {
		log.Printf("hiding the monitor: %v", err)
	}
}

type comObject struct{ vtbl *[32]uintptr }

func (o *comObject) call(i int, args ...uintptr) uintptr {
	r, _, _ := syscall.SyscallN(o.vtbl[i], append([]uintptr{ptr(o)}, args...)...)
	return r
}
func (o *comObject) release() { o.call(2) }

// findOutput maps a Windows display name to the indexes that FFmpeg uses.
func findOutput(name string) (Display, bool) {
	iid := syscall.GUID{Data1: 0x770aae78, Data2: 0xf26f, Data3: 0x4dba, Data4: [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
	var f *comObject
	if hr, _, _ := dxgi.NewProc("CreateDXGIFactory1").Call(ptr(&iid), ptr(&f)); int32(hr) < 0 || f == nil {
		return Display{}, false
	}
	defer f.release()
	for ai := 0; ; ai++ {
		var a *comObject
		if int32(f.call(7, uintptr(ai), ptr(&a))) < 0 || a == nil {
			return Display{}, false
		}
		for oi := 0; ; oi++ {
			var o *comObject
			if int32(a.call(7, uintptr(oi), ptr(&o))) < 0 || o == nil {
				break
			}
			var desc struct {
				Name       [32]uint16
				L, T, R, B int32
				Attached   int32
				Rotation   uint32
				Monitor    uintptr
			}
			hr := o.call(7, ptr(&desc))
			o.release()
			if int32(hr) >= 0 && syscall.UTF16ToString(desc.Name[:]) == name {
				a.release()
				return Display{Name: name, Adapter: ai, Output: oi, X: int(desc.L), Y: int(desc.T),
					W: int(desc.R - desc.L), H: int(desc.B - desc.T)}, true
			}
		}
		a.release()
	}
}

// --- Touch and pencil ------------------------------------------------------

type pointerInfo struct {
	Type, ID, Frame, Flags uint32
	Source, Target         uintptr
	X, Y                   int32
	_                      [6]int32
	Time, History          uint32
	InputData              int32
	KeyStates              uint32
	PerfCount              uint64
	Button                 uint32
	_                      uint32
}

// pointerRecord is POINTER_TYPE_INFO. Pen and touch share the space after Info.
type pointerRecord struct {
	Type uint32
	_    uint32
	Info pointerInfo
	More [12]uint32
}

var pointerDevice [2]uintptr

func injectContacts(pen bool, cs []Contact) error {
	i, kind, count := 0, 2, 10
	if pen {
		i, kind, count = 1, 3, 1
	}
	if pointerDevice[i] == 0 {
		p := user32.NewProc("CreateSyntheticPointerDevice")
		if p.Find() != nil {
			return errors.New("needs Windows 10 version 1809 or later")
		}
		h, _, err := p.Call(uintptr(kind), uintptr(count), 1)
		if h == 0 {
			return err
		}
		pointerDevice[i] = h
	}
	// These coordinates count from the corner of the whole desktop, not from
	// the main monitor.
	metric := func(n uintptr) int { r, _, _ := user32.NewProc("GetSystemMetrics").Call(n); return int(int32(r)) }
	ox, oy := metric(76), metric(77)
	rec := make([]pointerRecord, 0, len(cs))
	for _, c := range cs {
		if len(rec) == count {
			break
		}
		r := pointerRecord{Type: uint32(kind)}
		r.Info.Type, r.Info.ID = uint32(kind), uint32(c.ID)
		if pen {
			r.Info.ID = 0
		}
		r.Info.X, r.Info.Y = int32(c.X-ox), int32(c.Y-oy)
		const inRange, contact = 0x2, 0x4
		switch c.Phase {
		case down:
			r.Info.Flags = 0x10000 | inRange | contact
		case move:
			r.Info.Flags = 0x20000 | inRange | contact
		case up:
			r.Info.Flags = 0x40000
		case cancelled:
			r.Info.Flags = 0x40000 | 0x8000
		}
		if pen {
			r.More[1] = 1 | 4 | 8 // pressure and both tilts are valid
			r.More[2] = uint32(c.Pressure)
			r.More[4], r.More[5] = uint32(int32(c.TiltX)), uint32(int32(c.TiltY))
		} else {
			r.More[1] = 1 | 4 // contact area and pressure are valid
			r.More[2], r.More[3] = uint32(r.Info.X-8), uint32(r.Info.Y-8)
			r.More[4], r.More[5] = uint32(r.Info.X+8), uint32(r.Info.Y+8)
			r.More[11] = 512
		}
		rec = append(rec, r)
	}
	r, _, err := user32.NewProc("InjectSyntheticPointerInput").Call(pointerDevice[i], ptr(&rec[0]), uintptr(len(rec)))
	if r == 0 {
		return err
	}
	return nil
}

func releaseTouch() {
	for _, h := range pointerDevice {
		if h != 0 {
			user32.NewProc("DestroySyntheticPointerDevice").Call(h)
		}
	}
}

// --- Wi-Fi ------------------------------------------------------------------

// adminOnly hides a file from programs without administrator rights, which can
// otherwise read everything in Program Files.
func adminOnly(path string) error {
	c := exec.Command("icacls", path, "/inheritance:r", "/grant:r", "*S-1-5-32-544:F", "*S-1-5-18:F") // Administrators, SYSTEM
	hideConsole(c)
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

// favourWiFi sends the connection ahead of other traffic, and stops Windows
// from pausing Wi-Fi to look for networks. Both are best effort: the function
// it returns puts things back.
func favourWiFi(c *net.TCPConn) (undo func()) {
	var qos, wlan uintptr
	if qwave.Load() == nil {
		version := [2]uint16{1, 0}
		if r, _, err := qwave.NewProc("QOSCreateHandle").Call(ptr(&version), ptr(&qos)); r == 0 {
			log.Printf("Wi-Fi priority: %v", err)
			qos = 0
		} else if raw, err := c.SyscallConn(); err == nil {
			raw.Control(func(fd uintptr) {
				var flow uint32
				// 3 is audio and video, 2 is for apps that manage their own rate.
				if r, _, err := qwave.NewProc("QOSAddSocketToFlow").Call(qos, fd, 0, 3, 2, ptr(&flow)); r == 0 {
					log.Printf("Wi-Fi priority: %v", err)
				}
			})
		}
	}
	if wlanapi.Load() == nil {
		var version uint32
		if r, _, _ := wlanapi.NewProc("WlanOpenHandle").Call(2, 0, ptr(&version), ptr(&wlan)); r != 0 {
			wlan = 0 // no Wi-Fi in this PC; it may still reach the iPad through a router
		}
	}
	if wlan != 0 {
		type wlanInterface struct {
			ID    syscall.GUID
			Name  [256]uint16
			State uint32
		}
		var list *struct {
			Count, Index uint32
			First        wlanInterface
		}
		if r, _, _ := wlanapi.NewProc("WlanEnumInterfaces").Call(wlan, 0, ptr(&list)); r == 0 {
			items := unsafe.Slice(&list.First, list.Count)
			for i := range items {
				on := int32(1)
				// 3 is media streaming mode. It lasts until the handle closes.
				if r, _, _ := wlanapi.NewProc("WlanSetInterface").Call(wlan, ptr(&items[i].ID), 3, 4, ptr(&on), 0); r != 0 {
					log.Printf("Wi-Fi streaming mode: code %d", r)
				}
			}
			wlanapi.NewProc("WlanFreeMemory").Call(ptr(list))
		}
	}
	return func() {
		if qos != 0 {
			qwave.NewProc("QOSCloseHandle").Call(qos)
		}
		if wlan != 0 {
			wlanapi.NewProc("WlanCloseHandle").Call(wlan, 0)
		}
	}
}

// --- USB network link for the web version ----------------------------------

func usbNetworkIP() string {
	size := uint32(32 << 10)
	for range 3 {
		b := make([]byte, size)
		r, _, _ := iphlpapi.NewProc("GetAdaptersInfo").Call(ptr(&b[0]), ptr(&size))
		if r == 111 {
			continue // buffer too small; size now holds the right value
		}
		if r != 0 {
			return ""
		}
		for a := (*syscall.IpAdapterInfo)(unsafe.Pointer(&b[0])); a != nil; a = a.Next {
			desc := cstr(a.Description[:])
			ip := cstr(a.IpAddressList.IpAddress.String[:])
			if strings.Contains(desc, "Apple Mobile Device Ethernet") && ip != "0.0.0.0" {
				return ip
			}
		}
		return ""
	}
	return ""
}

func cstr(b []byte) string {
	s, _, _ := strings.Cut(string(b), "\x00")
	return s
}

// --- Start with Windows ----------------------------------------------------

const taskName = "Relay Display"

func autostartOn() bool {
	c := exec.Command("schtasks", "/query", "/tn", taskName)
	hideConsole(c)
	return c.Run() == nil
}

// setAutostart uses a scheduled task, because Windows blocks ordinary startup
// entries for apps that need administrator permission. The task runs a copy in
// Program Files: other programs could replace the downloaded one and gain
// administrator rights at the next sign-in.
func setAutostart(on bool) error {
	if !on {
		if !autostartOn() {
			return nil
		}
		_, err := powershell(fmt.Sprintf(`Unregister-ScheduledTask -TaskName '%s' -Confirm:$false`, taskName))
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	installed := filepath.Join(dataDir(), "RelayDisplay.exe")
	if !strings.EqualFold(exe, installed) {
		b, err := os.ReadFile(exe)
		if err != nil {
			return err
		}
		if err := os.WriteFile(installed, b, 0o755); err != nil {
			return err
		}
	}
	// The defaults would skip the task on battery and stop it after three days.
	_, err = powershell(fmt.Sprintf(`$u=[Security.Principal.WindowsIdentity]::GetCurrent().Name;`+
		`$a=New-ScheduledTaskAction -Execute '"%s"' -Argument '%s';`+
		`$t=New-ScheduledTaskTrigger -AtLogOn -User $u;`+
		`$p=New-ScheduledTaskPrincipal -UserId $u -LogonType Interactive -RunLevel Highest;`+
		`$s=New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit 0 -MultipleInstances IgnoreNew;`+
		`Register-ScheduledTask -TaskName '%s' -Action $a -Trigger $t -Principal $p -Settings $s -Force|Out-Null`, installed, backgroundFlag, taskName))
	return err
}

// --- One-time setup --------------------------------------------------------

const (
	vddURL = "https://github.com/VirtualDrivers/Virtual-Display-Driver/releases/download/25.7.23/VirtualDisplayDriver-x86.Driver.Only.zip"
	vddSum = "e24210692b442b39af763536330ce78b423f19342b7a7792c26de3944e418b3a"
	nefURL = "https://github.com/nefarius/nefcon/releases/download/v1.14.0/nefcon_v1.14.0.zip"
	nefSum = "a15557da24a9efca203158de3b43b0eaf982db231f0194031f1ed428bc13e669"
	ffBase = "https://github.com/BtbN/FFmpeg-Builds/releases/download/latest/"
)

func installAll(step func(string)) error {
	if !encoderInstalled() {
		if err := installEncoder(step); err != nil {
			return fmt.Errorf("Video encoder: %w", err)
		}
	}
	if !driverInstalled() {
		if err := installDriver(step); err != nil {
			return fmt.Errorf("Monitor driver: %w", err)
		}
	}
	return nil
}

func installEncoder(step func(string)) error {
	tmp := filepath.Join(dataDir(), "encoder.zip")
	defer os.Remove(tmp)
	var err error
	// shortcut: follows FFmpeg 8.1 while that branch is built, then the main branch
	for _, n := range []string{"ffmpeg-n8.1-latest-win64-gpl-8.1.zip", "ffmpeg-master-latest-win64-gpl.zip"} {
		if err = download(ffBase+n, tmp, "", func(p int) { step(fmt.Sprintf("Downloading the video encoder, %d%%", p)) }); err == nil {
			break
		}
	}
	if err != nil {
		return err
	}
	step("Unpacking the video encoder")
	part := ffmpegPath() + ".part"
	if err := unzip(tmp, func(name string) string {
		if strings.HasSuffix(name, "/bin/ffmpeg.exe") {
			return part
		}
		return ""
	}); err != nil {
		return err
	}
	return os.Rename(part, ffmpegPath())
}

func installDriver(step func(string)) error {
	tmp := filepath.Join(dataDir(), "setup")
	defer os.RemoveAll(tmp)
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return err
	}
	step("Downloading the monitor driver")
	quiet := func(int) {}
	for _, f := range [][3]string{{vddURL, vddSum, "vdd.zip"}, {nefURL, nefSum, "nef.zip"}} {
		z := filepath.Join(tmp, f[2])
		if err := download(f[0], z, f[1], quiet); err != nil {
			return err
		}
		if err := unzip(z, func(name string) string {
			if strings.HasPrefix(name, "VirtualDisplayDriver/") || name == "x64/nefconc.exe" {
				return filepath.Join(tmp, filepath.Base(name))
			}
			return ""
		}); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(vddDir, 0o755); err != nil {
		return err
	}
	settings, err := os.ReadFile(filepath.Join(tmp, "vdd_settings.xml"))
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(vddDir, "vdd_settings.xml"), settings, 0o644); err != nil {
		return err
	}
	step("Installing the monitor driver")
	// Trust only the publisher's own certificate, so Windows installs without a prompt.
	if _, err := powershell(fmt.Sprintf(`$c=New-Object Security.Cryptography.X509Certificates.X509Certificate2Collection;$c.Import('%s');`+
		`$s=New-Object Security.Cryptography.X509Certificates.X509Store('TrustedPublisher','LocalMachine');$s.Open('ReadWrite');`+
		`$c|?{$_.Subject -like 'CN=SignPath Foundation,*'}|%%{$s.Add($_)};$s.Close()`, filepath.Join(tmp, "mttvdd.cat"))); err != nil {
		return err
	}
	c := exec.Command(filepath.Join(tmp, "nefconc.exe"), "install", filepath.Join(tmp, "MttVDD.inf"), `Root\MttVDD`)
	hideConsole(c)
	c.Dir = tmp
	out, err := c.CombinedOutput()
	log.Printf("driver install: %s", bytes.TrimSpace(out))
	if !waitFor(20*time.Second, driverInstalled) {
		return fmt.Errorf("Windows didn't accept it (%v). Restart the PC and run setup again", err)
	}
	hideDisplay()
	return nil
}

func removeDriver() error {
	_, err := powershell(findVDD + `$inf=@(Get-CimInstance Win32_PnPSignedDriver|?{$_.HardWareID -contains 'Root\MttVDD'}|%{$_.InfName}|select -Unique);` +
		`$d|%{pnputil /remove-device $_.InstanceId|Out-Null};$inf|?{$_}|%{pnputil /delete-driver $_ /uninstall /force|Out-Null};` +
		`$s=New-Object Security.Cryptography.X509Certificates.X509Store('TrustedPublisher','LocalMachine');$s.Open('ReadWrite');` +
		`@($s.Certificates|?{$_.Subject -like 'CN=SignPath Foundation,*'})|%{$s.Remove($_)};$s.Close()`)
	return err
}

func download(url, path, sum string, progress func(int)) error {
	resp, err := http.Get(url)
	if err != nil {
		return fmt.Errorf("download failed, check your internet connection (%w)", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download failed: %s", resp.Status)
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	var n int64
	last := -1
	buf := make([]byte, 1<<20)
	for {
		k, rerr := resp.Body.Read(buf)
		if k > 0 {
			if _, err := f.Write(buf[:k]); err != nil {
				return err
			}
			h.Write(buf[:k])
			n += int64(k)
			if p := int(n * 100 / max(resp.ContentLength, n)); p != last {
				last = p
				progress(p)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return fmt.Errorf("download was interrupted (%w)", rerr)
		}
	}
	if sum != "" && hex.EncodeToString(h.Sum(nil)) != sum {
		return errors.New("the download doesn't match the expected file, so it was not used")
	}
	return f.Close()
}

// unzip extracts the entries for which dest returns a path.
func unzip(path string, dest func(string) string) error {
	z, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer z.Close()
	found := false
	for _, e := range z.File {
		to := dest(e.Name)
		if to == "" || e.FileInfo().IsDir() {
			continue
		}
		found = true
		r, err := e.Open()
		if err != nil {
			return err
		}
		f, err := os.Create(to)
		if err == nil {
			_, err = io.Copy(f, r)
			err = errors.Join(err, f.Close())
		}
		r.Close()
		if err != nil {
			return err
		}
	}
	if !found {
		return errors.New("the download has an unexpected layout")
	}
	return nil
}
