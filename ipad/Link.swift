import AVFoundation
import Network
import VideoToolbox

/// The connection to the PC, over the cable or Wi-Fi. Apple's USB driver on the PC
/// delivers its connections to this app's loopback interface. Wi-Fi has its own
/// port, which opens only after a cable has brought a PC's key, and it carries
/// the same messages encrypted. The message format is described in pc/native.go.
final class Link {
    var onConfig: (Data) -> Void = { _ in }
    var onFrame: (Data) -> Void = { _ in }
    var onStatus: (String) -> Void = { _ in }
    var onClosed: () -> Void = {}

    private final class Peer {
        let connection: NWConnection
        var cipher: Cipher? // nil on the cable
        init(_ connection: NWConnection) { self.connection = connection }
    }

    private static let maxMessage = 64 << 20
    private let queue = DispatchQueue(label: "link", qos: .userInteractive)
    private var listener: NWListener?
    private var wifiListener: NWListener?
    private var peer: Peer?
    private var strangers = 0 // Wi-Fi connections that haven't proved who they are
    private var hello: Data?
    private var lastHeard = Date()
    private var watchdog: DispatchSourceTimer?
    private var running = false

    func start() {
        queue.async {
            guard !self.running else { return }
            self.running = true
            self.listen()
            self.listenOnWiFi()
            let timer = DispatchSource.makeTimerSource(queue: self.queue)
            timer.schedule(deadline: .now() + 1, repeating: 1)
            timer.setEventHandler { [weak self] in
                guard let self, let peer = self.peer else { return }
                if Date().timeIntervalSince(self.lastHeard) > 8 { self.drop(peer) }
            }
            timer.resume()
            self.watchdog = timer
        }
    }

    func stop() {
        queue.async {
            self.running = false
            self.watchdog?.cancel()
            self.watchdog = nil
            self.listener?.cancel()
            self.listener = nil
            self.wifiListener?.cancel()
            self.wifiListener = nil
            if let peer = self.peer { self.drop(peer) }
        }
    }

    func describe(width: Int, height: Int, hz: Int) {
        let info: [String: Any] = ["w": width, "h": height, "hz": hz,
                                   "hevc": VTIsHardwareDecodeSupported(kCMVideoCodecType_HEVC)]
        guard let data = try? JSONSerialization.data(withJSONObject: info) else { return }
        queue.async {
            self.hello = data
            self.transmit("H", data)
        }
    }

    func send(_ kind: Character, _ payload: Data) {
        queue.async { self.transmit(kind, payload) }
    }

    private func transmit(_ kind: Character, _ payload: Data) {
        if let peer { transmit(kind, payload, to: peer) }
    }

    private func transmit(_ kind: Character, _ payload: Data, to peer: Peer) {
        guard let type = kind.asciiValue else { return }
        var message = Link.prefix(payload.count + 1)
        message.append(type)
        message.append(payload)
        if peer.cipher != nil {
            guard let sealed = try? peer.cipher?.seal(message) else { return drop(peer) }
            message = Link.prefix(sealed.count) + sealed
        }
        peer.connection.send(content: message, completion: .contentProcessed { [weak self] error in
            if error != nil { self?.drop(peer) }
        })
    }

    private static func prefix(_ length: Int) -> Data {
        withUnsafeBytes(of: UInt32(length).bigEndian) { Data($0) }
    }

    private static func parameters() -> NWParameters {
        let tcp = NWProtocolTCP.Options()
        tcp.noDelay = true
        let parameters = NWParameters(tls: nil, tcp: tcp)
        parameters.allowLocalEndpointReuse = true
        return parameters
    }

    private func listen() {
        let parameters = Link.parameters()
        parameters.requiredLocalEndpoint = .hostPort(host: "127.0.0.1", port: 7345)
        do {
            let listener = try NWListener(using: parameters)
            listener.newConnectionHandler = { [weak self] in self?.accept($0) }
            listener.stateUpdateHandler = { [weak self, weak listener] state in
                guard case .failed(let error) = state, let self else { return }
                listener?.cancel()
                self.retry(error)
            }
            listener.start(queue: queue)
            self.listener = listener
        } catch {
            retry(error)
        }
    }

    private func retry(_ error: Error) {
        onStatus("Restarting the connection\n\(error.localizedDescription)")
        queue.asyncAfter(deadline: .now() + 1) {
            if self.running { self.listen() }
        }
    }

