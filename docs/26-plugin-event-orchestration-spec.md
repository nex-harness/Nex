# 26. 通用插件事件编排与跨 Runner 托管能力规范（Plugin Event Orchestration, Server Tools & Session Delegation）

- **状态**: Implemented / Architecture & Implementation Spec
- **更新日期**: 2026-12-26
- **关联文档**:
  - [22-notes-and-app-plugins-spec.md](./22-notes-and-app-plugins-spec.md)
  - [24-unified-plugin-architecture-spec.md](./24-unified-plugin-architecture-spec.md)
  - [25-im-channel-plugin-spec.md](./25-im-channel-plugin-spec.md)

---

## 1. 背景、定位与边界

### 1.1 问题背景

当前 Nex-v3 的插件体系已经覆盖了三类典型场景：
1. **微应用与同步/通知插件**（Spec 22）：在 Server 侧按用户动作或固定间隔运行短命 Goja 脚本，提供 `rail` / `workbench_tab` UI 槽位。
2. **统一能力分发插件**（Spec 24）：支持 `ai.provider`、`workflow`、`skills`、`runner_entry` 工具与 Hook 打包同步。
3. **双向 IM 遥控渠道**（Spec 25，`provides: ["im.channel"]`）：允许已绑定的**主人**在外部聊天软件里遥控 Nex，模型生成的文本会直接流式回发给聊天窗口。

但在真实自动化场景中，存在一类与 `im.channel` **范式完全不同**的需求——**外部事件驱动的会话编排与代理托管（Event-Driven Session Orchestration / Conversation Delegation）**，例如：
- 外部协作平台、工单系统、邮件网关、本地桥接服务或仓库 Webhook 持续推送来自**外部联系人/第三方系统**的消息与事件；
- 需要按外部会话键（`external_key`）自动维护 **1:1 对应的 Nex 会话**，并为每个对象独立指定执行所在的 **Runner、Workspace、Model、Thinking Effort、Permission Mode 与 Agent Profile**；
- AI 的正常回复面向**用户本人**（上下文摘要、拟稿说明、风险提示、通过 `ask_user_question` 向用户求证），而**对外产生副作用的动作**（如写入草稿、发送消息、变更工单状态、标记已读）必须通过显式、受权限与审批门控的 **Tool Call** 完成；
- 同时需要支持**定时自动化**（既支持零 Token 预检的轻量定时回调，也支持直接续跑指定 1:1 会话或新建跨会话汇总任务的原生 Cron）。

### 1.2 核心设计原则

1. **100% 平台无关的通用原语**：Nex-v3 内核只提供通用的事件传输、防抖定时器、Server 侧托管工具、会话编排、定向 Cron 与宿主元数据原语；不内置任何特定第三方平台的协议细节、字段名或硬编码文案。
2. **Go Host 托管长连接与状态，JS 沙箱保持短命无状态**：延续 Spec 24 / 25 原则，所有 WebSocket / SSE / HTTP Polling 长连接、防抖定时器、Cron 调度与会话排队全部由 Go Host 托管；Goja VM 仅在事件触发时短命运行并复用编译缓存，空闲时内存占用接近于零。
3. **跨 Runner 执行与单一事实源**：插件部署在 `nex-server` 侧即可通过 `server_tools` 向任意在线 Runner 暴露受控工具；无论会话跑在哪台 Runner、哪个工作区、用哪个模型，工具最终回到 Server 侧执行——本地回环地址、凭据与业务风控规则永不外泄，也不存在多 Runner 配置漂移。
4. **最小权限与双层安全门控**：所有新增宿主原语均由 `manifest.json` 显式声明权限并在运行时强校验；外部入站内容触发的会话默认可绑定受限 `AgentProfile` 与 `permission_mode`，对外写操作同时经过 Runner 侧原生审批与 Server 侧插件策略双重把关。
5. **非侵入式 UI 收纳**：插件托管创建的会话默认采用 `sidebar_visibility: "attention_only"`——空闲时安静收纳在插件自己的面板视图中不污染主侧边栏，仅在运行中、存在待处理提问/审批或被主动打开时自动浮现。

---

## 2. Manifest 规范扩展（`pkg/appplugin/manifest.go`）

### 2.1 新增能力标识（`provides`）

| `provides` 标识 | 含义 |
| :--- | :--- |
| `trigger.event` | 声明插件由 Server Go Host 托管外部事件订阅（`websocket` / `sse` / `http_poll` / `webhook`）或防抖定时器，用于事件驱动编排 |
| `agent.tool`（扩展） | 除原有 `runner_entry` 本地注册工具外，支持通过 `server_tools` 声明由 Server 侧执行、跨 Runner 可调用的托管工具 |
| `trigger.cron` | 声明插件提供受控的 Server 侧轻量定时回调（`onCron`）或管理绑定自身来源的原生 Cron 任务 |

### 2.2 新增权限声明（`permissions`）

