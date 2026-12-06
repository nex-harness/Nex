import AppKit
import SwiftUI

@main
struct NexCompanionApp: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) private var appDelegate

    var body: some Scene {
        MenuBarExtra {
            MenuBarContentView(state: appDelegate.state, actions: appDelegate)
        } label: {
            Image(systemName: appDelegate.state.computerUseActive ? "cursorarrow.rays" : "hexagon")
        }
        .menuBarExtraStyle(.menu)

        Settings {
            EmptyView()
        }
    }
}

/// Owns the long-lived systems (runner, socket server, HUD, login item) and
/// serves as the menu action target.
final class AppDelegate: NSObject, NSApplicationDelegate, ObservableObject {
    let state = CompanionState()

    private let supervisor = RunnerSupervisor()
    private let server: RPCServer
    private let controller = DesktopController.shared
    private let permissions = PermissionsManager.shared
    private let hud = HUDController.shared

    override init() {
        server = RPCServer(socketPath: CompanionProtocol.resolveSocketPath())
        super.init()
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        // Menu bar only: no Dock icon, no main window.
        NSApp.setActivationPolicy(.accessory)

        wireSupervisor()
        wireServer()
        wireHUD()

        state.refreshPermissions()
        state.launchAtLogin = LaunchAtLogin.isEnabled
        state.socketPath = CompanionProtocol.resolveSocketPath()

        supervisor.start()
        server.registerDefaults(desktop: controller, permissions: permissions, hud: hud)
        server.start()

        // Permissions can only change while System Settings is open, so poll
        // at a low frequency instead of watching for URL scheme callbacks.
        schedulePermissionRefresh()
    }

    func applicationWillTerminate(_ notification: Notification) {
        server.stop()
        hud.setActive(false)
        supervisor.shutdown()
    }

    // MARK: - Wiring

    private func wireSupervisor() {
        supervisor.onStateChange = { [weak self] newState in
            self?.state.runnerStatus = newState
            if newState.isRunning {
                self?.state.runnerPath = self?.supervisor.runnerPath
            }
        }
        state.runnerPath = supervisor.runnerPath
    }

    private func wireServer() {
        server.onListening = { [weak self] path in
            self?.state.socketPath = path
            self?.state.socketListening = true
            self?.state.socketError = nil
        }
        server.onError = { [weak self] message in
            self?.state.socketError = message
            self?.state.socketListening = false
        }
        server.onHUDActiveChange = { [weak self] active in
            self?.hud.setActive(active)
        }
    }

    private func wireHUD() {
        hud.onEmergencyStop = { [weak self] in
            guard let self else { return }
            self.server.cancelComputerUse(reason: "emergency stop")
            self.state.lastEmergencyStop = "Cmd+. / double Esc"
            self.state.lastEmergencyStopAt = Date()
        }
        hud.onActiveChange = { [weak self] active in
            self?.state.computerUseActive = active
        }
        hud.onOverlayChange = { [weak self] active in
            self?.server.resolvePendingHUDResponses(isActive: active)
        }
    }

    private func schedulePermissionRefresh() {
        // Refresh immediately (screen recording may already be granted at
        // launch) and then every 2 seconds while the app is alive.
        state.refreshPermissions()
        DispatchQueue.main.asyncAfter(deadline: .now() + 2) { [weak self] in
            guard let self else { return }
            self.state.refreshPermissions()
            self.schedulePermissionRefresh()
        }
    }

    // MARK: - Menu actions

    func restartRunner() {
        supervisor.restart()
    }

    func emergencyStop() {
        hud.emergencyStop(reason: "menu bar")
    }

    func requestScreenRecording() {
        permissions.requestScreenRecording()
        permissions.openSettings(.screenRecording)
    }

    func requestAccessibility() {
        let granted = permissions.requestAccessibility()
        if !granted {
            permissions.openSettings(.accessibility)
        }
    }

    func openPrivacySettings() {
        permissions.openSettings(.privacy)
    }

    func setLaunchAtLogin(_ enabled: Bool) {
        if let error = LaunchAtLogin.setEnabled(enabled) {
            state.lastEmergencyStop = nil
            state.socketError = error
        }
        state.launchAtLogin = LaunchAtLogin.isEnabled
    }

    func openWebUI() {
        guard let url = state.webUIURL else { return }
        NSWorkspace.shared.open(url)
    }

    func quit() {
        NSApp.terminate(nil)
    }
}

/// SwiftUI menu bar contents. Every row is a `Button` so it works inside a
/// `MenuBarExtra(.menu)` menu while staying fully SwiftUI.
struct MenuBarContentView: View {
    @ObservedObject var state: CompanionState
    let actions: AppDelegate

    var body: some View {
        Section(header: Text("Nex Runner")) {
            Text(state.runnerSummary)
                .font(.caption)
                .foregroundColor(state.runnerRunning ? .primary : .secondary)
            if let runnerPath = state.runnerPath {
                Text(runnerPath)
                    .font(.caption2)
                    .foregroundColor(.secondary)
            } else {
                Text("nex-runner not found")
                    .font(.caption2)
                    .foregroundColor(.orange)
            }
            Button("Restart Runner", action: actions.restartRunner)
                .disabled(state.runnerPath == nil)
        }

        Section(header: Text("Computer Use")) {
            Text(state.computerUseActive ? "Active" : "Inactive")
                .font(.caption)
                .foregroundColor(state.computerUseActive ? .green : .secondary)
            Button("Emergency Stop", action: actions.emergencyStop)
                .disabled(!state.computerUseActive)
            Text("Hotkey: Cmd+. or press Esc twice")
                .font(.caption2)
                .foregroundColor(.secondary)
            if let time = state.lastEmergencyStopAt, let reason = state.lastEmergencyStop {
                Text("Last stop: \(reason) at \(Self.timeFormatter.string(from: time))")
                    .font(.caption2)
                    .foregroundColor(.secondary)
            }
        }

        Section(header: Text("macOS Permissions")) {
            Text(state.permissionsSummary)
                .font(.caption)
                .foregroundColor(state.allPermissionsGranted ? .primary : .orange)
            Button("Request Screen Recording Access", action: actions.requestScreenRecording)
            Button("Request Accessibility Access", action: actions.requestAccessibility)
            Button("Open System Settings", action: actions.openPrivacySettings)
        }

        Section(header: Text("Companion Socket")) {
            Text(state.socketListening ? "Listening: \(state.socketPath)" : "Not listening")
                .font(.caption2)
                .foregroundColor(state.socketListening ? .primary : .orange)
            if let error = state.socketError {
                Text(error)
                    .font(.caption2)
                    .foregroundColor(.red)
            }
        }

        Section {
            Toggle("Launch at Login", isOn: Binding(
                get: { state.launchAtLogin },
                set: { actions.setLaunchAtLogin($0) }
            ))
            Button("Open Web UI", action: actions.openWebUI)
                .disabled(state.webUIURL == nil)
            Button("Quit Nex", action: actions.quit)
        }
    }

    private static let timeFormatter: DateFormatter = {
        let formatter = DateFormatter()
        formatter.dateStyle = .none
        formatter.timeStyle = .medium
        return formatter
    }()
}
