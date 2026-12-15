# 24. 统一插件架构规范（Unified Plugin Architecture）：Provider、Workflow、Builtin 原生能力与扩展体系收口

- **状态**: Draft / Architecture & Implementation Spec
- **更新日期**: 2026-12-15
- **关联文档**:
  - [03-agent-and-plugin-spec.md](./03-agent-and-plugin-spec.md)
  - [10-browser-use-spec.md](./10-browser-use-spec.md)
  - [15-credentials-and-env-spec.md](./15-credentials-and-env-spec.md)
  - [19-webrtc-display-and-computer-use-spec.md](./19-webrtc-display-and-computer-use-spec.md)
  - [22-notes-and-app-plugins-spec.md](./22-notes-and-app-plugins-spec.md)
  - [23-acp-agents-spec.md](./23-acp-agents-spec.md)

---

## 1. 愿景与设计原则（为什么统一）

### 1.1 现状盘点

当前 Nex-v3 存在多套彼此独立的扩展与能力装配机制：

| 模块 | 当前包路径 / 存储实体 | 现状特征 |
| :--- | :--- | :--- |
| **Nex App Plugin（微应用 / 渠道 / 同步）** | `pkg/appplugin`、`store.AppPluginRecord`、`/api/v1/app-plugins` | 有完整的 `.nexapp` 包格式、`manifest.json`、权限模型、`settings_schema`、加密 `secrets`、Goja 后端及 `ui` iframe 槽位，但仅运行于 Server 侧。 |
| **Runner Session 扩展** | `pkg/extension`、`store.PluginRecord`、`ConfigSnapshot.Plugins` | 通过 esbuild + Goja 在 Runner 侧注册 `Tool`、`SlashCommand` 与生命周期 Hooks，独立存储与同步。 |
| **Workflow 编排** | `pkg/harness/workflow`、`store.WorkflowRecord`、`ConfigSnapshot.Workflows` | 支持 `prompt`（Markdown）与 `code`（Goja）两种形式及多层发现，但缺少与配套 Skill、Command、Trigger、UI 面板的统一打包分发能力。 |
| **模型 Provider 配置** | `pkg/ai`、`store.ProviderRecord`、`ConfigSnapshot.Providers` | 收敛了 `openai_chat`、`openai_responses`、`anthropic` 三种原生协议，但各厂家 Host、Key/OAuth、模型列表、自定义 Header 与代理规则硬编码或手工表单录入，无法以插件包分发。 |
| **重原生工具能力（Browser / Computer）** | `pkg/harness/browser`、`pkg/harness/computer`、`pkg/harness/display` | 在 `pkg/runner/execute.go` 中按 `BrowserSettings` / `ComputerSettings` 硬编码注入 `SessionTool` / `NewDisplayTool` 与 `prompts.BrowserSystemGuidance` / `prompts.ComputerSystemGuidance`，未走统一插件注册、权限与按需装配体系。 |

### 1.2 核心收口原则

1. **一份 Manifest 管全栈（规范与运行时解耦）**：以 `.nexapp` 的 `manifest.json` 升级为统一插件包规范，用 `runtime` 区分运行载体（`declarative` / `js` / `builtin` / `sidecar`），用 `targets` 声明生效域（`server` / `runner` / `ui`），用 `provides` 声明贡献的能力点。
2. **按需装配、零上下文污染**：未启用的插件（包含内置 `browser-use` 与 `computer-use`）不得向 Agent 会话上下文注入任何 Tool 定义或 System Prompt 段落，减少 Token 开销与模型决策干扰。
3. **热路径不进 JS 沙箱**：
   - AI 流式传输（HTTP/SSE、超时探测、多模态与 Prompt Cache）全程保留在 Go 原生 `pkg/ai`，插件只负责配置解析、动态鉴权/OAuth 换票与路由参数计算；
   - Browser CDP/Screencast 与 Computer OS 驱动/WebRTC 实时流继续由 Go 原生实现（或未来独立的 `sidecar` 进程）承担。
4. **向后兼容、平滑桥接**：现有手工创建的 `store.ProviderRecord`、`store.WorkflowRecord`、`store.PluginRecord`，以及 `BrowserSettings` / `DisplaySettings` / `ComputerSettings` 保持完全兼容，不破坏存量数据库与现有 API 契约。

---

## 2. 统一 Manifest 规范（`pkg/appplugin/manifest.go` 演进）

### 2.1 Manifest JSON Schema 示例

