import AppKit
import ApplicationServices
import CoreGraphics
import Foundation
import ImageIO
import UniformTypeIdentifiers

/// Performs screen capture and synthetic input via CoreGraphics.
///
/// The companion app owns the macOS permissions, so all computer-use actions
/// executed inside `Nex.app` live here. Coordinates accepted by the input
/// methods are logical (points) in the global display space with the origin at
/// the top-left of the primary display — the same space the captured images use.
final class DesktopController {
    static let shared = DesktopController()

    private let permissions = PermissionsManager.shared
    private let eventSource = CGEventSource(stateID: .hidSystemState)
    /// Mouse button currently held down by `mouse_drag`, if any.
    private let stateLock = NSLock()
    private var pressedButton: MouseButton?

    private init() {}

    // MARK: - Displays

    /// Enumerates active displays with their global frames and backing scale.
    func displays() -> [JSONValue] {
        NSScreen.screens.enumerated().map { index, screen in
            let number = displayNumber(for: screen)
            let frame = screen.frame
            var entry: [String: JSONValue] = [
                "id": .int(Int(number)),
                "name": .string(displayName(for: screen, number: number)),
                "x": .int(Int(frame.origin.x.rounded())),
                "y": .int(Int(frame.origin.y.rounded())),
                "width": .int(Int(frame.width.rounded())),
                "height": .int(Int(frame.height.rounded())),
                "scale": .double(Double(screen.backingScaleFactor)),
                "primary": .bool(index == 0),
            ]
            entry["logical_center_x"] = .int(Int((frame.origin.x + frame.width / 2).rounded()))
            entry["logical_center_y"] = .int(Int((frame.origin.y + frame.height / 2).rounded()))
            return .object(entry)
        }
    }

    // MARK: - Active window

    /// Frontmost application plus its focused window title, when exposed by AX.
    func activeWindow() -> JSONValue {
        guard let app = NSWorkspace.shared.frontmostApplication else {
            return .object([
                "app_name": .string(""),
                "bundle_id": .string(""),
                "title": .string(""),
                "pid": .int(0),
            ])
        }
        return .object([
            "app_name": .string(app.localizedName ?? ""),
            "bundle_id": .string(app.bundleIdentifier ?? ""),
            "title": .string(focusedWindowTitle(pid: app.processIdentifier)),
            "pid": .int(Int(app.processIdentifier)),
        ])
    }

    private func focusedWindowTitle(pid: pid_t) -> String {
        // Reading title for a foreign process needs Accessibility; when it is
        // not granted we simply report an empty title instead of failing.
        guard permissions.accessibilityGranted else { return "" }
        let appElement = AXUIElementCreateApplication(pid)
        var windowRef: CFTypeRef?
        guard AXUIElementCopyAttributeValue(appElement, kAXFocusedWindowAttribute as CFString, &windowRef) == .success,
              let window = windowRef as! AXUIElement? else {
            return ""
        }
        var titleRef: CFTypeRef?
        guard AXUIElementCopyAttributeValue(window, kAXTitleAttribute as CFString, &titleRef) == .success,
              let title = titleRef as? String else {
            return ""
        }
        return title
    }

    // MARK: - Capture

    struct CaptureOptions {
        var displayID: CGDirectDisplayID?
        var maxLongEdge: Int
        var quality: Double
    }