在现有 `http:*`、`http:<host>`、`ws:*`、`ws:<host>`、`fs:scope:*`、`secrets`、`kv`、`scheduler`、`chat.insert` 基础上，新增以下最小权限粒度：

| 权限标识 | 授权范围 |
| :--- | :--- |
| `sessions:drive` | 允许调用 `nex.sessions.*` 创建/更新/驱动/静默同步本插件名下的会话，并接收这些会话的 `onSessionEvent` 生命周期回调 |
| `cron:manage` | 允许调用 `nex.cron.*` 管理 `source_plugin_id == <plugin_id>` 的原生 Cron 任务，以及启用 `cron_triggers` 轻量定时回调 |
| `host:metadata` | 允许只读查询在线 Runner、可用 Provider/Model（含 ACP Agent）、Agent Profile 列表及受控目录浏览（`browseDirs`），不返回任何密钥或明文凭据 |
| `notify:dispatch` | 允许调用 `nex.notify(...)` 向已启用的 `notify.channel` 通知渠道派发提醒 |
| `ui:navigate` | 允许插件 iframe 通过前端桥接调用 `session.open` 跳转到指定会话 |

> **兼容说明**：`CheckHTTPPermission` 与 `CheckWSPermission`（[primitives.go](../pkg/appplugin/primitives.go)）已支持精确主机+端口授权（如 `http:127.0.0.1:9000`、`ws:127.0.0.1:9000`）。安装与启用插件时，Settings UI 必须清晰展示所有请求的权限与高敏徽章（`sessions:drive`、`cron:manage`、`http:*`、`ws:*`）。

### 2.3 Go 结构体与 Manifest 示例

```go
type EventTriggerManifest struct {
	Transports     []string `json:"transports,omitempty"`      // "websocket" | "sse" | "http_poll" | "webhook"
	DefaultMode    string   `json:"default_mode,omitempty"`    // 默认传输模式，可被 settings 覆盖
	MaxDebounceKey int      `json:"max_debounce_keys,omitempty"` // 默认 256，上限 2048
}

type ServerToolManifest struct {
	Name        string          `json:"name"`                  // 插件内短名，^[a-z0-9][a-z0-9_-]{0,47}$
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
	ReadOnly    bool            `json:"read_only,omitempty"`   // true: 免打扰只读/安全动作；false: 写操作按会话权限模式触发审批
	TimeoutMS   int             `json:"timeout_ms,omitempty"`  // 默认 30000，上限 120000
	Keywords    string          `json:"keywords,omitempty"`    // 供普通会话 tool_search 延迟发现使用
}

type CronTriggerManifest struct {
	Key         string `json:"key"`
	CronExpr    string `json:"cron_expr"` // 标准 5 段 Cron 表达式
	Timezone    string `json:"timezone,omitempty"`
	Description string `json:"description,omitempty"`
	Enabled     *bool  `json:"enabled,omitempty"`
}
```

在 `Manifest` 中新增三个可选字段：

```go
EventTrigger *EventTriggerManifest `json:"event_trigger,omitempty"`
ServerTools  []ServerToolManifest  `json:"server_tools,omitempty"`
CronTriggers []CronTriggerManifest `json:"cron_triggers,omitempty"`
```

#### 通用插件 `manifest.json` 示例

```json
{
  "id": "local-chat-delegate",
  "name": "Local Chat Delegate",
  "version": "0.1.0",
  "description": "Event-driven 1:1 conversation assistant with draft/approval workflows and scheduled digests.",
  "runtime": "js",
  "targets": ["server", "ui"],
  "backend": "server.ts",
  "provides": ["trigger.event", "agent.tool", "trigger.cron", "ui.slot"],
  "permissions": [
    "http:127.0.0.1:9000",
    "ws:127.0.0.1:9000",
    "sessions:drive",
    "cron:manage",
    "host:metadata",
    "notify:dispatch",
    "ui:navigate",
    "kv"
  ],
  "event_trigger": {
    "transports": ["websocket", "sse", "http_poll"],
    "default_mode": "websocket",
    "max_debounce_keys": 256
  },
  "server_tools": [
    {
      "name": "get_history",
      "description": "Fetch recent message history for an external conversation.",
      "read_only": true,
      "keywords": "chat messages history thread conversation",
      "input_schema": {
        "type": "object",
        "properties": {
          "conversation_id": { "type": "string" },
          "limit": { "type": "integer" }
        },
        "required": ["conversation_id"]
      }
    },
    {
      "name": "set_draft",
      "description": "Write a reply draft into the external client without sending.",
      "read_only": true,
      "keywords": "chat draft reply compose",
      "input_schema": {
        "type": "object",
        "properties": {
          "conversation_id": { "type": "string" },
          "text": { "type": "string" }
        },
        "required": ["conversation_id", "text"]
      }
    },
    {
      "name": "send_message",
      "description": "Send a message to an external conversation (policy & approval gated).",
      "read_only": false,
      "keywords": "chat send reply message",
      "input_schema": {
        "type": "object",
        "properties": {
          "conversation_id": { "type": "string" },
          "text": { "type": "string" },
          "reply_to_id": { "type": "string" }
        },
        "required": ["conversation_id", "text"]
      }
    }
  ],
  "ui": {
    "entry": "ui/index.html",
    "slots": ["rail", "workbench_tab"],
    "title": "Chat Delegate"
  }
}
```

