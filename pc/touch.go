package main

import (
	"encoding/binary"
	"log"
	"sync"
	"time"
)

// Contact is one finger or pencil on the iPad, in monitor pixels.
type Contact struct {
	ID           byte
	Pen          bool
	X, Y         int
	Pressure     int // 0 to 1024
	TiltX, TiltY int // degrees
	Phase        byte
}

const (
	down = iota
	move
	up
	cancelled
)

const contactSize = 12

// Touch keeps every active contact, because Windows needs all of them in every
// update and drops contacts that stay silent.
type Touch struct {
	mu     sync.Mutex
	d      Display
	active map[byte]Contact
	failed bool
	once   sync.Once
}

var touch = &Touch{active: map[byte]Contact{}}

func (t *Touch) target(d Display) {
	t.mu.Lock()
	t.d = d
	t.mu.Unlock()
	t.once.Do(func() {
		go func() {
			for range time.Tick(50 * time.Millisecond) {
				t.mu.Lock()
				if len(t.active) > 0 {
					t.inject(nil)
				}
				t.mu.Unlock()
			}
		}()
	})
}

// feed takes 12-byte records: id, phase, pen, 0, x, y, pressure (16-bit
// fractions, big-endian), tilt x, tilt y.
func (t *Touch) feed(b []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.d.W == 0 || len(b)%contactSize != 0 {
		return
	}
	var changed []Contact
	for ; len(b) > 0; b = b[contactSize:] {
		x, y := int(binary.BigEndian.Uint16(b[4:])), int(binary.BigEndian.Uint16(b[6:]))
		c := Contact{ID: b[0], Phase: b[1], Pen: b[2] == 1,
			X: t.d.X + x*(t.d.W-1)/65535, Y: t.d.Y + y*(t.d.H-1)/65535,
			Pressure: int(binary.BigEndian.Uint16(b[8:])) * 1024 / 65535,
			TiltX:    int(int8(b[10])), TiltY: int(int8(b[11]))}
		if c.ID > 9 || c.Phase > cancelled {
			continue
		}
		old, known := t.active[c.ID]
		switch {
		case known:
			c.Pen = old.Pen
			if c.Phase == down {
				c.Phase = move
			}
		case c.Phase != down:
			continue // the start was lost; ignore the rest of the gesture
		}
		// Two changes to one contact cannot share an update.
		for _, p := range changed {
			if p.ID == c.ID {
				t.inject(changed)
				changed = nil
				break
			}
		}
		changed = append(changed, c)
		c2 := c
		c2.Phase = move
		t.active[c.ID] = c2
	}
	if changed != nil {
		t.inject(changed)
	}
}

// inject sends the changed contacts plus every unchanged one, then forgets the
// contacts that ended.
func (t *Touch) inject(changed []Contact) {
	now := map[byte]Contact{}
	for id, c := range t.active {
		now[id] = c
	}
	for _, c := range changed {
		now[c.ID] = c
	}
	for _, pen := range []bool{false, true} {
		var out []Contact
		for id := byte(0); id < 10; id++ {
			if c, ok := now[id]; ok && c.Pen == pen {
				out = append(out, c)
			}
		}
		if len(out) == 0 {
			continue
		}
		if err := injectContacts(pen, out); err != nil && !t.failed {
			t.failed = true // log once; the picture still works
			log.Printf("touch input: %v", err)
		}
	}
	for _, c := range changed {
		if c.Phase == up || c.Phase == cancelled {
			delete(t.active, c.ID)
		}
	}
}

func (t *Touch) releaseAll() {
	t.mu.Lock()
	defer t.mu.Unlock()
	var all []Contact
	for _, c := range t.active {
		c.Phase = cancelled
		all = append(all, c)
	}
	if all != nil {
		t.inject(all)
	}
}
