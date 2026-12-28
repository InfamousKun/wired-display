package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// fakePad plays a paired iPad on the network and hands over each connection
// after the greeting.
func fakePad(t *testing.T, key func() []byte) chan net.Conn {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	real := findPads
	findPads = func() []string { return []string{ln.Addr().String()} }
	t.Cleanup(func() { ln.Close(); findPads = real })
	out := make(chan net.Conn, 4)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			b := make([]byte, idSize+32)
			if _, err := io.ReadFull(c, b); err != nil || !bytes.Equal(b[:idSize], keyID(key())) {
				c.Close()
				continue
			}
			mine := make([]byte, 32)
			rand.Read(mine)
			c.Write(mine)
			out <- seal(c, key(), append(b[idSize:], mine...), "ipad to pc", "pc to ipad")
		}
	}()
	return out
}

func TestSealedLink(t *testing.T) {
	key := bytes.Repeat([]byte{7}, keySize)
	conns := fakePad(t, func() []byte { return key })
	c, err := dialWiFi(findPads()[0], key)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	pc, ipad := &link{c: c}, &link{c: <-conns}
	for i := range 3 {
		if err := pc.send('S', []byte{byte(i)}, []byte("text")); err != nil {
			t.Fatal(err)
		}
		if kind, b, err := readMsg(ipad.c); err != nil || kind != 'S' || string(b) != string(rune(i))+"text" {
			t.Fatalf("%q %q %v", kind, b, err)
		}
	}
	if err := ipad.send('P'); err != nil {
		t.Fatal(err)
	}
	if kind, b, err := readMsg(pc.c); err != nil || kind != 'P' || len(b) != 0 {
		t.Fatalf("%q %q %v", kind, b, err)
	}

	// A replayed or altered record must not be accepted.
	s := ipad.c.(*sealedConn)
	s.sent--
	ipad.send('P')
	if _, _, err := readMsg(pc.c); err == nil {
		t.Fatal("accepted a replayed record")
	}

	if _, err := dialWiFi(findPads()[0], bytes.Repeat([]byte{8}, keySize)); err == nil {
		t.Fatal("connected with the wrong key")
	}
}

func unhex(s string) []byte { b, _ := hex.DecodeString(s); return b }

// The iPad's Cipher must produce the same bytes. Checked against Node's crypto module.
func TestKeySchedule(t *testing.T) {
	a, b := net.Pipe()
	key, salt := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 64)
	go seal(a, key, salt, "pc to ipad", "ipad to pc").Write([]byte("hello"))
	got := make([]byte, 4+5+16)
	if _, err := io.ReadFull(b, got); err != nil {
		t.Fatal(err)
	}
	if want := unhex("000000156f91ab0f7d29f5874d90b09330f169c00e8078c554"); !bytes.Equal(got, want) {
		t.Errorf("record %x", got)
	}
	if want := unhex("61daf43b26d22b5118fc506ecca26428"); !bytes.Equal(keyID(key), want) {
		t.Errorf("id %x", keyID(key))
	}
}

// measure must read a throttled link correctly, or the picture starts too heavy.
func TestMeasure(t *testing.T) {
	a, b := net.Pipe() // unbuffered, so the reader sets the pace
	l := &link{c: a}
	const mbps = 80
	go func() {
		start, n := time.Now(), 0
		for {
			kind, body, err := readMsg(b)
			if err != nil {
				return
			}
			n += len(body)
			time.Sleep(time.Until(start.Add(time.Duration(n) * 8 * time.Microsecond / mbps)))
			if kind == 'P' {
				l.echoes.Add(1)
			}
		}
	}()
	got := l.measure()
	a.Close()
	if got < mbps*8/10 || got > mbps*11/10 {
		t.Fatalf("measured %d Mb/s on a link of %d", got, mbps)
	}
	if wifiRate(1) != minRate || wifiRate(100) != 60 || wifiRate(5000) != 200 {
		t.Fatal("wrong rate limits")
	}
}

func TestBonjourAnswer(t *testing.T) {
	name := "\x0d_relaydisplay\x04_tcp\x05local\x00"
	for _, tc := range []struct {
		packet string
		want   bool
	}{
		{"\x00\x00\x84\x00\x00\x00\x00\x01\x00\x00\x00\x00" + name, true},
		{"\x00\x00\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00" + name, false}, // a question
		{"\x00\x00\x84\x00\x00\x00\x00\x01\x00\x00\x00\x00\x08_airplay", false},
		{"\x00\x00\x84", false},
	} {
		if got := isAnswer([]byte(tc.packet), bonjourName[0]); got != tc.want {
			t.Errorf("%q: got %v", tc.packet, got)
		}
	}
}

func TestOwnWindow(t *testing.T) {
	own := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { servePage(w, "ui/control.html") }))
	defer own.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("<title>Wired Display</title>"))
	}))
	defer other.Close()
	if !ownWindow(own.URL) || ownWindow(other.URL) {
		t.Fatal("can't tell the two apps apart")
	}
}
