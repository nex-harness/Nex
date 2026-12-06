import CoreGraphics
import Foundation
import Network

/// Newline-delimited JSON-RPC server on a Unix domain socket.
///
/// Wire format (one JSON document per line, both directions):
///   request:  {"id":"...","method":"...","params":{...}}
///   response: {"id":"...","result":{...}}
///             {"id":"...","error":"..."}
///
/// Handlers run on `handlerQueue`; UI-affecting methods hop to the main queue
/// themselves and resolve their response asynchronously via `respond`.
final class RPCServer {
    enum Auth {
        case none
    }

    /// Async response continuation for methods that must touch the main thread.
    final class PendingResponse {
        let id: String?
        let connection: RPCConnection
        private let onComplete: (JSONValue?, String?) -> Void
        private let lock = NSLock()
        private var completed = false
        /// Set when the emergency stop cancels the in-flight request.
        private var isCancelled = false

        init(id: String?, connection: RPCConnection, onComplete: @escaping (JSONValue?, String?) -> Void) {
            self.id = id
            self.connection = connection
            self.onComplete = onComplete
        }

        func respond(result: JSONValue) {
            finish(result: result, error: nil)
        }

        func respond(error: Error) {
            finish(result: nil, error: String(describing: error))
        }

        func respond(error: String) {
            finish(result: nil, error: error)
        }

        /// Marks the request cancelled and writes an `error` response unless
        /// a response was already sent.
        func cancel(reason: String) {
            lock.lock()
            if completed {
                lock.unlock()
                return
            }
            isCancelled = true
            lock.unlock()
            finish(result: nil, error: reason)
        }

        func finish(result: JSONValue?, error: String?) {
            lock.lock()
            guard !completed else {
                lock.unlock()
                return
            }
            completed = true
            lock.unlock()
            onComplete(result, error)
        }
    }

    typealias Handler = (_ params: JSONValue, _ pending: PendingResponse) -> Void

    private let socketPath: String
    private let queue = DispatchQueue(label: "com.nex.companion.rpc.listener")
    private let handlerQueue = DispatchQueue(label: "com.nex.companion.rpc.handler", attributes: .concurrent)
    private var listener: NWListener?
    private var connections: [ObjectIdentifier: RPCConnection] = [:]
    private let connectionsLock = NSLock()
    private var handlers: [String: Handler] = [:]
    private let decoder = JSONDecoder()
    private let encoder = JSONEncoder()

    /// Methods currently allowed to run. Cleared by the emergency stop.
    private let blockedMethods: Set<String> = [
        "mouse_move", "mouse_click", "mouse_drag", "scroll", "key_press", "type_text",
    ]

    /// Requests waiting on the main thread to finish applying the HUD state.
    private var overlayResponses: [ObjectIdentifier: (pending: PendingResponse, requested: Bool)] = [:]
    /// Invoked when an in-flight request should be aborted (emergency stop).
    private var inFlight: [ObjectIdentifier: PendingResponse] = [:]
    private var isComputerUseCancelled = false
    private let stateLock = NSLock()

    private(set) var isRunning = false
    var onListening: ((String) -> Void)?
    var onError: ((String) -> Void)?
    /// Called when a client sets the HUD state; used to mirror it in the menu bar.
    var onHUDActiveChange: ((Bool) -> Void)?

    init(socketPath: String = CompanionProtocol.resolveSocketPath()) {
        self.socketPath = socketPath
    }

    // MARK: - Registration

