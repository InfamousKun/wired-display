import AVFoundation
import Network
import VideoToolbox

/// The cable connection. Apple's USB driver on the PC delivers its connections to
/// this app's loopback interface, so listening only there keeps Wi-Fi out.
/// The message format is described in pc/native.go.
final class Link {
    var onConfig: (Data) -> Void = { _ in }
    var onFrame: (Data) -> Void = { _ in }
    var onStatus: (String) -> Void = { _ in }
    var onClosed: () -> Void = {}

    private let queue = DispatchQueue(label: "link", qos: .userInteractive)
    private var listener: NWListener?
    private var connection: NWConnection?
    private var hello: Data?
    private var lastHeard = Date()
    private var watchdog: DispatchSourceTimer?
    private var running = false

    func start() {
        queue.async {
            guard !self.running else { return }
            self.running = true
            self.listen()
            let timer = DispatchSource.makeTimerSource(queue: self.queue)
            timer.schedule(deadline: .now() + 1, repeating: 1)
            timer.setEventHandler { [weak self] in
                guard let self, let connection = self.connection else { return }
                if Date().timeIntervalSince(self.lastHeard) > 8 { self.drop(connection) }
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
            if let connection = self.connection { self.drop(connection) }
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
        guard let connection, let type = kind.asciiValue else { return }
        var length = UInt32(payload.count + 1).bigEndian
        var message = Data(bytes: &length, count: 4)
        message.append(type)
        message.append(payload)
        connection.send(content: message, completion: .contentProcessed { [weak self] error in
            if error != nil { self?.drop(connection) }
        })
    }

    private func listen() {
        let tcp = NWProtocolTCP.Options()
        tcp.noDelay = true
        let parameters = NWParameters(tls: nil, tcp: tcp)
        parameters.allowLocalEndpointReuse = true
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

    private func accept(_ new: NWConnection) {
        if let old = connection { drop(old) }
        connection = new
        lastHeard = Date()
        new.stateUpdateHandler = { [weak self, weak new] state in
            guard let self, let new else { return }
            switch state {
            case .ready:
                if let hello = self.hello { self.transmit("H", hello) }
            case .failed, .cancelled:
                self.drop(new)
            default:
                break
            }
        }
        new.start(queue: queue)
        readHeader(new)
    }

    private func drop(_ old: NWConnection) {
        guard connection === old else { return }
        connection = nil
        old.cancel()
        onClosed()
    }

    private func readHeader(_ connection: NWConnection) {
        connection.receive(minimumIncompleteLength: 5, maximumLength: 5) { [weak self] data, _, _, _ in
            guard let self else { return }
            guard let data, data.count == 5 else { return self.drop(connection) }
            let header = [UInt8](data)
            let length = header[0..<4].reduce(0) { $0 << 8 | Int($1) } - 1
            guard (0...(64 << 20)).contains(length) else { return self.drop(connection) }
            self.lastHeard = Date()
            if length == 0 {
                self.handle(header[4], Data())
                return self.readHeader(connection)
            }
            connection.receive(minimumIncompleteLength: length, maximumLength: length) { [weak self] body, _, _, _ in
                guard let self else { return }
                guard let body, body.count == length else { return self.drop(connection) }
                self.lastHeard = Date()
                self.handle(header[4], body)
                self.readHeader(connection)
            }
        }
    }

    private func handle(_ kind: UInt8, _ body: Data) {
        switch Character(UnicodeScalar(kind)) {
        case "C": onConfig(body)
        case "V": onFrame(body)
        case "S": onStatus(String(decoding: body, as: UTF8.self))
        case "P": transmit("P", Data())
        default: break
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