    /// Captures the requested display, downscales it to `maxLongEdge` and
    /// returns a JPEG payload. The logical size is reported so the agent can
    /// map image pixels back to click coordinates.
    func capture(_ options: CaptureOptions) throws -> JSONValue {
        guard permissions.screenRecordingGranted else {
            throw CompanionError.permissionDenied("screen recording permission is required for capture")
        }
        let screen = try resolveScreen(options.displayID)
        let displayID = displayNumber(for: screen)

        guard let image = CGDisplayCreateImage(displayID) else {
            throw CompanionError.failure("CGDisplayCreateImage returned nil for display \(displayID)")
        }
        let pixelWidth = image.width
        let pixelHeight = image.height
        if pixelWidth == 0 || pixelHeight == 0 {
            throw CompanionError.failure("captured image has zero dimensions")
        }
        let scale = Double(screen.backingScaleFactor)
        let logicalWidth = Int(screen.frame.width.rounded())
        let logicalHeight = Int(screen.frame.height.rounded())

        let longEdge = max(pixelWidth, pixelHeight)
        let targetLongEdge = max(1, options.maxLongEdge)
        var outputImage = image
        var outputWidth = pixelWidth
        var outputHeight = pixelHeight
        if longEdge > targetLongEdge {
            let ratio = Double(targetLongEdge) / Double(longEdge)
            // Keep the aspect ratio; never round a side down to zero.
            outputWidth = max(1, Int((Double(pixelWidth) * ratio).rounded()))
            outputHeight = max(1, Int((Double(pixelHeight) * ratio).rounded()))
            if let resized = Self.resized(image, width: outputWidth, height: outputHeight) {
                outputImage = resized
            } else {
                outputWidth = pixelWidth
                outputHeight = pixelHeight
            }
        }

        let quality = min(max(options.quality, 0.1), 1.0)
        guard let data = Self.encodeJPEG(outputImage, quality: quality) else {
            throw CompanionError.failure("failed to encode JPEG")
        }

        return .object([
            "jpeg_base64": .string(data.base64EncodedString()),
            "width": .int(outputWidth),
            "height": .int(outputHeight),
            "logical_width": .int(logicalWidth),
            "logical_height": .int(logicalHeight),
            "scale": .double(scale),
            "display_id": .int(Int(displayID)),
        ])
    }

    private static func resized(_ image: CGImage, width: Int, height: Int) -> CGImage? {
        let colorSpace = image.colorSpace ?? CGColorSpaceCreateDeviceRGB()
        guard let context = CGContext(
            data: nil,
            width: width,
            height: height,
            bitsPerComponent: 8,
            bytesPerRow: 0,
            space: colorSpace,
            bitmapInfo: CGImageAlphaInfo.noneSkipFirst.rawValue
        ) else {
            return nil
        }
        context.interpolationQuality = .high
        context.draw(image, in: CGRect(x: 0, y: 0, width: width, height: height))
        return context.makeImage()
    }

    private static func encodeJPEG(_ image: CGImage, quality: Double) -> Data? {
        let buffer = NSMutableData()
        guard let destination = CGImageDestinationCreateWithData(
            buffer as CFMutableData,
            UTType.jpeg.identifier as CFString,
            1,
            nil
        ) else {
            return nil
        }
        CGImageDestinationAddImage(destination, image, [kCGImageDestinationLossyCompressionQuality: quality] as CFDictionary)
        guard CGImageDestinationFinalize(destination) else { return nil }
        return buffer as Data
    }

    private func resolveScreen(_ displayID: CGDirectDisplayID?) throws -> NSScreen {
        if let displayID {
            if let match = NSScreen.screens.first(where: { displayNumber(for: $0) == displayID }) {
                return match
            }
            throw CompanionError.invalidParams("unknown display_id \(displayID)")
        }
        if let main = NSScreen.main {
            return main
        }
        guard let first = NSScreen.screens.first else {
            throw CompanionError.failure("no screens available")
        }
        return first
    }

    private func displayNumber(for screen: NSScreen) -> CGDirectDisplayID {
        (screen.deviceDescription[NSDeviceDescriptionKey("NSScreenNumber")] as? NSNumber)?.uint32Value
            ?? CGMainDisplayID()
    }

    private func displayName(for screen: NSScreen, number: CGDirectDisplayID) -> String {
        let name = screen.localizedName
        if name.isEmpty || name == "Unknown" {
            return "Display \(number)"
        }
        return name
    }

    // MARK: - Mouse

    /// Moves the pointer. `x`/`y` are logical points in the CGEvents space.
    func mouseMove(x: Double, y: Double) {
        guard permissions.accessibilityGranted else { return }
        guard let point = Self.eventPoint(x: x, y: y) else { return }
        post(.mouseMoved, point: point, button: .left)
    }

    struct ClickOptions {
        var x: Double
        var y: Double
        var button: MouseButton
        var clicks: Int
    }

    enum MouseButton: String {
        case left
        case right
        case middle

        var cgButton: CGMouseButton {
            switch self {
            case .left: return .left
            case .right: return .right
            case .middle: return .center
            }
        }

        var downType: CGEventType {
            switch self {
            case .left: return .leftMouseDown
            case .right: return .rightMouseDown
            case .middle: return .otherMouseDown
            }
        }

        var upType: CGEventType {
            switch self {
            case .left: return .leftMouseUp
            case .right: return .rightMouseUp
            case .middle: return .otherMouseUp
            }
        }

