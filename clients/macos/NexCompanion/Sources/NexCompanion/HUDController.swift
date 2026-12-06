import AppKit
import SwiftUI

/// Draws the "computer use is active" glow: a rounded border inset from the
/// screen edge with a soft inner shadow. The window itself is click-through,
/// so this view never receives mouse events.
struct HUDBorderView: View {
    var accent: Color
    var cornerRadius: CGFloat = 18

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
        ZStack {
            shape
                .strokeBorder(accent.opacity(0.9), lineWidth: 2.5)
                .shadow(color: accent.opacity(0.85), radius: 10)
                .shadow(color: accent.opacity(0.45), radius: 26)
            shape
                .strokeBorder(accent.opacity(0.25), lineWidth: 12)
                .blur(radius: 10)
        }
        .padding(8)
        .allowsHitTesting(false)
    }
}

/// Compact top-center floating pill with the emergency stop button.
struct HUDPillView: View {
    var isStopping: Bool
    var onStop: () -> Void

    var body: some View {
        HStack(spacing: 10) {
            Circle()
                .fill(Color(nsColor: .systemRed))
                .frame(width: 8, height: 8)
                .shadow(color: Color(nsColor: .systemRed).opacity(0.8), radius: 4)
            Text("Nex Computer Use Active")
                .font(.system(size: 12, weight: .semibold))
                .foregroundColor(.white)
                .fixedSize()
            Button(action: onStop) {
                Text(isStopping ? "Stopping…" : "Stop")
                    .font(.system(size: 12, weight: .bold))
                    .foregroundColor(.white)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 3)
            }
            .buttonStyle(.plain)
            .background(
                Capsule().fill(Color(nsColor: .systemRed).opacity(isStopping ? 0.5 : 0.95))
            )
            .disabled(isStopping)
            .help("Emergency stop (Cmd+. or press Esc twice)")
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 8)
        .background(
            Capsule()
                .fill(Color.black.opacity(0.78))
                .overlay(Capsule().strokeBorder(Color.white.opacity(0.18), lineWidth: 1))
        )
        .shadow(color: Color.black.opacity(0.35), radius: 12, y: 4)
    }
}

/// Border window: always covers the whole screen, ignores the mouse and never
/// activates the app.
final class HUDBorderPanel: NSPanel {
    override var canBecomeKey: Bool { false }
    override var canBecomeMain: Bool { false }
}

/// Pill window: clickable (the Stop button) but still non-activating so the
/// user's focused application keeps keyboard focus.
final class HUDPillPanel: NSPanel {
    override var canBecomeKey: Bool { false }
    override var canBecomeMain: Bool { false }
}

/// Manages the floating overlay windows plus the global emergency-stop hotkeys.
final class HUDController {
    static let shared = HUDController()

    /// Fired on the main queue when the emergency stop is triggered.
    var onEmergencyStop: (() -> Void)?
    /// Fired on the main queue when the HUD active flag changes (from RPC or
    /// the kill switch).
    var onActiveChange: ((Bool) -> Void)?
    /// Fired on the main queue once the overlay windows have been shown or
    /// hidden, so the RPC response reflects the real window state.
    var onOverlayChange: ((Bool) -> Void)?

    /// Second Esc must land within this window to count as a double-Esc.
    private let doubleEscapeWindow: TimeInterval = 0.7
    /// Cmd+. must not repeat faster than this (key repeat would spam stops).
    private let commandPeriodCooldown: TimeInterval = 0.5

    private let accent = Color(red: 0.42, green: 0.66, blue: 1.0)
    private var borderPanels: [HUDBorderPanel] = []
    private var pillPanel: HUDPillPanel?
    private var localMonitor: Any?
    private var globalMonitor: Any?
    private var lastEscapeDown: TimeInterval = 0
    private var lastCommandPeriod: TimeInterval = 0
    private var screenObserver: NSObjectProtocol?

    private(set) var isActive = false

    private init() {}

    // MARK: - Enable / disable

    /// Shows or hides the overlay. Safe to call repeatedly from any thread;
    /// the caller therefore never learns whether the overlay is visible right
    /// after the call (use `onOverlayChange`).
    func setActive(_ active: Bool) {
        DispatchQueue.main.async { [weak self] in
            self?.applyActive(active)
        }
    }

    /// Main-thread entry point for the overlay state change.
    func applyActive(_ active: Bool) {
        dispatchPrecondition(condition: .onQueue(.main))
        // Idempotent: report the current state without rebuilding anything.
        guard active != isActive else {
            onOverlayChange?(isActive)
            return
        }
        isActive = active
        if active {
            showOverlay()
        } else {
            hideOverlay()
        }
        onActiveChange?(active)
        onOverlayChange?(active)
    }

