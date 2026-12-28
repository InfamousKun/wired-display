package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"
)

// Wi-Fi carries the same messages as the cable, each sealed with AES-256-GCM.
// The secret key only ever travels over the cable, so plugging in once is the
// pairing. The PC dials the iPad, so nothing on the PC listens on the network.

const (
	wifiPort = 7348 // the iPad app listens here once it is paired
	keySize  = 32
	idSize   = 16
)

func wifiKeyPath() string { return filepath.Join(dataDir(), "wifi.key") }

// pairedKey returns the key that iPads get over the cable, or nil before that.
func pairedKey() []byte {
	b, err := os.ReadFile(wifiKeyPath())
	if err != nil || len(b) != keySize {
		return nil
	}
	return b
}

func pairingKey() ([]byte, error) {
	if k := pairedKey(); k != nil {
		return k, nil
	}
	k := make([]byte, keySize)
	rand.Read(k)
	// Restrict the file while it is still empty: whoever holds the key can pose
	// as the iPad and send input to this PC.
	if err := os.WriteFile(wifiKeyPath(), nil, 0o600); err != nil {
		return nil, err
	}
	if err := adminOnly(wifiKeyPath()); err != nil {
		return nil, err
	}
	return k, os.WriteFile(wifiKeyPath(), k, 0o600)
}

func derive(key, salt []byte, info string, n int) []byte {
	b, err := hkdf.Key(sha256.New, key, salt, info, n)
	if err != nil {
		panic(err) // only for impossible lengths
	}
	return b
}

// keyID tells the iPad which paired PC is calling without revealing the key.
func keyID(key []byte) []byte { return derive(key, nil, "wired-display id", idSize) }

// sealedConn encrypts each Write as one record: 4-byte big-endian length, then
// the ciphertext and tag. Nonces count up, so records can't be replayed,
// dropped or reordered.
type sealedConn struct {
	net.Conn
	out, in   cipher.AEAD
	sent, got uint64
	rest      []byte // opened, not read yet
}

// seal sets up one end. The salt holds fresh random bytes from both ends, so no
// two connections share a key.
func seal(c net.Conn, key, salt []byte, outInfo, inInfo string) *sealedConn {
	aead := func(info string) cipher.AEAD {
		b, err := aes.NewCipher(derive(key, salt, info, 32))
		if err != nil {
			panic(err)
		}
		g, err := cipher.NewGCM(b)
		if err != nil {
			panic(err)
		}
		return g
	}
	return &sealedConn{Conn: c, out: aead(outInfo), in: aead(inInfo)}
}

func nonce(n uint64) []byte {
	b := make([]byte, 12)
	binary.BigEndian.PutUint64(b[4:], n)
	return b
}

func (s *sealedConn) Write(p []byte) (int, error) {
	b := make([]byte, 4, 4+len(p)+s.out.Overhead())
	binary.BigEndian.PutUint32(b, uint32(len(p)+s.out.Overhead()))
	b = s.out.Seal(b, nonce(s.sent), p, nil)
	s.sent++
	if _, err := s.Conn.Write(b); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (s *sealedConn) Read(p []byte) (int, error) {
	for len(s.rest) == 0 {
		var h [4]byte
		if _, err := io.ReadFull(s.Conn, h[:]); err != nil {
			return 0, err
		}
		n := binary.BigEndian.Uint32(h[:])
		if n > 1<<20 {
			return 0, fmt.Errorf("bad record length %d", n)
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(s.Conn, b); err != nil {
			return 0, err
		}
		var err error
		if s.rest, err = s.in.Open(b[:0], nonce(s.got), b, nil); err != nil {
			return 0, errors.New("the iPad doesn't hold this PC's key")
		}
		s.got++
	}
	n := copy(p, s.rest)
	s.rest = s.rest[n:]
	return n, nil
}

func dialWiFi(addr string, key []byte) (net.Conn, error) {
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 64) // ours, then the iPad's
	rand.Read(salt[:32])
	c.SetDeadline(time.Now().Add(3 * time.Second))
	defer c.SetDeadline(time.Time{})
	if _, err = c.Write(append(keyID(key), salt[:32]...)); err == nil {
		_, err = io.ReadFull(c, salt[32:])
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	return seal(c, key, salt, "pc to ipad", "ipad to pc"), nil
}

// tryWiFi serves a paired iPad on the network. It reports whether one was
// served, and an error alone means that an iPad answered but refused.
func (a *App) tryWiFi(ctx context.Context) (bool, error) {
	key := pairedKey()
	if key == nil {
		return false, nil
	}
	var last error
	for _, addr := range findPads() {
		conn, err := dialWiFi(addr, key)
		if err != nil {
			last = err // most likely an iPad that is paired with another PC
			continue
		}
		raw := conn.(*sealedConn).Conn.(*net.TCPConn)
		raw.SetNoDelay(true)
		raw.SetWriteBuffer(128 << 10) // half of the cable's: a shorter queue is less delay
		defer favourWiFi(raw)()
		return true, a.untilCabled(ctx, conn)
	}
	return false, last
}

// untilCabled serves a Wi-Fi iPad and hands it over when it is plugged in.
func (a *App) untilCabled(ctx context.Context, conn net.Conn) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			pause(ctx, 2*time.Second)
			devs, _ := listDevices()
			for _, d := range devs {
				// The app answering here means the cable is ready to take over.
				if c, err := dialDevice(d.ID, devicePort); err == nil {
					c.Close()
					cancel()
					return
				}
			}
		}
	}()
	return a.serveNative(ctx, conn, Device{WiFi: true})
}

