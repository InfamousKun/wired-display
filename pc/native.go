package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// Messages are the same on the cable and on Wi-Fi: 4-byte big-endian length, 1-byte type, payload.
//
//	iPad to PC: H hello (JSON), T touches, P heartbeat
//	PC to iPad: C codec setup, V video frame, S status text, P heartbeat,
//	            K key for Wi-Fi (cable only), B filler to measure the network
type link struct {
	mu     sync.Mutex
	c      net.Conn
	pinged atomic.Int64 // when the unanswered heartbeat left, or 0
	echoes atomic.Int64 // heartbeats answered
}

func (l *link) send(kind byte, parts ...[]byte) error {
	n := 1
	for _, p := range parts {
		n += len(p)
	}
	b := make([]byte, 5, 4+n)
	binary.BigEndian.PutUint32(b, uint32(n))
	b[4] = kind
	for _, p := range parts {
		b = append(b, p...)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.c.SetWriteDeadline(time.Now().Add(6 * time.Second))
	_, err := l.c.Write(b)
	return err
}

func readMsg(r io.Reader) (byte, []byte, error) {
	var h [4]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(h[:])
	if n < 1 || n > 64<<10 {
		return 0, nil, fmt.Errorf("bad message length %d", n)
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return 0, nil, err
	}
	return b[0], b[1:], nil
}

// Client describes the screen the iPad wants.
type Client struct {
	W    int  `json:"w"`
	H    int  `json:"h"`
	Hz   int  `json:"hz"`
	HEVC bool `json:"hevc"`
}

func (c Client) check() (Client, error) {
	c.W, c.H = c.W&^1, c.H&^1 // video needs even sizes
	if c.W < 320 || c.H < 320 || c.W > 8192 || c.H > 8192 {
		return c, fmt.Errorf("unsupported screen size %dx%d", c.W, c.H)
	}
	c.Hz = min(max(c.Hz, 30), 120)
	return c, nil
}

// ping sends a heartbeat that times the round trip, including any queued video.
func (l *link) ping() error {
	l.pinged.CompareAndSwap(0, time.Now().UnixNano())
	return l.send('P')
}

func (a *App) serveNative(parent context.Context, conn net.Conn, d Device) error {
	defer conn.Close()
	if t, ok := conn.(*net.TCPConn); ok {
		t.SetNoDelay(true)
		t.SetWriteBuffer(256 << 10) // small on purpose: late frames must not queue up
	}
	l := &link{c: conn}
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	kind, body, err := readMsg(conn)
	if err != nil {
		return err
	}
	parse := func(b []byte) (Client, error) {
		var cl Client
		if err := json.Unmarshal(b, &cl); err != nil {
			return cl, err
		}
		return cl.check()
	}
	if kind != 'H' {
		return fmt.Errorf("unexpected first message %q", kind)
	}
	cl, err := parse(body)
	if err != nil {
		return err
	}
	ctx, done, err := a.claim(parent, "app")
	if err != nil {
		return err
	}
	defer done()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	context.AfterFunc(ctx, func() { conn.Close() })

	beat := func() { // heartbeat, also keeps the iPad's message up to date
		last := ""
		for ctx.Err() == nil {
			s := a.status()
			if m := s.Message + "\n" + s.Help; s.Phase == "live" {
				last = ""
			} else if m != last {
				l.send('S', []byte(m))
				last = m
			}
			if l.ping() != nil {
				cancel()
				return
			}
			time.Sleep(time.Second)
		}
	}

	hello := make(chan Client, 1)
	hello <- cl
	go func() {
		defer cancel()
		for {
			conn.SetReadDeadline(time.Now().Add(6 * time.Second))
			kind, b, err := readMsg(conn)
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("iPad disconnected: %v", err)
				}
				return
			}
			switch kind {
			case 'T':
				touch.feed(b)
			case 'P':
				l.echoes.Add(1)
				if t := l.pinged.Swap(0); t != 0 {
					ms := float64(time.Now().UnixNano()-t) / 1e6
					a.update(func(s *Status) { s.Delay = ms })
				}
			case 'H': // the iPad was rotated or resized
				if cl, err := parse(b); err == nil {
					select {
					case <-hello:
					default:
					}
					hello <- cl
				}
			}
		}
	}()

	maxRate := 120
	if d.Speed > 480_000_000 {
		maxRate = 200
	}
	via := "USB cable"
	if d.WiFi {
		via = "Wi-Fi"
		maxRate = wifiRate(l.measure())
	} else if key, err := pairingKey(); err != nil {
		log.Printf("pairing for Wi-Fi: %v", err)
	} else {
		l.send('K', key)
	}
	a.update(func(s *Status) { s.Via, s.Delay = via, 0 })
	go beat()
	var stop context.CancelFunc
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		select {
		case <-ctx.Done():
			if stop != nil {
				stop()
			}
			return nil
		case cl := <-hello:
			if stop != nil {
				stop()
				wg.Wait()
			}
			var run context.Context
			run, stop = context.WithCancel(ctx)
			wg.Add(1)
			go func() {
				defer wg.Done()
				a.stream(run, cl, maxRate, nativeSink{l})
			}()
		}
	}
}