```json
{
  "id": "openrouter-preset",
  "name": "OpenRouter Provider",
  "version": "1.0.0",
  "description": "Preconfigured OpenRouter models, headers, and proxy routing.",
  "runtime": "declarative",
  "targets": ["server", "runner", "ui"],
  "provides": ["ai.provider"],
  "permissions": ["ai:provider", "http:openrouter.ai", "secrets"],
  "backend": "dist/server.js",
  "runner_entry": "dist/runner.js",
  "provider": {
    "driver": "openai_chat",
    "base_url": "https://openrouter.ai/api/v1",
    "auth_mode": "api_key",
    "proxy_mode": "direct",
    "default_headers": {
      "HTTP-Referer": "https://nex.local",
      "X-Title": "Nex"
    },
    "models": [
      {
        "id": "anthropic/claude-sonnet-4",
        "display_name": "Claude Sonnet 4 (OpenRouter)",
        "context_window": 200000,
        "max_output_tokens": 16384,
        "supports_vision": true,
        "supports_tools": true,
        "supports_reasoning": true
      }
    ]
  },
  "settings_schema": [
    { "key": "api_key", "label": "API Key", "type": "password", "required": true },
    { "key": "proxy_url", "label": "HTTP/SOCKS5 Proxy", "type": "text", "placeholder": "http://127.0.0.1:7890" }
  ]
}
```

### 2.2 Go 结构体扩展设计

在 `pkg/appplugin/manifest.go` 的 `Manifest` 上做向后兼容扩展：

```go
type Manifest struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Version        string            `json:"version"`
	Description    string            `json:"description,omitempty"`
	Icon           string            `json:"icon,omitempty"`
	Runtime        string            `json:"runtime,omitempty"`      // "declarative" | "js" (default) | "builtin" | "sidecar"
	Targets        []string          `json:"targets,omitempty"`      // "server" | "runner" | "ui"
	Backend        string            `json:"backend,omitempty"`      // Server 侧 Goja 入口
	RunnerEntry    string            `json:"runner_entry,omitempty"` // Runner 侧 JS/TS 扩展入口（供 pkg/extension 编译/执行）
	UI             *UIManifest       `json:"ui,omitempty"`
	Provides       []string          `json:"provides,omitempty"`
	Permissions    []string          `json:"permissions,omitempty"`
	SettingsSchema []SettingField    `json:"settings_schema,omitempty"`
	Actions        []PluginAction    `json:"actions,omitempty"`

	// 能力专属声明块（按 provides 按需校验）
	Provider  *ProviderManifest  `json:"provider,omitempty"`
	Workflows []WorkflowManifest `json:"workflows,omitempty"`
	Skills    []SkillManifest    `json:"skills,omitempty"`
	Stream    *StreamManifest    `json:"stream,omitempty"`
	Sidecar   *SidecarManifest   `json:"sidecar,omitempty"`
}
```

#### 运行时模式（`runtime`）

| `runtime` | 含义与适用场景 | 是否要求 `backend` |
| :--- | :--- | :--- |
| `declarative` | 纯 JSON/Markdown 声明，零脚本执行（如标准 Provider 预设、纯 Prompt Workflow、Skill 打包）。 | 否 |
| `js`（默认） | Goja JS 沙箱执行（Server 侧 `backend` 跑于 `pkg/appplugin`；Runner 侧 `runner_entry` 跑于 `pkg/extension`），向后兼容现有 `.nexapp`。 | 若含 `targets: ["server"]` 动态能力则要求 |
| `builtin` | 编译内置于 Nex 二进制的 Go 原生能力（如 `browser-use`、`computer-use`），通过插件表统一注册、启停、配置与权限管理。 | 否 |
| `sidecar` | 独立外部进程（通过 MCP / Unix Socket / stdio JSON-RPC 通信），为重型第三方原生插件预留。 | 否（使用 `sidecar` 块） |

#### 生效域（`targets`）

- `server`：在 `nex-server` 侧加载（Provider 鉴权与路由托管、IM/通知渠道、Vault 同步、Cron 调度）。
- `runner`：通过 `ConfigSnapshot` 同步到目标 Runner 并在 Runner 侧生效（`runner_entry` 工具/Hook/命令、`builtin` 工具、`workflow`、`skills`）。
- `ui`：在 Web / Desktop / Mobile 客户端渲染（`settings_schema` 表单、`rail`/`workbench_tab` iframe、产物渲染器、实时媒体流槽位）。
- **默认值推断**：若旧插件未显式填写 `targets`，当声明 `backend` 或 `provides` 含 `notify.channel` / `sync.provider` / `ai.provider` 时默认包含 `server`；当声明 `runner_entry` / `workflows` / `skills` 时默认包含 `runner`；当声明 `ui` 或 `settings_schema` 时默认包含 `ui`。

#### 统一能力标识符（`provides`）

