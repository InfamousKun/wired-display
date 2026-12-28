package main

import (
	"bufio"
	"context"
	"embed"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"time"
)

//go:embed ui
var ui embed.FS

func servePage(w http.ResponseWriter, name string) {
	b, err := ui.ReadFile(name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Write(b)
}

func serveIcon(w http.ResponseWriter, _ *http.Request) {
	b, _ := ui.ReadFile("ui/icon.png")
	w.Header().Set("Content-Type", "image/png")
	w.Write(b)
}

// serveWeb offers the web version, but only on the network link that an iPad's
// Personal Hotspot creates over USB. It never listens on Wi-Fi or a LAN.
func (a *App) serveWeb(ctx context.Context) {
	for ctx.Err() == nil {
		ip := usbNetworkIP()
		if ip == "" || !a.ready() {
			pause(ctx, 2*time.Second)
			continue
		}
		addr := net.JoinHostPort(ip, strconv.Itoa(webPort))
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			log.Printf("web version: %v", err)
			pause(ctx, 3*time.Second)
			continue
		}
		srv := &http.Server{Handler: a.webHandler(addr), ReadHeaderTimeout: 5 * time.Second}
		a.update(func(s *Status) { s.WebURL = "http://" + addr })
		log.Printf("web version on %s", addr)
		go func() {
			for ctx.Err() == nil && usbNetworkIP() == ip {
				pause(ctx, 2*time.Second)
			}
			srv.Close()
		}()
		srv.Serve(ln)
		a.update(func(s *Status) { s.WebURL = "" })
	}
}

func (a *App) webHandler(addr string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { servePage(w, "ui/ipad.html") })
	mux.HandleFunc("GET /icon.png", serveIcon)
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, a.status()) })
	mux.HandleFunc("GET /stream", a.webStream)
	mux.HandleFunc("POST /touch", func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil {
			http.Error(w, "too large", http.StatusBadRequest)
			return
		}
		touch.feed(b)
		w.WriteHeader(http.StatusNoContent)
	})
	return sameOrigin(mux, func(host string) bool { return host == addr })
}

func (a *App) webStream(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	num := func(k string) int { n, _ := strconv.Atoi(q.Get(k)); return n }
	cl, err := Client{W: num("w"), H: num("h"), Hz: num("hz"), HEVC: q.Get("hevc") == "1"}.check()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, done, err := a.claim(r.Context(), "web")
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	defer done()
	a.update(func(s *Status) { s.Via, s.Delay = "USB cable", 0 })
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	rc := http.NewResponseController(w)
	rc.Flush()
	a.stream(ctx, cl, 80, &webSink{w: w, rc: rc})
}

// webSink forwards fragmented MP4 one box at a time.
type webSink struct {
	w  io.Writer
	rc *http.ResponseController
}

func (*webSink) muxer(hevc bool) []string {
	tag := "avc1"
	if hevc {
		tag = "hvc1"
	}
	return []string{"-tag:v", tag, "-f", "mp4", "-movflags", "+frag_every_frame+empty_moov+default_base_moof"}
}

func (s *webSink) next(r *bufio.Reader, _ Display) (int, time.Duration, error) {
	h, err := r.Peek(8)
	if err != nil {
		return 0, 0, err
	}
	size, kind := int64(binary.BigEndian.Uint32(h)), string(h[4:8])
	if size < 8 {
		return 0, 0, fmt.Errorf("bad box size %d", size)
	}
	b := make([]byte, size)
	if _, err := io.ReadFull(r, b); err != nil {
		return 0, 0, err
	}
	start := time.Now()
	s.rc.SetWriteDeadline(start.Add(6 * time.Second))
	if _, err := s.w.Write(b); err != nil {
		return 0, 0, err
	}
	if err := s.rc.Flush(); err != nil {
		return 0, 0, err
	}
	if kind != "mdat" {
		return 0, 0, nil
	}
	return len(b), time.Since(start), nil
}