    /// Waits for a pairing first, so people who only use the cable are never
    /// asked for access to the local network. Failures stay quiet, because the
    /// cable works without this.
    private func listenOnWiFi() {
        guard running, wifiListener == nil, Pairing.exists else { return }
        let parameters = Link.parameters()
        parameters.serviceClass = .interactiveVideo
        parameters.prohibitedInterfaceTypes = [.cellular]
        guard let listener = try? NWListener(using: parameters, on: 7348) else { return retryWiFi() }
        listener.service = NWListener.Service(type: "_relaydisplay._tcp") // how the PC finds this iPad
        listener.newConnectionHandler = { [weak self] in self?.acceptWiFi($0) }
        listener.stateUpdateHandler = { [weak self, weak listener] state in
            guard case .failed = state, let self, let listener else { return }
            listener.cancel()
            guard self.wifiListener === listener else { return }
            self.wifiListener = nil
            self.retryWiFi()
        }
        listener.start(queue: queue)
        wifiListener = listener
    }

    private func retryWiFi() {
        queue.asyncAfter(deadline: .now() + 3) { self.listenOnWiFi() }
    }

    private func accept(_ new: NWConnection) {
        let peer = Peer(new)
        use(peer)
        open(peer) { [weak self] in
            if let self, let hello = self.hello { self.transmit("H", hello, to: peer) }
        }
        readHeader(peer)
    }

    /// Makes this the one connection in use.
    private func use(_ new: Peer) {
        if let old = peer { drop(old) }
        peer = new
        lastHeard = Date()
    }

    private func open(_ peer: Peer, onReady: @escaping () -> Void) {
        peer.connection.stateUpdateHandler = { [weak self, weak peer] state in
            guard let self, let peer else { return }
            switch state {
            case .ready: onReady()
            case .failed, .cancelled: self.drop(peer)
            default: break
            }
        }
        peer.connection.start(queue: queue)
    }

    private func drop(_ old: Peer) {
        old.connection.stateUpdateHandler = nil
        old.connection.cancel()
        guard peer === old else { return }
        peer = nil
        onClosed()
    }

    // MARK: Cable

    private func readHeader(_ peer: Peer) {
        peer.connection.receive(minimumIncompleteLength: 5, maximumLength: 5) { [weak self] data, _, _, _ in
            guard let self else { return }
            guard let data, data.count == 5 else { return self.drop(peer) }
            let header = [UInt8](data)
            let length = Link.length(header) - 1
            guard (0...Link.maxMessage).contains(length) else { return self.drop(peer) }
            self.lastHeard = Date()
            if length == 0 {
                self.handle(header[4], Data(), from: peer)
                return self.readHeader(peer)
            }
            peer.connection.receive(minimumIncompleteLength: length, maximumLength: length) { [weak self] body, _, _, _ in
                guard let self else { return }
                guard let body, body.count == length else { return self.drop(peer) }
                self.lastHeard = Date()
                self.handle(header[4], body, from: peer)
                self.readHeader(peer)
            }
        }
    }

    private static func length(_ header: [UInt8]) -> Int {
        header[0..<4].reduce(0) { $0 << 8 | Int($1) }
    }

    // MARK: Wi-Fi

    /// Anyone on the network can connect, so a connection counts for nothing
    /// until it sends something that only a paired PC could have encrypted.
    private func acceptWiFi(_ new: NWConnection) {
        guard strangers < 8 else { return new.cancel() }
        strangers += 1
        let peer = Peer(new)
        queue.asyncAfter(deadline: .now() + 5) {
            self.strangers -= 1
            if self.peer !== peer { self.drop(peer) }
        }
        open(peer) {}
        let size = Pairing.idSize + Pairing.nonceSize
        new.receive(minimumIncompleteLength: size, maximumLength: size) { [weak self] data, _, _, _ in
            guard let self else { return }
            guard let data, data.count == size, let hello = self.hello,
                  let key = Pairing.key(id: Data(data.prefix(Pairing.idSize))) else { return self.drop(peer) }
            let mine = Pairing.randomBytes()
            new.send(content: mine, completion: .contentProcessed { _ in })
            peer.cipher = Cipher(key: key, salt: Data(data.suffix(Pairing.nonceSize)) + mine)
            self.transmit("H", hello, to: peer)
            self.readRecord(peer)
        }
    }

    private func readRecord(_ peer: Peer) {
        peer.connection.receive(minimumIncompleteLength: 4, maximumLength: 4) { [weak self] data, _, _, _ in
            guard let self else { return }
            guard let data, data.count == 4 else { return self.drop(peer) }
            let length = Link.length([UInt8](data))
            // A stranger doesn't get to make this app set aside much memory.
            let limit = self.peer === peer ? Link.maxMessage : 64 << 10
            guard (21...limit).contains(length) else { return self.drop(peer) }
            peer.connection.receive(minimumIncompleteLength: length, maximumLength: length) { [weak self] body, _, _, _ in
                guard let self else { return }
                guard let body, body.count == length, let message = try? peer.cipher?.open(body),
                      message.count >= 5 else { return self.drop(peer) }
                if self.peer !== peer {
                    // The cable is always the better link.
                    if let current = self.peer, current.cipher == nil { return self.drop(peer) }
                    self.use(peer)
                }
                self.lastHeard = Date()
                self.handle(message[4], message.dropFirst(5), from: peer) // skip the inner length
                self.readRecord(peer)
            }
        }
    }