---

## 3. Server 侧通用事件传输与防抖定时器（`pkg/appplugin`）

### 3.1 Go Host 托管事件传输器（`EventTriggerHub`）

在 Server 启动并加载启用插件后，对所有声明 `provides: ["trigger.event"]` 的插件启动独立的传输托管器（复用并泛化 `pkg/channel` 的断线退避、连接指纹热重载和并发串行关闭语义）：

| 传输类型 | 插件导出钩子 | Host 托管行为 |
| :--- | :--- | :--- |
| `websocket` | `getWSConfig(state)`、`onWSOpen(state)`、`onWSMessage(frame, state)`、`onWSHeartbeat(state)` | 校验 `CheckWSPermission`；维护断线指数退避重连与心跳；重连成功回调 `onWSOpen` 便于插件基于 `nex.kv` 游标补拉断连期间漏掉的事件 |
| `sse` | `getSSEConfig(state)`、`onSSEOpen(state)`、`onSSEEvent(ev, state)` | 校验 `CheckHTTPPermission`；流式解析 `text/event-stream`（`id`、`event`、`data`、`retry`），断线重连自动携带 `Last-Event-ID` |
| `http_poll` | `buildPollRequest(cursor)`、`parsePollResponse(resp, cursor)` | 校验 `CheckHTTPPermission`；仅在 `parsePollResponse` 成功返回后持久化推进 `next_cursor` |
| `webhook` | `onWebhook(req)` | 暴露 `POST /api/v1/app-plugins/{id}/webhook`；在 `pkg/server/auth.go` 豁免 Web Cookie 鉴权，由插件在 `onWebhook` 内完成 HMAC/Token 验签 |

**热重载不变量**：插件启停、配置或密钥更新时，先取消旧传输 goroutine 并等待其退出，再按新连接指纹启动，杜绝双消费。

### 3.2 Go 托管防抖定时器（`nex.timers`）

外部实时消息常出现连续多条短消息气泡（burst messages）。为避免在 JS 沙箱内引入常驻事件循环，由 Go Host 提供按插件隔离的内存防抖原语：

```ts
// 重置 key 对应的防抖定时器；delayMs 范围 [200, 300000]
nex.timers.debounce(key: string, delayMs: number, payload?: any): void;

// 取消尚未触发的定时器
nex.timers.cancel(key: string): boolean;
```

- 当 `delayMs` 静默窗口内未再收到同一 `key` 的 `debounce` 调用时，Go Host 异步调用插件导出的 `onTimer(key, payload)`；
- 每个插件的活跃定时器数受 `max_debounce_keys`（默认 256，硬上限 2048）约束，单条 `payload` 序列化上限 64 KB（大消息体应存入 `nex.kv` 或 `nex.fs`，timer payload 仅传索引键）；
- 插件禁用或热重载时自动清空该插件全部待触发定时器。

---

## 4. Server 侧托管工具（`server_tools` 与跨 Runner RPC）

### 4.1 规范工具命名与碰撞保护

所有声明在 `manifest.json` `server_tools` 里的工具，在运行时注册为统一命名空间名称：

```text
plugin__<normalized_plugin_id>__<normalized_tool_name>
```

- 规范化规则：小写字母、数字与单下划线（`-` 替换为 `_`），总长度不超过 64 字符（满足各主流 LLM Provider 的工具名正则 `^[a-zA-Z0-9_-]{1,64}$`）；
- 安装/加载校验时拒绝非法名称或与内置工具、`mcp__*` 前缀冲突的声明。

### 4.2 配置同步（`ConfigSnapshot`）

扩展 [frames.go](../pkg/protocol/frames.go) 中的 `PluginBundleSync`：

```go
type PluginServerToolSync struct {
	CanonicalName string          `json:"canonical_name"` // plugin__<plugin_id>__<tool_name>
	PluginID      string          `json:"plugin_id"`
	ToolName      string          `json:"tool_name"`
	Description   string          `json:"description"`
	InputSchema   json.RawMessage `json:"input_schema"`
	ReadOnly      bool            `json:"read_only,omitempty"`
	TimeoutMS     int             `json:"timeout_ms,omitempty"`
	Keywords      string          `json:"keywords,omitempty"`
}
```

在 `PluginBundleSync` 中新增 `ServerTools []PluginServerToolSync`，由 `buildConfigSnapshot` 自动聚合所有已启用插件的 `server_tools` 并随 `ConfigSnapshot` 同步到所有在线 Runner。**敏感配置、Secrets 与本机地址不下发到 Runner。**