| 能力域 | `provides` 标识 | 说明 |
| :--- | :--- | :--- |
| **基础设施层** | `ai.provider`、`sync.provider`、`memory.backend`、`telemetry.exporter` | 模型接入、数据同步、长期记忆后端、可观测性导出 |
| **Agent 能力层** | `agent.tool`、`agent.hook`、`agent.skill`、`agent.command`、`agent.acp` | 工具注入、生命周期拦截、Skill 资产、`/` 命令、外部 ACP Agent 适配 |
| **编排与入口层** | `workflow`、`im.channel`、`notify.channel`、`trigger` | 多步骤工作流、双向 IM 机器人、单向通知渠道、定时/事件触发器 |
| **交互与媒体层** | `ui.slot`、`ui.renderer`、`ui.stream` | 工作台侧边栏/标签页微应用、产物自定义渲染器、实时画面流 + Handoff 接管 |

#### 权限模型（`permissions`）扩展

在现有 `http:*`、`fs:scope:*`、`secrets`、`kv`、`scheduler` 基础上，新增：

- `ai:provider`：允许向系统注册模型 Provider 与模型目录；
- `workflow:run`：允许注入可执行的 Workflow（`code` 类型需额外显式呈现脚本执行风险）；
- `tool:register`：允许向 Agent 上下文注入自定义工具；
- `tool:intercept`：允许挂载 `OnToolCallHook` / `OnToolResultHook` / `OnSystemPromptHook` / `OnContextBuildHook`；
- `os:browser`：允许启动/附着浏览器实例并采集网页内容与截图；
- `os:computer`、`os:screen`、`os:accessibility`：允许桌面屏幕采集、WebRTC 推流及系统键鼠注入；
- `sidecar:exec`：允许启动外部 Sidecar 进程（默认需管理员显式确认）。

**权限校验与 UI 告知规则**：安装或启用插件时，Server 与 Settings UI 必须展示清单请求的 `permissions` 列表；运行时所有 `ctx.*` 宿主机原语（HTTP、KV、Secrets、FS、OAuth）必须在执行前做 `Manifest.HasPermission(...)` 断言；涉及高敏感权限（`os:*`、`tool:intercept`、`sidecar:exec`）的第三方插件在 UI 卡片上标注权限徽章。

---

## 3. 核心能力 1：模型配置插件（`provides: ["ai.provider"]`）

### 3.1 协议复用边界

`pkg/ai` 已收敛三种原生协议驱动：
- `openai_chat`（`ai.DriverOpenAIChat`）
- `openai_responses`（`ai.DriverOpenAIResponses`）
- `anthropic`（`ai.DriverAnthropic`）

所有模型配置插件均基于上述三种底层协议之一工作，**禁止插件在 JS 沙箱内自行解析或重发 SSE 流**，从而保证：
1. 完整复用 `pkg/ai` 的流式事件（`StreamEvent`）、活跃心跳检测（`stream_liveness_test.go`）、Prompt Cache、Thinking/Effort 映射与多模态编码；
2. 密钥始终托管于 Server 加密存储（`secrets`），不以明文形式暴露给浏览器前端。

### 3.2 `ProviderManifest` 结构与两种工作模式

```go
type ProviderManifest struct {
	Driver         ai.Driver         `json:"driver"`                    // "openai_chat" | "openai_responses" | "anthropic"
	BaseURL        string            `json:"base_url,omitempty"`        // 预设接口 Host，可被 settings.base_url 覆盖
	DefaultHeaders map[string]string `json:"default_headers,omitempty"` // 固定附加请求头
	ProxyURL       string            `json:"proxy_url,omitempty"`       // HTTP / HTTPS / SOCKS5 代理地址
	ProxyMode      string            `json:"proxy_mode,omitempty"`      // "direct" (default) | "server_proxy"
	AuthMode       string            `json:"auth_mode,omitempty"`       // "api_key" | "oauth" | "custom" | "none"
	OAuth          *OAuthManifest    `json:"oauth,omitempty"`           // 可选声明式 OAuth2 / Device Flow 配置
	Models         []ai.ModelMeta    `json:"models,omitempty"`          // 静态预置模型列表
}
```

#### 模式 A：纯声明式 Preset（`runtime: "declarative"`）

适合 DeepSeek、OpenRouter、硅基流动、Ollama、企业内部网关等兼容三类协议之一的厂家：
- 插件包内仅需 `manifest.json`，声明 `driver`、`base_url`、`default_headers`、`proxy_url`、`proxy_mode`、`auth_mode` 与 `models` 列表；
- 配合 `settings_schema` 向用户暴露可覆盖项（如 `api_key`、`base_url`、`proxy_url`、`region`）；
- 安装即用，零 JS 运行时开销。

#### 模式 B：动态脚本模式（`runtime: "js"`）