    /// Emergency stop: tears the overlay down immediately and reports it to
    /// whoever owns the agent state (the RPC server, then the runner).
    func emergencyStop(reason: String) {
        NSLog("[NexCompanion] emergency stop triggered (%@)", reason)
        // The global monitor runs on a background thread; hop to main for UI.
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            let wasActive = self.isActive
            self.isActive = false
            self.hideOverlay()
            DesktopController.shared.releaseMouseButtons()
            self.onEmergencyStop?()
            if wasActive {
                self.onActiveChange?(false)
            }
        }
    }

    // MARK: - Overlay windows

    private func showOverlay() {
        buildPanelsIfNeeded()
        layoutPanels()
        for panel in borderPanels {
            panel.ignoresMouseEvents = true
            panel.orderFrontRegardless()
        }
        pillPanel?.orderFrontRegardless()
        startMonitors()
    }

    private func hideOverlay() {
        for panel in borderPanels {
            panel.orderOut(nil)
        }
        pillPanel?.orderOut(nil)
        stopMonitors()
    }

    private func buildPanelsIfNeeded() {
        if borderPanels.isEmpty {
            for screen in NSScreen.screens {
                borderPanels.append(makeBorderPanel(for: screen))
            }
            screenObserver = NotificationCenter.default.addObserver(
                forName: NSApplication.didChangeScreenParametersNotification,
                object: nil,
                queue: .main
            ) { [weak self] _ in
                self?.rebuildPanelsForScreens()
            }
        }
        if pillPanel == nil {
            pillPanel = makePillPanel()
        }
    }

    private func rebuildPanelsForScreens() {
        for panel in borderPanels {
            panel.orderOut(nil)
            panel.contentView = nil
        }
        borderPanels.removeAll()
        if isActive {
            for screen in NSScreen.screens {
                borderPanels.append(makeBorderPanel(for: screen))
            }
            layoutPanels()
            for panel in borderPanels {
                panel.orderFrontRegardless()
            }
            pillPanel?.orderFrontRegardless()
        }
    }

    private func makeBorderPanel(for screen: NSScreen) -> HUDBorderPanel {
        let panel = HUDBorderPanel(
            contentRect: screen.frame,
            styleMask: [.borderless, .nonactivatingPanel],
            backing: .buffered,
            defer: false
        )
        configure(panel, level: .floating)
        panel.ignoresMouseEvents = true
        let host = NSHostingView(rootView: HUDBorderView(accent: accent))
        host.wantsLayer = true
        host.layer?.backgroundColor = NSColor.clear.cgColor
        panel.contentView = host
        return panel
    }

    private func makePillPanel() -> HUDPillPanel {
        let panel = HUDPillPanel(
            contentRect: NSRect(x: 0, y: 0, width: 320, height: 44),
            styleMask: [.borderless, .nonactivatingPanel],
            backing: .buffered,
            defer: false
        )
        configure(panel, level: .statusBar)
        panel.ignoresMouseEvents = false
        panel.hasShadow = false
        let host = NSHostingView(rootView: HUDPillView(isStopping: false) { [weak self] in
            self?.emergencyStop(reason: "HUD stop button")
        })
        host.wantsLayer = true
        host.layer?.backgroundColor = NSColor.clear.cgColor
        panel.contentView = host
        return panel
    }

    private func configure(_ panel: NSPanel, level: NSWindow.Level) {
        panel.level = level
        panel.isFloatingPanel = true
        panel.hidesOnDeactivate = false
        panel.isOpaque = false
        panel.backgroundColor = .clear
        panel.hasShadow = false
        panel.isMovable = false
        panel.isReleasedWhenClosed = false
        panel.animationBehavior = .none
        panel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary, .stationary, .ignoresCycle]
        panel.orderFrontRegardless()
    }

    private func layoutPanels() {
        for (index, panel) in borderPanels.enumerated() {
            guard index < NSScreen.screens.count else { continue }
            panel.setFrame(NSScreen.screens[index].frame, display: true)
        }
        guard let pill = pillPanel else { return }
        guard let screen = NSScreen.main ?? NSScreen.screens.first else { return }
        let size = NSSize(width: 340, height: 44)
        let frame = screen.frame
        let origin = NSPoint(
            x: frame.midX - size.width / 2,
            y: frame.maxY - size.height - 12
        )
        pill.setFrame(NSRect(origin: origin, size: size), display: true)
    }

    // MARK: - Global hotkeys

    /// A local monitor only sees events delivered to this app; the global
    /// monitor sees everything else. Both are installed so the hotkey works
    /// regardless of which app is frontmost. Both require Accessibility
    /// permission for keyboard events to be delivered to the global monitor.
    private func startMonitors() {
        guard localMonitor == nil, globalMonitor == nil else { return }
        localMonitor = NSEvent.addLocalMonitorForEvents(matching: .keyDown) { [weak self] event in
            if self?.handleKeyDown(event) == true {
                return nil
            }
            return event
        }
        globalMonitor = NSEvent.addGlobalMonitorForEvents(matching: .keyDown) { [weak self] event in
            _ = self?.handleKeyDown(event)
        }
    }

    private func stopMonitors() {
        if let localMonitor {
            NSEvent.removeMonitor(localMonitor)
            self.localMonitor = nil
        }
        if let globalMonitor {
            NSEvent.removeMonitor(globalMonitor)
            self.globalMonitor = nil
        }
    }

    /// Returns true when the event was consumed by the kill switch.
    private func handleKeyDown(_ event: NSEvent) -> Bool {
        let flags = event.modifierFlags.intersection(.deviceIndependentFlagsMask)
        let now = Date().timeIntervalSince1970

        if event.keyCode == 47, flags.contains(.command) {
            if now - lastCommandPeriod < commandPeriodCooldown {
                return true
            }
            lastCommandPeriod = now
            lastEscapeDown = 0
            emergencyStop(reason: "Cmd+.")
            return true
        }

        if event.keyCode == 53, flags.isEmpty {
            // Key repeat also produces `.keyDown`; only discrete presses count.
            if event.isARepeat {
                return false
            }
            if now - lastEscapeDown <= doubleEscapeWindow {
                lastEscapeDown = 0
                emergencyStop(reason: "double Esc")
                return true
            }
            lastEscapeDown = now
        }
        return false
    }
}
