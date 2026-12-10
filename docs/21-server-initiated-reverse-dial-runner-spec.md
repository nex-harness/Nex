# 21. Server 主动拨号反向多路复用接入 Runner 规范 (Server-Initiated Reverse-Dial Runner Spec)

- **状态**: Draft / Ready for Implementation
- **更新日期**: 2026-04-16
- **关联文档**:
  - [01-architecture-spec.md](./01-architecture-spec.md)
  - [02-client-and-protocol-spec.md](./02-client-and-protocol-spec.md)
  - [12-remote-access-spec.md](./12-remote-access-spec.md)
  - [15-runner-auth-and-relay-spec.md](./15-runner-auth-and-relay-spec.md)
  - [19-webrtc-display-and-computer-use-spec.md](./19-webrtc-display-and-computer-use-spec.md)

---

## 1. 背景与核心问题

Nex-v3 默认假设 **`nex-runner` 主动向外拨号连接 `nex-server`**（`/ws/runner` 出站长连接，或经 `nex://pair` + `nex-relay` 穿透）。但在企业严格网络隔离环境中，存在一种典型反向拓扑：

- **Server 可以主动访问 Runner**（例如 Server 所在宿主机/跳板区允许访问目标机器 IP 与自定义端口，且通常能通过 SSH 部署管理 Runner）；
- **Runner 无法主动访问 Server**（目标机位于受限网段，禁止向开发机/Server 所在网段发起出站 TCP/WS/HTTP 连接，或无路由回连 Server）；
- **禁用外部 Relay 进程**：企业信安策略禁止启用 `nex-relay` / `frp` 等独立中继进程或公网暴露服务。

本规范定义一套**零外部进程、纯 Go 内建（`CGO_ENABLED=0`）的 Server → Runner 主动直连与反向多路复用机制**：
1. 仅将底层的 TCP/TLS 建连方向倒转为 **`nex-server` 主动拨号 `nex-runner` 的监听端口（默认 `18090`）**；
2. 握手鉴权后在该直连通道上建立 **`TLS 1.3 + yamux` 双向多路复用会话**（并调大流控窗口以支撑高频二进制流）；
3. 通过 Runner 侧本地回环代理（`127.0.0.1:<ephemeral>`），让现有的 **`/ws/runner` 控制/事件流、`0x10` Browser Screencast、`0x11` MJPEG 远程桌面降级流、`display.*` WebRTC 信令、`/llm-proxy/*` 模型网关代理与 Runner 自更新二进制下载** 全部原封不动走通，同时支持与现有 SSH 一键部署闭环集成。

---

## 2. 已确定的核心架构决策

1. **连接方向反转，业务协议零重写**：
   - 不额外维护两套 Runner 消息协议；Server 拨号连上 Runner 的 `:18090` 后，通过 `yamux`（Server 侧运行 `yamux.Server` + `http.Server(s.Handler())`，Runner 侧运行 `yamux.Client` + 本地 `127.0.0.1` HTTP/WS 代理）复用到现有的 `/ws/runner` 与 REST/Proxy 路由上。
2. **安全模型（双向强校验，不暴露未授权监听端口）**：
   - Runner 的监听端口必须跑在 **TLS 1.3** 之上，采用项目现有的 `pkg/remote` `Ed25519` 自签证书身份模型；
   - **双向认证二选一或叠加**：
     - **模式 A（推荐，SSH 自动部署 / 显式配对）**：Server 与 Runner 各自拥有持久化 `remote.Identity`（Ed25519 公私钥 + SHA-256 Fingerprint）。SSH 部署时双方交换/钉死（Pin）对方的 Ed25519 公钥指纹（mTLS 双向 Pin），任何内网未经授权主机连入 `18090` 在 TLS 握手阶段直接拒绝。
     - **模式 B（手动轻量部署兜底）**：若手动启动且未提前交换 Server 指纹，Runner 在 TLS 握手后可通过应用层前置帧/Header 校验共享 `PairingSecret`（`subtle.ConstantTimeCompare`）或首次受控配对绑定 Server 指纹（TOFU / Pin-on-deploy）。
   - 所有来自 Runner 隧道内 `yamux` 会话的请求，在 Server `authMiddleware` / `handleRunnerWS` 中拥有明确可识别的受信任上下文（如 `remote.PeerInfo{Transport: "reverse_dial"}`），确保既能正常调用 `/ws/runner`、`/llm-proxy/*`、`/api/v1/runners/binary/*` 与 `/api/v1/sessions`，又不意外绕过 Web 用户鉴权边界。
