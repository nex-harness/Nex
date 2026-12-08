# 19. WebRTC Display Streaming & Computer Use Spec

- **状态**: Draft / Approved Architecture
- **更新日期**: 2026-12-08
- **关联仓库**: [`nex-harness/nex-display`](https://github.com/nex-harness/nex-display)（独立跨平台原生 Display Adaptor Sidecar）
- **关联文档**:
  - [01-architecture-spec.md](./01-architecture-spec.md)
  - [02-client-and-protocol-spec.md](./02-client-and-protocol-spec.md)
  - [10-browser-use-spec.md](./10-browser-use-spec.md)
  - [12-remote-access-spec.md](./12-remote-access-spec.md)
  - [15-runner-auth-and-relay-spec.md](./15-runner-auth-and-relay-spec.md)

---

## 1. 背景与目标

当前 Nex-v3 的 Browser Use（见 [10-browser-use-spec.md](./10-browser-use-spec.md)）通过 CDP `Page.startScreencast` 推送逐帧静态 JPEG（`0x10` 二进制 WebSocket 帧）到 Web 侧栏 `<canvas>`。该方案零依赖且稳定，但存在天然上限：

1. **视频流带宽与流畅度受限**：MJPEG 无帧间压缩，页面滚动/动画/视频带宽高；TCP(WebSocket) 在弱网或中继下存在队头阻塞。
2. **缺少完整浏览器 UI 外壳与系统级界面**：CDP Screencast 仅捕获单个 Tab 的网页视口，无法渲染/操控地址栏、标签栏、右键菜单、扩展弹窗及 `chrome://settings` 等特权页面。
3. **Computer Use 尚无统一低延迟画布**：整机/桌面操控（接管本机桌面或运行 Linux GUI 应用）需要原生 30–60fps 视频硬件解码与低延迟键鼠注入。

本规格定义了一套 **同时服务 Computer Use（接管本机桌面）与 Browser Use（完整浏览器串流）的统一 WebRTC 远程显示与控制体系**，在严格守住 Nex-v3 **纯 Go (`CGO_ENABLED=0`) 单二进制** 约束的前提下，实现接近 Sunshine/Moonlight 与 UU 远程级别的侧栏观看与实时操控体验。

---

## 2. 已确定的核心架构决策

1. **零 CGO 铁律不变**：`nex-server` 与 `nex-runner` 保持 100% 纯 Go (`CGO_ENABLED=0`) 交叉编译。WebRTC 传输层在 `nex-runner` 中由纯 Go **`pion/webrtc`** 实现。
2. **原生捕获与编码独立拆仓 (`nex-harness/nex-display`)**：
   - 将 OS 原生屏幕/窗口捕获、Linux 无头 Wayland 虚拟显示合成、以及硬件/软件视频编码抽离为独立的轻量 Sidecar 二进制（`nex-display`），由 `nex-runner` 类似 `chrome-headless-shell` 机制按需下载与拉起。
   - **Linux**：使用 **Zig** + 裸 **`libwayland-server`** 实现无头显示合成 Adaptor（伪装真实 GUI 显示器给有头 Chromium 与任意 Linux GUI 应用），第三方 C/C++ 编解码库全静态链接，锁低 `glibc 2.28` 基线，无 GPU 走静态软件编码，有 GPU 运行期 `dlopen` 加载 VA-API / NVENC 走 `zwp_linux_dmabuf_v1` 零拷贝硬编。
   - **macOS**：原生 **Swift** Helper（`ScreenCaptureKit` + `VideoToolbox` + `CGEvent`）。
   - **Windows**：原生 Helper（`Windows.Graphics.Capture` / `DXGI` + `MediaFoundation` + `SendInput`）。
3. **统一 WebRTC 传输 + 自动多编码协商**：
   - 支持 **H.264（必选兜底）/ H.265 (HEVC) / AV1** 三档编解码能力探测与 SDP 优先级协商，遵循「硬件编码优先、端到端可硬解优先、弱网动态降码率、丢包 PLI 毫秒级补关键帧」策略。
   - 当企业内网禁 UDP、目标主机缺少 `nex-display` 或浏览器不支持时，Browser Use 自动无感回落至现有 **`0x10` CDP MJPEG 通道**。
4. **运行模式定位**：
   - **Computer Use**：默认 **接管本机桌面**（macOS / Windows 捕获物理显示器；无 GUI Linux 启动 `nex-display` 虚拟 Wayland 桌面），支持人机协同与一键人工接管。
   - **Browser Use**：复用同一套 `nex-display` + WebRTC 通道渲染完整浏览器界面（含地址栏、扩展弹窗与 `chrome://settings`），同时保留 **CDP 语义控制面**（DOM Snapshot / Ref 定位）供 Agent 高效执行，实现 **“Agent 走 CDP、人类看 WebRTC”** 双轨合一。

---

## 3. 端到端系统拓扑

```text
┌────────────────────────────────────────────────────────────────────────────┐
│ Web / mygo Desktop (WKWebView/WebView2) / React Native Mobile              │
│                                                                            │
│  WorkbenchSidebar: Browser Tab / Computer Tab                              │
│   • <video> (RTCPeerConnection 硬件解码 H.264 / H.265 / AV1)               │
│   • RTCDataChannel (低延迟 mouse / wheel / key / IME text / clipboard)     │
│   • 自动降级: WebRTC 不可用时 Browser Tab 回落至 0x10 <canvas> MJPEG        │
└───────────────────┬──────────────────────────────────┬─────────────────────┘
                    │ WS JSON 信令                      │ UDP/ICE (P2P / TURN)
                    │ display.webrtc.* / display.*      │ SRTP Video + DataChannel
                    ▼                                  │
┌──────────────────────────────────────────┐           │
│ nex-server (Control Plane, CGO_ENABLED=0)│           │
│ • 转发 display.* / display.webrtc.* 信令 │           │
│ • 下发 ICE/STUN/TURN 配置与临时凭证      │           │
│ • 管理单/多观察者会话订阅与自动停流      │           │
└───────────────────┬──────────────────────┘           │
                    │ /ws/runner                       │
                    ▼                                  ▼
┌────────────────────────────────────────────────────────────────────────────┐
│ nex-runner (纯 Go, CGO_ENABLED=0)                                          │
│                                                                            │
│  ┌──────────────────────┐   ┌───────────────────────────────────────────┐ │
│  │ DisplayManager       │   │ WebRTCEngine (pion/webrtc)                │ │
│  │ • 生命周期 & 按需安装 │──►│ • VideoTrack (H.264 / H.265 / AV1 RTP)    │ │
│  │ • 权限守卫 & 接管状态 │   │ • RTCP PLI / REMB / TWCC 回调闭环         │ │
│  └──────────┬───────────┘   │ • DataChannel -> Adaptor 输入事件转发      │ │
│             │               └───────────────────────────────────────────┘ │
│             │ 本地二进制 IPC (Unix Socket / Named Pipe, 见 nex-display 协议)│
│             ▼                                                              │
│  ┌──────────────────────────────────────────────────────────────────────┐ │
│  │ nex-display Sidecar (独立进程，崩溃隔离，不拖垮 nex-runner)           │ │
│  │ • Linux:   Zig + libwayland-server (wl_shm / dmabuf) + 软/硬编       │ │
│  │ • macOS:   Swift (ScreenCaptureKit + VideoToolbox + CGEvent)         │ │
│  │ • Windows: Native (WGC/DXGI + MediaFoundation + SendInput)           │ │
│  └──────────────────────────────┬───────────────────────────────────────┘ │
│                                 │                                         │
│         ┌───────────────────────┴────────────────────────┐                │
│         ▼                                                ▼                │
│  Host Desktop / Virtual Wayland                 Headed Chromium           │
│  (Computer Use 目标)                            (+ CDP 供 Agent 语义控制)  │
└────────────────────────────────────────────────────────────────────────────┘
```

---

## 4. 编解码器协商与画质策略

### 4.1 编解码器支持矩阵与优先级

| 编码器 | 定位 | 硬件编码典型环境 | 浏览器 WebRTC 解码兼容性 |
| :--- | :--- | :--- | :--- |
| **H.264** (`video/H264`) | **必选兜底**（100% 保证可通） | 全平台 GPU + 静态 `OpenH264` 软编 | Chrome / Edge / Safari / WKWebView / Firefox / Mobile 全支持硬解 |
| **H.265 / HEVC** (`video/H265`) | **Apple 生态主力高画质** | macOS VideoToolbox（M1–M4）、Windows MF、Linux VA-API/NVENC + 静态 `kvazaar` | Safari / macOS `mygo` WKWebView / iOS 原生硬解极佳；新版 Chrome 136+ 视系统支持 |
| **AV1** (`video/AV1`) | **高压缩 + 文字最锐利 (SCC)** | RTX 40+、Intel Arc/Core Ultra、RX 7000+ + 静态 `SVT-AV1` | Chrome / Edge / Firefox 原生支持；Safari 17+/M3+/iPhone 15 Pro+ 支持 |

### 4.2 自动协商规则 (`codec: "auto"`)

1. `nex-display` 启动上报 `READY` 帧，列出本机每个编码器的能力等级：`hardware`（硬编）或 `software`（软编）。
2. `nex-runner` 创建 `pion/webrtc` `MediaEngine` 时，只注册本机可用编码器，并按以下策略排优先级：
   - **优先选择采集端具备 `hardware` 硬编能力的编码器**（避免在无 AV1 硬编的 Apple Silicon 上强跑 CPU AV1 软编）。
   - 在均有硬编时：若客户端 Offer 声明支持 AV1 且开启文字优化则选 **AV1**；Apple 端（Safari / WKWebView）优先 **H.265 (HEVC)**；其余回落 **H.264**。
   - 在纯 CPU 无头 Linux 服务器上：若客户端支持 AV1 且 CPU 核心充足（>= 4 vCPU）可选 **SVT-AV1**（SCC 屏幕内容模式），否则默认 **OpenH264**（超低延迟 preset）。
3. 用户可在 Settings 中手动覆盖为 `Auto` / `H.264` / `H.265` / `AV1`。

### 4.3 桌面与网页专属视频调优

- **按变化出帧（VFR / 脏区驱动）**：静止桌面/网页不重复编码发送，空闲带宽与 CPU 趋近于 0；交互发生立即升至目标帧率（默认 30fps，可配 60fps）。
- **零 B 帧低延迟**：所有编码器强制关闭 B 帧（`zero-latency` / `RealTime` 模式），目标端到端延迟局域网 `< 40ms`，公网 `< 100ms`。
- **RTCP 闭环反馈**：
  - 收到浏览器 RTCP `PLI` / `FIR` → `nex-runner` 立即通过 IPC 发送 `FORCE_IDR` → `nex-display` 下一帧产出 IDR 关键帧。
  - 收到 REMB/TWCC 带宽估计变化 → `nex-runner` 发送 `SET_BITRATE` 平滑调码率。
- **动态 Resize**：前端侧栏面板尺寸变化（防抖 150ms）时，经 `DataChannel` 发送目标逻辑分辨率与 DPR；Linux Wayland Adaptor 原地发 `xdg_toplevel.configure(w, h)` 实现浏览器无缝重排。

---

## 5. Nex-v3 协议扩展 (`pkg/protocol/frames.go`)

在复用现有 `/ws/client ↔ nex-server ↔ /ws/runner` 信道的前提下，新增统一 `display.*` 帧族：

| Frame Type | 方向 | 核心字段 | 用途 |
| :--- | :--- | :--- | :--- |
| `display.probe` | Client ↔ Runner | `{}` → `{ installed, version, backend, has_gpu, codecs[], displays[], permissions }` | 探测目标 Runner 的 `nex-display` 就绪状态、GPU 与权限（如 macOS 屏幕录制/辅助功能权限） |
| `display.install` | Client ↔ Runner | `{ version?, mirror? }` → 进度与结果事件 | 触发 Runner 从 GitHub Release/镜像按需下载并 SHA-256 校验安装 `nex-display` |
| `display.session.start` | Client ↔ Runner | `{ session_id, target_kind: "desktop"\|"browser", display_id?, tab_id?, codec?, max_fps?, width?, height? }` | 启动或复用一个显示串流会话，返回 `stream_id` 与最终传输模式（`webrtc` / `mjpeg_fallback`） |
| `display.session.stop` | Client → Runner | `{ session_id, stream_id }` | 释放观察者订阅；当无任何前端观看时自动停流释放编码器资源 |
| `display.webrtc.offer` | Client ↔ Runner | `{ stream_id, sdp, ice_servers[] }` | WebRTC SDP Offer（默认由前端或 Runner 发起，附带 Server 下发的 STUN/TURN 列表） |
| `display.webrtc.answer` | Client ↔ Runner | `{ stream_id, sdp }` | WebRTC SDP Answer |
| `display.webrtc.ice` | Client ↔ Runner | `{ stream_id, candidate }` | Trickle ICE 候选地址交换 |
| `display.handoff` | Runner ↔ Client | `{ session_id, stream_id, target_kind, state: "awaiting_human"\|"resumed"\|"cancelled", reason }` | Computer Use / Browser Use 统一人工接管通知 |

### 5.1 `RTCDataChannel` 交互信道规范

建立名为 `nex-control` 的双通道（或单通道区分消息类型）：

1. **`nex-input`（Unordered, `maxRetransmits: 0` 用于高频鼠标移动；Ordered Reliable 用于点击/按键/剪贴板）**：
   - 鼠标移动/按下/抬起/滚轮（归一化坐标 `0.0–1.0` + 目标像素坐标，避免 HiDPI 错位）。
   - 键盘 `keyDown` / `keyUp`（标准 W3C `KeyboardEvent.code` + `modifiers`）。
   - IME 组合上屏文本 `text_commit`（直接透传给 Linux `zwp_text_input_v3` / macOS Unicode 输入 / Windows `KEYEVENTF_UNICODE`，无需在远端装中文输入法）。
   - 双向剪贴板同步 `clipboard_set` / `clipboard_changed`。
   - 视口自适应 `viewport_resize { width, height, dpr }`。
   - 远程光标形状同步 `cursor_shape`（由 Adaptor 上报指针/文本/手型图标，前端同步 CSS cursor 消除“双光标”迟滞感）。

### 5.2 NAT 穿透与中继（STUN / TURN）

- **局域网 / 直连公网**：Host / srflx ICE 候选直接 UDP P2P 建连，媒体流不经过 `nex-server`。
- **对称 NAT / 跨公网受限环境**：在 `nex-server` 配置中新增 `webrtc.ice_servers`（支持自建 `coturn` REST ephemeral credentials，及未来扩展复用 `nex-relay` UDP/TLS 中继）。
- **完全禁 UDP 环境**：ICE 建连超时（默认 `5s`）自动降级：
  - Browser Use → 无缝切回现有 `0x10` CDP MJPEG 通道并提示“已切换兼容画质”。
  - Computer Use → 通过 `nex-display` 的 `SNAPSHOT_PNG` / 低帧率 JPEG 走现有 WS 二进制通道降级保活。

---

## 6. Browser Use 与 Computer Use 融合设计

### 6.1 Browser Use 升级（与现有方案完全向后兼容）

| 运行环境 | 启动模式 | Agent 控制面 | 人类侧栏观看面 |
| :--- | :--- | :--- | :--- |
| **Linux 无 GUI Runner** | `nex-display` 拉起 Wayland Socket → 有头模式 Chrome (`--ozone-platform=wayland --remote-debugging-port=0`) | 现有 CDP `snapshot` / `click` / `fill` 等（零改动） | **WebRTC 60fps 全界面**（含地址栏、`chrome://settings`、插件弹窗、DevTools） |
| **macOS / Windows Runner** | 有头 Chrome 窗口（可选放副屏）+ `nex-display` 按窗口 ID 捕获 | 现有 CDP 控制面 | **WebRTC 单窗口硬编**（即使被遮挡也能捕获） |
| **未安装 `nex-display` 或 `chrome-headless-shell`** | 现有无头模式 | 现有 CDP 控制面 | 自动回退至现有 **`0x10` MJPEG `<canvas>`** |

> **关键设计**：Agent 的浏览器操作继续 100% 走语义 DOM Snapshot + Ref 定位（省 Token、精准），不退化成低效的纯视觉坐标点网页；WebRTC 仅升级**视觉观看、远程人工接管与完整浏览器外壳交互**。

### 6.2 Computer Use 工具与内置 `computer` Subagent

新增 `pkg/harness/computer` 与内置 `computer` 工具（与 `browser` 工具同构）：

- **核心动作集合**：
  - 观察：`screenshot`（调 `nex-display` `SNAPSHOT_PNG` 获取无损原图 + 分辨率元数据，不污染主上下文，复用历史截图裁剪策略）、`list_displays`、`get_cursor`。
  - 操控：`click`、`dblclick`、`right_click`、`move`、`drag`、`scroll`、`type`（支持 Unicode 文本）、`key` / `hotkey`、`wait`、`request_handoff`。
- **坐标规范**：统一使用**逻辑像素坐标**（并在截图元数据中明确 `logical_width × logical_height` 与 `scale_factor`），在 `nex-display` 内部完成 HiDPI 换算，避免 Retina 屏上 Agent 点击偏移 2 倍。
- **内置 `computer` Subagent**：在 Settings → Subagents 中新增内置 `computer` 角色，支持独立绑定强视觉/GUI 定位模型，隔离高频截图上下文。

---

## 7. 前端工作台与 Settings UI (`clients/web` & `clients/shared`)

严格遵循 Nex-v3 前端与 i18n 规范（全部文案成对写入 `en-US.ts` 与 `zh-CN.ts`，零硬编码 locale 判断）：

1. **统一视频画布组件 `WebRTCDisplaySurface.tsx`**：
   - 被 `BrowserTabPanel`（升级版）与新增 `ComputerTabPanel` 共同复用。
   - 渲染 `<video autoPlay playsInline muted={false}>`（支持静音/音量切换）+ 叠层状态条（编解码器徽章 `H.264 / H.265 / AV1`、实时延迟 RTT/FPS、P2P/Relay 图标、清晰度/自适应开关、「接管 / 交还」按钮）。
   - 完整接管全屏模式、快捷键穿透（可选 Pointer Lock / Keyboard Lock 开关，防止 `Cmd+W` 误关外层网页）、以及移动端触控手势映射。
2. **WorkbenchSidebar**：
   - 新增 `Computer` Tab（支持直接查看并接管当前选定 Runner 的桌面，无需先发消息也能手动远控）。
   - `Browser` Tab 在 WebRTC 就绪时自动使用 `WebRTCDisplaySurface`，不可用时静默回退现有 `<canvas>` MJPEG 逻辑。
3. **Settings → Display & Computer Use**（同步持久化到 `nex-server` 并经 `ConfigSnapshot` 下发至 Runner）：
   - **Computer Use 总开关** 与 **Browser Use 启用 WebRTC 串流开关**。
   - **编码器偏好**：`Auto` / `H.264` / `H.265 (HEVC)` / `AV1`，以及最大帧率（`30 / 60 fps`）与码率上限。
   - **ICE / TURN 服务器配置**：自定义 STUN/TURN URL、用户名与共享密钥（带连通性测试）。
   - **Runner `nex-display` 就绪面板**：展示各在线 Runner 的 `nex-display` 版本、GPU 硬编探测结果、OS 权限引导（macOS 屏幕录制 & 辅助功能授权状态），提供一键安装/更新按钮。

---

## 8. 安全边界与权限控制

1. **PermissionGuard 分级**：
   - `read_only` / `plan` 模式：仅允许 `screenshot` / 观看画面，严禁注入任何 OS 级键鼠事件。
   - `interactive` 模式：首次接管本机桌面及高风险组合键/批量操作走现有 Approval 审批确认，并在桌面端显著提示“Agent 正在控制桌面”状态指示器。
   - `full_access` 模式：允许 Agent 自主执行桌面任务，保留全局紧急中止快捷键（Escape / 侧栏一键接管立即剥夺 Agent 输入权）。
2. **本机抢焦点保护**：接管本机桌面模式下，只要用户物理移动本机鼠标或点击侧栏「接管」，立即暂停 Agent 输入注入，防止人机互抢光标。
3. **传输加密**：WebRTC 强制 DTLS-SRTP 端到端加密；信令走现有 mTLS / Bearer Token 认证的 WebSocket 通道；`nex-display` 本地 IPC 仅监听当前用户 `0600` 权限的 Unix Socket（Linux/macOS）或当前用户 ACL Named Pipe（Windows），严禁暴露 TCP 监听端口。
4. **隐私与凭据**：人工接管输入密码时走 `RTCDataChannel` 直达 `nex-display`，不落盘审计日志、不进入对话上下文。

---

## 9. 分阶段实施路线

- **Phase 0（协议与仓库建基）**：
  - 建立独立仓库 `nex-harness/nex-display`，定稿 IPC 二进制协议规范与三端后端设计文档。
  - 在 `Nex-v3` 定稿本规格文档。
- **Phase 1（WebRTC 通道 + macOS 桌面串流 MVP）**：
  - `nex-server` 新增 `display.*` / `display.webrtc.*` 信令转发与 `ConfigSnapshot` 同步。
  - `nex-runner` 引入纯 Go `pion/webrtc`、IPC 客户端与 `nex-display` 进程管理（支持 `NEX_DISPLAY_BIN` 本地联调覆盖）。
  - `nex-display` 完成 macOS Swift Helper（`ScreenCaptureKit + VideoToolbox H.264/HEVC + CGEvent`）。
  - Web 前端上线 `WebRTCDisplaySurface` 与 `ComputerTabPanel`，实现低延迟侧栏观看与操控。
- **Phase 2（Linux 无头 Wayland Adaptor + Browser Use 融合）**：
  - `nex-display` 完成 Linux Zig + 裸 `libwayland-server` Adaptor（`wl_shm` + 静态 `OpenH264`/`kvazaar`/`SVT-AV1`，锁 `glibc 2.28`）。
  - `pkg/harness/browser` 支持在 Linux 无 GUI Runner 下通过 `nex-display` 启动完整有头 Chromium，实现全界面 WebRTC 串流 + CDP 语义控制双轨融合。
- **Phase 3（Linux GPU 零拷贝 + Windows 后端 + Computer Use Agent）**：
  - `nex-display` Linux 补齐 `zwp_linux_dmabuf_v1` + 运行期 `dlopen` VA-API / NVENC 硬编。
  - `nex-display` 补齐 Windows Native 后端（`WGC/DXGI + MediaFoundation + SendInput`）。
  - `Nex-v3` 上线完整 `computer` 工具、`computer` 内置 Subagent、Settings → Display & Computer Use 页面及一键按需分发机制。
