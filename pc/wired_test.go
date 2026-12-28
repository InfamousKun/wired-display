//go:build !windows

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var unplugged atomic.Bool // hides the cabled device

// fakeMux plays Apple's USB service with one cabled and one Wi-Fi device, and
// hands accepted connections to the test, which plays the iPad app.
func fakeMux(t *testing.T) chan net.Conn {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	usbmuxAddr = ln.Addr().String()
	out := make(chan net.Conn, 4)
	reply := func(c net.Conn, body string) {
		p := `<?xml version="1.0"?><!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "x"><plist version="1.0">` + body + `</plist>`
		h := make([]byte, 16)
		binary.LittleEndian.PutUint32(h, uint32(16+len(p)))
		c.Write(append(h, p...))
	}
	dev := func(id int, kind string) string {
		return fmt.Sprintf(`<dict><key>DeviceID</key><integer>%d</integer><key>Properties</key><dict><key>ConnectionSpeed</key><integer>480000000</integer><key>ConnectionType</key><string>%s</string><key>Data</key><data>AAEC</data></dict></dict>`, id, kind)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			h := make([]byte, 16)
			io.ReadFull(c, h)
			b := make([]byte, binary.LittleEndian.Uint32(h)-16)
			io.ReadFull(c, b)
			switch s := string(b); {
			case strings.Contains(s, "ListDevices") && unplugged.Load():
				reply(c, `<dict><key>DeviceList</key><array>`+dev(3, "Network")+`</array></dict>`)
			case strings.Contains(s, "ListDevices"):
				reply(c, `<dict><key>DeviceList</key><array>`+dev(3, "Network")+dev(7, "USB")+`</array></dict>`)
			case strings.Contains(s, "<integer>7</integer>") && strings.Contains(s, "<integer>45340</integer>"): // 7345 byte-swapped
				reply(c, `<dict><key>MessageType</key><string>Result</string><key>Number</key><integer>0</integer></dict>`)
				out <- c
			default:
				reply(c, `<dict><key>Number</key><integer>3</integer></dict>`)
			}
		}
	}()
	return out
}

func newApp() *App {
	a := &App{kick: make(chan struct{}, 1), quit: func() {}}
	a.checkSetup()
	return a
}

type pad struct {
	t *testing.T
	l *link
}

func (p pad) hello(w, h int, hevc bool) {
	b, _ := json.Marshal(Client{w, h, 60, hevc})
	p.l.send('H', b)
}

// video answers heartbeats and returns a config of the given width plus n frames
// as a playable stream.
func (p pad) video(width, n int) (config []byte, annexB []byte) {
	p.t.Helper()
	sc := []byte{0, 0, 0, 1}
	for n > 0 {
		p.l.c.SetReadDeadline(time.Now().Add(20 * time.Second))
		var h [4]byte
		if _, err := io.ReadFull(p.l.c, h[:]); err != nil {
			p.t.Fatal(err)
		}
		b := make([]byte, binary.BigEndian.Uint32(h[:]))
		if _, err := io.ReadFull(p.l.c, b); err != nil {
			p.t.Fatal(err)
		}
		switch b[0] {
		case 'P':
			p.l.send('P')
		case 'C':
			config, annexB = b[1:], nil
			r := config[5:]
			if config[0] == 1 { // avcC: one SPS then one PPS
				n := int(binary.BigEndian.Uint16(r[6:]))
				annexB = append(append(annexB, sc...), r[8:8+n]...)
				r = r[8+n+1:]
				annexB = append(append(annexB, sc...), r[2:2+int(binary.BigEndian.Uint16(r))]...)
			} else { // hvcC arrays
				k := int(r[22])
				r = r[23:]
				for ; k > 0; k-- {
					c := int(binary.BigEndian.Uint16(r[1:]))
					r = r[3:]
					for ; c > 0; c-- {
						n := int(binary.BigEndian.Uint16(r))
						annexB = append(append(annexB, sc...), r[2:2+n]...)
						r = r[2+n:]
					}
				}
			}
		case 'V':
			if config == nil || int(binary.BigEndian.Uint16(config[1:])) != width {
				continue // still the previous run
			}
			if len(annexB) < 400 && b[1] != 1 {
				p.t.Fatal("a run must start with a keyframe")
			}
			for f := b[2:]; len(f) > 4; {
				n := int(binary.BigEndian.Uint32(f))
				annexB = append(append(annexB, sc...), f[4:4+n]...)
				f = f[4+n:]
			}
			n--
		}
	}
	return config, annexB
}

func decode(t *testing.T, format string, stream []byte) string {
	t.Helper()
	c := exec.Command("ffmpeg", "-v", "error", "-xerror", "-f", format, "-i", "pipe:0", "-f", "framecrc", "-")
	c.Stdin = bytes.NewReader(stream)
	var e bytes.Buffer
	c.Stderr = &e
	out, err := c.Output()
	if err != nil {
		t.Fatalf("decode: %v %s", err, e.String())
	}
	return string(out)
}

