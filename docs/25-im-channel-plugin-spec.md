# 25. 双向 IM 渠道插件架构规范（IM Channel Plugin Architecture）

- **状态**: Implemented / Architecture & Implementation Spec
- **更新日期**: 2026-12-23
- **关联文档**:
  - [22-notes-and-app-plugins-spec.md](./22-notes-and-app-plugins-spec.md)
  - [24-unified-plugin-architecture-spec.md](./24-unified-plugin-architecture-spec.md)

---

## 1. 目标与边界

本规范定义 Nex-v3 的**双向 IM 机器人渠道（`provides: ["im.channel"]`）**体系，使 Telegram、Discord、Webhook 等外部聊天平台可以安全地驱动 Nex 会话（发消息、切 Runner / Workspace / Session / Model / Mode、审批工具调用、回答提问与计划评审、流式输出、发送图片与语音）。

### 核心原则

1. **单向通知与双向渠道严格分离**：
   - `notify.channel`（如 `nex-plugin-telegram-notify`）继续保持轻量单向推送定位，不与 `im.channel` 合并。
   - `im.channel` 专注双向会话驱动与交互控制。
2. **1 个渠道插件 -> N 个 Bot 实例**：
   - 安装一个渠道插件包（Driver，如 `nex-channel-telegram`）后，用户可在 Settings → Channels 创建多个独立的 Bot 实例（`channel_instances`），各自拥有独立的 Token/Secrets、运行状态、允许的 Runner/Workspace 白名单、最大权限模式与绑定用户。
3. **内核做大脑（`pkg/channel`），插件做协议翻译官（`ChannelDriver`）**：
   - 安全绑定（`/bind`）、命令路由、会话状态机、运行中消息护栏、审批/提问投影、流式节流与封口（Seal）、长文本分片与短回调 Token、语音转写与附件落盘全部收敛在 Server 侧 `pkg/channel`；
   - 插件只负责平台协议编解码（Polling 构造/解析、WebSocket 帧处理、Webhook 验签、出站消息/按钮渲染、附件下载）。
4. **Go Host 托管长连接，热路径不堵 JS 沙箱**：
   - 沿用 Spec 24 的原则：不把 Goja 改造成长驻 Node.js 事件循环，而是由 Go Host 托管 `http_poll`、`websocket`、`webhook` 三类传输生命周期，以及连接指纹热重载（Latest-Wins）与游标提交事务；
   - 脚本编译结果按文件 mtime/size 缓存；媒体文件由 `nex.media.downloadToTemp` 直接流式落盘到受控临时目录，不经过 JS 内存。
5. **运行中消息护栏（与 Zcode 对齐）**：
   - 当绑定会话正在运行（`running`）且当前消息不是阻塞交互（审批/提问）响应或控制命令（`/status`、`/stop`、`/new`、`/help`）时，拒绝作为新 Prompt 注入，并清晰提示用户等待当前任务完成、发送 `/stop` 中止或 `/new` 新建会话。

---

## 2. Manifest 规范扩展（`pkg/appplugin`）

`im.channel` 插件在 `manifest.json` 中声明 `channel` 元数据块：

```json
{
  "id": "nex-channel-telegram",
  "name": "Telegram Channel",
  "version": "0.1.0",
  "runtime": "js",
  "targets": ["server", "ui"],
  "backend": "backend.js",
  "provides": ["im.channel"],
  "permissions": ["im:channel", "http:api.telegram.org", "secrets", "kv"],
  "channel": {
    "transports": ["http_poll", "webhook"],
    "multi_instance": true,
    "capabilities": {
      "edit_message": true,
      "delete_message": true,
      "inline_buttons": true,
      "threads": true,
      "typing": true,
      "attachments": true,
      "max_text_len": 3800,
      "callback_data_max_bytes": 64
    }
  },
  "settings_schema": [
    { "key": "bot_token", "label": "Bot Token", "type": "password", "required": true }
  ]
}
```

### 权限扩展

- `im:channel`：允许作为双向 IM 渠道驱动被 Channel Hub 加载。
- `ws:*` / `ws:<host>`：允许 Host 托管的 WebSocket 传输连接指定主机（如 `ws:gateway.discord.gg`）。

---

## 3. 插件导出契约（`ChannelDriver`）

所有 `im.channel` 插件后端（`backend.js`）按需导出以下纯函数/短调用接口，运行时由 Host 注入实例隔离的 `nex.config`、`nex.secrets`、`nex.kv`、`nex.http`、`nex.media`：