适合需要 OAuth 换票、企业 SSO/HMAC 签名、动态模型目录或按模型路由不同 Endpoint/代理的场景。插件后端脚本（`backend`）可导出以下标准钩子：

| 钩子函数 | 签名与返回值 | 职责 |
| :--- | :--- | :--- |
| `resolveRequest` | `(ctx, { model, settings, secrets }) -> { driver, base_url, api_key, headers, proxy_url, model_id }` | 每次需要解析/刷新上游请求配置时调用，支持按模型分流、动态签名 Header、注入最新 OAuth `access_token`。 |
| `listModels` | `(ctx, { settings, secrets }) -> ModelMeta[]` | 拉取上游 `/models` 并映射为标准 `ai.ModelMeta`（上下文窗口、多模态、reasoning 等）。 |
| `oauthStart` | `(ctx) -> { auth_url, state, user_code?, verification_uri?, expires_in? }` | 启动 OAuth2 Authorization Code 或 Device Flow。 |
| `oauthCallback` | `(ctx, params) -> { ok, expires_at? }` | 校验回调 `code`/`state` 并交换 Token，将 `refresh_token` 写入 `ctx.secrets`，短期 `access_token` 存入 `ctx.kv`。 |
| `oauthRefresh` | `(ctx) -> { ok, access_token, expires_at? }` | 在 `access_token` 临近过期时自动刷新。 |
| `checkQuota` | `(ctx) -> { ok, summary, details? }` | 可选额度/余额查询，配合 `actions` 在 Settings UI 一键展示。 |

### 3.3 与现有 Provider / Model 体系及 `pkg/ai` 的集成

1. **命名空间与防冲突**：
   - 插件注册的 Provider 使用稳定 ID：`plugin:<plugin_id>`（单配置）或 `plugin:<plugin_id>:<profile>`（多实例）；
   - 明确保留 `acp:` 前缀给外部 ACP Agent（参考 `23-acp-agents-spec.md`），插件不得使用 `acp:` 命名空间。
2. **物化与下发链路（Server → `ConfigSnapshot` → Runner）**：
   - 扩展 `store.ProviderRecord` 与同步结构，增加：
     - `ExtraHeaders map[string]string`（`json:"extra_headers,omitempty"`）
     - `ProxyURL string`（`json:"proxy_url,omitempty"`）
     - `PluginID string`（`json:"plugin_id,omitempty"`）
   - Server 在 `buildConfigSnapshot` 时，遍历已启用且包含 `ai.provider` 能力的插件：
     - 声明式插件直接物化为 `store.ProviderRecord` 与 `[]ai.ModelMeta` 并入 `ConfigSnapshot.Providers` / `ConfigSnapshot.Models`；
     - 含动态签名或 OAuth 刷新逻辑的 JS 插件：若 `proxy_mode == "server_proxy"`，由 Server 代理端点在转发前实时调用 `resolveRequest` / `oauthRefresh` 注入鉴权头；若 `proxy_mode == "direct"`，由 Server 物化当前有效的短期凭证随 `ConfigSnapshot` 下发，并在刷新后触发 `BroadcastConfigSync()`。
3. **`pkg/ai` 传输增强**：
   - 在 `pkg/ai/openai_chat.go`、`pkg/ai/openai_responses.go`、`pkg/ai/anthropic.go` 的 HTTP 客户端构建逻辑中，支持读取请求级 `ExtraHeaders`（保留必要系统头不被恶意覆盖）与 `ProxyURL`（配置 `http.Transport{Proxy: http.ProxyURL(...)}` 或 SOCKS5 dialer，并做好连接池复用与安全校验）。

---

## 4. 核心能力 2：Workflow 插件分发（`provides: ["workflow"]`）

### 4.1 打包形态

一个 `.nexapp` 插件可以将流程定义与它所依赖的全部上下文资产打包为一个可安装单元：
- **流程定义（`workflows`）**：支持 `kind: "prompt"`（指向包内 `.md` 模板或内联 `body`）与 `kind: "code"`（指向包内 `.js`/`.ts` 编排脚本，运行于 `pkg/harness/workflow` 的 Goja `Runtime`），可声明 `thinking_effort`、`permission_mode`、`title`、`description`；
- **配套 Skills（`skills`）**：随工作流一同启用的只读/领域知识 Markdown；
- **配套 Slash Commands 与 Hooks（`runner_entry`）**：如自定义参数校验、工具输出格式化、`UIBridge.Prompt` 人工审批卡点；
- **可选触发器与交互面板（`scheduler` / `ui`）**：支持在 `rail` 或 `workbench_tab` 提供表单发起页、步骤进度条或报告预览视图。