func TestCable(t *testing.T) {
	bad := Encoder{"broken", false, func(Display, int, int) []string { return []string{"-f", "lavfi", "-i", "nosuchsource"} }}
	for _, tc := range []struct {
		name string
		hevc bool
		encs []Encoder
	}{{"h264", false, []Encoder{simHEVC, bad, simH264}}, {"hevc", true, []Encoder{bad, simHEVC}}} {
		t.Run(tc.name, func(t *testing.T) {
			simEncoders = tc.encs
			conns := fakeMux(t)
			ctx, cancel := context.WithCancel(context.Background())
			a := newApp()
			finished := make(chan struct{})
			go func() { a.watch(ctx); close(finished) }()
			defer func() { cancel(); <-finished }()

			p := pad{t, &link{c: <-conns}}
			p.hello(641, 480, tc.hevc) // odd width must be rounded down
			_, video := p.video(640, 90)
			if got := decode(t, tc.name, video); strings.Count(got, "\n0,") < 88 || !strings.Contains(got, "640x480") {
				t.Fatalf("decoded:\n%.300s", got)
			}
			if s := a.status(); s.Phase != "live" || !s.Device {
				t.Fatalf("status %+v", s)
			}

			p.l.send('T', []byte{0, down, 0, 0, 0xff, 0xff, 0, 0, 0x80, 0, 0, 0})
			p.hello(480, 640, tc.hevc) // rotate
			_, video = p.video(480, 30)
			if got := decode(t, tc.name, video); !strings.Contains(got, "480x640") {
				t.Fatalf("after rotation:\n%.300s", got)
			}

			p.l.c.Close() // unplug, then plug back in
			p = pad{t, &link{c: <-conns}}
			p.hello(640, 480, tc.hevc)
			p.video(640, 10)
		})
	}
}

// TestWiFi pairs over the cable, unplugs, streams over the network, and plugs in again.
func TestWiFi(t *testing.T) {
	simEncoders = []Encoder{simH264}
	conns := fakeMux(t)
	network := fakePad(t, func() []byte { return pairedKey() })
	defer unplugged.Store(false)
	ctx, cancel := context.WithCancel(context.Background())
	a := newApp()
	finished := make(chan struct{})
	go func() { a.watch(ctx); close(finished) }()
	defer func() { cancel(); <-finished }()

	p := pad{t, &link{c: <-conns}}
	p.hello(640, 480, false)
	if kind, key, err := readMsg(p.l.c); err != nil || kind != 'K' || !bytes.Equal(key, pairedKey()) {
		t.Fatalf("no key over the cable: %q %v", kind, err)
	}
	unplugged.Store(true)
	p.l.c.Close()

	p = pad{t, &link{c: <-network}}
	p.hello(640, 480, false)
	_, video := p.video(640, 60)
	if got := decode(t, "h264", video); strings.Count(got, "\n0,") < 58 {
		t.Fatalf("decoded:\n%.300s", got)
	}
	if s := a.status(); s.Phase != "live" || s.Via != "Wi-Fi" {
		t.Fatalf("status %+v", s)
	}

	unplugged.Store(false)
	<-conns // the check that the cable is ready
	p = pad{t, &link{c: <-conns}}
	p.hello(640, 480, false)
	p.video(640, 10)
	if s := a.status(); s.Via != "USB cable" {
		t.Fatalf("status %+v", s)
	}
}

func rec(id, phase, pen byte, x, y uint16) []byte {
	b := []byte{id, phase, pen, 0, 0, 0, 0, 0, 0xff, 0xff, 0xf6, 10}
	binary.BigEndian.PutUint16(b[4:], x)
	binary.BigEndian.PutUint16(b[6:], y)
	return b
}

func TestTouch(t *testing.T) {
	simContacts = nil
	tt := &Touch{active: map[byte]Contact{}, d: Display{X: -100, Y: 50, W: 1001, H: 501}}
	tt.feed(rec(4, move, 0, 0, 0)) // never started: ignored
	tt.feed(rec(0, down, 0, 65535, 65535))
	if c := simContacts; len(c) != 1 || c[0].X != 900 || c[0].Y != 550 || c[0].Pressure != 1024 || c[0].TiltX != -10 {
		t.Fatalf("%+v", c)
	}
	tt.feed(rec(1, down, 0, 0, 0)) // the first finger must be repeated
	if c := simContacts[1:]; len(c) != 2 || c[0].Phase != move || c[1].Phase != down {
		t.Fatalf("%+v", c)
	}
	simContacts = nil
	tt.feed(append(rec(1, move, 0, 5, 5), rec(1, up, 0, 5, 5)...)) // two updates, in order
	if c := simContacts; len(c) != 4 || c[1].Phase != move || c[3].Phase != up {
		t.Fatalf("%+v", c)
	}
	simContacts = nil
	tt.releaseAll()
	if len(simContacts) != 1 || simContacts[0].Phase != cancelled || len(tt.active) != 0 {
		t.Fatalf("%+v %+v", simContacts, tt.active)
	}
	tt.feed([]byte{1, 2, 3}) // malformed
}

func TestOnlyOwnPageMayPost(t *testing.T) {
	h := newApp().controlHandler()
	for _, tc := range []struct {
		host, origin string
		want         int
	}{{controlAddr, "http://" + controlAddr, 200}, {controlAddr, "http://evil.example", 403}, {controlAddr, "", 403}, {"evil.example", "http://evil.example", 403}} {
		r := httptest.NewRequest(http.MethodPost, "/quit", nil)
		r.Host = tc.host
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%+v: got %d", tc, w.Code)
		}
	}
}