// findPads asks every network this PC is on, once, which devices run the app.
// It returns addresses to dial.
var findPads = func() []string {
	ifs, _ := net.Interfaces()
	var mu sync.Mutex
	var found []string
	var wg sync.WaitGroup
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagMulticast == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			ip, err := askNetwork(&i, bonjourName, 900*time.Millisecond)
			if err != nil || ip == nil {
				return // for example, an adapter without IPv4
			}
			mu.Lock()
			defer mu.Unlock()
			if addr := net.JoinHostPort(ip.String(), strconv.Itoa(wifiPort)); !slices.Contains(found, addr) {
				found = append(found, addr)
			}
		}()
	}
	wg.Wait()
	return found
}

var bonjourName = []string{"_relaydisplay", "_tcp", "local"}

// askNetwork sends one Bonjour question and returns who answered first.
// The port is fixed, so the sender's address is all that is needed. A false
// answer gains nothing, because only a paired iPad holds the key.
// shortcut: serves the first iPad that answers, collect them all if several iPads per PC are ever supported
func askNetwork(i *net.Interface, name []string, wait time.Duration) (net.IP, error) {
	group := &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251)}
	c, err := net.ListenMulticastUDP("udp4", i, group) // a free port, so answers come straight back
	if err != nil {
		return nil, err
	}
	defer c.Close()
	q := []byte{0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	for _, l := range name {
		q = append(append(q, byte(len(l))), l...)
	}
	q = append(q, 0, 0, 12, 0, 1) // PTR, IN
	if _, err := c.WriteToUDP(q, &net.UDPAddr{IP: group.IP, Port: 5353}); err != nil {
		return nil, err
	}
	c.SetReadDeadline(time.Now().Add(wait))
	b := make([]byte, 9000)
	for {
		n, from, err := c.ReadFromUDP(b)
		if err != nil {
			return nil, err
		}
		if isAnswer(b[:n], name[0]) {
			return from.IP, nil
		}
	}
}

func isAnswer(b []byte, label string) bool {
	return len(b) > 12 && b[2]&0x80 != 0 && (b[6] != 0 || b[7] != 0) &&
		bytes.Contains(bytes.ToLower(b[12:]), append([]byte{byte(len(label))}, label...))
}

// measure finds out how many Mb/s the network carries, by sending filler that
// the iPad acknowledges and discards.
// shortcut: measured once per connection, repeat it if links that improve later matter
func (l *link) measure() int {
	const size = 32 << 10
	filler := make([]byte, size)
	fill := func(d time.Duration) int64 {
		for end := time.Now().Add(d); time.Now().Before(end); {
			if l.send('B', filler) != nil || l.send('P') != nil {
				break
			}
		}
		return l.echoes.Load()
	}
	warm := fill(200 * time.Millisecond) // TCP is still speeding up
	start := time.Now()
	n := fill(400*time.Millisecond) - warm
	mbps := float64(n*size*8) / 1e6 / time.Since(start).Seconds()
	log.Printf("Wi-Fi carries %.0f Mb/s", mbps)
	return int(mbps)
}

// wifiRate leaves headroom: a link that is nearly full queues frames, which is lag.
func wifiRate(measured int) int { return min(max(measured*6/10, minRate), 200) }
