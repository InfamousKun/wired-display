// Relay Display turns an iPad into an extra Windows monitor over a USB cable or Wi-Fi.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

const (
	devicePort  = 7345             // the iPad app listens here, on its loopback only
	webPort     = 7346             // web version, served only on the iPad's USB network link
	controlAddr = "127.0.0.1:7347" // status window

	backgroundFlag = "--background" // started by Windows at sign-in: no window
)

// Status is what the control window and the iPad show.
type Status struct {
	Phase      string  `json:"phase"` // setup, installing, waiting, starting, live, error
	Message    string  `json:"message"`
	Help       string  `json:"help"`
	Driver     bool    `json:"driver"`
	Encoder    bool    `json:"encoder"`
	AppleUSB   bool    `json:"appleUsb"`
	Device     bool    `json:"device"`
	WebURL     string  `json:"webUrl"`
	Autostart  bool    `json:"autostart"`
	Resolution string  `json:"resolution"`
	Hz         int     `json:"hz"`
	FPS        float64 `json:"fps"`
	Mbps       float64 `json:"mbps"`
	Codec      string  `json:"codec"`
	Via        string  `json:"via"`   // USB cable or Wi-Fi
	Delay      float64 `json:"delay"` // round trip to the iPad in ms
}

type App struct {
	mu   sync.Mutex
	st   Status
	kick chan struct{}
	quit context.CancelFunc

	sess     sync.Mutex // held for the whole of one streaming session
	owner    string     // "", "app" or "web"
	stopSess context.CancelFunc

	setupMu   sync.Mutex
	lastGood  string // encoder that worked last time
	hideTimer *time.Timer
}

func (a *App) update(f func(*Status)) {
	a.mu.Lock()
	f(&a.st)
	a.mu.Unlock()
}

func (a *App) status() Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.st
}

func (a *App) phase(p, msg, help string) {
	a.update(func(s *Status) {
		if s.Phase != p || s.Message != msg {
			log.Printf("%s: %s %s", p, msg, help)
		}
		s.Phase, s.Message, s.Help = p, msg, help
		if p != "live" {
			s.FPS, s.Mbps = 0, 0
		}
	})
}

func (a *App) ready() bool {
	s := a.status()
	return s.Driver && s.Encoder && s.Phase != "installing"
}

// claim makes the caller the only active session. The native app may take over
// from the web version; the web version may not take over from the app.
func (a *App) claim(parent context.Context, who string) (context.Context, func(), error) {
	a.mu.Lock()
	if who == "web" && a.owner == "app" {
		a.mu.Unlock()
		return nil, nil, errors.New("The iPad app is already connected. Close it to use the web version.")
	}
	if a.stopSess != nil {
		a.stopSess()
	}
	a.mu.Unlock()

	a.sess.Lock()
	ctx, cancel := context.WithCancel(parent)
	a.mu.Lock()
	a.owner, a.stopSess = who, cancel
	if a.hideTimer != nil {
		a.hideTimer.Stop()
	}
	a.mu.Unlock()

	return ctx, func() {
		cancel()
		a.mu.Lock()
		a.owner, a.stopSess = "", nil
		// A short unplug should not shuffle every open window, so wait before
		// removing the monitor.
		a.hideTimer = time.AfterFunc(10*time.Second, func() {
			if a.sess.TryLock() {
				defer a.sess.Unlock()
				hideDisplay()
			}
		})
		a.mu.Unlock()
		a.phase("waiting", "Waiting for your iPad", "Open Relay Display on the iPad.")
		a.sess.Unlock()
	}, nil
}

// watch keeps looking for an iPad and serves it until ctx ends.
func (a *App) watch(ctx context.Context) {
	for ctx.Err() == nil {
		if err := a.tryDevice(ctx); err != nil && ctx.Err() == nil {
			log.Printf("iPad link: %v", err)
		}
		select {
		case <-ctx.Done():
		case <-a.kick:
		case <-time.After(time.Second):
		}
	}
}

func (a *App) idle(msg, help string) {
	a.mu.Lock()
	busy := a.owner != "" || a.st.Phase == "installing" || a.st.Phase == "error"
	a.mu.Unlock()
	if !busy {
		a.phase("waiting", msg, help)
	}
}

func (a *App) tryDevice(ctx context.Context) error {
	if !a.ready() {
		return nil
	}
	conn, d, msg, help := a.dialCable()
	if conn != nil {
		return a.serveNative(ctx, conn, d)
	}
	served, err := a.tryWiFi(ctx)
	if served {
		return err
	}
	if err != nil {
		msg, help = "An iPad on Wi-Fi didn't accept the connection", "Connect the cable once to pair it with this PC."
	} else if pairedKey() != nil {
		help += " Or open Relay Display on the iPad while it is on the same Wi-Fi as this PC."
	}
	a.idle(msg, help)
	return nil
}