    private func handle(_ kind: UInt8, _ body: Data, from peer: Peer) {
        switch Character(UnicodeScalar(kind)) {
        case "C": onConfig(body)
        case "V": onFrame(body)
        case "S": onStatus(String(decoding: body, as: UTF8.self))
        case "P": transmit("P", Data(), to: peer)
        case "K" where peer.cipher == nil && body.count == 32: // only the cable may pair
            Pairing.save(body)
            listenOnWiFi()
        default: break // including the filler that measures the network
        }
    }
}

/// Hands compressed frames to the system's hardware video layer.
/// Everything here runs on the link's queue.
final class Decoder {
    let layer: AVSampleBufferDisplayLayer
    var onFirstFrame: () -> Void = {}

    private var format: CMVideoFormatDescription?
    private var needsKeyframe = true
    private var shown = false

    init(layer: AVSampleBufferDisplayLayer) {
        self.layer = layer
        layer.videoGravity = .resizeAspect
    }

    func reset() {
        format = nil
        needsKeyframe = true
        shown = false
    }

    /// A message now covers the picture, so report the next frame again.
    func coverShown() { shown = false }

    /// Payload: codec, width, height, then the codec's configuration record.
    func configure(_ data: Data) {
        let bytes = [UInt8](data)
        guard bytes.count > 5 else { return }
        reset()
        let hevc = bytes[0] == 2
        let atoms = [hevc ? "hvcC" : "avcC": Data(bytes[5...])]
        let extensions = [kCMFormatDescriptionExtension_SampleDescriptionExtensionAtoms as String: atoms]
        CMVideoFormatDescriptionCreate(
            allocator: kCFAllocatorDefault,
            codecType: hevc ? kCMVideoCodecType_HEVC : kCMVideoCodecType_H264,
            width: Int32(bytes[1]) << 8 | Int32(bytes[2]),
            height: Int32(bytes[3]) << 8 | Int32(bytes[4]),
            extensions: extensions as CFDictionary,
            formatDescriptionOut: &format)
    }

    /// Payload: 1 for a keyframe or 0, then the frame.
    func show(_ data: Data) {
        guard let format, data.count > 1, let first = data.first else { return }
        if layer.status == .failed || layer.requiresFlushToResumeDecoding {
            layer.flush()
            needsKeyframe = true
        }
        if needsKeyframe && first != 1 { return }

        let size = data.count - 1
        var block: CMBlockBuffer?
        guard CMBlockBufferCreateWithMemoryBlock(
            allocator: kCFAllocatorDefault, memoryBlock: nil, blockLength: size,
            blockAllocator: kCFAllocatorDefault, customBlockSource: nil, offsetToData: 0,
            dataLength: size, flags: 0, blockBufferOut: &block) == kCMBlockBufferNoErr, let block else { return }
        let copied = data.withUnsafeBytes { raw in
            CMBlockBufferReplaceDataBytes(with: raw.baseAddress! + 1, blockBuffer: block,
                                          offsetIntoDestination: 0, dataLength: size)
        }
        guard copied == kCMBlockBufferNoErr else { return }

        var sample: CMSampleBuffer?
        var sizes = [size]
        var timing = CMSampleTimingInfo(duration: .invalid,
                                        presentationTimeStamp: CMClockGetTime(CMClockGetHostTimeClock()),
                                        decodeTimeStamp: .invalid)
        guard CMSampleBufferCreateReady(
            allocator: kCFAllocatorDefault, dataBuffer: block, formatDescription: format,
            sampleCount: 1, sampleTimingEntryCount: 1, sampleTimingArray: &timing,
            sampleSizeEntryCount: 1, sampleSizeArray: &sizes, sampleBufferOut: &sample) == noErr, let sample else { return }

        // Show each frame the moment it is decoded instead of scheduling it.
        if let list = CMSampleBufferGetSampleAttachmentsArray(sample, createIfNecessary: true),
           CFArrayGetCount(list) > 0 {
            let entry = unsafeBitCast(CFArrayGetValueAtIndex(list, 0), to: CFMutableDictionary.self)
            CFDictionarySetValue(entry,
                                 Unmanaged.passUnretained(kCMSampleAttachmentKey_DisplayImmediately).toOpaque(),
                                 Unmanaged.passUnretained(kCFBooleanTrue).toOpaque())
        }
        layer.enqueue(sample)
        needsKeyframe = false
        if !shown {
            shown = true
            onFirstFrame()
        }
    }
}
