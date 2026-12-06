import Foundation

/// Shared definitions for the companion socket protocol spoken between
/// `nex-runner` and `Nex.app`.
enum CompanionProtocol {
    /// Default socket location: `~/.nex/companion.sock`.
    static let defaultSocketPath = NSString(string: "~/.nex/companion.sock").expandingTildeInPath

    /// Environment variables understood by both sides.
    static let socketEnvKey = "NEX_COMPANION_SOCKET"
    static let runnerBinEnvKey = "NEX_RUNNER_BIN"
    static let webUIURLEnvKey = "NEX_WEB_UI_URL"

    /// Socket path resolution order: explicit env override, then `~/.nex/companion.sock`.
    static func resolveSocketPath(environment: [String: String] = ProcessInfo.processInfo.environment) -> String {
        if let override = environment[socketEnvKey], !override.isEmpty {
            return NSString(string: override).expandingTildeInPath
        }
        return defaultSocketPath
    }

    /// Web UI target used by the "Open Web UI" menu item.
    static func resolveWebUIURL(environment: [String: String] = ProcessInfo.processInfo.environment) -> URL? {
        if let raw = environment[webUIURLEnvKey], !raw.isEmpty {
            return URL(string: raw)
        }
        return URL(string: "http://localhost:8080")
    }

    private static let encoder: JSONEncoder = {
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.sortedKeys]
        return encoder
    }()

    /// Encodes a response line, keeping it free of raw newlines.
    static func encodeResponse(id: String?, result: JSONValue?, error: String?) -> Data {
        var object: [String: JSONValue] = ["id": .string(id ?? "")]
        if let error {
            object["error"] = .string(error)
            object["result"] = .null
        } else {
            object["result"] = result ?? .object([:])
        }
        var payload = JSONValue.object(object).serialized()
        // The framing is newline-delimited, so escape any control characters
        // that could split a line (JSONSerialization already escapes quotes).
        payload = escapeControlCharacters(payload)
        payload.append(0x0A)
        return payload
    }

    private static func escapeControlCharacters(_ data: Data) -> Data {
        var output = [UInt8]()
        output.reserveCapacity(data.count + 16)
        for byte in data {
            if byte == 0x0A {
                output.append(contentsOf: Array("\\n".utf8))
            } else if byte == 0x0D {
                output.append(contentsOf: Array("\\r".utf8))
            } else {
                output.append(byte)
            }
        }
        return Data(output)
    }
}

/// Domain errors surfaced as the `error` field of a JSON-RPC response.
enum CompanionError: Error, CustomStringConvertible {
    case invalidParams(String)
    case unsupported(String)
    case failure(String)
    case permissionDenied(String)
    case timeout(String)

    var description: String {
        switch self {
        case let .invalidParams(message): return "invalid_params: \(message)"
        case let .unsupported(message): return "unsupported: \(message)"
        case let .failure(message): return "failed: \(message)"
        case let .permissionDenied(message): return "permission_denied: \(message)"
        case let .timeout(message): return "timeout: \(message)"
        }
    }
}
