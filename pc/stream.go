package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// Display is a live Windows monitor.
type Display struct {
	Name            string
	Adapter, Output int // DXGI indexes
	X, Y, W, H, Hz  int
}

// Encoder is one way to turn the monitor into video. They are tried in order.
type Encoder struct {
	Name string
	HEVC bool
	Args func(d Display, hz, mbps int) []string
}

// Sink receives finished video. Muxer is the FFmpeg container it wants.
type Sink interface {
	muxer(hevc bool) []string
	// next reads one frame from FFmpeg and forwards it. It reports the bytes
	// sent and how long the receiving side made us wait.
	next(r *bufio.Reader, d Display) (n int, blocked time.Duration, err error)
}

func rate(mbps, hz int) []string {
	return []string{"-b:v", fmt.Sprintf("%dM", mbps), "-maxrate", fmt.Sprintf("%dM", mbps),
		"-bufsize", fmt.Sprintf("%dk", mbps*4000/hz), "-g", fmt.Sprint(hz * 2), "-bf", "0"}
}

func grab(d Display, hz int, tail string) []string {
	return []string{"-init_hw_device", fmt.Sprintf("d3d11va=dx:%d", d.Adapter), "-filter_hw_device", "dx",
		"-filter_complex", fmt.Sprintf("ddagrab=output_idx=%d:framerate=%d:draw_mouse=1%s[v]", d.Output, hz, tail), "-map", "[v]"}
}

// live captures a frame when the screen changes, not on a timer: Windows' sleep
// is too coarse for 120 Hz. FFmpeg still paces to its nominal rate, so that is
// set higher than the screen can reach and the bitrate is scaled to match.
const nominal = 4

func live(d Display, hz int, tail string) []string {
	return grab(d, hz*nominal, ":dup_frames=0"+tail)
}

const toCPU = ",hwdownload,format=bgra,scale=out_color_matrix=bt709:out_range=tv,format=yuv420p"

func hw(name string, hevc bool, tail string, opts ...string) Encoder {
	return Encoder{name, hevc, func(d Display, hz, mbps int) []string {
		r := []string{"-b:v", fmt.Sprintf("%dM", mbps*nominal), "-maxrate", fmt.Sprintf("%dM", mbps*nominal),
			"-bufsize", fmt.Sprintf("%dk", mbps*4000/hz), "-g", fmt.Sprint(hz * 2), "-bf", "0"}
		if hevc { // state the real level, not the one for the nominal rate
			r = append(r, "-bsf:v", "hevc_metadata=level=5.1")
		}
		return slices.Concat(live(d, hz, tail), []string{"-c:v", strings.Fields(name)[0]}, opts, r)
	}}
}

var x264 = []string{"-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency", "-crf", "16", "-pix_fmt", "yuv420p"}

func encoders() []Encoder {
	if simEncoders != nil {
		return simEncoders
	}
	nv := []string{"-preset", "p4", "-tune", "ull", "-rc", "cbr", "-multipass", "qres", "-zerolatency", "1", "-delay", "0"}
	amf := []string{"-usage", "ultralowlatency", "-quality", "balanced", "-rc", "cbr", "-latency", "1", "-async_depth", "1"}
	qsv := []string{"-preset", "veryfast", "-async_depth", "1", "-low_delay_brc", "1", "-scenario", "displayremoting"}
	const qsvIn = ",hwmap=derive_device=qsv,format=qsv,vpp_qsv=format=nv12:async_depth=1"
	high := func(o []string, k string) []string { return append(slices.Clone(o), k, "high") }
	cpu := func(name string, tail func(d Display, hz int) []string) Encoder {
		return Encoder{name, false, func(d Display, hz, mbps int) []string {
			hz = min(hz, 60) // more is beyond most processors at this size
			return slices.Concat(tail(d, hz), x264, []string{"-maxrate", fmt.Sprintf("%dM", mbps), "-bufsize", fmt.Sprintf("%dk", mbps*4000/hz), "-g", fmt.Sprint(hz * 2)})
		}}
	}
	return []Encoder{
		hw("hevc_nvenc", true, "", high(nv, "-tier")...),
		hw("hevc_amf", true, "", high(amf, "-profile_tier")...),
		hw("hevc_qsv", true, qsvIn, qsv...),
		hw("h264_nvenc", false, "", nv...),
		hw("h264_amf", false, "", amf...),
		hw("h264_qsv", false, qsvIn, qsv...),
		// Laptops where the monitor and the NVIDIA encoder are on different chips.
		hw("hevc_nvenc (copied)", true, toCPU, high(nv, "-tier")...),
		hw("h264_nvenc (copied)", false, toCPU, nv...),
		cpu("libx264", func(d Display, hz int) []string { return grab(d, hz, toCPU) }),
		cpu("libx264 (basic capture)", func(d Display, hz int) []string {
			return []string{"-probesize", "32", "-analyzeduration", "0", "-f", "gdigrab", "-framerate", fmt.Sprint(hz), "-offset_x", fmt.Sprint(d.X), "-offset_y", fmt.Sprint(d.Y),
				"-video_size", fmt.Sprintf("%dx%d", d.W, d.H), "-i", "desktop"}
		}),
	}
}