    func registerDefaults(desktop: DesktopController = .shared,
                          permissions: PermissionsManager = .shared,
                          hud: HUDController = .shared) {
        register("ping") { _, pending in
            pending.respond(result: .object([
                "pong": .bool(true),
                "app": .string("Nex.app"),
                "version": .string(Self.appVersion()),
                "pid": .int(Int(ProcessInfo.processInfo.processIdentifier)),
                "socket": .string(self.socketPath),
            ]))
        }

        register("permissions") { _, pending in
            pending.respond(result: permissions.snapshot())
        }

        register("request_permission") { params, pending in
            let kind = params["kind"]?.stringValue ?? params["type"]?.stringValue ?? ""
            switch kind {
            case "screen_recording", "screen", "capture":
                let granted = permissions.requestScreenRecording()
                permissions.openSettings(.screenRecording)
                pending.respond(result: .object(["requested": .bool(true), "granted": .bool(granted)]))
            case "accessibility", "ax", "input":
                let granted = permissions.requestAccessibility()
                if !granted {
                    permissions.openSettings(.accessibility)
                }
                pending.respond(result: .object(["requested": .bool(true), "granted": .bool(granted)]))
            default:
                pending.respond(error: CompanionError.invalidParams("unknown permission kind '\(kind)'"))
            }
        }

        register("displays") { _, pending in
            pending.respond(result: .object(["displays": .array(desktop.displays())]))
        }

        register("active_window") { _, pending in
            pending.respond(result: desktop.activeWindow())
        }

        register("capture") { params, pending in
            let options = DesktopController.CaptureOptions(
                displayID: params["display_id"].flatMap { $0.intValue }.map { CGDirectDisplayID($0) },
                maxLongEdge: params["max_long_edge"]?.intValue ?? 1568,
                quality: params["quality"]?.doubleValue ?? 0.7
            )
            do {
                pending.respond(result: try desktop.capture(options))
            } catch {
                pending.respond(error: error)
            }
        }

        register("mouse_move") { params, pending in
            guard let x = params["x"]?.doubleValue, let y = params["y"]?.doubleValue else {
                pending.respond(error: CompanionError.invalidParams("mouse_move requires numeric x and y"))
                return
            }
            desktop.mouseMove(x: x, y: y)
            pending.respond(result: .object(["ok": .bool(true)]))
        }

        register("mouse_click") { params, pending in
            let buttonName = params["button"]?.stringValue ?? "left"
            guard let button = DesktopController.MouseButton(rawValue: buttonName) else {
                pending.respond(error: CompanionError.invalidParams("unknown mouse button '\(buttonName)'"))
                return
            }
            guard let x = params["x"]?.doubleValue, let y = params["y"]?.doubleValue else {
                pending.respond(error: CompanionError.invalidParams("mouse_click requires numeric x and y"))
                return
            }
            let options = DesktopController.ClickOptions(
                x: x,
                y: y,
                button: button,
                clicks: params["clicks"]?.intValue ?? 1
            )
            do {
                try desktop.mouseClick(options)
                pending.respond(result: .object(["ok": .bool(true)]))
            } catch {
                pending.respond(error: error)
            }
        }

        register("mouse_drag") { params, pending in
            let buttonName = params["button"]?.stringValue ?? "left"
            guard let button = DesktopController.MouseButton(rawValue: buttonName) else {
                pending.respond(error: CompanionError.invalidParams("unknown mouse button '\(buttonName)'"))
                return
            }
            let fromX = params["from_x"]?.doubleValue ?? params["x"]?.doubleValue
            let fromY = params["from_y"]?.doubleValue ?? params["y"]?.doubleValue
            guard let fromX, let fromY, let toX = params["to_x"]?.doubleValue, let toY = params["to_y"]?.doubleValue else {
                pending.respond(error: CompanionError.invalidParams(
                    "mouse_drag requires from_x/from_y and to_x/to_y"))
                return
            }
            let options = DesktopController.DragOptions(
                fromX: fromX,
                fromY: fromY,
                toX: toX,
                toY: toY,
                button: button,
                duration: params["duration"]?.doubleValue ?? 0.3
            )
            do {
                try desktop.mouseDrag(options)
                pending.respond(result: .object(["ok": .bool(true)]))
            } catch {
                pending.respond(error: error)
            }
        }

        register("scroll") { params, pending in
            let deltaY = params["delta_y"]?.intValue ?? params["dy"]?.intValue ?? 0
            let deltaX = params["delta_x"]?.intValue ?? params["dx"]?.intValue ?? 0
            do {
                try desktop.scroll(
                    deltaX: deltaX,
                    deltaY: deltaY,
                    x: params["x"]?.doubleValue,
                    y: params["y"]?.doubleValue
                )
                pending.respond(result: .object(["ok": .bool(true)]))
            } catch {
                pending.respond(error: error)
            }
        }

        register("key_press") { params, pending in
            let combo = params["combo"]?.stringValue
                ?? params["key"]?.stringValue
                ?? params["keys"]?.stringValue
            guard let combo, !combo.isEmpty else {
                pending.respond(error: CompanionError.invalidParams("key_press requires 'combo' (e.g. cmd+shift+p)"))
                return
            }
            let options = DesktopController.KeyOptions(
                combo: combo,
                repeatCount: params["repeat"]?.intValue ?? 1
            )
            do {
                try desktop.keyPress(options)
                pending.respond(result: .object(["ok": .bool(true)]))
            } catch {
                pending.respond(error: error)
            }
        }

        register("type_text") { params, pending in
            guard let text = params["text"]?.stringValue else {
                pending.respond(error: CompanionError.invalidParams("type_text requires 'text'"))
                return
            }
            do {
                try desktop.typeText(text)
                pending.respond(result: .object(["ok": .bool(true)]))
            } catch {
                pending.respond(error: error)
            }
        }

        register("set_hud") { params, pending in
            guard let active = params["active"]?.boolValue else {
                pending.respond(error: CompanionError.invalidParams("set_hud requires boolean 'active'"))
                return
            }
            // Re-arm input methods when a new computer-use session begins.
            self.rearmComputerUseIfNeeded(active: active)
            // `pending` is stored before the main-queue hop below and answers
            // once the overlay windows have actually been ordered in/out.
            self.overlayResponses[ObjectIdentifier(pending)] = (pending, active)
            self.onHUDActiveChange?(active)
        }
    }

