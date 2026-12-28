import CryptoKit
import Foundation
import Security

/// Encrypts one Wi-Fi connection. The other end is sealedConn in pc/wifi.go.
struct Cipher {
    private let outgoing: SymmetricKey
    private let incoming: SymmetricKey
    private var sent: UInt64 = 0
    private var opened: UInt64 = 0

    /// The salt holds fresh random bytes from the PC, then from this iPad.
    init(key: Data, salt: Data) {
        func derive(_ info: String) -> SymmetricKey {
            HKDF<SHA256>.deriveKey(inputKeyMaterial: SymmetricKey(data: key), salt: salt,
                                   info: Data(info.utf8), outputByteCount: 32)
        }
        outgoing = derive("ipad to pc")
        incoming = derive("pc to ipad")
    }

    mutating func seal(_ message: Data) throws -> Data {
        let box = try AES.GCM.seal(message, using: outgoing, nonce: Cipher.nonce(sent))
        sent += 1
        return box.ciphertext + box.tag
    }

    mutating func open(_ record: Data) throws -> Data {
        let box = try AES.GCM.SealedBox(nonce: Cipher.nonce(opened), ciphertext: record.dropLast(16), tag: record.suffix(16))
        let message = try AES.GCM.open(box, using: incoming)
        opened += 1
        return message
    }

    private static func nonce(_ count: UInt64) throws -> AES.GCM.Nonce {
        try AES.GCM.Nonce(data: Data(count: 4) + withUnsafeBytes(of: count.bigEndian) { Data($0) })
    }
}

/// The keys of PCs that this iPad has been cabled to.
enum Pairing {
    static let idSize = 16
    static let nonceSize = 32
    private static let service = "wired-display"

    static var exists: Bool {
        let query: [CFString: Any] = [kSecClass: kSecClassGenericPassword, kSecAttrService: service]
        return SecItemCopyMatching(query as CFDictionary, nil) == errSecSuccess
    }

    static func save(_ key: Data) {
        let id = HKDF<SHA256>.deriveKey(inputKeyMaterial: SymmetricKey(data: key),
                                        info: Data("wired-display id".utf8), outputByteCount: idSize)
        let account = id.withUnsafeBytes { Data($0) }.base64EncodedString()
        let query: [CFString: Any] = [
            kSecClass: kSecClassGenericPassword, kSecAttrService: service, kSecAttrAccount: account,
            kSecValueData: key, kSecAttrAccessible: kSecAttrAccessibleWhenUnlockedThisDeviceOnly,
        ]
        SecItemAdd(query as CFDictionary, nil) // already there after the first time
    }

    static func key(id: Data) -> Data? {
        let query: [CFString: Any] = [
            kSecClass: kSecClassGenericPassword, kSecAttrService: service,
            kSecAttrAccount: id.base64EncodedString(), kSecReturnData: true,
        ]
        var item: CFTypeRef?
        guard SecItemCopyMatching(query as CFDictionary, &item) == errSecSuccess else { return nil }
        return item as? Data
    }

    static func randomBytes() -> Data {
        SymmetricKey(size: .bits256).withUnsafeBytes { Data($0) }
    }
}