### 4.3 工具挂载与可见性策略（已确认）

遵循**“插件会话直挂 + 普通会话延迟按需加载”**原则，在 [deferred_tools.go](../pkg/runner/deferred_tools.go) 的 `classifySessionTool` 中处理 `Category() == "plugin_server"` 的工具：

1. **直挂（`toolMountEager`）**：满足以下任一条件时直接注入本会话工具列表，无需额外 `tool_search` 轮次：
   - 当前会话的 `SourcePluginID == tool.PluginID`（即该插件创建的托管/定时会话）；
   - 当前会话选用的 `AgentProfile.ToolsAllow` 显式包含该工具名或通配符 `plugin__<plugin_id>__*`。
2. **延迟按需加载（`toolMountDeferred`）**：所有其他普通主会话默认将其归入 `tool_search` 目录（按插件聚合为一行紧凑摘要，附带 `keywords`），日常写代码会话**零额外工具 Schema Token 占用**，但用户随时可在任意对话里自然唤起使用。
3. **只读子代理过滤（`toolMountOmit`）**：`explore` / `reviewer` / `researcher` 等只读子代理默认隐藏 `ReadOnly == false` 的写工具，仅允许只读查询类 `server_tools` 按需加载。

### 4.4 跨 Runner 执行与双层门控链路

新增两类双向 WS 帧（[frames.go](../pkg/protocol/frames.go)）：
- `TypePluginToolExec = "plugin.tool_exec"`（Runner → Server RPC）
- `TypePluginToolResult = "plugin.tool_result"`（Server → Runner Reply）

```go
type PluginToolExecPayload struct {
	PluginID      string          `json:"plugin_id"`
	ToolName      string          `json:"tool_name"`
	CanonicalName string          `json:"canonical_name"`
	SessionID     string          `json:"session_id"`
	ExternalKey   string          `json:"external_key,omitempty"`
	RunnerID      string          `json:"runner_id"`
	WorkspacePath string          `json:"workspace_path,omitempty"`
	Arguments     json.RawMessage `json:"arguments"`
	TimeoutMS     int             `json:"timeout_ms,omitempty"`
}

type PluginToolResultPayload struct {
	Output  string `json:"output"`
	IsError bool   `json:"is_error,omitempty"`
}
```

完整执行时序：
1. **Runner 侧第一道门控（原生审批）**：LLM 发出 `tool_call` 后，Runner 侧的代理工具实现 `tools.Tool` 接口并返回 `IsReadOnly() = spec.ReadOnly`。在 `interactive` 模式下，`ReadOnly == false` 的写操作自动触发 Nex 原生审批卡片（支持桌面端/Web/移动端及 `im.channel` 跨端审批）；`ReadOnly == true` 的读历史/写草稿操作静默放行。
2. **Runner → Server RPC**：审批通过后，Runner 通过 `CallServerRPC` 发送 `plugin.tool_exec`（超时取 `spec.TimeoutMS`，默认 30s，最大 120s，跟随 `ctx` 取消）。
3. **Server 侧校验与执行（第二道权威门控）**：Server 确认插件已启用且工具已在 Manifest 声明，调用 `onToolCall(toolName, args, callCtx)`：
   ```ts
   // callCtx 由 Server 可信注入（不可被模型参数伪造）
   interface ServerToolCallContext {
     session_id: string;
     source_plugin_id: string;
     external_key: string;
     runner_id: string;
     workspace_path: string;
   }
   ```
   插件在 `onToolCall` 内按 `external_key` 强制校验托管档位（如仅草稿模式拒绝发送工具并提示模型改用草稿工具）、全局急停开关和防死循环熔断计数，再访问本机回环接口或外部 API。
4. **结果回传与截断**：Server 返回 `PluginToolResultPayload`（单次输出默认限制 256 KB，超长截断并提示分页参数）。涉及媒体/附件下载时沿用 `channel_media` 落盘模式（[channel_runtime.go](../pkg/appplugin/channel_runtime.go)），不把大二进制数据复制进 Goja 堆内存。

> **离线与容错**：当 Runner 处于离线或 Server 正在重启导致 RPC 不可达时，立即返回明确的 `IsError: true` 工具错误（不静默重试副作用写操作），避免重复发送。

---

## 5. 会话编排 API（`nex.sessions.*`）与静默上下文同步

### 5.1 存储模型扩展（`pkg/store`）

同步迁移 `main.db` 与 `archive.db` 的 `sessions` 表（[schema.go](../pkg/store/schema.go)、[entities.go](../pkg/store/entities.go)），并在迁移测试中覆盖旧库升级：

```sql
ALTER TABLE sessions ADD COLUMN source_plugin_id   TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN external_key       TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN sidebar_visibility TEXT NOT NULL DEFAULT 'default';

CREATE UNIQUE INDEX IF NOT EXISTS idx_sessions_plugin_extkey
    ON sessions(source_plugin_id, external_key)
    WHERE source_plugin_id != '' AND external_key != '';
```