// dialCable connects over USB, or says what is missing.
func (a *App) dialCable() (conn net.Conn, d Device, msg, help string) {
	devs, err := listDevices()
	a.update(func(s *Status) { s.AppleUSB = err == nil; s.Device = len(devs) > 0 })
	if err != nil {
		startAppleService()
		return nil, d, "Apple's USB driver isn't running",
			"Install iTunes from apple.com/itunes/download/win64, not the Microsoft Store version, then plug the iPad back in."
	}
	if len(devs) == 0 {
		return nil, d, "Plug in your iPad", "Use a data cable. If the iPad asks, tap Trust and enter its passcode."
	}
	for _, d := range devs {
		conn, err := dialDevice(d.ID, devicePort)
		if err == nil {
			return conn, d, "", ""
		}
		if errors.Is(err, errRefused) {
			msg, help = "iPad found", "Open Relay Display on the iPad and unlock it."
		} else {
			msg, help = "iPad found, but it isn't answering", "Unlock the iPad, tap Trust if asked, then plug it in again."
		}
	}
	return nil, d, msg, help
}

func main() {
	if platformStart() { // relaunched as administrator, or already running
		return
	}
	background := slices.Contains(os.Args[1:], backgroundFlag)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &App{kick: make(chan struct{}, 1), quit: cancel}

	ln, err := net.Listen("tcp", controlAddr)
	if err != nil {
		if background {
			return
		}
		if ownWindow("http://" + controlAddr) {
			openWindow("http://" + controlAddr) // another copy owns the port
		} else {
			fatalBox("Quit Wired Display first: right-click its icon beside the clock and choose Quit. Both apps use the same virtual monitor, so only one can run at a time.")
		}
		return
	}
	if err := os.MkdirAll(dataDir(), 0o755); err == nil {
		if f, err := os.Create(filepath.Join(dataDir(), "wired-display.log")); err == nil {
			log.SetOutput(io.MultiWriter(f, os.Stderr))
		}
	}
	go http.Serve(ln, a.controlHandler())

	defer startTray(func() { openWindow("http://" + controlAddr) }, cancel)()
	hideDisplay() // clear a monitor left behind by a crash
	a.checkSetup()
	if !background {
		openWindow("http://" + controlAddr)
	}
	go func() {
		on := autostartOn()
		if on { // keep the copy that Windows starts up to date
			if err := setAutostart(true); err != nil {
				log.Printf("start with Windows: %v", err)
			}
		}
		a.update(func(s *Status) { s.Autostart = on })
	}()
	go a.watch(ctx)
	go a.serveWeb(ctx)
	<-ctx.Done()

	a.mu.Lock()
	if a.stopSess != nil {
		a.stopSess()
	}
	a.mu.Unlock()
	a.sess.Lock()
	hideDisplay()
	releaseTouch()
	time.Sleep(200 * time.Millisecond) // let the window receive its last reply
}

// ownWindow tells this app's window from the one of Wired Display, which it is
// based on and shares its port with.
func ownWindow(url string) bool {
	c := http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get(url)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return bytes.Contains(b, []byte("<title>Relay Display</title>"))
}

func (a *App) checkSetup() {
	drv, enc := driverInstalled(), encoderInstalled()
	a.update(func(s *Status) { s.Driver, s.Encoder = drv, enc })
	if drv && enc {
		a.phase("waiting", "Looking for your iPad", "")
	} else {
		a.phase("setup", "One-time setup", "Installs the virtual monitor driver and the video encoder.")
	}
}

func (a *App) install() {
	if !a.setupMu.TryLock() {
		return
	}
	defer a.setupMu.Unlock()
	step := func(m string) { a.phase("installing", m, "This happens once.") }
	step("Starting setup")
	if err := installAll(step); err != nil {
		a.checkSetup()
		a.phase("error", "Setup didn't finish", err.Error())
		return
	}
	a.checkSetup()
}

func (a *App) controlHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { servePage(w, "ui/control.html") })
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, a.status()) })
	mux.HandleFunc("GET /log", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		b, _ := os.ReadFile(filepath.Join(dataDir(), "wired-display.log"))
		w.Write(b)
	})
	mux.HandleFunc("POST /install", func(w http.ResponseWriter, r *http.Request) { go a.install() })
	mux.HandleFunc("POST /remove", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		busy := a.owner != ""
		a.mu.Unlock()
		if busy {
			http.Error(w, "Disconnect the iPad first.", http.StatusConflict)
			return
		}
		if err := removeDriver(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		a.checkSetup()
	})
	mux.HandleFunc("POST /autostart", func(w http.ResponseWriter, r *http.Request) {
		on := r.URL.Query().Get("on") == "1"
		if err := setAutostart(on); err != nil {
			log.Printf("start with Windows: %v", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		a.update(func(s *Status) { s.Autostart = on })
	})
	mux.HandleFunc("GET /icon.png", serveIcon)
	mux.HandleFunc("POST /quit", func(w http.ResponseWriter, r *http.Request) { a.quit() })
	return sameOrigin(mux, func(host string) bool { return host == controlAddr })
}

// sameOrigin stops other web pages from reaching these endpoints, including by
// pointing their own domain name at this address.
func sameOrigin(h http.Handler, hostOK func(string) bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o := r.Header.Get("Origin")
		if !hostOK(r.Host) || (o != "" && o != "http://"+r.Host) || (r.Method == http.MethodPost && o == "") {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("reply: %v", err)
	}
}

func resolution(w, h int) string { return fmt.Sprintf("%d × %d", w, h) }