```go
type WorkflowManifest struct {
	Name           string `json:"name"`
	Title          string `json:"title,omitempty"`
	Description    string `json:"description"`
	Kind           string `json:"kind"`                      // "prompt" | "code"
	Entry          string `json:"entry,omitempty"`           // 包内相对路径（.md / .js / .ts）
	Body           string `json:"body,omitempty"`            // 或直接内联（短模板）
	ThinkingEffort string `json:"thinking_effort,omitempty"`
	PermissionMode string `json:"permission_mode,omitempty"`
}

type SkillManifest struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Entry       string `json:"entry"` // 包内 .md 相对路径
}
```

### 4.2 命名冲突与发现优先级

扩展 `pkg/harness/workflow` 的 `Source` 枚举，新增 `SourcePlugin Source = "plugin"`，并增加 `PluginID string` 字段：

- **默认命令名**：注册为 `/<workflow.name>`；
- **冲突保留规则**：当多个插件或更高优先级层存在同名 Workflow 时，保留全限定别名 `/<plugin_id>:<workflow.name>`，确保用户始终可以显式调用；
- **覆盖优先级（由低到高）**：
  `builtin` < `plugin` < `global (~/.nex/workflows)` < `workspace (<workDir>/.nex/workflows)` < `server (store.WorkflowRecord)`。

### 4.3 同步、执行与 UI 集成

1. Server 在生成 `ConfigSnapshot` 时，把所有已启用且面向当前 Runner 生效的插件 Workflow（标记 `Source: "plugin"`、`PluginID`）聚合下发。
2. Runner 侧 `workflow.Discover(...)` 将插件 Workflow 与本地/Server Workflow 合并排序，执行时直接复用 `pkg/harness/workflow/runtime.go` 的模板变量替换与 Goja 编排能力；配套 `skills` 同步注入该 Runner 的可用 Skill 列表。
3. Web UI：
   - Settings → Plugins 卡片展示插件提供的 Workflows、Skills 数量与入口；
   - Chat 输入框 `/` 补全菜单对来自插件的 Workflow 展示来源插件徽章；
   - 带 `ui` 的 Workflow 插件可从右侧 Workbench 启动页或左侧 Rail 打开交互界面，并通过插件 `rpc` / `sendUserMessage` 驱动会话执行。

---

## 5. 核心能力 3：Browser Use 与 Computer Use 的 Builtin 原生插件化（`runtime: "builtin"`）

### 5.1 设计动机

当前 `pkg/runner/execute.go` 在构造 Session 工具链时，直接通过 `n.cfg.Browser.Enabled()`、`n.cfg.DisplayManager.Enabled()` 与 `n.cfg.Computer.Enabled()` 注入工具和 `prompts.BrowserSystemGuidance` / `prompts.ComputerSystemGuidance`。将其纳入统一插件体系后：
1. **统一启停与作用域**：用户在统一的插件中心管理内置原生能力，可按全局或特定 Runner（`allowed_runner_ids`）启用/关闭；
2. **零上下文污染**：禁用对应内置插件时，Runner 严格跳过该插件的工具注册与系统提示词段落，不向模型暴露任何无关工具；
3. **能力可替换与可扩展**：官方内置实现走 `runtime: "builtin"`，第三方未来可用 `runtime: "sidecar"` 或 `runtime: "js"` 注册等价的 `agent.tool` + `ui.stream`（如 `android-adb-use`、`playwright-remote`、`vnc-use`）。

### 5.2 `BuiltinPlugin` 注册接口

在 `pkg/appplugin`（及 Runner 侧适配层）定义内置插件注册表：

```go
type BuiltinDefinition struct {
	Manifest       Manifest
	DefaultEnabled bool
	DefaultConfig  map[string]any
}
```

首批注册两个核心 Builtin 插件：

| 插件 ID | `runtime` | `targets` | `provides` | `permissions` | 涵盖现有模块与工具 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `browser-use` | `builtin` | `["server", "runner", "ui"]` | `["agent.tool", "ui.stream"]` | `["os:browser"]` | `pkg/harness/browser`（`browser` 工具、`prompts.BrowserSystemGuidance`、Screencast 推流与 Handoff） |
| `computer-use` | `builtin` | `["server", "runner", "ui"]` | `["agent.tool", "ui.stream"]` | `["os:computer", "os:screen", "os:accessibility"]` | `pkg/harness/computer` + `pkg/harness/display`（`computer` / `display` 工具、`prompts.ComputerSystemGuidance`、WebRTC 实时画面与 Handoff） |

### 5.3 行为约定与兼容桥接