3. **默认端口与参数**：
   - Runner 监听默认端口固定为 **`18090`**（可配置覆盖，允许 `0.0.0.0:18090` 或指定内网网卡 IP 如 `10.10.x.x:18090`）。
   - SSH Target 与手动接入均支持三态连接模式：`runner_to_server`（默认直连）、`relay`（现有 Relay 隧道）、`server_to_runner`（本规范新增的 Server 主动拨号模式）。
4. **高性能多路复用调优（面向 Browser Use / Remote Desktop Fallback / Teamwork）**：
   - 在 `yamux.Config` 中将 `MaxStreamWindowSize` 从默认 `256 KiB` 提升至 **`4 MiB`（`4 * 1024 * 1024`）**（或为反向直连隧道提供可配置大窗口），避免高帧率 `0x10` Browser Screencast、`0x11` MJPEG Fallback 与大体积二进制传输在高 RTT 下触发流控卡死。
   - **Browser Use 与远程桌面支持边界**：
     - **Browser Use**：100% 原生可用，CDP 控制帧与 `0x10` JPEG 二进制流全双工透传。
     - **Remote Desktop (`nex-display`)**：WebRTC 信令走隧道 100% 通；当客户端浏览器与 Runner UDP 可达时（含同内网 Host Candidate，无需公网 STUN），WebRTC 30/60fps 硬件编码直连直接生效；当 UDP 亦被拦截时，`WebRTCDisplaySurface` 自动无感回落至 `0x11` MJPEG over WS，经本隧道稳定回传画面与键鼠事件。
   - 可选多连接扩展（Phase 2 预留）：允许在控制隧道之外，按需由 Server 主动建第 2 条传输会话专供高带宽媒体/文件流，隔离 TCP 队头阻塞。
5. **纯 Go 零 CGO 铁律**：严禁引入任何 CGO 依赖，完整兼容 `linux` / `darwin` / `windows`（`amd64` / `arm64`）。

---

## 3. 端到端连接拓扑与时序

```text
┌──────────────────────────────┐                 ┌──────────────────────────────┐
│ nex-server (Control Plane)   │                 │ nex-runner (受限网络节点)     │
│                              │                 │                              │
│  ReverseDialManager          │  1. TCP + TLS   │  ReverseListener (:18090)    │
│   • 读取持久化的 dial targets │ ──────────────▶ │   • Ed25519 TLS 1.3 Cert     │
│   • 后台指数退避重连循环     │                 │   • 校验 Server 指纹 / Token  │
│   • yamux.Server             │  2. 角色反转    │   • yamux.Client             │
│   • http.Server(s.Handler()) │ ◀═════════════▶ │   • LoopbackProxy (127.0.0.1)│
│                              │                 │                              │
│  /ws/runner ◀────────────────┼── Stream 1 ─────┼── Node.StartConnectLoop()    │
│  /llm-proxy/* ◀──────────────┼── Stream 2..N ──┼── ai.Provider HTTP Client    │
│  /api/v1/runners/binary/* ◀──┼── Stream N+1 ───┼── Updater.downloadOne()      │
└──────────────────────────────┘                 └──────────────────────────────┘
```

### 3.1 建连完整步骤（Server → Runner）

