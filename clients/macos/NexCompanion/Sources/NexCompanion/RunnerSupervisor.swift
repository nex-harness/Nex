import AppKit
import Foundation

/// Owns the `nex-runner` child process: locates the bundled binary, exports
/// the companion socket path, restarts unexpected exits with backoff and
/// terminates the child on app quit.
final class RunnerSupervisor {
    enum State: Equatable {
        case stopped
        case launching
        case running(pid: Int32)
        case restarting(attempt: Int, delay: TimeInterval, reason: String)
        case failed(String)

        var isRunning: Bool {
            if case .running = self { return true }
            return false
        }
    }

    /// Notified on the main queue whenever `state` changes.
    var onStateChange: ((State) -> Void)?

    private let socketPath: String
    private let environment: [String: String]
    private let lock = NSLock()
    private var process: Process?
    private var launchedAt: Date?
    private var restartTask: Task<Void, Never>?
    private var restartAttempt = 0
    private var isShuttingDown = false
    private var _state: State = .stopped

    /// Backoff schedule in seconds; the last value is reused forever.
    private let backoffSchedule: [TimeInterval] = [1, 2, 4, 8, 15, 30]
    /// A run that lasts this long resets the backoff counter.
    private let stableRunThreshold: TimeInterval = 30

    var state: State {
        lock.lock()
        defer { lock.unlock() }
        return _state
    }

    var runnerPath: String? {
        Self.locateRunnerBinary(environment: environment)
    }

    init(socketPath: String = CompanionProtocol.resolveSocketPath(),
         environment: [String: String] = ProcessInfo.processInfo.environment) {
        self.socketPath = socketPath
        self.environment = environment
    }

    // MARK: - Binary discovery

    /// Resolution order:
    /// 1. `Nex.app/Contents/MacOS/nex-runner` (bundled next to the app binary)
    /// 2. `NEX_RUNNER_BIN` environment override
    /// 3. `/usr/local/bin/nex-runner`
    static func locateRunnerBinary(environment: [String: String] = ProcessInfo.processInfo.environment) -> String? {
        let fileManager = FileManager.default
        var candidates: [String] = []
        candidates.append(Bundle.main.bundlePath + "/Contents/MacOS/nex-runner")
        if let override = environment[CompanionProtocol.runnerBinEnvKey], !override.isEmpty {
            candidates.append(NSString(string: override).expandingTildeInPath)
        }
        candidates.append("/usr/local/bin/nex-runner")
        candidates.append("/opt/homebrew/bin/nex-runner")
        for candidate in candidates where fileManager.isExecutableFile(atPath: candidate) {
            return candidate
        }
        return nil
    }

    // MARK: - Lifecycle

    /// Starts the runner if it is not already running (idempotent).
    func start() {
        lock.lock()
        if isShuttingDown {
            lock.unlock()
            return
        }
        if let process, process.isRunning {
            lock.unlock()
            return
        }
        lock.unlock()
        launch(reason: "start")
    }

    /// Stops the child and clears any pending restart; used by the
    /// "Restart Runner" menu action and by app termination.
    func restart() {
        lock.lock()
        restartTask?.cancel()
        restartTask = nil
        restartAttempt = 0
        lock.unlock()
        stopProcess(graceful: true)
        launch(reason: "manual restart")
    }

    func stop() {
        lock.lock()
        isShuttingDown = true
        restartTask?.cancel()
        restartTask = nil
        lock.unlock()
        stopProcess(graceful: true)
        setState(.stopped)
    }

    /// Called from `applicationWillTerminate`: make sure the child dies with us.
    func shutdown() {
        lock.lock()
        isShuttingDown = true
        restartTask?.cancel()
        restartTask = nil
        let current = process
        lock.unlock()
        guard let current, current.isRunning else { return }
        current.terminate()
        // Give the runner a short window to exit, then make sure it is gone.
        let deadline = Date().addingTimeInterval(2.0)
        while current.isRunning && Date() < deadline {
            usleep(50_000)
        }
        if current.isRunning {
            kill(current.processIdentifier, SIGKILL)
        }
    }

    // MARK: - Launching

    private func launch(reason: String) {
        lock.lock()
        if isShuttingDown {
            lock.unlock()
            return
        }
        lock.unlock()

        guard let binary = Self.locateRunnerBinary(environment: environment) else {
            setState(.failed("nex-runner not found (expected Contents/MacOS/nex-runner, $\(CompanionProtocol.runnerBinEnvKey) or /usr/local/bin/nex-runner)"))
            return
        }

        setState(.launching)
        let child = Process()
        child.executableURL = URL(fileURLWithPath: binary)
        var childEnvironment = environment
        childEnvironment[CompanionProtocol.socketEnvKey] = socketPath
        childEnvironment["NEX_COMPANION_PARENT_PID"] = String(ProcessInfo.processInfo.processIdentifier)
        child.environment = childEnvironment
        child.terminationHandler = { [weak self] finished in
            self?.handleTermination(finished)
        }

        do {
            try child.run()
        } catch {
            setState(.failed("failed to launch nex-runner: \(error.localizedDescription)"))
            scheduleRestart(reason: "launch failure")
            return
        }

        lock.lock()
        process = child
        launchedAt = Date()
        lock.unlock()
        NSLog("[NexCompanion] nex-runner started pid=%d (%@) socket=%@", child.processIdentifier, reason, socketPath)
        setState(.running(pid: child.processIdentifier))
    }

    private func handleTermination(_ finished: Process) {
        let status = finished.terminationStatus

        lock.lock()
        let wasCurrent = process === finished
        // An uptime past the threshold means the runner was healthy; reset the
        // backoff so a later crash starts at the minimum delay again.
        let uptime = launchedAt.map { Date().timeIntervalSince($0) } ?? 0
        if wasCurrent {
            process = nil
            launchedAt = nil
        }
        let shuttingDown = isShuttingDown
        if uptime >= stableRunThreshold {
            restartAttempt = 0
        }
        lock.unlock()

        guard wasCurrent, !shuttingDown else { return }
        NSLog("[NexCompanion] nex-runner exited status=%d uptime=%.1fs", status, uptime)
        scheduleRestart(reason: "exit status \(status)")
    }

    private func scheduleRestart(reason: String) {
        lock.lock()
        if isShuttingDown {
            lock.unlock()
            return
        }
        restartAttempt += 1
        let attempt = restartAttempt
        let index = min(attempt - 1, backoffSchedule.count - 1)
        let delay = backoffSchedule[max(0, index)]
        restartTask?.cancel()
        let task = Task { [weak self] in
            if delay > 0 {
                try? await Task.sleep(nanoseconds: UInt64(delay * 1_000_000_000))
            }
            guard !Task.isCancelled else { return }
            self?.launch(reason: "auto-restart #\(attempt)")
        }
        restartTask = task
        lock.unlock()
        setState(.restarting(attempt: attempt, delay: delay, reason: reason))
    }

    private func stopProcess(graceful: Bool) {
        lock.lock()
        let current = process
        process = nil
        lock.unlock()
        guard let current, current.isRunning else { return }
        // Detach the handler so a manual stop is not treated as a crash.
        current.terminationHandler = nil
        if graceful {
            current.terminate()
            let deadline = Date().addingTimeInterval(3.0)
            while current.isRunning && Date() < deadline {
                usleep(50_000)
            }
        }
        if current.isRunning {
            kill(current.processIdentifier, SIGKILL)
        }
    }

    private func setState(_ newState: State) {
        lock.lock()
        _state = newState
        lock.unlock()
        DispatchQueue.main.async { [weak self] in
            self?.onStateChange?(newState)
        }
    }
}