    /// Applies the overlay state on the main thread, then sends its response.
    // Only the main queue touches this dictionary.
    func applyHUDActive(_ active: Bool, pending: PendingResponse) {
        overlayResponses[ObjectIdentifier(pending)] = (pending, active)
        HUDController.shared.applyActive(active)
    }

    /// Called from `HUDController.onOverlayChange` once the windows settled.
    /// Requests that queued the same target state are answered together.
    func resolvePendingHUDResponses(isActive: Bool) {
        let matching = overlayResponses.filter { $0.value.requested == isActive }
        for (key, entry) in matching {
            overlayResponses.removeValue(forKey: key)
            entry.pending.respond(result: .object([
                "active": .bool(entry.requested),
                "overlay": .bool(isActive),
            ]))
        }
    }

    func register(_ method: String, handler: @escaping Handler) {
        handlers[method] = handler
    }

    // MARK: - Emergency stop

    /// Cancels every in-flight request and blocks input methods until the next
    /// `set_hud(active: true)`. Called by the local kill switch.
    func cancelComputerUse(reason: String) {
        stateLock.lock()
        isComputerUseCancelled = true
        let pendingRequests = inFlight
        inFlight.removeAll()
        stateLock.unlock()
        for pending in pendingRequests.values {
            pending.cancel(reason: "cancelled: \(reason)")
        }
    }

    private func rearmComputerUseIfNeeded(active: Bool) {
        guard active else {
            stateLock.lock()
            isComputerUseCancelled = true
            stateLock.unlock()
            return
        }
        stateLock.lock()
        isComputerUseCancelled = false
        stateLock.unlock()
    }

    private func isBlocked(_ method: String) -> Bool {
        guard blockedMethods.contains(method) else { return false }
        stateLock.lock()
        defer { stateLock.unlock() }
        return isComputerUseCancelled
    }

    // MARK: - Listener

    func start() {
        queue.async { [weak self] in
            self?.startLocked()
        }
    }

    private func startLocked() {
        guard listener == nil else { return }
        do {
            try prepareSocketPath()
            let parameters = NWParameters.tcp
            parameters.allowLocalEndpointReuse = true
            parameters.requiredLocalEndpoint = .unix(path: socketPath)
            let listener = try NWListener(using: parameters)
            listener.newConnectionHandler = { [weak self] connection in
                self?.accept(connection)
            }
            listener.stateUpdateHandler = { [weak self] state in
                guard let self else { return }
                switch state {
                case .ready:
                    self.isRunning = true
                    NSLog("[NexCompanion] companion socket listening at %@", self.socketPath)
                    self.emit { $0.onListening?(self.socketPath) }
                case let .failed(error):
                    self.isRunning = false
                    self.emit { $0.onError?("listener failed: \(error)") }
                case .cancelled:
                    self.isRunning = false
                default:
                    break
                }
            }
            self.listener = listener
            listener.start(queue: queue)
        } catch {
            emit { $0.onError?("failed to start companion socket: \(error)") }
        }
    }

    func stop() {
        queue.async { [weak self] in
            guard let self else { return }
            self.listener?.cancel()
            self.listener = nil
            self.isRunning = false
            self.connectionsLock.lock()
            let all = Array(self.connections.values)
            self.connections.removeAll()
            self.connectionsLock.unlock()
            for connection in all {
                connection.close()
            }
            // Leave the socket file in place; the next start unlinks it again.
        }
    }

    /// Removing a stale socket file is safe because only this app binds it.
    private func prepareSocketPath() throws {
        let fileManager = FileManager.default
        let directory = (socketPath as NSString).deletingLastPathComponent
        if !directory.isEmpty {
            try fileManager.createDirectory(atPath: directory, withIntermediateDirectories: true)
        }
        if fileManager.fileExists(atPath: socketPath) {
            try fileManager.removeItem(atPath: socketPath)
        }
    }