1. **Runner 启动监听（`ListenAddr != ""`）**：
   - 加载或生成持久化 Ed25519 身份 `<DataDir>/remote_identity.json`（复用 `remote.LoadOrCreateIdentity`）。
   - 在指定地址（如 `0.0.0.0:18090`）启动 TCP Listener，使用 TLS 1.3 包装入站连接。
   - **入站鉴权**：
     - 若配置了 `ServerFingerprint`（`-server-fp` / `NEX_SERVER_FP`），TLS `VerifyPeerCertificate` 强制校验 Server 提供的客户端证书公钥指纹（严格 mTLS Pin）；
     - 同时/或在未指定 `ServerFingerprint` 时，在 TLS 连接建好后的轻量前置握手（或 HTTP/TLS Header / Magic Frame）校验 `AuthToken` 与 `runner_pairing_secret` 匹配；推荐 SSH 部署时**同时注入 `ServerFingerprint` + `AuthToken`**，未通过则立即关闭连接。
   - TLS 握手通过后，Runner 在该连接上调用 `yamux.Client(tlsConn, reverseYamuxConfig())`，将该 `yamux.Session` 注入本地 `LoopbackProxy`（监听 `127.0.0.1:0`），并通知 `Node` 将 `ServerWSURL` 指向 `ws://127.0.0.1:<ephemeral>/ws/runner` 立即建链（若已有旧会话则平滑替换，触发 `Node` 重连并 `flushOutbox`）。

2. **Server 主动拨号（`ReverseDialManager`）**：
   - Server 启动时确保拥有持久化的 `remoteMgr.Identity()`（已有，存于 `<DataDir>/remote_identity.json`）。
   - 为每个启用的目标记录启动后台协程 `dialLoop(ctx, target)`（`200ms` 起步，最大 `10s` 指数退避，支持热新增/更新/删除/立即重连）。
   - 发起 TCP 拨号到 `DialAddr`（例如 `10.0.0.55:18090`），升级 TLS 1.3 客户端连接：
     - 发送 Server 自己的 Ed25519 证书（`remoteMgr.Identity().TLSCert`）；
     - 若目标记录中保存了 `ExpectedRunnerFP`，校验 Runner 证书公钥指纹（防中间人/冒充）；若首次手动添加且未填指纹，可选支持在 UI 显式确认或通过带 `Token` 的首连记录 `RunnerFP`（TOFU 锁定并在后续强制校验）。
   - TLS 建链完成后，Server 在该连接上调用 `yamux.Server(tlsConn, reverseYamuxConfig())`，并像 `remote.ServeTunnelConn` 一样执行 `httpSrv.Serve(yamuxSess)`，底层 Handler 为 `s.Handler()`（带 `PeerInfo{Transport: "reverse_dial", RunnerID: target.RunnerID}` 注入上下文）。
   - Server 本次 `httpSrv.Serve` 阻塞直到隧道断开，随即释放资源并进入退避重连等待。

3. **业务链路贯通（零侵入 Runner 内部业务逻辑）**：
   - Runner 侧 `LoopbackProxy` 就绪后，`Node` 的 `connectOnce` 连向 `ws://127.0.0.1:<port>/ws/runner`，发出 `runner.hello`（携带 `AuthToken`），Server 校验通过后下发 `runner.welcome` + `ConfigSnapshot`。
   - Runner 发往 `/llm-proxy/*` 的模型调用、`/api/v1/sessions` 查询、自更新安装包下载 `/api/v1/runners/binary/{os}/{arch}` 均经由 `http://127.0.0.1:<port>` 走 `yamux.Open()` 到达 Server，完全不触发任何从 Runner 到 Server IP 的出站连接。

---

## 4. 数据模型与存储设计（`pkg/store`）

### 4.1 扩展 `ssh_targets` 与新增 `runner_dial_targets`（或统一结构）

建议分清两个实体职责，既支持 SSH 部署自动生成拨号目标，也支持**不走 SSH 的纯手动拨号接入**：

