package main

import (
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

// Apple's driver on Windows exposes USB devices through this local service.
var usbmuxAddr = "127.0.0.1:27015"

var errRefused = errors.New("the iPad app is not running")

type Device struct {
	ID    int
	Speed int // bits per second
	WiFi  bool
}

const plistHead = `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>ClientVersionString</key><string>wired-display</string><key>ProgName</key><string>wired-display</string>`

func muxRequest(c net.Conn, body string) (map[string]any, error) {
	c.SetDeadline(time.Now().Add(4 * time.Second))
	defer c.SetDeadline(time.Time{})
	p := plistHead + body + "</dict></plist>"
	h := make([]byte, 16)
	binary.LittleEndian.PutUint32(h, uint32(16+len(p)))
	binary.LittleEndian.PutUint32(h[4:], 1) // plist protocol
	binary.LittleEndian.PutUint32(h[8:], 8) // plist message
	binary.LittleEndian.PutUint32(h[12:], 1)
	if _, err := c.Write(append(h, p...)); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(c, h); err != nil {
		return nil, err
	}
	n := binary.LittleEndian.Uint32(h)
	if n < 16 || n > 1<<20 {
		return nil, fmt.Errorf("bad reply length %d", n)
	}
	b := make([]byte, n-16)
	if _, err := io.ReadFull(c, b); err != nil {
		return nil, err
	}
	v, err := parsePlist(string(b))
	if err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("unexpected reply")
	}
	return m, nil
}

// listDevices returns only devices on a cable; the service also reports Wi-Fi ones.
func listDevices() ([]Device, error) {
	c, err := net.DialTimeout("tcp", usbmuxAddr, time.Second)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	m, err := muxRequest(c, "<key>MessageType</key><string>ListDevices</string>")
	if err != nil {
		return nil, err
	}
	var out []Device
	list, _ := m["DeviceList"].([]any)
	for _, e := range list {
		d, _ := e.(map[string]any)
		p, _ := d["Properties"].(map[string]any)
		id, ok := d["DeviceID"].(int)
		if ok && p["ConnectionType"] == "USB" {
			speed, _ := p["ConnectionSpeed"].(int)
			out = append(out, Device{ID: id, Speed: speed})
		}
	}
	return out, nil
}

func dialDevice(id, port int) (net.Conn, error) {
	c, err := net.DialTimeout("tcp", usbmuxAddr, time.Second)
	if err != nil {
		return nil, err
	}
	swapped := port>>8 | port&0xff<<8 // the service wants network byte order
	m, err := muxRequest(c, fmt.Sprintf("<key>MessageType</key><string>Connect</string><key>DeviceID</key><integer>%d</integer><key>PortNumber</key><integer>%d</integer>", id, swapped))
	if err != nil {
		c.Close()
		return nil, err
	}
	if n, ok := m["Number"].(int); !ok || n != 0 {
		c.Close()
		if n == 3 {
			return nil, errRefused
		}
		return nil, fmt.Errorf("connect result %v", m["Number"])
	}
	return c, nil
}

// parsePlist reads the part of the XML property list format that usbmuxd uses.
func parsePlist(s string) (any, error) {
	d := xml.NewDecoder(strings.NewReader(s))
	d.Strict = false
	for {
		t, err := d.Token()
		if err != nil {
			return nil, err
		}
		if e, ok := t.(xml.StartElement); ok && e.Name.Local != "plist" {
			return plistValue(d, e, 0)
		}
	}
}

func plistValue(d *xml.Decoder, e xml.StartElement, depth int) (any, error) {
	if depth > 16 {
		return nil, errors.New("plist too deep")
	}
	switch e.Name.Local {
	case "dict", "array":
		m, a, key := map[string]any{}, []any{}, ""
		for {
			t, err := d.Token()
			if err != nil {
				return nil, err
			}
			switch t := t.(type) {
			case xml.EndElement:
				if e.Name.Local == "dict" {
					return m, nil
				}
				return a, nil
			case xml.StartElement:
				v, err := plistValue(d, t, depth+1)
				if err != nil {
					return nil, err
				}
				if t.Name.Local == "key" {
					key, _ = v.(string)
				} else {
					m[key] = v
					a = append(a, v)
				}
			}
		}
	}
	var s string
	if err := d.DecodeElement(&s, &e); err != nil {
		return nil, err
	}
	switch e.Name.Local {
	case "integer":
		return strconv.Atoi(strings.TrimSpace(s))
	case "true", "false":
		return e.Name.Local == "true", nil
	}
	return s, nil
}
