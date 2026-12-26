import AVFoundation
import UIKit

/// Shows the video and turns fingers and Apple Pencil into 12-byte records
/// (see Touch.feed in pc/touch.go).
final class ScreenView: UIView {
    override class var layerClass: AnyClass { AVSampleBufferDisplayLayer.self }

    lazy var decoder = Decoder(layer: layer as! AVSampleBufferDisplayLayer)
    var onTouches: (Data) -> Void = { _ in }

    private var ids: [ObjectIdentifier: UInt8] = [:]

    override init(frame: CGRect) {
        super.init(frame: frame)
        isMultipleTouchEnabled = true
        backgroundColor = .black
    }

    required init?(coder: NSCoder) { fatalError("not used") }

    override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent?) { report(touches, 0, event) }
    override func touchesMoved(_ touches: Set<UITouch>, with event: UIEvent?) { report(touches, 1, event) }
    override func touchesEnded(_ touches: Set<UITouch>, with event: UIEvent?) { report(touches, 2, event) }
    override func touchesCancelled(_ touches: Set<UITouch>, with event: UIEvent?) { report(touches, 3, event) }

    private func report(_ touches: Set<UITouch>, _ phase: UInt8, _ event: UIEvent?) {
        var out = Data()
        for touch in touches {
            let key = ObjectIdentifier(touch)
            if phase == 0 {
                guard let free = (UInt8(0)..<10).first(where: { !ids.values.contains($0) }) else { continue }
                ids[key] = free
            }
            guard let id = ids[key] else { continue }
            if phase > 1 { ids[key] = nil }
            // The Pencil samples faster than the screen; keep every point of a stroke.
            let points = phase == 1 && touch.type == .pencil ? event?.coalescedTouches(for: touch) ?? [touch] : [touch]
            for point in points { append(point, id, phase, to: &out) }
        }
        if !out.isEmpty { onTouches(out) }
    }

    private func append(_ touch: UITouch, _ id: UInt8, _ phase: UInt8, to out: inout Data) {
        let position = touch.preciseLocation(in: self)
        let pen = touch.type == .pencil
        let pressure = touch.maximumPossibleForce > 0 ? touch.force / touch.maximumPossibleForce : 0.5
        var tiltX: CGFloat = 0, tiltY: CGFloat = 0
        if pen {
            let lean = tan(max(touch.altitudeAngle, 0.02))
            let azimuth = touch.azimuthAngle(in: self)
            tiltX = atan(cos(azimuth) / lean) * 180 / .pi
            tiltY = atan(sin(azimuth) / lean) * 180 / .pi
        }
        out.append(contentsOf: [id, phase, pen ? 1 : 0, 0])
        for value in [position.x / max(bounds.width, 1), position.y / max(bounds.height, 1), pressure] {
            let scaled = UInt16(min(max(value, 0), 1) * 65535)
            out.append(contentsOf: [UInt8(scaled >> 8), UInt8(scaled & 0xff)])
        }
        out.append(UInt8(bitPattern: Int8(tiltX)))
        out.append(UInt8(bitPattern: Int8(tiltY)))
    }
}