1. **自动种子化与保护**：Server 启动初始化存储时自动写入/更新 Builtin 插件的 Manifest 元数据（标记 `Builtin: true`），保留用户已保存的 `Enabled` 状态与 `Config`；`DELETE /api/v1/app-plugins/{id}` 对 `Builtin == true` 的插件返回 `400 Bad Request`（仅允许启用/禁用，不允许卸载）。
2. **与旧设置双向同步**：
   - `browser-use` 插件的 `settings_schema` 字段（`mode`、`headless`、`profile_mode`、`attach_url`、`executable_path`、`download_mirror`）与现有 `BrowserSettings` 保持双向映射；
   - `computer-use` 插件的 `settings_schema` 字段（`mode`、`max_long_edge`、`auto_screenshot`、`stream_fps`、`stream_quality` 等）与现有 `ComputerSettings` / `DisplaySettings` 保持双向映射；
   - 无论是通过旧设置接口还是新插件中心修改，双方状态始终一致，并实时触发 `BroadcastConfigSync()`。
3. **Runner 按需装配逻辑（`pkg/runner/execute.go`）**：
   - Runner 依据 `ConfigSnapshot` 中的插件启用状态（优先读取 `PluginBundles`，无插件记录时回退旧 `BrowserSettings` / `ComputerSettings` 兼容判定）：
     - 若 `browser-use` 在当前 Runner 未启用，**不**追加 `n.cfg.Browser.SessionTool(...)`，**不**追加 `prompts.BrowserSystemGuidance`；
     - 若 `computer-use` 在当前 Runner 未启用，**不**追加 `computer.NewDisplayTool(...)` / `n.cfg.Computer.SessionTool(...)`，**不**追加 `prompts.ComputerSystemGuidance`。
4. **通用 `ui.stream` 槽位契约**：
   - 在 `Manifest.Stream` 中声明实时媒体通道类型（`screencast` | `webrtc` | `iframe`）、是否支持人工接管（`supports_handoff`）及关联工具前缀；
   - 工作台前端逐步收敛为基于 `ui.stream` 元数据挂载实时画面与 Handoff 控制条，为后续 `sidecar` 设备控制插件复用。

---

## 6. 统一存储、API、同步与前端 UI 规格

### 6.1 Server 持久化扩展（`pkg/store`）

1. **`store.AppPluginRecord`（`pkg/store/app_plugins.go`）扩展字段**：
   - `Builtin bool`（是否为编译内置插件）
   - `Targets []string`（从 Manifest 提取并索引，便于按域过滤）
   - `Provides []string`（从 Manifest 提取并索引，便于按能力筛选）
   - `Scope string`（`"global"` | `"runners"`，默认 `"global"`）
   - `AllowedRunnerIDs []string`（当 `Scope == "runners"` 时生效的 Runner 白名单）
2. **`store.ProviderRecord`（`pkg/store/store.go`）扩展字段**：
   - `ExtraHeaders map[string]string`（持久化于 `providers` 表扩展列或 JSON 列）
   - `ProxyURL string`
   - `PluginID string`（标识由哪个 Provider 插件物化，便于插件停用/卸载时自动清理关联物化记录）

### 6.2 Server HTTP API（`pkg/server/app_plugins_api.go` 扩展）

在现有 `/api/v1/app-plugins` 路由族上保持兼容并新增端点：

| 方法与路径 | 说明 |
| :--- | :--- |
| `GET /api/v1/app-plugins` | 返回内置插件 + 已安装外部插件的统一列表（含 `builtin`、`runtime`、`targets`、`provides`、`has_secrets`，敏感字段永不明文返回）；支持 `?provide=` / `?target=` 过滤。 |
| `POST /api/v1/app-plugins/install-dir` | 从本地目录安装 `.nexapp`（新增支持 `declarative` 无 `backend` 插件，以及含 `runner_entry` / `workflows` / `skills` 的插件校验）。 |
| `POST /api/v1/app-plugins/install-archive` | 上传 `.nexapp` / `.zip` 归档安装，同上校验与解压。 |
| `PUT /api/v1/app-plugins/{id}` | 更新 `enabled`、`config`、`secrets`、`scope`、`allowed_runner_ids`；校验必填项与 `Builtin` 保护；若是 `ai.provider` 插件则同步物化 Provider/Models；若是 `browser-use`/`computer-use` 则同步旧设置；最后触发 `BroadcastConfigSync()`。 |
| `DELETE /api/v1/app-plugins/{id}` | 卸载外部插件并清理关联物化资源（Provider/Workflow/Skill）后触发 `BroadcastConfigSync()`；对 `builtin == true` 返回错误禁止卸载。 |
| `POST /api/v1/app-plugins/{id}/oauth/start` | 触发 `ai.provider` 插件的 `oauthStart`，返回授权 URL / Device Code 信息。 |
| `GET /api/v1/app-plugins/{id}/oauth/callback` | 接收 OAuth2 回调，调用插件 `oauthCallback` 保存凭证并完成状态同步。 |
| `POST /api/v1/app-plugins/{id}/sync-models` | 调用 `ai.provider` 插件的 `listModels`（或重载静态清单），刷新并持久化该插件关联的 `ai.ModelMeta` 列表并广播同步。 |

