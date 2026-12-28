# How it works

```mermaid
flowchart LR
  subgraph PC
    W[Windows desktop] --> D[Virtual monitor driver]
    D --> C[Screen capture]
    C --> E[Hardware encoder]
    E --> A[RelayDisplay.exe]
    A --> U[Apple USB service]
    A --> N[Encryption]
  end
  subgraph iPad
    L[App on loopback port 7345] --> V[Hardware decoder]
    V --> S[Screen]
    T[Touch and Pencil] --> L
    X[Decryption, port 7348] --> L
  end
  U <-->|USB cable| L
  N <-->|Wi-Fi| X
```

1. The PC app asks Apple's USB service (usbmuxd, `127.0.0.1:27015`) for devices connected by cable. It ignores Wi-Fi ones. If there is no cable and an iPad has been paired, it looks for the app on Wi-Fi.
2. The iPad app tells the PC its pixel size, refresh rate and video support.
3. The PC app adds that exact mode to the virtual monitor driver and extends the desktop onto it.
4. FFmpeg captures the new monitor on the graphics card and encodes it there.
5. The iPad hands each frame to the system's video layer, marked for immediate display.
6. Touches come back over the same connection and are injected as Windows touch or pen input.

## The protocol

Each message is a 4-byte big-endian length, a 1-byte type, then the payload. The length counts the type and payload.

| Type | Direction | Payload |
|---|---|---|
| `H` | iPad to PC | JSON: `w`, `h`, `hz`, `hevc`. Sent again after a rotation |
| `T` | iPad to PC | 12-byte touch records, see `Touch.feed` in [touch.go](../pc/touch.go) |
| `C` | PC to iPad | Codec, width, height, then the `avcC` or `hvcC` record |
| `V` | PC to iPad | 1 for a keyframe or 0, then one frame |
| `S` | PC to iPad | Title and detail text, separated by a line break |
| `K` | PC to iPad | 32-byte key for Wi-Fi. Sent and accepted only over the cable |
| `B` | PC to iPad | Filler that measures the network. The iPad ignores it |
| `P` | Both | Heartbeat. The iPad answers each one, which gives the round-trip time |

## Wi-Fi

Wi-Fi uses the same messages, video settings and touch path as the cable. Only the transport differs.

- **Pairing.** The PC creates a random key and sends it over the cable. There is no PIN, and the key never crosses the network.
- **Finding the iPad.** The paired app announces `_relaydisplay._tcp` with Bonjour. The PC asks for that name on each of its networks and dials whoever answers, on port 7348. The PC opens no port of its own.
- **Handshake.** The PC sends a 16-byte key ID and 32 random bytes. The iPad answers with 32 random bytes. HKDF-SHA256 turns the key and both random values into one key per direction.
- **Records.** Each message becomes a 4-byte length plus AES-256-GCM output. Nonces count up from zero, so nothing can be replayed or reordered. Only an end that holds the key gets past the first record.
- **Bitrate.** Before the first frame, the PC measures the network for 0.6 seconds and uses at most 60% of it. A nearly full link queues frames, which you feel as lag. If the link gets slower, the bitrate drops. It is raised again later, at a moment when the screen is still.
- **Delay.** The send buffer is 128 KB, half of the cable's. The video is marked as audio/video traffic, and Windows is asked not to scan for networks while streaming.
- **Why TCP.** Wi-Fi already repeats lost packets by itself. With UDP, a lost frame would spoil the picture until the next keyframe, because FFmpeg can't be asked for one.

## What we learned

These took the longest to work out. They may help with similar projects.

### Pace capture by screen updates, not a timer

FFmpeg's `ddagrab` normally sleeps between frames. At 120 Hz, a frame lasts 8.3 ms, which is finer than Windows' default timer. In our first version the frame rate fell well short, most likely for this reason.

With `dup_frames=0`, `ddagrab` waits for a real screen update instead. It still paces itself to its `framerate`, so Relay Display sets that to four times the real rate, which the screen can never reach. The encoder believes that rate too, so the bitrate is multiplied by four and the HEVC level is written back to the correct one.

### Let the desktop draw the cursor

With a hardware cursor, each mouse report counts as a screen update. A 1000 Hz mouse could then flood the encoder. Setting `HardwareCursor` to `false` in the driver makes the cursor part of the picture.

### Don't lower the refresh rate when things look slow

Our first version halved the rate when frames were late, and ended up asking Windows for 30 Hz, a mode that didn't exist. Now only the bitrate drops, and only when the cable itself is backed up.

### Use a container with sizes

Raw H.264 or HEVC only shows where a frame ends when the next one starts, which costs one frame of delay. FLV writes each frame's size first, so a frame can leave at once. Its frames are also already in the form that Apple's decoder takes.

### Keep the send buffer small

A large buffer hides a slow link by queueing old frames, which you feel as lag. With 256 KB, a slow cable holds back capture instead, so what you see stays recent.

### Listening on the iPad

A web page can't accept a USB connection, so a native app is needed for iPads without mobile data. Connections from Apple's USB service arrive on the iPad's loopback interface. Listening only there avoids the local network prompt until the iPad is paired for Wi-Fi.

### Building for iPad without a Mac

GitHub's macOS runners can compile the app with `swiftc` and no Xcode project. [build.sh](../ipad/build.sh) does it in a few lines, and Sideloadly adds your signature on Windows.

## Security

- The PC app runs as administrator, because it adds a monitor and sends input. Its files live in Program Files, where other programs can't swap them.
- Setup checks the SHA-256 of the monitor driver and its installer. FFmpeg comes from a rolling release over HTTPS, so it has no fixed checksum.
- Setup trusts the driver publisher's certificate (SignPath Foundation) for drivers on that PC. **Remove monitor driver** takes it out again.
- **Start with Windows** uses a scheduled task with administrator rights, so there is no prompt at sign-in. It runs a copy in Program Files, because a program that could replace the original would gain those rights.
- The status page answers only on `127.0.0.1` and refuses requests from other websites.
- Wi-Fi is encrypted, and both ends must hold the key from the cable. On the PC, only administrators can read it (`C:\Program Files\Relay Display\wifi.key`). On the iPad it is in the Keychain. There is no forward secrecy: someone who records the traffic and later steals the key could decrypt it.
- To cancel pairing, delete `wifi.key` and connect the cable again to pair with a new key.
- The web version listens only on the iPad's USB network link.