        var dragType: CGEventType {
            switch self {
            case .left: return .leftMouseDragged
            case .right: return .rightMouseDragged
            case .middle: return .otherMouseDragged
            }
        }
    }

    /// Performs a click sequence. Double-clicks reuse the same event with an
    /// incrementing click state, which is what AppKit checks for.
    func mouseClick(_ options: ClickOptions) throws {
        guard permissions.accessibilityGranted else {
            throw CompanionError.permissionDenied("accessibility permission is required for mouse clicks")
        }
        guard let point = Self.eventPoint(x: options.x, y: options.y) else {
            throw CompanionError.invalidParams("invalid click coordinates")
        }
        let clicks = max(1, options.clicks)
        movePointerSilently(to: point)
        for clickIndex in 1...clicks {
            guard let down = CGEvent(mouseEventSource: eventSource, mouseType: options.button.downType,
                                     mouseCursorPosition: point, mouseButton: options.button.cgButton) else {
                throw CompanionError.failure("failed to create mouse down event")
            }
            down.setIntegerValueField(.mouseEventClickState, value: Int64(clickIndex))
            down.post(tap: .cghidEventTap)
            usleep(useconds_t(20_000))

            guard let up = CGEvent(mouseEventSource: eventSource, mouseType: options.button.upType,
                                   mouseCursorPosition: point, mouseButton: options.button.cgButton) else {
                throw CompanionError.failure("failed to create mouse up event")
            }
            up.setIntegerValueField(.mouseEventClickState, value: Int64(clickIndex))
            up.post(tap: .cghidEventTap)
            usleep(useconds_t(20_000))
        }
    }

    struct DragOptions {
        var fromX: Double
        var fromY: Double
        var toX: Double
        var toY: Double
        var button: MouseButton
        var duration: Double
    }

    /// Presses at `from`, interpolates the pointer to `to`, then releases.
    func mouseDrag(_ options: DragOptions) throws {
        guard permissions.accessibilityGranted else {
            throw CompanionError.permissionDenied("accessibility permission is required for mouse drags")
        }
        guard let start = Self.eventPoint(x: options.fromX, y: options.fromY),
              let end = Self.eventPoint(x: options.toX, y: options.toY) else {
            throw CompanionError.invalidParams("invalid drag coordinates")
        }
        let steps = max(4, min(60, Int(options.duration / 0.016)))
        stateLock.lock()
        pressedButton = options.button
        stateLock.unlock()
        defer {
            stateLock.lock()
            pressedButton = nil
            stateLock.unlock()
        }

        movePointerSilently(to: start)
        if let down = CGEvent(mouseEventSource: eventSource, mouseType: options.button.downType,
                              mouseCursorPosition: start, mouseButton: options.button.cgButton) {
            down.post(tap: .cghidEventTap)
        }
        for step in 1...steps {
            let progress = Double(step) / Double(steps)
            let point = CGPoint(
                x: start.x + (end.x - start.x) * progress,
                y: start.y + (end.y - start.y) * progress
            )
            if let drag = CGEvent(mouseEventSource: eventSource, mouseType: options.button.dragType,
                                  mouseCursorPosition: point, mouseButton: options.button.cgButton) {
                drag.post(tap: .cghidEventTap)
            }
            usleep(useconds_t(16_000))
        }
        if let up = CGEvent(mouseEventSource: eventSource, mouseType: options.button.upType,
                            mouseCursorPosition: end, mouseButton: options.button.cgButton) {
            up.post(tap: .cghidEventTap)
        }
    }

    /// Posts a scroll wheel event. Positive `deltaY` scrolls content up.
    func scroll(deltaX: Int, deltaY: Int, x: Double?, y: Double?) throws {
        guard permissions.accessibilityGranted else {
            throw CompanionError.permissionDenied("accessibility permission is required for scrolling")
        }
        if let x, let y, let point = Self.eventPoint(x: x, y: y) {
            movePointerSilently(to: point)
        }
        guard let event = CGEvent(scrollWheelEvent2Source: eventSource, units: .pixel, wheelCount: 2,
                                  wheel1: Int32(deltaY), wheel2: Int32(deltaX), wheel3: 0) else {
            throw CompanionError.failure("failed to create scroll event")
        }
        event.post(tap: .cghidEventTap)
    }

