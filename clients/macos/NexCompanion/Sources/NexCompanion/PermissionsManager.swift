import AppKit
import CoreGraphics
import Foundation

/// Screen Recording + Accessibility permission helpers.
///
/// Both permissions are granted to `Nex.app` itself, so the app must be the
/// process that performs the capture and posts the synthetic input events
/// (which is why the desktop controller lives here and not in `nex-runner`).
final class PermissionsManager {
    static let shared = PermissionsManager()

    private init() {}

    /// Whether the process may capture the screen (Screen Recording permission).
    var screenRecordingGranted: Bool {
        CGPreflightScreenCaptureAccess()
    }

    /// Whether the process may post synthetic input events (Accessibility permission).
    var accessibilityGranted: Bool {
        AXIsProcessTrusted()
    }

    var allGranted: Bool {
        screenRecordingGranted && accessibilityGranted
    }

    /// Result payload shaped for the `permissions` RPC method.
    func snapshot() -> JSONValue {
        let screen = screenRecordingGranted
        let accessibility = accessibilityGranted
        return .object([
            "screen_recording": .bool(screen),
            "accessibility": .bool(accessibility),
            "granted": .bool(screen && accessibility),
            "platform": .string("macos"),
        ])
    }

    /// Prompts for Screen Recording permission (shows the system dialog once).
    @discardableResult
    func requestScreenRecording() -> Bool {
        CGRequestScreenCaptureAccess()
    }

    /// Prompts for Accessibility permission with the "open settings" option.
    @discardableResult
    func requestAccessibility() -> Bool {
        let promptKey = kAXTrustedCheckOptionPrompt.takeUnretainedValue() as String
        return AXIsProcessTrustedWithOptions([promptKey: true] as CFDictionary)
    }

    /// Deep links into System Settings. `x-apple.systempreferences` is the
    /// documented entry point for the Privacy & Security panes.
    func openSettings(_ pane: SystemSettingsPane) {
        if let url = URL(string: pane.urlString) {
            NSWorkspace.shared.open(url)
        }
    }

    enum SystemSettingsPane {
        case screenRecording
        case accessibility
        case privacy

        /// The anchor must come before the `?` query, otherwise the Settings
        /// app ignores it and opens at the root pane.
        var urlString: String {
            switch self {
            case .screenRecording:
                return "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture"
            case .accessibility:
                return "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"
            case .privacy:
                return "x-apple.systempreferences:com.apple.preference.security?Privacy"
            }
        }
    }
}