1. **`ssh_targets` 表（`pkg/store/schema.go` & `pkg/store/ssh_targets.go`）新增列**：
   - 幂等迁移（`pkg/store/store.go` `applyMigrations`）：
     - `connection_mode TEXT NOT NULL DEFAULT 'runner_to_server'`（枚举：`'runner_to_server'` | `'relay'` | `'server_to_runner'`；兼容旧字段：若 `use_relay == 1 || relay_url != ''` 且 `connection_mode` 为空/默认时兼容迁移为 `'relay'`）
     - `runner_listen_port INTEGER NOT NULL DEFAULT 18090`
     - `dial_host_override TEXT NOT NULL DEFAULT ''`（可选；留空时默认复用 `ssh_targets.host`）
   - `SSHTargetRecord` 对应字段：
     - `ConnectionMode string` (`json:"connection_mode,omitempty"`)
     - `RunnerListenPort int` (`json:"runner_listen_port,omitempty"`)
     - `DialHostOverride string` (`json:"dial_host_override,omitempty"`)

2. **新增 `reverse_dial_targets` 表（Server 主动拨号注册表）**：
   ```sql
   CREATE TABLE IF NOT EXISTS reverse_dial_targets (
       id                 TEXT PRIMARY KEY,
       name               TEXT NOT NULL DEFAULT '',
       runner_id          TEXT NOT NULL DEFAULT '',
       ssh_target_id      TEXT NOT NULL DEFAULT '',
       dial_addr          TEXT NOT NULL,          -- host:port, 例如 "10.0.0.55:18090"
       expected_fp        TEXT NOT NULL DEFAULT '', -- 可选 Ed25519 公钥 SHA-256 指纹 (64 hex)
       enabled            INTEGER NOT NULL DEFAULT 1,
       last_status        TEXT NOT NULL DEFAULT 'idle', -- "idle" | "connecting" | "connected" | "error"
       last_error         TEXT NOT NULL DEFAULT '',
       last_connected_at  INTEGER NOT NULL DEFAULT 0,
       created_at         INTEGER NOT NULL,
       updated_at         INTEGER NOT NULL
   );
   ```
   - `runner_id` 为由 SSH Target 名称生成的 `run_<slug>` 或手动填写的标识；当 `ssh_target_id` 删除时联动删除或提示清理对应 `reverse_dial_targets`。
   - 当 Runner 首次通过 SSH 部署建立连接并验证通过后，若 `expected_fp` 为空，可将实际握手拿到的 Runner Ed25519 公钥指纹回填持久化（TOFU Pin），后续每次连接严格校验，防止局域网 IP 漂移或被替换。

---

## 5. 各模块详细改动清单