    /// Releases any button that an interrupted drag might have left pressed.
    /// Used by the emergency stop path.
    func releaseMouseButtons() {
        stateLock.lock()
        let button = pressedButton
        pressedButton = nil
        stateLock.unlock()
        guard let button else { return }
        let location = CGEvent(source: nil)?.location ?? .zero
        if let up = CGEvent(mouseEventSource: eventSource, mouseType: button.upType,
                            mouseCursorPosition: location, mouseButton: button.cgButton) {
            up.post(tap: .cghidEventTap)
        }
    }

    private func movePointerSilently(to point: CGPoint) {
        post(.mouseMoved, point: point, button: .left)
    }

    private func post(_ type: CGEventType, point: CGPoint, button: CGMouseButton) {
        guard let event = CGEvent(mouseEventSource: eventSource, mouseType: type,
                                  mouseCursorPosition: point, mouseButton: button) else {
            return
        }
        event.post(tap: .cghidEventTap)
    }

    /// `CGEvent` positions are top-left origin in global display space, which
    /// matches the coordinate space of the captured screenshot images.
    private static func eventPoint(x: Double, y: Double) -> CGPoint? {
        guard x.isFinite, y.isFinite else { return nil }
        return CGPoint(x: x, y: y)
    }

    // MARK: - Keyboard

    struct KeyOptions {
        var combo: String
        var repeatCount: Int
    }

    /// Sends a key combo such as `cmd+c`, `cmd+shift+p`, `return` or `f5`.
    func keyPress(_ options: KeyOptions) throws {
        guard permissions.accessibilityGranted else {
            throw CompanionError.permissionDenied("accessibility permission is required for key presses")
        }
        let parsed = try KeyCombo.parse(options.combo)
        let repeats = max(1, options.repeatCount)
        for _ in 0..<repeats {
            guard let down = CGEvent(keyboardEventSource: eventSource, virtualKey: parsed.keyCode, keyDown: true),
                  let up = CGEvent(keyboardEventSource: eventSource, virtualKey: parsed.keyCode, keyDown: false) else {
                throw CompanionError.failure("failed to create key event")
            }
            if parsed.flags != [] {
                down.flags = parsed.flags
                up.flags = parsed.flags
            }
            down.post(tap: .cghidEventTap)
            usleep(useconds_t(8_000))
            up.post(tap: .cghidEventTap)
            if repeats > 1 {
                usleep(useconds_t(12_000))
            }
        }
    }

    /// Types arbitrary Unicode text.
    ///
    /// ASCII characters are sent as real key events (so application shortcuts
    /// and focus behave naturally), while everything else goes through
    /// `CGEventKeyboardSetUnicodeString`. If no character produces a working
    /// key event (e.g. an unmapped layout), the text is placed on the
    /// pasteboard and pasted with Cmd+V as a fallback.
    func typeText(_ text: String) throws {
        guard permissions.accessibilityGranted else {
            throw CompanionError.permissionDenied("accessibility permission is required to type text")
        }
        guard !text.isEmpty else { return }

        var usedKeyEvents = 0
        for character in text {
            let string = String(character)
            if let keyCode = KeyCombo.keyCode(forCharacter: string) {
                postUnicode(string, keyCode: keyCode)
                usedKeyEvents += 1
            } else {
                postUnicode(string, keyCode: 0)
            }
            usleep(useconds_t(6_000))
        }

        let nonASCII = text.unicodeScalars.contains { $0.value > 0x7E }
        if usedKeyEvents == 0 && nonASCII {
            try pasteViaPasteboard(text)
        }
    }

    private func postUnicode(_ text: String, keyCode: CGKeyCode) {
        guard let down = CGEvent(keyboardEventSource: eventSource, virtualKey: keyCode, keyDown: true),
              let up = CGEvent(keyboardEventSource: eventSource, virtualKey: keyCode, keyDown: false) else {
            return
        }
        var utf16 = Array(text.utf16)
        down.keyboardSetUnicodeString(stringLength: utf16.count, unicodeString: &utf16)
        up.keyboardSetUnicodeString(stringLength: utf16.count, unicodeString: &utf16)
        down.post(tap: .cghidEventTap)
        up.post(tap: .cghidEventTap)
    }

    private func pasteViaPasteboard(_ text: String) throws {
        let pasteboard = NSPasteboard.general
        pasteboard.clearContents()
        pasteboard.setString(text, forType: .string)
        try keyPress(KeyOptions(combo: "cmd+v", repeatCount: 1))
    }
}
