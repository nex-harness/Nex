import CoreGraphics
import Foundation

/// Parses key combo strings such as `cmd+shift+p`, `return` or `f5` into a
/// virtual keycode plus the modifier flags to attach to the event.
struct KeyCombo {
    let keyCode: CGKeyCode
    let flags: CGEventFlags

    private static let modifierFlags: [String: CGEventFlags] = [
        "cmd": .maskCommand,
        "command": .maskCommand,
        "meta": .maskCommand,
        "super": .maskCommand,
        "win": .maskCommand,
        "shift": .maskShift,
        "alt": .maskAlternate,
        "opt": .maskAlternate,
        "option": .maskAlternate,
        "ctrl": .maskControl,
        "control": .maskControl,
    ]

    private static let namedKeys: [String: CGKeyCode] = [
        "return": 36,
        "enter": 36,
        "kp_enter": 76,
        "keypad_enter": 76,
        "tab": 48,
        "space": 49,
        "spacebar": 49,
        "backspace": 51,
        "delete": 51,
        "back_space": 51,
        "forward_delete": 117,
        "delete_forward": 117,
        "escape": 53,
        "esc": 53,
        "caps_lock": 57,
        "capslock": 57,
        "left": 123,
        "arrow_left": 123,
        "left_arrow": 123,
        "right": 124,
        "arrow_right": 124,
        "right_arrow": 124,
        "down": 125,
        "arrow_down": 125,
        "down_arrow": 125,
        "up": 126,
        "arrow_up": 126,
        "up_arrow": 126,
        "home": 115,
        "end": 119,
        "page_up": 116,
        "pageup": 116,
        "prior": 116,
        "page_down": 121,
        "pagedown": 121,
        "next": 121,
        "help": 114,
        "insert": 114,
        "fn": 63,
        "f1": 122,
        "f2": 120,
        "f3": 99,
        "f4": 118,
        "f5": 96,
        "f6": 97,
        "f7": 98,
        "f8": 100,
        "f9": 101,
        "f10": 109,
        "f11": 103,
        "f12": 111,
        "f13": 105,
        "f14": 107,
        "f15": 113,
        "f16": 106,
        "f17": 64,
        "f18": 79,
        "f19": 80,
        "f20": 90,
        "minus": 27,
        "equal": 24,
        "comma": 43,
        "period": 47,
        "slash": 44,
        "backslash": 42,
        "semicolon": 41,
        "quote": 39,
        "grave": 50,
        "left_bracket": 33,
        "right_bracket": 30,
    ]

    /// US-QWERTY virtual keycodes, used when a character is part of a combo.
    private static let characterKeys: [Character: CGKeyCode] = [
        "a": 0, "s": 1, "d": 2, "f": 3, "h": 4, "g": 5, "z": 6, "x": 7, "c": 8, "v": 9,
        "b": 11, "q": 12, "w": 13, "e": 14, "r": 15, "y": 16, "t": 17,
        "1": 18, "2": 19, "3": 20, "4": 21, "6": 22, "5": 23, "9": 25, "7": 26,
        "8": 28, "0": 29, "]": 30, "o": 31, "u": 32, "[": 33, "i": 34, "p": 35,
        "l": 37, "j": 38, "'": 39, "k": 40, ";": 41, "\\": 42, ",": 43, "/": 44,
        "n": 45, "m": 46, ".": 47, "`": 50, "-": 27, "=": 24,
    ]

    /// Characters that need Shift on a US layout, used to derive flags when a
    /// combo names an uppercase letter or a shifted symbol.
    private static let shiftedSymbols: Set<Character> = ["~", "!", "@", "#", "$", "%", "^", "&", "*",
                                                         "(", ")", "_", "+", "{", "}", "|", ":", "\"",
                                                         "<", ">", "?"]

    static func parse(_ combo: String) throws -> KeyCombo {
        let trimmed = combo.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else {
            throw CompanionError.invalidParams("empty key combo")
        }

        let rawParts = trimmed.split(separator: "+", omittingEmptySubsequences: false).map(String.init)
        // A trailing "+" means the literal plus key ("cmd++").
        var parts = rawParts
        if parts.count > 1, parts.last == "" {
            parts.removeLast()
            parts.append("+")
        }

        var flags: CGEventFlags = []
        var keyPart: String?
        for (index, rawPart) in parts.enumerated() {
            let part = rawPart.trimmingCharacters(in: .whitespaces).lowercased()
            if part.isEmpty {
                throw CompanionError.invalidParams("malformed key combo '\(combo)'")
            }
            if index < parts.count - 1, let flag = modifierFlags[part] {
                flags.insert(flag)
                continue
            }
            guard keyPart == nil else {
                throw CompanionError.invalidParams("multiple keys in combo '\(combo)'")
            }
            keyPart = part
        }

        guard let keyPart else {
            throw CompanionError.invalidParams("combo '\(combo)' has modifiers but no key")
        }

        if let named = namedKeys[keyPart] {
            return KeyCombo(keyCode: named, flags: flags)
        }
        if let character = keyPart.first, keyPart.count == 1 {
            if let code = resolvedCharacterCode(character, flags: &flags) {
                return KeyCombo(keyCode: code, flags: flags)
            }
        }
        // Single letters spelled with a leading "key" prefix, e.g. "key:enter".
        if keyPart.hasPrefix("key:"), let named = namedKeys[String(keyPart.dropFirst(4))] {
            return KeyCombo(keyCode: named, flags: flags)
        }
        throw CompanionError.invalidParams("unknown key '\(keyPart)' in combo '\(combo)'")
    }

    /// Maps a single character to a keycode, adding Shift when needed.
    private static func resolvedCharacterCode(_ character: Character, flags: inout CGEventFlags) -> CGKeyCode? {
        if let code = characterKeys[character] {
            return code
        }
        let lowercased = Character(String(character).lowercased())
        if let code = characterKeys[lowercased] {
            if character.isUppercase {
                flags.insert(.maskShift)
            }
            return code
        }
        if shiftedSymbols.contains(character),
           let code = characterKeys[unshiftedSymbol(for: character)] {
            flags.insert(.maskShift)
            return code
        }
        return nil
    }

    private static func unshiftedSymbol(for character: Character) -> Character {
        switch character {
        case "~": return "`"
        case "!": return "1"
        case "@": return "2"
        case "#": return "3"
        case "$": return "4"
        case "%": return "5"
        case "^": return "6"
        case "&": return "7"
        case "*": return "8"
        case "(": return "9"
        case ")": return "0"
        case "_": return "-"
        case "+": return "="
        case "{": return "["
        case "}": return "]"
        case "|": return "\\"
        case ":": return ";"
        case "\"": return "'"
        case "<": return ","
        case ">": return "."
        case "?": return "/"
        default: return character
        }
    }

    /// Keycode used when replaying a single character during `type_text`.
    /// Falls back to `0` (`a`) because the Unicode string attached to the event
    /// is what actually determines the inserted text.
    static func keyCode(forCharacter character: String) -> CGKeyCode? {
        guard let scalar = character.unicodeScalars.first, character.unicodeScalars.count == 1 else {
            return nil
        }
        if let code = characterKeys[Character(scalar)] {
            return code
        }
        let lowercased = Character(character.lowercased())
        if let code = characterKeys[lowercased] {
            return code
        }
        if shiftedSymbols.contains(Character(scalar)) {
            return characterKeys[unshiftedSymbol(for: Character(scalar))]
        }
        return nil
    }
}
