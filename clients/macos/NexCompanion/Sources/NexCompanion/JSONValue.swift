import Foundation

/// A minimal, dynamically typed JSON value used by the newline-delimited
/// JSON-RPC transport. Requests are decoded leniently (numbers may arrive as
/// `1`, `1.0` or `"1"`) while responses are always encoded strictly.
enum JSONValue: Equatable {
    case null
    case bool(Bool)
    case int(Int)
    case double(Double)
    case string(String)
    case array([JSONValue])
    case object([String: JSONValue])

    init(_ any: Any) {
        switch any {
        case is NSNull:
            self = .null
        case let value as Bool:
            self = .bool(value)
        case let value as Int:
            self = .int(value)
        case let value as Int64:
            self = .int(Int(value))
        case let value as Double:
            self = .double(value)
        case let value as NSNumber:
            // JSON booleans are bridged as NSNumber; `Bool` is checked first.
            if CFGetTypeID(value) == CFBooleanGetTypeID() {
                self = .bool(value.boolValue)
            } else {
                let doubleValue = value.doubleValue
                if doubleValue == doubleValue.rounded(),
                   doubleValue >= Double(Int.min),
                   doubleValue <= Double(Int.max) {
                    self = .int(Int(doubleValue))
                } else {
                    self = .double(doubleValue)
                }
            }
        case let value as String:
            self = .string(value)
        case let value as [Any]:
            self = .array(value.map { JSONValue($0) })
        case let value as [String: Any]:
            self = .object(value.mapValues { JSONValue($0) })
        default:
            self = .string(String(describing: any))
        }
    }

    /// Parses a single JSON document (one line of the socket protocol).
    static func parse(_ data: Data) throws -> JSONValue {
        let object = try JSONSerialization.jsonObject(with: data, options: [.fragmentsAllowed])
        return JSONValue(object)
    }

    var objectValue: [String: JSONValue]? {
        if case let .object(dict) = self { return dict }
        return nil
    }

    var stringValue: String? {
        if case let .string(value) = self { return value }
        return nil
    }

    var boolValue: Bool? {
        if case let .bool(value) = self { return value }
        if case let .int(value) = self { return value != 0 }
        return nil
    }

    var doubleValue: Double? {
        switch self {
        case let .int(value): return Double(value)
        case let .double(value): return value
        case let .string(value): return Double(value)
        case let .bool(value): return value ? 1 : 0
        default: return nil
        }
    }

    var intValue: Int? {
        switch self {
        case let .int(value): return value
        case let .double(value): return Int(value)
        case let .string(value): return Int(value) ?? Double(value).map { Int($0) }
        case let .bool(value): return value ? 1 : 0
        default: return nil
        }
    }

    /// Subscript helper allowing `params["display_id"]?.int`.
    subscript(key: String) -> JSONValue? {
        objectValue?[key]
    }
}

extension JSONValue: ExpressibleByStringLiteral {
    init(stringLiteral value: String) { self = .string(value) }
}

// MARK: - Encoding

extension JSONValue {
    /// Converts the tree back into Foundation objects suitable for `JSONSerialization`.
    var foundationObject: Any {
        switch self {
        case .null: return NSNull()
        case let .bool(value): return value
        case let .int(value): return value
        case let .double(value): return value
        case let .string(value): return value
        case let .array(values): return values.map { $0.foundationObject }
        case let .object(dict): return dict.mapValues { $0.foundationObject }
        }
    }

    func serialized() -> Data {
        // `JSONSerialization` cannot fail for the value trees produced here
        // (no NaN / infinity), so fall back to an empty object defensively.
        (try? JSONSerialization.data(withJSONObject: foundationObject, options: [])) ?? Data("{}".utf8)
    }
}