### 5.1 `pkg/remote/` — 复用并扩展反向隧道原语
- 新增文件 `pkg/remote/reverse_dial.go`（与 `tunnel.go` / `client_proxy.go` 风格保持一致）：
  1. **`reverseYamuxConfig()`**：
     - 基于 `yamuxConfig()`，将 `MaxStreamWindowSize` 调大至 `4 * 1024 * 1024`（4 MiB），`KeepAliveInterval = 15s`，`ConnectionWriteTimeout = 30s`，保障 Browser Use 屏幕流与 MJPEG Fallback 吞吐与心跳灵敏度。
  2. **握手前导认证帧 / Header（兼容无预置 RunnerFP 的手动场景 + 防未授权探测）**：
     - 建议在 TLS 握手之后、移交 `yamux` 之前，先交换 1 条极简定长/换行 JSON 鉴权握手（例如 Server 发送 `{"v":1,"token":"<pairing_secret>","server_node_id":"...","server_fp":"..."}`，Runner 用 `subtle.ConstantTimeCompare` 校验 token 并校验 Server 指纹（若 Runner 配了 `-server-fp`），回复 `{"ok":true,"runner_id":"...","runner_fp":"..."}` 后双方立刻将同一条 `tlsConn` 升级为 `yamux.Server` / `yamux.Client`）。
     - **好处**：
       1. 即使内网没有事先通过 SSH 交换 Runner 指纹，也依然有 TLS 1.3 加密 + 强 `PairingSecret` 双向鉴权；
       2. 端口扫描器连上来如果不发送合法 token，会被立刻断开且不进入 HTTP/yamux 解析路径；
       3. Server 可在响应里拿到 Runner 自报的 `runner_fp` 与 `runner_id`。
  3. **`ReverseLoopbackProxy`（Runner 侧）**：
     - 结构对齐 `LocalProxy`，绑定 `127.0.0.1:0`；
     - 暴露 `AcceptConn(ctx, rawConn, expectedServerFP, expectedToken)`：完成 TLS 1.3 服务端握手 + 鉴权握手 → 构造 `yamux.Client(tlsConn, reverseYamuxConfig())` → 原子切换当前活跃 `yamuxSess`（关闭旧会话）→ 回调 `onSessionReady()`；
     - 所有进来的 HTTP/WebSocket 请求（来自 Runner 自身的 `ws://127.0.0.1:<port>/ws/runner`、`/llm-proxy/*`、`updater` 下载）通过 `httputil.ReverseProxy` + `yamuxSess.Open()` 转发到 Server 侧的 `http.Server`。
     - 注意：支持单连接并发打开多个 stream，且在 `yamuxSess` 断开时及时通知上层状态变化。
  4. **`DialReverseRunnerTunnel`（Server 侧）**：
     - 拨号 `dialAddr`（`net.DialTimeout` / `DialContext` 5s 超时）→ `tls.Client`（携带 Server `Identity.TLSCert`，若 `expectedRunnerFP != ""` 则强 Pin 公钥指纹）→ 发送鉴权帧 → 启动 `yamux.Server(tlsConn, reverseYamuxConfig())` → 运行 `ServeReverseHTTP(ctx, yamuxSess, handler, peerInfo)`。

### 5.2 `cmd/nex-runner/` & `pkg/runner/` — Runner 监听模式支持
- `cmd/nex-runner/main.go`：
  - 新增 CLI Flag 与环境变量：
    - `-listen` / `NEX_RUNNER_LISTEN`（例如 `:18090` 或 `0.0.0.0:18090`；仅启用反向监听端口时，可不传 `-server`）
    - `-server-fp` / `NEX_SERVER_FP`（可选，Server Ed25519 公钥指纹；若非空则强制校验客户端证书指纹）
    - 新增 `-identity-only` 或 `nex-runner identity` 子命令（可选但非常实用）：打印本机 `<data-dir>/remote_identity.json` 的 `NodeID` 与 `Fingerprint`，方便手动接入时核对/复制。
  - 启动逻辑分流：
    - 当 `*listenAddr != ""` 时：
      1. 加载或创建 `<dataDir>/remote_identity.json`；
      2. 启动 `ReverseLoopbackProxy` 与 TLS TCP Listener（监听 `*listenAddr`）；
      3. 将 `effectiveServerWS` 设为 `ws://127.0.0.1:<proxyPort>/ws/runner`；
      4. `Node.StartConnectLoop(ctx)` 在没有活跃 `yamux` 会话时，可通过一个信号 channel 或快速检测等待隧道就绪（避免空闲等待时反复打“connection refused”噪声日志，一旦 Server 连入立即 0ms 唤醒建连）。
  - 自更新兼容性（`pkg/runner/updater_unix.go` / `updater_windows.go`）：
    - `syscall.Exec` / 重启子进程透传 `os.Args` 与 `os.Environ()`，systemd `EnvironmentFile` 持久化 `NEX_RUNNER_LISTEN`、`NEX_PAIRING_TOKEN`、`NEX_SERVER_FP`，确保自更新或崩溃拉起后继续监听原端口。