### 6.3 `ConfigSnapshot` 同步协议（`pkg/protocol/frames.go`）

新增统一插件同步切片，同时保留原有字段保证滚动升级兼容：

```go
type PluginBundleSync struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Version        string            `json:"version"`
	Runtime        string            `json:"runtime"`
	Builtin        bool              `json:"builtin,omitempty"`
	Provides       []string          `json:"provides,omitempty"`
	Permissions    []string          `json:"permissions,omitempty"`
	Enabled        bool              `json:"enabled"`
	Config         map[string]any    `json:"config,omitempty"`
	RunnerJS       string            `json:"runner_js,omitempty"`      // Server 预编译后的 runner_entry JS
	RunnerJSHash   string            `json:"runner_js_hash,omitempty"`
	Workflows      []WorkflowSync    `json:"workflows,omitempty"`      // 已解析内容的插件 Workflow 列表
	Skills         []SkillSync       `json:"skills,omitempty"`         // 已解析内容的插件 Skill 列表
}
```

在 `ConfigSnapshot` 中新增：
- `PluginBundles []PluginBundleSync`（`json:"plugin_bundles,omitempty"`）
- `PluginBundlesSynced bool`（`json:"plugin_bundles_synced,omitempty"`）

**Runner 侧接收与幂等清理（`pkg/runner/node.go`）**：
- `ApplyConfigSnapshot` 收到 `PluginBundlesSynced == true` 时，按目标 Runner 过滤结果持久化到本地状态，自动剪除已停用或已卸载的插件包；
- 对已启用的插件，加载 `RunnerJS` 到 `pkg/extension`，注入 `Workflows` / `Skills`，并更新 `builtin` 插件（`browser-use`、`computer-use`）的有效启用态与配置。

### 6.4 Web UI（`clients/web`）规格

1. **统一插件中心（Settings → Plugins）**：
   - 顶部分类标签筛选：**全部** / **模型 Provider** / **工作流** / **内置原生能力** / **工具与扩展** / **微应用与渠道**；
   - 每个插件卡片清晰展示：`icon`、名称、版本、`builtin` / `runtime` 徽章、`provides` 能力标签、请求权限摘要、生效 Runner 范围（全局或指定 Runner）及总开关；
   - 展开/详情抽屉根据 `settings_schema` 自动渲染配置表单；
   - 针对 `ai.provider` 插件额外渲染：**OAuth 登录/重新授权按钮**（若声明 `auth_mode: "oauth"`）、**同步模型列表按钮**、**测试连通性 / 查看额度动作**及已关联模型列表预览；
   - 针对 `workflow` 插件展示内含 `/command` 列表及「在工作台打开」快捷入口（若有 `ui`）。
2. **国际化与样式规范（遵循 `AGENTS.md`）**：
   - 所有新增用户可见文本必须同时写入 `clients/web/src/i18n/locales/en-US.ts` 与 `clients/web/src/i18n/locales/zh-CN.ts`，保持 100% 键与 `{placeholder}` 一致；
   - 禁止在 `clients/web/src/i18n/` 之外使用任何硬编码语言判断；
   - 自定义样式统一使用 `nex-*` 前缀。

---

## 7. 分阶段实施路线图（Phased Implementation Plan）

### Phase 1：统一 Manifest、Builtin 注册表与 `ConfigSnapshot` 同步底座
- **范围**：`pkg/appplugin`、`pkg/store`、`pkg/protocol`、`pkg/server`、`pkg/runner`、`clients/web`。
- **交付**：
  - 扩展 `Manifest`（`runtime`、`targets`、`runner_entry`、`provider`、`workflows`、`skills`、`stream`、`sidecar` 及扩展权限校验）；
  - 实现 Builtin 插件注册表与 Server 启动自动种子化/保护逻辑；
  - 新增 `ConfigSnapshot.PluginBundles` 下发与 Runner 本地状态持久化/剪枝；
  - 升级 Web Settings 插件中心分类筛选、能力/权限徽章与 Runner 作用域设置。

### Phase 2：Builtin 原生插件化（`browser-use` & `computer-use`）
- **范围**：`pkg/appplugin`、`pkg/server`、`pkg/runner/execute.go`、`pkg/runner/node.go`、`clients/web`。
- **交付**：
  - 注册 `browser-use` 与 `computer-use` 两个 Builtin 插件及其完整 `settings_schema`；
  - 实现与 `BrowserSettings` / `DisplaySettings` / `ComputerSettings` 的双向同步；
  - 改造 `pkg/runner/execute.go`，严格按 Builtin 插件启用状态按需注入工具与 System Guidance，验证关闭时零工具/Prompt 注入；
  - 补齐 `ui.stream` 声明元数据与端到端测试。

