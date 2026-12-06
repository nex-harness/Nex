import Foundation
import SwiftUI

/// Observable app-wide state shared by the menu bar UI and the headless
/// systems (RPC server, HUD, runner supervisor).
final class CompanionState: ObservableObject {
    @Published var runnerStatus: RunnerSupervisor.State = .stopped
    @Published var socketPath: String = CompanionProtocol.resolveSocketPath()
    @Published var socketListening = false
    @Published var socketError: String?
    @Published var screenRecordingGranted = false
    @Published var accessibilityGranted = false
    @Published var computerUseActive = false
    @Published var launchAtLogin = LaunchAtLogin.isEnabled
    @Published var lastEmergencyStop: String?
    @Published var lastEmergencyStopAt: Date?
    @Published var runnerPath: String?

    /// Web UI opened by the "Open Web UI" menu item.
    let webUIURL: URL?

    init(webUIURL: URL? = CompanionProtocol.resolveWebUIURL()) {
        self.webUIURL = webUIURL
        self.runnerPath = RunnerSupervisor.locateRunnerBinary()
    }

    var runnerSummary: String {
        switch runnerStatus {
        case .stopped:
            return "Stopped"
        case .launching:
            return "Starting…"
        case let .running(pid):
            return "Running (pid \(pid))"
        case let .restarting(attempt, delay, reason):
            return "Restarting in \(Int(delay))s (attempt \(attempt), \(reason))"
        case let .failed(message):
            return "Failed: \(message)"
        }
    }

    var runnerRunning: Bool {
        runnerStatus.isRunning
    }

    var permissionsSummary: String {
        switch (screenRecordingGranted, accessibilityGranted) {
        case (true, true): return "Screen Recording & Accessibility granted"
        case (false, false): return "Screen Recording & Accessibility missing"
        case (true, false): return "Accessibility missing"
        case (false, true): return "Screen Recording missing"
        }
    }

    var allPermissionsGranted: Bool {
        screenRecordingGranted && accessibilityGranted
    }

    func refreshPermissions() {
        screenRecordingGranted = PermissionsManager.shared.screenRecordingGranted
        accessibilityGranted = PermissionsManager.shared.accessibilityGranted
    }
}

/// `SMAppService.mainApp` wrapper for the "Launch at Login" toggle.
enum LaunchAtLogin {
    /// macOS 13+ binding of `SMAppService.mainApp`, resolved dynamically so the
    /// package builds against every SDK that ships `ServiceManagement`, and
    /// fails soft on hosts where the app is not a proper bundle.
    private static let mainAppService: NSObject? = {
        guard let serviceClass = NSClassFromString("SMAppService") as? NSObject.Type else {
            return nil
        }
        let selector = NSSelectorFromString("mainAppService")
        guard serviceClass.responds(to: selector) else { return nil }
        return serviceClass.perform(selector)?.takeUnretainedValue() as? NSObject
    }()

    @discardableResult
    private static func invokeStatus() -> Int? {
        guard let mainAppService else { return nil }
        let selector = NSSelectorFromString("status")
        guard mainAppService.responds(to: selector) else { return nil }
        return mainAppService.value(forKey: "status") as? Int
    }

    /// `SMAppService.Status.enabled` is `1`.
    static var isEnabled: Bool {
        invokeStatus() == 1
    }

    /// Returns an error message when the toggle could not be applied.
    @discardableResult
    static func setEnabled(_ enabled: Bool) -> String? {
        guard let mainAppService else {
            return "Launch at Login requires the bundled Nex.app (running from `swift build` is unsupported)"
        }
        let selector = NSSelectorFromString(enabled ? "registerAndReturnError:" : "unregisterAndReturnError:")
        guard mainAppService.responds(to: selector) else {
            return "ServiceManagement is unavailable on this macOS version"
        }
        typealias ErrorPointer = UnsafeMutablePointer<NSError?>?
        typealias Method = @convention(c) (AnyObject, Selector, ErrorPointer) -> Bool

        let implementation = mainAppService.method(for: selector)
        let function = unsafeBitCast(implementation, to: Method.self)
        var error: NSError?
        let succeeded = function(mainAppService, selector, &error)
        if !succeeded {
            return error?.localizedDescription ?? "failed to update Launch at Login"
        }
        return nil
    }
}