### 5.3 `pkg/server/` — Server 主动拨号管理器、SSH 部署集成与 API
1. **新增 `pkg/server/reverse_dial.go`（`ReverseDialManager`）**：
   - 在 `Server` 结构体挂载 `reverseDial *reverseDialManager`，在 `server.New` 结束前启动 `s.reverseDial.Start()`，在 `server.Close()` 中优雅关闭所有主动拨号连接。
   - 维护每个 `ReverseDialTarget` 的运行时状态（`connecting` / `connected` / `error`，最近错误信息、当前连通延迟/时间）及独立 cancel func。
   - **拨号鉴权上下文**：Server 侧为 `ReverseLoopbackProxy` 过来的 HTTP 请求注入 `PeerInfo{Transport: "reverse_dial", DeviceID: target.ID}`，并在 `pkg/server/auth.go` 中处理：
     - 放行 Runner 必须端点（`/ws/runner`、`/llm-proxy/*`、`/api/v1/runners/binary/{os}/{arch}`、`/api/v1/sessions` 只读查询与 `/api/v1/health`）；
     - 同样对 `/ws/runner` 中的 `runner.hello` 校验 `AuthToken`。
   - **断开清理**：当主动拨号隧道意外断开时，`ws.go` 中的 `handleRunnerWS` `defer` 块会自动将该 Runner 标记为 `offline` 并广播给前端。

2. **REST API（`pkg/server/api.go` & `pkg/server/reverse_dial.go`）**：
   - `GET /api/v1/runners/reverse-targets`：列出所有主动拨号目标及实时连接状态（`last_status`, `last_error`, `expected_fp`, `runner_id`）。
   - `POST /api/v1/runners/reverse-targets`：手动新增或更新一个主动拨号目标（字段：`id`, `name`, `runner_id`, `dial_addr`, `expected_fp`, `enabled`），保存后立即触发拨号循环。
   - `DELETE /api/v1/runners/reverse-targets/{id}`：停止拨号并删除记录。
   - `POST /api/v1/runners/reverse-targets/{id}/reconnect`：强制断开并立即重拨（供 UI 点击“重连/测试”）。
   - `GET /api/v1/runners/identity`（可选）：返回 Server 的 `node_id` / `fingerprint`，用于手动启动 Runner 时展示 `-server-fp`。

3. **SSH 一键部署集成（`pkg/server/ssh_deploy.go` & `pkg/server/linux_autostart.go`）**：
   - 当 `target.ConnectionMode == "server_to_runner"` 时：
     - 确定监听端口 `listenPort := target.RunnerListenPort`（若 `<= 0` 默认 `18090`）。
     - 确定 Server 拨号地址 `dialHost := firstNonEmpty(target.DialHostOverride, target.Host)`，拼出 `dialAddr = net.JoinHostPort(dialHost, strconv.Itoa(listenPort))`。
     - **下发配置到 Runner**：
       - 获取 Server 指纹 `serverFP := s.remoteMgr.Identity().Fingerprint` 与 `pairingSecret`。
       - **Linux**（`linuxRunnerServiceVars`）：新增 `ListenAddr`（`0.0.0.0:<port>`）与 `ServerFP`；写入 `runner.env`（`NEX_RUNNER_LISTEN`、`NEX_SERVER_FP`、`NEX_PAIRING_TOKEN`），且不写入 `NEX_SERVER_WS` / `PAIR_URI`。
       - **macOS**（`buildDarwinLaunchAgentPlist` + `startCmd`）：向 `ProgramArguments` 或 `EnvironmentVariables` 注入 `-listen 0.0.0.0:<port>`、`-server-fp <fp>`、`-token <secret>`（不传 `-server`）。
       - **Windows**（`ssh_deploy.go` PowerShell 启动参数）：传入 `'-listen','0.0.0.0:<port>','-server-fp','<fp>','-token','<secret>'`（若开启了防火墙规则需要提示/可选记录提示信息）。
     - **Step 5 上线验证反转**：
       - 在远端 Runner 进程确认启动成功后，**由 Server 创建/更新对应的 `reverse_dial_targets` 记录并立即触发 `ConnectNow(ctx, targetID)`**，然后在 `6s` 内等待 `s.isRunnerOnline(runnerID)` 变为 `true`；
       - 同时顺手将首次握手拿到的 Runner Ed25519 公钥指纹自动锁定到 `reverse_dial_targets.expected_fp`！
     - **防火墙/网络诊断提示**：若 `ConnectNow` 报 `connection refused` / `i/o timeout`，Deploy 日志明确输出：“Runner 已在 `<dialAddr>` 启动监听，但 Server 拨号超时/被拒；请检查 Runner 本机防火墙（ufw/firewalld/Windows Firewall）或安全组是否放行 `<listenPort>/TCP` 入站”。
   - **Self-Update / 升级模式适配**：
     - 当 Runner 通过 `server_to_runner` 连接时，因为本地 `LoopbackProxy` 打通了 `/api/v1/runners/binary/{os}/{arch}`，**`self_update` 模式和 `SCP` 模式均可正常使用**（建议当 Runner 无外网访问 GitHub 时，在 `resolveTargetForPlatform` 下发 URL 时仍包含 `/api/v1/runners/binary/{os}/{arch}` fallback，由 `updater.go` 自动从 Server 隧道拉取）。