| 导出函数 | 适用传输 | 签名与返回 |
| :--- | :--- | :--- |
| `probe()` | 全部 | 验证凭证并返回 `{ ok, bot_id?, bot_name?, username?, message? }` |
| `syncCommands(commands)` | 可选 | 向平台同步 `/` 命令菜单 |
| `buildPollRequest(cursor)` | `http_poll` | 返回 `{ url, method, headers, body, timeout_ms, delay_ms? }` |
| `parsePollResponse(resp, cursor)` | `http_poll` | 返回 `{ events: InboundEvent[], next_cursor?, retry_after_ms?, error? }` |
| `getWSConfig(state)` | `websocket` | 返回 `{ url, headers?, heartbeat_interval_ms? }` |
| `onWSOpen(state)` | `websocket` | 返回 `{ send_frames?, state_patch?, heartbeat_interval_ms? }` |
| `onWSMessage(frame, state)` | `websocket` | 返回 `{ events?, send_frames?, state_patch?, heartbeat_interval_ms?, reconnect?, error? }` |
| `onWSHeartbeat(state)` | `websocket` | 返回 `{ send_frames?, state_patch? }` |
| `onWebhook(req)` | `webhook` | 验签并解析请求，返回 `{ status, headers?, body?, events? }` |
| `send(msg)` | 全部 | 发送 `OutboundMessage`（含文本、可选 `selection` 按钮、thread/reply 目标），返回 `{ message_id }` |
| `edit(messageId, msg)` | 可选 | 原地更新流式文本或移除过期交互按钮 |
| `ackInteraction(interactionId, toast, msg?)` | 可选 | 立即确认平台按钮/交互回调 |
| `sendTyping(target)` | 可选 | 发送“正在输入”状态 |
| `downloadAttachment(att)` | 可选 | 利用 `nex.media.downloadToTemp` 下载附件，返回 `{ media_id, filename, mime_type, size_bytes }` |

---

## 4. 存储模型（`pkg/store`）

新增两张表（随 Server SQLite 自动迁移）：

1. **`channel_instances`**：存储每个 Bot 实例的 `plugin_id`、`name`、`enabled`、`config_json`、`secrets_enc_json`（AES-GCM 加密）、`policy_json`、`transport_state_json` 及运行状态（`last_status`、`last_error`、`last_event_at`）。
2. **`channel_bindings`**：按 `(instance_id, chat_key)` 持久化已绑定私聊或群 Thread/Topic 的授权主体、当前 `active_session_id`、选中的 `runner_id` / `workspace_path` / `provider_id` / `model_id` / `permission_mode` / `thinking_effort` / `reply_mode` 以及待处理交互状态。

---

## 5. Server 内部解耦与 API

### 5.1 内部会话控制与事件总线
从 `pkg/server/ws.go` 抽离进程内控制能力：
- `DispatchSessionPrompt(ctx, protocol.PromptPayload) (string, error)`
- `AbortSession(ctx, sessionID string) bool`
- `ResolveApproval(ctx, sessionID string, payload protocol.ApprovalResolvePayload) error`
- `ResolveUIPrompt(ctx, sessionID string, payload protocol.UIResolvePayload) error`
- `SubscribeSessionEvents(id, fn)` / `UnsubscribeSessionEvents(id)`
- `TranscribeAudioBytes(ctx, filename, data) (string, error)`

确保 Web UI 与所有 IM 渠道共享同一套 Session 事实源，实时互相看到流式输出和审批处理结果。

### 5.2 HTTP REST API
- `GET /api/v1/channels/drivers`
- `GET / POST /api/v1/channels`
- `GET / PUT / DELETE /api/v1/channels/{id}`
- `POST /api/v1/channels/{id}/test`
- `POST /api/v1/channels/{id}/bind-code`
- `GET /api/v1/channels/{id}/bindings`
- `DELETE /api/v1/channels/{id}/bindings/{binding_id}`
- `POST /api/v1/channels/webhook/{id}`（在 `auth.go` 中豁免 Web Cookie 鉴权，由插件 `onWebhook` 执行平台签名校验）

---

## 6. 关键工程不变量

1. **流式封口（Seal）**：流式编辑中的消息在遇到 `approval_requested`、`ui_prompt_requested` 或 `exit_plan_mode` 时立即封口，交互卡片独立发送，交互后的新回复另起新消息。
2. **分片按钮尾挂**：超长内容分片时，内联按钮仅附着在最后一条消息上。
3. **游标事务提交**：`http_poll` 仅在所有入站事件经 Channel Hub 处理成功后推进 `poll_cursor`。
4. **连接指纹热重载**：实例配置或密钥变化时，串行队列先取消并等待旧轮询/WS goroutine 完全退出后再启动新实例，杜绝双消费或 `409 Conflict`。
5. **权限护栏**：未绑定用户仅允许 `/bind`；`/mode` 受实例 `max_permission_mode` 上限约束；目标 Runner 离线时明确报错，不静默切往其他 Runner。
6. **跨端审批联动**：用户在 Web/Desktop 端解决审批或提问后，Channel Hub 收到 `approval_resolved` / `ui_prompt_resolved` 自动清除 IM 端对应消息的按钮并标注已处理。