新增 Server 侧待投递外部上下文表 `session_pending_context`（`main.db`）：

```sql
CREATE TABLE IF NOT EXISTS session_pending_context (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id       TEXT NOT NULL,
    source_plugin_id TEXT NOT NULL,
    sender           TEXT NOT NULL DEFAULT '',
    content          TEXT NOT NULL,
    created_at       INTEGER NOT NULL,
    consumed_at      INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_pending_ctx_session
    ON session_pending_context(session_id, consumed_at, id);
```

### 5.2 `nex.sessions.*` 脚本 API（需 `sessions:drive` 权限）

所有操作默认施加**插件归属隔离**：除显式只读校验外，插件只能操作 `source_plugin_id == nex.pluginId` 的会话。

| API | 参数与行为 |
| :--- | :--- |
| `nex.sessions.findOrCreate(opts)` | 按 `(pluginId, externalKey)` 原子查找或创建 1:1 会话。支持传入：`externalKey`、`title`、`runnerId`、`workspacePath`、`providerId`、`modelId`、`thinkingEffort`、`permissionMode`、`agentProfile`、`sidebarVisibility`（默认 `"attention_only"`）。返回会话记录对象（含 `id`、`created`） |
| `nex.sessions.get(sessionId)` | 读取本插件名下会话的元数据与实时状态（`status`、`runner_id`、`workspace_path`、`model_id`、`pending_ui_prompt`、`pending_approval`） |
| `nex.sessions.list(filter?)` | 列出本插件名下的全部会话（支持 `externalKeyPrefix`、`status`、`limit`） |
| `nex.sessions.update(sessionId, patch)` | 动态更新已有会话的 `title`、`runnerId`、`workspacePath`、`providerId`、`modelId`、`thinkingEffort`、`permissionMode`、`agentProfile`、`sidebarVisibility`，并广播 `session.updated` |
| `nex.sessions.sendPrompt(sessionId, req)` | 驱动一轮推理。支持：`text`、`images`（通过 `media_id` 引用已落盘图片）、`busyPolicy`（`"queue"` 默认 / `"steer"` / `"skip"`）、可选单轮覆盖参数。返回 `{ ok, status: "dispatched" \| "queued" \| "steered" \| "skipped", queue_depth? }` |
| `nex.sessions.appendContext(sessionId, entry)` | **静默同步上下文，不触发 LLM 推理**（详见 §5.3）。支持：`sender`、`text`、`timestamp` |
| `nex.sessions.abort(sessionId)` | 复用 `AbortSessionHeadless` 中止当前运行中的轮次，并可选择清空该会话的待执行队列 |

### 5.3 `appendContext` 的多 Runner 与 ACP 一致性设计

由于 Runner 恢复历史优先读取本地 SQLite 的 `PromptHistory`（[history.go](../pkg/runner/history.go)），且 ACP 会话由外部 Agent 进程管理自身上下文，**单写 Server 事件库无法保证目标 Runner 或 ACP Agent 在下一轮看到外部同步消息**。

因此 `appendContext` 采用**双轨持久化 + 下轮自动前置注入**：
1. **即时 UI 可见**：立即向 Server 会话事件流写入一条类型为 `external_context_sync` 的持久化事件（客户端以低视觉干扰的灰底上下文条渲染，完整保留时间线，但不触发推理、不改变 `idle` 状态）。
2. **可靠送达模型**：同步向 `session_pending_context` 写入记录；当该会话下一次通过 `sendPrompt`（或用户在 Nex UI 亲自发消息、或定向 Cron 触发）执行时，Server 在派发 `PromptPayload` 前自动捞取所有 `consumed_at == 0` 的待投递上下文，按时间顺序格式化为 `<external_context_sync>` 前缀拼入本轮 Prompt，派发成功后在事务中标记 `consumed_at`（失败则保留供重试）。

该方案具备三大优势：
- 目标 Runner 当时离线也能 100% 补齐上下文；
- 原生模型 Runner 与外部 ACP Agent 行为完全一致；
- 即使会话在中途切换了 Runner 或模型，外部上下文依然连贯。

### 5.4 忙碌排队（`busyPolicy`）与事件回流（`onSessionEvent`）

- **Server 侧每会话 FIFO 队列**：当 `busyPolicy == "queue"` 且目标会话处于 `running`（或正等待 `pendingUIPrompt` / `pendingApproval`）时，新入站批次进入内存/轻量队列（每会话上限默认 16 条，超出返回明确错误防止无限积压）；当订阅到该会话的 `turn_end` 且无阻塞交互时，Server 自动出队并合并连续积压批次触发下一轮。
- **生命周期回调 `onSessionEvent(ev)`**：插件可导出 `onSessionEvent(ev)`，Server 仅推送属于该插件名下会话的关键离散事件（**不推送 token 级流式 delta，避免热路径进 Goja**）：
  - `turn_end`（含是否错误、最终文本摘要）
  - `ui_prompt_requested` / `ui_prompt_resolved`
  - `approval_requested` / `approval_resolved`
  - `session_error`
  插件借此更新收件箱角标，或在出现提问/审批时调用 `nex.notify(...)` 经 `notify.channel` 推送提醒。