### Phase 3：模型配置插件（`ai.provider`）
- **范围**：`pkg/appplugin`、`pkg/ai`、`pkg/store`、`pkg/server`、`pkg/runner`、`clients/web`。
- **交付**：
  - 实现声明式 Provider Manifest 解析与 `runtime: "js"` 动态钩子宿主桥（`resolveRequest`、`listModels`、`oauthStart`/`oauthCallback`/`oauthRefresh`、`checkQuota`）；
  - Server 物化 `plugin:<id>` Provider 与模型目录、新增 `/oauth/start`、`/oauth/callback`、`/sync-models` API；
  - `pkg/ai` 三种原生驱动支持 `ExtraHeaders` 与 `ProxyURL`（HTTP/HTTPS/SOCKS5）；
  - 提供内置/示例 Provider 插件（至少覆盖 1 个声明式预设如 OpenRouter/DeepSeek 模板 + 1 个含动态模型/OAuth 流程的可测插件）并完成 UI 联调。

### Phase 4：Workflow 组合插件分发（`workflow` + 配套 Skill/Command/UI）
- **范围**：`pkg/appplugin`、`pkg/harness/workflow`、`pkg/extension`、`pkg/server`、`pkg/runner`、`clients/web`。
- **交付**：
  - 支持 `.nexapp` 内置 `workflows`、`skills` 与 `runner_entry`；Server 预编译 `runner_entry` 并随 `PluginBundles` 下发；
  - `pkg/harness/workflow.Discover` 接入 `SourcePlugin` 及优先级/冲突命名规则（`/<plugin_id>:<name>`）；
  - Runner 侧 `pkg/extension` 自动挂载插件 `RunnerJS` 注册的 Tool/Hook/Command；
  - Chat `/` 补全菜单展示插件来源徽章，并提供一个完整示例 Workflow 插件完成端到端验收。

### Phase 5（预留演进）：`sidecar` 进程插件与社区生态完善
- **范围**：`pkg/appplugin`、`pkg/runner`、`pkg/acp` / MCP 桥接。
- **交付**：基于 `SidecarManifest` 实现独立外部进程（stdio MCP / Unix Socket）的生命周期托管、权限确认与 `ui.stream` 绑定。

---

## 8. 测试与验收标准

### 8.1 Go 后端与 Runner 测试（`CGO_ENABLED=0 go test ./...`）

1. **Manifest 与存储单测（`pkg/appplugin`、`pkg/store`）**：
   - 验证 `declarative` / `js` / `builtin` / `sidecar` 校验规则、非法路径拦截、权限前缀匹配（如 `http:*`、`os:browser`）与 Builtin 卸载保护。
2. **同步与幂等性测试（`pkg/server`、`pkg/runner`）**：
   - 验证 `ConfigSnapshot.PluginBundles` 按 `allowed_runner_ids` 正确过滤，插件禁用/卸载后 Runner 本地缓存、扩展工具与插件 Workflow 被完整剪除。
3. **Builtin 按需装配测试（`pkg/runner`）**：
   - 验证关闭 `browser-use` 或 `computer-use` 后，Session 工具列表中不包含 `browser` / `computer` / `display` 工具，且 `SystemSections` 不含对应 Guidance；开启后恢复注入，且配置与 `BrowserSettings` / `ComputerSettings` 保持一致。
4. **Provider 插件集成测试（`pkg/ai`、`pkg/server`）**：
   - Mock 上游 HTTP/SSE 与代理服务器，验证声明式与 JS 动态 Provider 正确注入 `ExtraHeaders`、走指定 `ProxyURL`、`listModels` 同步及 OAuth `start -> callback -> refresh` 状态机（不泄露明文 Secret）。
5. **Workflow 插件测试（`pkg/harness/workflow`、`pkg/runner`）**：
   - 验证 `SourcePlugin` 发现顺序、优先级覆盖（`builtin < plugin < global < workspace < server`）、冲突别名 `/<plugin_id>:<name>` 及配套 `runner_entry` Tool/Command 执行。

### 8.2 Web 前端测试与构建

1. 执行 `npm --prefix clients/web test`：
   - 覆盖 `i18n.test.ts`（确保 `en-US.ts` 与 `zh-CN.ts` 100% 键与占位符一致，零硬编码语言判断）；
   - 覆盖统一插件中心筛选、表单渲染、Builtin 开关与 Provider OAuth/模型同步交互组件测试。
2. 执行 `npm --prefix clients/web run build`，确保无 TypeScript 或打包错误。