var (
	errSlowLink = errors.New("the connection can't keep up")
	errRetry    = errors.New("trying a higher quality again")
	errNoVideo  = errors.New("no video from the encoder")
	errBlocked  = errors.New("Windows isn't letting apps capture the screen")
)

// captureBlocked finds FFmpeg's messages for a screen that Windows took away,
// as it does for the lock screen and admin prompts.
func captureBlocked(stderr string) bool {
	return strings.Contains(stderr, "Desktop duplication access denied") ||
		strings.Contains(stderr, "AcquireNextFrame failed") ||
		strings.Contains(stderr, "Failed to capture image")
}

// encoderFailed decides whether a run without a single frame is the encoder's
// fault. worked means that this encoder has shown a picture before.
func encoderFailed(err error, worked bool) bool {
	if errors.Is(err, errBlocked) {
		return false
	}
	// A sleeping screen sends nothing, whichever encoder is waiting for it.
	// shortcut: a proven encoder that hangs for good is retried for ever, check the display's power state if that is ever reported
	return !(worked && errors.Is(err, errNoVideo))
}

const minRate = 10 // Mb/s

// stream shows the monitor on the iPad until ctx ends, recovering from failures.
func (a *App) stream(ctx context.Context, cl Client, maxRate int, sink Sink) {
	hz := cl.Hz // never lowered: a late frame is better than half the frames
	mbps := min(max(cl.W*cl.H*hz/4_000_000, 40), maxRate)
	full, wait := mbps, time.Minute
	var retry time.Time
	first := 0 // encoders before this one have failed in this session
	empty := 0 // runs in a row that Windows ended before the first frame
	list := encoders()
	if i := slices.IndexFunc(list, func(e Encoder) bool { return e.Name == a.lastGood }); i > 0 {
		list = append([]Encoder{list[i]}, slices.Delete(slices.Clone(list), i, i+1)...)
	}
	a.phase("starting", "Starting your monitor", resolution(cl.W, cl.H))
	for ctx.Err() == nil {
		d, err := showDisplay(cl.W, cl.H, hz)
		if err != nil {
			a.phase("error", "Windows couldn't add the monitor", err.Error())
			pause(ctx, 3*time.Second)
			continue
		}
		touch.target(d)
		for first < len(list) && list[first].HEVC && !cl.HEVC {
			first++
		}
		if first >= len(list) {
			a.phase("error", "No video encoder worked on this PC", "Update your graphics driver. Trying again.")
			first = 0
			pause(ctx, 5*time.Second)
			continue
		}
		enc := list[first]
		frames, err := a.pump(ctx, enc, d, min(hz, d.Hz), mbps, retry, sink)
		touch.releaseAll()
		if ctx.Err() != nil {
			return
		}
		log.Printf("%s stopped after %d frames: %v", enc.Name, frames, err)
		switch {
		case errors.Is(err, errSlowLink) && mbps > minRate:
			mbps = max(mbps*6/10, minRate)
			retry = time.Now().Add(wait)
			wait *= 2
		case errors.Is(err, errRetry):
			mbps, retry = min(mbps*10/6+1, full), time.Now().Add(wait)
			if mbps == full {
				retry = time.Time{}
			}
		case frames == 0 && encoderFailed(err, enc.Name == a.lastGood):
			first++
		default: // lock screen, admin prompt, sleep, display change: same settings again
			if frames > 0 {
				empty = 0
			} else {
				empty++
			}
			a.phase("starting", "Reconnecting the picture", "Windows interrupted the screen. This is normal after a lock or an admin prompt.")
			pause(ctx, max(500*time.Millisecond, time.Duration(min(empty, 5))*time.Second))
		}
	}
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// pump runs one FFmpeg process and forwards its frames. After retry, unless it
// is zero, pump stops at a still moment so that a higher bitrate can be tried.
func (a *App) pump(ctx context.Context, enc Encoder, d Display, hz, mbps int, retry time.Time, sink Sink) (shown int, err error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	args := slices.Concat([]string{"-hide_banner", "-loglevel", "warning", "-nostdin", "-fflags", "nobuffer"},
		enc.Args(d, hz, mbps), []string{"-fps_mode", "passthrough", "-flush_packets", "1"}, sink.muxer(enc.HEVC), []string{"pipe:1"})
	log.Printf("%s: %v", enc.Name, args)
	cmd := exec.CommandContext(ctx, ffmpegPath(), args...)
	hideConsole(cmd)
	raisePriority(cmd)
	var errs tail
	cmd.Stderr = &errs
	out, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	defer func() {
		cancel(nil)
		cmd.Wait()
		if s := errs.String(); s != "" {
			log.Printf("ffmpeg: %s", s)
			if shown == 0 && captureBlocked(s) {
				err = errBlocked
			}
		}
	}()

	var frames, sent, blocked atomic.Int64
	go func() {
		const every = 2 * time.Second
		slow := 0
		var lf, ls, lb int64
		for tick := 1; ; tick++ {
			select {
			case <-ctx.Done():
				return
			case <-time.After(every):
			}
			f, s, b := frames.Load(), sent.Load(), blocked.Load()
			if f == 0 {
				if tick >= 6 {
					cancel(errNoVideo)
					return
				}
				continue
			}
			// A still screen sends nothing, so few frames is not a fault.
			a.update(func(st *Status) {
				st.FPS, st.Mbps = float64(f-lf)/every.Seconds(), float64(s-ls)*8/1e6/every.Seconds()
			})
			// Changing the rate restarts the encoder, so do it while nothing moves.
			if f == lf && !retry.IsZero() && time.Now().After(retry) {
				cancel(errRetry)
				return
			}
			if time.Duration(b-lb) > every/2 {
				slow++
			} else {
				slow = 0
			}
			lf, ls, lb = f, s, b
			if slow >= 2 {
				cancel(errSlowLink)
				return
			}
		}
	}()

	r := bufio.NewReaderSize(out, 1<<20)
	for {
		n, wait, err := sink.next(r, d)
		if err != nil {
			if c := context.Cause(ctx); c != nil {
				err = c
			}
			return int(frames.Load()), err
		}
		if n == 0 {
			continue
		}
		sent.Add(int64(n))
		blocked.Add(int64(wait))
		if frames.Add(1) == 1 {
			a.lastGood = enc.Name
			codec := "H.264"
			if enc.HEVC {
				codec = "HEVC"
			}
			a.update(func(s *Status) {
				s.Resolution, s.Hz, s.Codec = resolution(d.W, d.H), expected(enc, hz), codec+" · "+enc.Name
			})
			a.phase("live", "Your iPad is a monitor", "")
		}
	}
}

func expected(e Encoder, hz int) int {
	if strings.HasPrefix(e.Name, "libx264") {
		return min(hz, 60)
	}
	return hz
}

// tail keeps the last part of FFmpeg's messages for the log.
type tail struct{ b []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 4096 {
		t.b = t.b[len(t.b)-4096:]
	}
	return len(p), nil
}
func (t *tail) String() string { return strings.TrimSpace(string(t.b)) }

// nativeSink unwraps FLV, whose size-prefixed tags let each frame leave at once,
// into the length-prefixed form that the iPad's decoder takes directly.
type nativeSink struct{ l *link }

func (nativeSink) muxer(bool) []string {
	return []string{"-f", "flv", "-flvflags", "no_duration_filesize"}
}

func (s nativeSink) next(r *bufio.Reader, d Display) (int, time.Duration, error) {
	if h, err := r.Peek(3); err != nil {
		return 0, 0, err
	} else if string(h) == "FLV" {
		if _, err := r.Discard(13); err != nil {
			return 0, 0, err
		}
	}
	var h [11]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, 0, err
	}
	b := make([]byte, int(h[1])<<16|int(h[2])<<8|int(h[3]))
	if _, err := io.ReadFull(r, b); err != nil {
		return 0, 0, err
	}
	if _, err := r.Discard(4); err != nil {
		return 0, 0, err
	}
	if h[0] != 9 {
		return 0, 0, nil
	}
	v, err := parseVideoTag(b)
	if err != nil || len(v.data) == 0 {
		return 0, 0, err
	}
	start := time.Now()
	if v.config {
		head := []byte{v.codec, 0, 0, 0, 0}
		binary.BigEndian.PutUint16(head[1:], uint16(d.W))
		binary.BigEndian.PutUint16(head[3:], uint16(d.H))
		return 0, 0, s.l.send('C', head, v.data)
	}
	key := []byte{0}
	if v.key {
		key[0] = 1
	}
	err = s.l.send('V', key, v.data)
	return len(v.data), time.Since(start), err
}

type videoTag struct {
	codec       byte // 1 H.264, 2 HEVC
	key, config bool
	data        []byte
}

func parseVideoTag(b []byte) (v videoTag, err error) {
	if len(b) < 5 {
		return v, nil
	}
	v.key = b[0]>>4&7 == 1
	if b[0]&0x80 != 0 { // extended header with a codec name
		if string(b[1:5]) != "hvc1" {
			return v, fmt.Errorf("unexpected codec %q", b[1:5])
		}
		v.codec = 2
		switch b[0] & 15 {
		case 0:
			v.config, v.data = true, b[5:]
		case 1:
			if len(b) > 8 {
				v.data = b[8:]
			}
		case 3:
			v.data = b[5:]
		}
		return v, nil
	}
	if b[0]&15 != 7 {
		return v, fmt.Errorf("unexpected codec %d", b[0]&15)
	}
	v.codec = 1
	switch b[1] {
	case 0:
		v.config, v.data = true, b[5:]
	case 1:
		v.data = b[5:]
	}
	return v, nil
}