---

## 6. 两层定时自动化（`onCron` 轻量预检 + 原生 `nex.cron.*`）

针对“定时获取外部对话历史、分析汇总并写草稿或发回”这类场景，同时提供两层互补能力：

### 6.1 第一层：Server 侧轻量定时回调（`onCron`，零 Token 预检）

- 在 Server 侧复用 `robfig/cron/v3` 驱动已启用插件的 `cron_triggers`（以及插件运行时通过 `nex.cron.upsertLocal(...)` 注册的轻量定时项）；
- 到点触发插件导出的 `onCron(jobKey, payload)`：
  - 插件可直接调本地或外部 HTTP 接口拉取自上次游标以来的增量历史（耗时 `< 5ms`、**0 Token 消耗**）；
  - 若无新内容或未命中规则，直接返回；
  - 若发现待跟进/待汇总内容，再按配置调用 `nex.sessions.findOrCreate` + `nex.sessions.sendPrompt` 唤醒指定 Runner / Workspace / Model 执行推理。

### 6.2 第二层：原生 Cron 扩展与定向续跑（`nex.cron.*`）

扩展 `cron_jobs` 表与 `store.CronJobRecord`（[schema.go](../pkg/store/schema.go)、[registries.go](../pkg/store/registries.go)）：

```sql
ALTER TABLE cron_jobs ADD COLUMN source_plugin_id   TEXT NOT NULL DEFAULT '';
ALTER TABLE cron_jobs ADD COLUMN target_session_id  TEXT NOT NULL DEFAULT '';
ALTER TABLE cron_jobs ADD COLUMN agent_profile_slug TEXT NOT NULL DEFAULT '';
```

行为约定：
1. **独立汇总模式（`target_session_id == ""`）**：沿用现有 [cron.go](../pkg/harness/scheduler/cron.go) 逻辑，每次生成 `sess_cron_<jobID>_<unixNano>`，在指定 `runner_id` / `workspace_path` / `model_id` / `agent_profile_slug` 下执行（如跨多会话日报/周报汇总）。
2. **定向续跑模式（`target_session_id != ""`）**：
   - `BuildPromptForCron` 使用 `SessionID: job.TargetSessionID`；
   - `ExecuteCronPrompt`（[wiring.go](../pkg/runner/wiring.go)）若检测到目标会话当前正忙，不直接并发冲突，而是尊重会话忙碌队列顺序投递；
   - 若 Cron 任务的 `workspace_path` / `provider_id` / `model_id` 留空，自动继承目标会话当前配置。
3. **插件 API（需 `cron:manage` 权限）**：
   - `nex.cron.list()` / `nex.cron.upsert(job)` / `nex.cron.delete(jobId)` / `nex.cron.runNow(jobId)`；
   - 强制校验并写入 `job.SourcePluginID = nex.pluginId`，禁止读写或删除其他插件及用户手工创建的 Cron 任务；变更后自动触发 `BroadcastConfigSync` 同步至对应 Runner。

---

## 7. 宿主元数据、前端 UI 桥接与侧边栏 UX

### 7.1 宿主只读元数据 API（需 `host:metadata` 权限）

暴露给插件后端 `nex.host.*`（插件 UI 通过现有 `/api/v1/app-plugins/{id}/rpc` 按需查询，无需向 iframe 开放整套 Server 管理 API）：

| API | 返回内容（严格脱敏，不含任何密钥） |
| :--- | :--- |
| `nex.host.listRunners()` | `id`、`name`、`status`、`os`、`arch`、`workspace_default`、`known_repos`、`delegation_policy` |
| `nex.host.listModels()` | 已启用 Provider/Model 列表（`provider_id`、`model_id`、`display_name`、`supports_vision`、`supports_reasoning`）及各 Runner 可用的 `acp:<agent>` 清单 |
| `nex.host.listProfiles()` | 已配置的 `AgentProfile` 列表（`slug`、`display_name`、`description`、`model_ref`、`thinking_effort`） |
| `nex.host.browseDirs(runnerId, path?)` | 复用 Server 现有的 `fs_browse_dirs` RPC，返回目标 Runner 上可供选择的工作区子目录列表 |

### 7.2 前端 iframe 桥接扩展（`PluginHostFrame.tsx`）

在 [PluginHostFrame.tsx](../clients/web/src/features/PluginHostFrame.tsx) 新增一个受权限门控的前端方法：

- **`session.open`**（需 `ui:navigate` 或 `sessions:drive` 权限）：
  - 入参：`{ sessionId: string }`；
  - 行为：校验 `sessionId` 存在且可访问后，切换主工作区选中该会话；若当前插件运行在 `rail` 抽屉槽位则自动平滑收起或切回会话视图，让用户一眼看到完整对话流、草稿说明、审批卡片或 `ask_user_question` 交互卡。