### 5.4 `pkg/harness/display/` & `clients/web/` — 远程桌面与 Browser Use 联动优化
- **默认 STUN 容错（`clients/web/src/features/WebRTCDisplaySurface.tsx` & `pkg/harness/display/webrtc_engine.go`）**：
  - 在纯内网隔离环境下，外网 `stun:stun.l.google.com:19302` 探测超时可能耗时数秒。建议在 `Settings -> Remote Desktop Control`（`SettingsComputer.tsx`）允许清空 ICE Server 字段（空值表示仅使用本地 Host Candidate，不访问外部 STUN），并在 `WebRTCDisplaySurface.tsx` 中：
    - 当 `st.ice_servers` 显式为空数组（由用户保存为空）时，不强制回填 `stun.l.google.com:19302`；
    - 增加合理的 ICE 建连超时保护（如 `5s` 内未 `connected` 则自动触发 `triggerMJPEGFallback()`），确保“Client 也连不上 Runner UDP”的内网场景能秒级切入 `0x11` MJPEG Fallback，避免长时间停留在等待画面。

---

## 6. 前端 UI 与 i18n 改动清单（`clients/web` & `clients/shared`）

严格遵循 `AGENTS.md` 规范：**所有用户可见文案必须成对写入 `clients/shared/src/i18n/locales/en-US.ts` 与 `clients/shared/src/i18n/locales/zh-CN.ts`（100% key 与占位符一致），禁止在组件内硬编码语言判断**。

1. **类型定义（`clients/shared/src/core/types.ts`）**：
   - `SSHTargetRecord` 新增：`connection_mode?: 'runner_to_server' | 'relay' | 'server_to_runner'`, `runner_listen_port?: number`, `dial_host_override?: string`。
   - 新增 `ReverseDialTargetRecord` 接口，并在 `useNexStore` 中拉取与刷新 `/api/v1/runners/reverse-targets`。

2. **SSH 配置弹窗（`clients/web/src/features/SettingsRunners.tsx`）**：
   - 将原本单一的 Relay 下拉选择器重构为清晰的**连接模式选择**：
     1. `Runner → Server`（默认，Runner 主动连 Server）
     2. `Runner → Server (Relay)`（仅在需要中继时，保留选择具体 Relay 节点）
     3. `Server → Runner`（主动直连，适用隔离内网/禁 Relay 场景）
   - 当选中 `Server → Runner` 时展开对应配置项：
     - **Runner 监听端口**：数字输入，默认 `18090`；
     - **主动拨号地址覆盖（可选）**：placeholder 显示当前 SSH Host（如 `10.0.0.55`），说明仅在 SSH 走了跳板机与实际业务 IP 不同时填写。
   - 在已接入设备卡片中展示连接方式徽章（如 `Server → Runner · :18090`），在状态异常时展示最近一次拨号报错与「重连」操作。