    private func accept(_ connection: NWConnection) {
        let rpcConnection = RPCConnection(connection: connection, queue: queue)
        connectionsLock.lock()
        connections[ObjectIdentifier(rpcConnection)] = rpcConnection
        connectionsLock.unlock()
        rpcConnection.onClose = { [weak self] in
            guard let self else { return }
            self.connectionsLock.lock()
            self.connections.removeValue(forKey: ObjectIdentifier(rpcConnection))
            self.connectionsLock.unlock()
        }
        rpcConnection.onRequest = { [weak self] data in
            self?.handleRequestLine(data, connection: rpcConnection)
        }
        rpcConnection.start()
    }

    // MARK: - Dispatch

    private func handleRequestLine(_ data: Data, connection: RPCConnection) {
        let request: JSONValue
        do {
            request = try JSONValue.parse(data)
        } catch {
            connection.send(CompanionProtocol.encodeResponse(
                id: nil, result: nil, error: "parse_error: \(error.localizedDescription)"))
            return
        }
        guard let dict = request.objectValue else {
            connection.send(CompanionProtocol.encodeResponse(
                id: nil, result: nil, error: "invalid_request: expected a JSON object"))
            return
        }

        let id = dict["id"]?.stringValue ?? dict["id"].flatMap { $0.intValue.map(String.init) }
        let method = dict["method"]?.stringValue ?? ""
        let params = dict["params"] ?? .object([:])

        let pending = PendingResponse(id: id, connection: connection) { result, error in
            connection.send(CompanionProtocol.encodeResponse(id: id, result: result, error: error))
        }

        guard !method.isEmpty else {
            pending.respond(error: "invalid_request: missing method")
            return
        }
        guard let handler = handlers[method] else {
            pending.respond(error: "unknown_method: \(method)")
            return
        }
        if isBlocked(method) {
            pending.respond(error: "cancelled: computer use stopped by the local kill switch")
            return
        }

        stateLock.lock()
        inFlight[ObjectIdentifier(pending)] = pending
        stateLock.unlock()
        defer {
            stateLock.lock()
            inFlight.removeValue(forKey: ObjectIdentifier(pending))
            stateLock.unlock()
        }

        if method == "set_hud" {
            // The HUD must be driven from the main thread; `pending` is kept
            // alive by the `inFlight` map until it is answered.
            guard let active = params["active"]?.boolValue else {
                pending.respond(error: CompanionError.invalidParams("set_hud requires boolean 'active'"))
                return
            }
            DispatchQueue.main.async { [weak self] in
                self?.applyHUDActive(active, pending: pending)
            }
        } else {
            handler(params, pending)
        }
    }

    private func emit(_ block: @escaping (RPCServer) -> Void) {
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            block(self)
        }
    }

    static func appVersion() -> String {
        let version = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String
        return version ?? "dev"
    }
}

/// Buffers incoming bytes and splits them into newline-delimited messages.
final class RPCConnection {
    let connection: NWConnection
    private let queue: DispatchQueue
    private var buffer = Data()
    /// Guards against a client that never sends a newline.
    private let maxBufferSize = 4 * 1024 * 1024

    var onRequest: ((Data) -> Void)?
    var onClose: (() -> Void)?
    private var isClosed = false

    init(connection: NWConnection, queue: DispatchQueue) {
        self.connection = connection
        self.queue = queue
    }

    func start() {
        connection.stateUpdateHandler = { [weak self] state in
            switch state {
            case .failed, .cancelled:
                self?.close()
            default:
                break
            }
        }
        connection.start(queue: queue)
        receive()
    }

    func send(_ data: Data) {
        connection.send(content: data, completion: .contentProcessed { _ in })
    }

    func close() {
        guard !isClosed else { return }
        isClosed = true
        connection.cancel()
        let handler = onClose
        onClose = nil
        handler?()
    }

    private func receive() {
        connection.receive(minimumIncompleteLength: 1, maximumLength: 64 * 1024) { [weak self] data, _, isComplete, error in
            guard let self else { return }
            if let data, !data.isEmpty {
                self.buffer.append(data)
                self.drain()
            }
            if isComplete || error != nil {
                self.close()
                return
            }
            self.receive()
        }
    }

    private func drain() {
        while let newlineIndex = buffer.firstIndex(of: 0x0A) {
            let line = buffer[buffer.startIndex..<newlineIndex]
            buffer.removeSubrange(buffer.startIndex...newlineIndex)
            let trimmed = line.drop { $0 == 0x0D || $0 == 0x20 }
            if trimmed.isEmpty {
                continue
            }
            onRequest?(Data(trimmed))
        }
        if buffer.count > maxBufferSize {
            close()
        }
    }
}