### 7.3 侧边栏防刷屏策略（`sidebar_visibility`，已确认）

在 [ProjectSidebar.tsx](../clients/web/src/features/ProjectSidebar.tsx) 中将现有 `isHiddenCronSession` 升级为通用 `isHiddenManagedSession(s)`：

```ts
const isHiddenManagedSession = (s: SessionRecord): boolean => {
  const st = streams[s.id];
  const running = st ? st.running : s.status === 'running';
  const hasBlocker = Boolean(st?.pendingUIPrompt || st?.pendingApproval);

  if (s.sidebar_visibility === 'hidden') {
    return s.id !== activeSessionId;
  }
  if (s.sidebar_visibility === 'attention_only') {
    return s.id !== activeSessionId && !running && !hasBlocker;
  }
  // 向后兼容原有 Cron 会话折叠规则
  return s.id.startsWith('sess_cron_') && s.id !== activeSessionId && !running && !hasBlocker;
};
```

交互效果：
- 插件通过 `nex.sessions.findOrCreate` 创建的 1:1 托管会话默认 `sidebar_visibility = "attention_only"`；
- 平时几十上百条空闲托管会话不会淹没主侧边栏，统一在插件自己的收件箱面板查看；
- 只要某条托管会话正在运行、抛出了 `ask_user_question` 提问或工具审批卡片，主侧边栏和对应 Runner Tab 会立即浮现并点亮注意徽章，同时可联动 `notify.channel` 推送提醒；
- 处理完成后回到空闲态自动退回插件面板收纳；用户也可以随时在单条会话配置中改为 `"default"` 常驻主侧边栏。

> **i18n 与样式规范**：所有新增的权限文案、侧边栏标识、外部上下文同步条和设置说明必须同时添加到 `clients/web/src/i18n/locales/en-US.ts` 与 `zh-CN.ts`（100% key 与占位符对齐），自定义 CSS 类使用 `nex-*` 前缀。

---

## 8. 安全模型与资源护栏

### 8.1 纵深防御（应对不可信外部入站消息）

1. **输入隔离**：由插件在拼装 `sendPrompt` 文本时，将所有外部入站文本包裹在明确的数据边界（如 `<untrusted_inbound_messages>`）内，并与用户的系统规则分离。
2. **能力隔离**：托管会话强烈建议绑定专用的受限 `AgentProfile`（利用 `ToolsAllow` 仅开启当前插件的 `server_tools`、`ask_user_question` 及按需只读工具，关闭 `bash` / `write` / `edit`）。
3. **动作门控**：
   - 第一层（Runner）：`server_tools` 中带对外副作用的工具标注 `read_only: false`，在 `interactive` 模式下必须经用户显式审批；
   - 第二层（Server）：插件在 `onToolCall` 中基于 `callCtx.external_key`（由 Server 可信注入、LLM 无法伪造）做最终策略判决（L0 观察 / L1 仅草稿 / L2 审批发 / L3 规则内自动发）、全局急停与连续自动回复熔断。
4. **租户/插件隔离**：插件 A 无法读写插件 B 的会话、Cron 任务、防抖定时器、KV 或 Secrets。

### 8.2 资源与内存上限

| 维度 | 护栏默认值 / 上限 |
| :--- | :--- |
| 单次 Goja 回调超时 | 30s（`onToolCall` 可按工具 `timeout_ms` 上浮至最大 120s） |
| 活跃防抖定时器数量 | 每插件默认 256 个，硬上限 2048 个 |
| 单会话忙碌队列长度 | 默认 16 条，超限拒收并返回错误 |
| `server_tools` 单次输出 | 上限 256 KB，超长截断并标注提示 |
| 媒体下载 | 走 Host 流式落盘（上限 15 MB/文件），不进入 JS VM 内存 |

---

## 9. 分阶段实施路线与验证计划

### Phase 1：存储模型、会话编排与侧边栏收纳
- **范围**：
  - `pkg/store`：`sessions`（`main.db` + `archive.db`）新增 `source_plugin_id`、`external_key`、`sidebar_visibility` 及部分唯一索引；新增 `session_pending_context` 表及 CRUD；
  - `pkg/appplugin` + `pkg/server`：新增 `sessions:drive` 权限与 `nex.sessions.*`（含 `busyPolicy` 队列、`appendContext` 双轨投递与 `onSessionEvent` 离散回调）；
  - `clients/web`：`ProjectSidebar.tsx` 支持 `sidebar_visibility`（`attention_only` / `hidden` / `default`），对话时间线渲染 `external_context_sync` 上下文同步条；补齐中英 i18n。
- **验证**：`main.db` & `archive.db` 存量升级迁移测试；`findOrCreate` 并发幂等测试；`appendContext` 离线 Runner 滞后补送测试；`busyPolicy` 排队/转向测试；前端 `vitest` 侧边栏显隐与 i18n 校验。