3. **手动接入弹窗（`SettingsRunners.tsx`）**：
   - 增加「Server 主动直连（免配置 Relay）」标签页或分区：
     - 展示手动在 Runner 上运行的命令模板（带 `-listen 0.0.0.0:18090 -server-fp <fp> -token <secret>`）；
     - 提供「添加主动拨号节点」表单（名称、`host:port`、可选 Runner 指纹），保存后直接在页面观察连接状态变绿上线。

---

## 7. 验证与测试矩阵（必须全部通过后方可交付）

1. **Go 单元与集成测试（`CGO_ENABLED=0`）**：
   - `pkg/remote`：测试 `ReverseLoopbackProxy` + `DialReverseRunnerTunnel` 端到端 TLS 1.3 Pinning、Wrong Token 拒绝、Wrong Fingerprint 拒绝、HTTP 请求 + WebSocket Echo + 大载荷（模拟 `0x10`/`0x11` 二进制帧）高并发透传。
   - `pkg/server` + `pkg/runner`：端到端集成测试（起真实 `Server` + 带 `-listen 127.0.0.1:0` 的真实 `Node`）：
     - 验证 **不配置 `ServerWSURL`**、由 Server 主动拨号后 Runner 成功完成 `runner.hello` → `runner.welcome` 上线；
     - 验证断线重连（重启 Runner 监听或断开隧道后 Server 自动重拨恢复在线）；
     - 验证通过隧道反向调用 `/llm-proxy/*` 与 `/api/v1/runners/binary/{os}/{arch}`；
     - 验证 `ssh_deploy` 生成的 Linux systemd `runner.env` / macOS LaunchAgent plist / Windows 参数在 `connection_mode = server_to_runner` 下正确包含 `NEX_RUNNER_LISTEN` / `-listen` 与 `NEX_SERVER_FP`，且 `ssh_targets` / `reverse_dial_targets` SQLite 迁移与 CRUD 完整。
   - 运行全量 Go 测试：`CGO_ENABLED=0 go test -race ./...`
   - 运行零 CGO 跨平台验证：`./scripts/verify-nocgo.sh`
2. **Web UI 与 i18n 测试**：
   - `clients/web/src/__tests__/workbench.test.tsx`：覆盖 SSH 弹窗切换 `Server → Runner` 模式与默认端口 `18090` 保存、手动添加主动拨号目标列表展示与重连触发。
   - 运行 `npm --prefix clients/web test`（包含 `i18n.test.ts` 严格校验）与 `npm --prefix clients/web run build`。
3. **浏览器端到端 E2E 验证**：
   - 使用内置 Playwright / `browser` 工具启动本地 `nex-server`，打开 `Settings -> Runners`，验证新建/编辑 `Server → Runner` SSH Target、手动添加主动拨号节点及状态卡片渲染无误且无控制台报错。

---

## 8. 分阶段落地建议

- **Phase 1（核心闭环，一次性交付 MVP）**：
  - `pkg/remote` 反向隧道 + 4 MiB `yamux` 窗口；
  - `cmd/nex-runner` `-listen`（默认 `18090`）与 `Node` 就绪触发；
  - `pkg/store` + `pkg/server` `ReverseDialManager`、API 与 SSH 部署三端脚本适配；
  - `SettingsRunners.tsx` UI + 双语 i18n + 全套单测/集成测试/E2E。
- **Phase 2（按需增强）**：
  - 媒体/控制双 TCP 连接分离（若在极高码率 MJPEG Fallback 下观测到终端交互存在微弱队头阻塞，可让 Server 针对同一节点维护 1 条控制隧道 + 1 条大流量媒体隧道）。