### Phase 2：Server 侧托管工具（`server_tools`）与跨 Runner RPC
- **范围**：
  - `pkg/appplugin/manifest.go` & `pkg/protocol/frames.go`：新增 `ServerToolManifest`、`PluginServerToolSync`、`plugin.tool_exec` / `plugin.tool_result` 帧；
  - `pkg/server`：聚合 `ConfigSnapshot.PluginBundles[].ServerTools`，处理 Runner 来的 `plugin.tool_exec` 并附带可信 `callCtx` 调用 `onToolCall`；
  - `pkg/runner`：将 `PluginBundleSync.ServerTools` 注册为远程代理 `tools.Tool`，在 `deferred_tools.go` 实现“插件会话直挂 + 普通会话延迟按需加载 + 只读子代理过滤”，复用 Runner 原生审批流。
- **验证**：真实多 Runner（httptest Server + 2 个 Runner）跨机调用 `server_tools` E2E 测试；`read_only: false` 审批拦截测试；普通会话延迟发现（`tool_search`）vs 插件会话直挂测试；工具超时/断连错误分支测试。

### Phase 3：通用事件传输、防抖定时器与两层 Cron
- **范围**：
  - `pkg/appplugin`：通用 `EventTriggerHub`（`websocket` / `sse` / `http_poll` / `webhook`）与 `nex.timers.debounce` / `cancel`；`POST /api/v1/app-plugins/{id}/webhook` 路由与鉴权豁免；
  - `pkg/store` & `pkg/harness/scheduler` & `pkg/runner`：`CronJobRecord` 增加 `source_plugin_id`、`target_session_id`、`agent_profile_slug`；`BuildPromptForCron` 与 `ExecuteCronPrompt` 支持定向续跑已有会话；
  - `pkg/server` & `pkg/appplugin`：Server 侧 `onCron` 轻量调度器与 `nex.cron.*`（严格按 `source_plugin_id` 隔离）及 `nex.notify(...)`（`notify:dispatch`）。
- **验证**：WS/SSE 断线重连与连接指纹热重载测试；防抖合并与并发刷新测试；定向 `target_session_id` Cron 与实时消息并发排队测试；跨插件 Cron 越权拒绝对照测试。

### Phase 4：宿主元数据与前端桥接完善
- **范围**：
  - `pkg/appplugin` & `pkg/server`：`host:metadata` 权限与 `nex.host.{listRunners, listModels, listProfiles, browseDirs}`；
  - `clients/web`：`PluginHostFrame.tsx` 新增 `session.open`（`ui:navigate` 门控）；Settings Plugins 页面展示新增权限与 `server_tools` / `trigger.event` 能力徽章。
- **验证**：元数据脱敏测试（确保不泄露任何 API Key / Secret）；前端 `PluginHostFrame` 权限拦截与跳转单测；`go test ./...`、`npm --prefix clients/web test` 与 `npm --prefix clients/web run build` 全量通过。

---

## 10. 参考蓝图：外部对话托管插件如何组合这 5 块原语

以下示意一个完全独立的外部 `.nexapp` 插件（纯 TS，仅 `server.ts` + `ui/`，无需 `runner.ts`）如何零样板代码落地完整的 1:1 对话托管与定时汇总能力：

```text
local-chat-delegate.nexapp/
├── manifest.json   # provides: ["trigger.event", "agent.tool", "trigger.cron", "ui.slot"]
├── server.ts       # 1. onWSMessage: 过滤入站事件
│                   #    - 本人手动发送事件 → nex.sessions.appendContext() + 写入冷却期
│                   #    - 外部联系人消息   → 写入缓冲区 + nex.timers.debounce(chatId, 5000)
│                   # 2. onTimer: 合并气泡 → 按三层继承解析 Runner/Workspace/Model/规则
│                   #    → nex.sessions.findOrCreate({ externalKey: chatId, ... })
│                   #    → nex.sessions.sendPrompt(sid, { text: fencedBatch, busyPolicy: "queue" })
│                   # 3. onToolCall: 执行 get_history / set_draft / send_message
│                   #    → 强校验 L0~L3 档位、全局急停、防死循环熔断 → 调用本地回环接口
│                   # 4. onCron: 定时零 Token 拉取增量历史 → 有内容才唤醒定向或汇总会话
│                   # 5. onSessionEvent: 捕获 ui_prompt_requested / approval_requested
│                   #    → 刷新收件箱角标 + nex.notify() 推送提醒
└── ui/             # Rail / Workbench Tab 微应用：
                    #   - 托管收件箱（档位/草稿/待确认/冷却状态，点击调 session.open）
                    #   - 规则与执行环境（调 nex.host.* 选择全局默认及单会话 Runner/目录/模型）
                    #   - 定时任务面板（管理轻量预检与定向/汇总原生 Cron）
```
