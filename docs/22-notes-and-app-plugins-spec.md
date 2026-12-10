# 22. 全能 AI 工作台演进规范：内置 Notes（简版 Obsidian）与 Nex App Plugin 微应用扩展架构

- **状态**: Draft / Brainstorm & Architecture Spec
- **更新日期**: 2026-12-10
- **关联文档**:
  - [01-architecture-spec.md](./01-architecture-spec.md)
  - [02-client-and-protocol-spec.md](./02-client-and-protocol-spec.md)
  - [03-agent-and-plugin-spec.md](./03-agent-and-plugin-spec.md)
  - [06-storage-and-observability-spec.md](./06-storage-and-observability-spec.md)
  - [07-remote-terminal-and-workspace-spec.md](./07-remote-terminal-and-workspace-spec.md)
  - [15-credentials-and-env-spec.md](./15-credentials-and-env-spec.md)
  - [18-sidebar-and-teamwork-ui-spec.md](./18-sidebar-and-teamwork-ui-spec.md)

---

## 1. 愿景与架构边界

### 1.1 从「AI 对话 + 远程终端」迈向「全能 AI 工作台」

当前 Nex 已具备完整的跨设备 Agent 对话、远程 Runner 文件/命令执行、WebRTC/Terminal、Memory 与 Teamwork 能力。下一步目标是将日常办公与研发高频场景整合为一个统一工作台：

- **不仅能在对话里让 AI 干活**（Chat-first），也能在 **图形化视图** 中直接浏览、编辑、拖拽、点选（App-first）；
- **两个入口共享同一份数据与能力**：用户在微应用里改了一条 TODO 或保存了一篇笔记，AI 立刻感知；在 Chat 里让 AI 整理会议纪要、拆解任务，微应用界面实时刷新。

### 1.2 核心模块 vs 插件（Nex App Plugin）的职责划分

为了避免功能膨胀成臃肿单体，同时避免基础设施碎片化，采用**「核心内置 + 微应用插件」**双层架构：

| 维度 | **内置核心模块：Notes（简版 Obsidian）** | **扩展机制：Nex App Plugin（微应用插件）** |
| :--- | :--- | :--- |
| **定位** | 知识库与长期记忆底座（Markdown-first） | 面向垂直日常办公/效率场景的轻量化微应用 |
| **典型功能** | 双向链接 `[[wikilink]]`、目录树、大纲、全文检索、`@note` 上下文引用、AI 直接读写/润色文档 | TODO 看板、稍后阅读/RSS 摘要、习惯打卡、轻量表格/记账、语音速记、运维巡检、PR 收件箱等 |
| **为何如此划分** | Markdown 笔记高度依赖编辑器体验、全文索引、附件粘贴、`workspace.fs_*` 与 Memory 打通，是平台级基础设施 | TODO 等场景形态因人而异（列表 vs 看板 vs 四象限），适合作为插件开放能力，甚至未来可由用户让 Nex AI 现场生成并安装 |

> **关键设计原则**：现有的 `pkg/extension`（Server `esbuild` 转译 + Runner `goja` 沙箱，负责 Hook/拦截与轻量 `ctx.ui`）继续服务于 **Agent 生命周期拦截与无头交互**；本文档引入的 **Nex App Plugin** 在其之上扩展出 **「逻辑层 + 沙箱前端视图层 + 中心化结构化存储 + 分级宿主能力」**，形成完整的 AI 原生微应用平台。

---

## 2. UI 信息架构与交互组织

### 2.1 左侧 Icon Rail 模式导航 + 上下文工作台

将最左侧边缘收拢为一个窄长 **Icon Rail（52px 宽）**，上下分区明确区分「工作模式」与「基础设施」：

```text
┌──────┬────────────────────┬────────────────────────────────────┬──────────────────────┐
│ Rail │   Context List     │            Main Stage              │   AI / Inspector     │
│ 52px │      260px         │             (Flex)                 │     (按需抽屉/分栏)   │
├──────┼────────────────────┼────────────────────────────────────┼──────────────────────┤
│ 上区  │                    │                                    │                      │
│ 💬   │  [Chat 模式]       │  对话流 / 工具卡片 / Artifacts      │  右侧 Workbench Tab： │
│ 对话  │  - 会话列表        │                                    │  可随时打开 Notes /  │
│      │  - Teamwork 钻取   │                                    │  Terminal / Files /  │
│ 📝   │                    │                                    │  任意 App Plugin UI  │
│ 笔记  │  [Notes 模式]      │  Markdown 实时编辑 / 预览           │                      │
│      │  - Vault 目录树    │  大纲 + 反向链接 Backlinks          │  [AI 伴随抽屉]        │
│ ✅   │  - Tag / 检索      │                                    │  自动注入当前笔记/    │
│ TODO │                    │                                    │  选区/插件记录上下文  │
│      │  [App Plugin 模式] │  沙箱 iframe 渲染插件自定义 UI     │  支持一键 Diff 改写   │
│ 🔌   │  - 插件子视图/筛选  │  （或宿主渲染 Declarative UI）       │  或生成 TODO/纪要    │
│ 更多  │  - 固定/已安装列表 │                                    │                      │
├──────┼────────────────────┼────────────────────────────────────┼──────────────────────┤
│ 下区  │                    │                                    │                      │
│ 🖥   │  Runners 状态      │                                    │                      │
│ ⚙    │  系统设置          │                                    │                      │
└──────┴────────────────────┴────────────────────────────────────┴──────────────────────┘
```

### 2.2 三种互不割裂的使用路径

1. **沉浸式主视图（Full-Stage Mode）**：
   - 点击 Rail 上的 `📝 Notes` 或已固定的某个 App（如 `✅ TODO`），主舞台切换为对应的编辑器或微应用页面。
   - 右侧保留一个可一键折叠/唤出的 **AI Companion Drawer（伴随对话抽屉）**，打开后自动注入当前上下文（如正在编辑的笔记路径、鼠标选中的段落、当前插件的可见列表状态）。
2. **对话侧边工作台（Chat-First + Right Workbench Tab）**：
   - 在 `💬 Chat` 主视图中，右侧工作台（现已承接 Terminal / Files）扩展为多 Tab 容器：用户无需离开当前对话，即可在右侧 Tab 中顺手打开某篇笔记或 TODO 面板，对照着与 AI 协作。
   - 若 AI 在对话中调用了某个插件工具（如 `todo_add`）或创建了笔记，工具卡片提供 **「在工作台打开」** 快捷跳转按钮。
3. **全局统一命令面板（`⌘K` / `Ctrl+K`）**：
   - 统一检索：**历史会话**、**Notes 文件名与全文**、**插件结构化记录（如 TODO 标题）**、**插件注册的快捷动作（`command.register`）**。

### 2.3 移动端（Mobile / 窄屏）自适应

- 窄屏模式下，Icon Rail 收起为底部导航栏（`Chat` / `Notes` / `Apps` / `Runners`）或抽屉菜单；
- App Plugin iframe 遵循响应式视口与注入的 Nex 主题 CSS 变量，保障手机浏览器同样可用。

---

## 3. 内置核心模块：Notes（简版 Obsidian）

### 3.1 存储与 Vault 模型：纯 Markdown + 混合同步

遵循 **「零厂商锁定、文件即事实」** 原则，Vault 支持两种绑定形态：

1. **Runner 本地 Vault（首选研发模式）**：
   - 将任意在线 Runner 上的目录（例如 `~/Vault` 或项目的 `docs/`）设为 Vault；
   - 复用现有 Runner 的 `workspace.fs_*` RPC 读写文件与目录树，天然支持 Git 版本管理、本地 Obsidian/VS Code 协同打开。
2. **Server 托管 Vault（随时随地轻量模式）**：
   - 存放在 `nex-server` 数据目录（如 `$DATA_DIR/notes/`），不依赖某台特定 Runner 在线，手机端或纯网页端随时可读可写；
   - 可选配置双向同步或定期导出到 Runner。

### 3.2 核心编辑与知识图谱能力

| 能力域 | MVP 范围 | 后续增强 |
| :--- | :--- | :--- |
| **编辑器** | 实时预览 / 分栏 Markdown 编辑器（CodeMirror 6 或同级）、代码高亮、表格与任务列表 `- [ ]` 交互勾选 | 所见即所得 Block 编辑、Canvas 白板 |
| **双链与导航** | 解析 `[[笔记名]]`、`[[笔记名#标题]]`；右侧/底部自动展示 **反向链接（Backlinks）** 与文档 **大纲（Outline）** | 局部关系图谱（Local Graph） |
| **组织与检索** | 文件夹树、YAML Frontmatter 标签（`#tag`）、文件名与全文关键字检索（Server FTS5 / Runner `rg`） | 向量语义检索（复用 Embedding 配置） |
| **媒体与资产** | 剪贴板粘贴图片自动保存到 Vault `assets/` 并插入相对路径 | 拖拽 PDF 预览与摘要 |
| **协同与版本** | 乐观锁 / mtime 冲突检测，避免覆盖外部编辑器改动；支持快捷 Git Commit（Runner Vault） | 历史快照对比 |

### 3.3 与 Agent 的深度双向协同

1. **输入侧引用（`@note`）**：在 Chat 输入框输入 `@note:` 自动补全 Vault 内笔记标题，发送时精准注入笔记正文（或指定段落/Frontmatter）与路径元数据。
2. **内置 Agent 工具集（`notes_*`）**：
   - `notes_search(query, tag?)`：全文与标签检索笔记；
   - `notes_read(path)`：读取指定笔记及反向链接摘要；
   - `notes_write / notes_patch(path, content | diff)`：创建新笔记（如会议纪要、读书摘要）或对现有笔记局部更新（修改类操作遵循安全审批或展示 Diff 预览）；
   - `notes_daily_append(text)`：一键追加内容到当日日记（`Daily/YYYY-MM-DD.md`）。
3. **与 Nex Memory 联动**：
   - 用户可在笔记中标记重要结论一键「存入长期记忆」，或在对话结束时让 AI 将沉淀的经验自动整理归档为结构化 Markdown 笔记。

---

## 4. Nex App Plugin 运行时架构（Go 宿主 + JS/TS 插件）

### 4.1 架构选型：Go 宿主能力层 + JS/TS 双层插件

**绝对不采用 Go 原生 `plugin` / CGO**：Nex 严格要求纯 Go（`CGO_ENABLED=0`）单二进制跨平台交付，且原生共享库无法沙箱化与热安装。

采用 **「Go 安全宿主 + JS/TS 插件运行时」**：

```text
┌─────────────────────────────────────────────────────────────────────────┐
│                          Nex Web / Desktop Client                       │
│                                                                         │
│  ┌───────────────────────────────────────────────────────────────────┐  │
│  │ AppHostFrame (React)                                              │  │
│  │  • 注入 Nex 主题 CSS 变量 (--nex-bg, --nex-text, ...)              │  │
│  │  • 管理 <iframe sandbox="allow-scripts">                          │  │
│  │  • 拦截并校验 window.nex postMessage Bridge 请求                    │  │
│  └───────────────────────────────▲───────────────────────────────────┘  │
└──────────────────────────────────┼──────────────────────────────────────┘
                                   │ WebSocket + REST (Session / Plugin RPC)
┌──────────────────────────────────▼──────────────────────────────────────┐
│                         Nex Server (Pure Go Host)                       │
│                                                                         │
│  ┌─────────────────────┐  ┌──────────────────────┐  ┌────────────────┐  │
│  │  Plugin Registry    │  │  plugin_records / kv │  │ Host Proxy     │  │
│  │  • manifest 校验    │  │  (SQLite 隔离命名空间)│  │ • net.fetch    │  │
│  │  • 权限/配额管控    │  │  • 变更实时 WS 广播   │  │ • agent.complete│ │
│  │  • esbuild 转译缓存 │  │                      │  │ • scheduler    │  │
│  └──────────┬──────────┘  └──────────▲───────────┘  └───────▲────────┘  │
└─────────────┼────────────────────────┼──────────────────────┼───────────┘
              │ 下发插件包               │ 读写数据 / 推送变更    │ 代理调用
┌─────────────▼────────────────────────┴──────────────────────┴───────────┐
│                         Nex Runner (Pure Go Host)                       │
│                                                                         │
│  ┌───────────────────────────────────────────────────────────────────┐  │
│  │ pkg/extension (Goja JS Sandbox)                                   │  │
│  │  • 运行插件 logic.ts / tools.ts                                    │  │
│  │  • 注册 LLM Tools + Agent Hooks + Cron/Event Handlers              │  │
│  │  • 通过受控 Host API 访问 Server storage / scoped fs / ctx.ui       │  │
│  └───────────────────────────────────────────────────────────────────┘  │
└─────────────────────────────────────────────────────────────────────────┘
```

#### 双层分工

1. **JS/TS 逻辑层（Logic & Tools，Runner/Server `goja` 沙箱）**：
   - 复用并扩展现有 `pkg/extension` 运行时（Server 端 `esbuild` 转译单文件或插件包）。
   - 负责：向 LLM 注册 Tool（如 `todo_add`、`rss_summarize`）、监听系统事件与 Hook、执行定时任务（Cron）、处理 Ingress Webhook 数据清洗、调用轻量 AI 推理。
   - **独立于具体会话存在**：既能在某次对话中被模型作为 Tool 触发，也能被用户的 UI 操作或后台定时调度器触发。
2. **视图层（View，双渲染模式）**：
   - **模式 A：沙箱 HTML/JS 微应用（`iframe` + `window.nex` SDK）**
     - 插件打包静态资源 `ui/index.html` + `ui/app.js`（可由原生 HTML/JS、Preact/React/Tailwind 构建）。
     - 宿主通过 `<iframe sandbox="allow-scripts">` 渲染，**不授予 `allow-same-origin`**，确保插件脚本完全无法读取主站 `localStorage`、Cookie 或操控主页面 DOM。
     - 宿主向 `iframe` 注入统一主题样式变量（浅/深色自适应）及轻量 `nex-sdk.js`（提供 `window.nex.*` 异步 API）。
   - **模式 B：声明式 JSON UI（零前端极简模式）**
     - 针对简单插件，允许复用并扩展 `ctx.ui` 的声明式组件 Schema（列表、表单、统计卡片、按钮动作），无需自带 HTML，由客户端原生 React 组件直接渲染，天然适配桌面与移动端，且非常适合让 AI 即兴生成小工具。

### 4.2 插件包结构（`Plugin Bundle`）

一个完整的 Nex App Plugin 可以是一个本地目录、`.nexapp.zip` 压缩包，或由 Git 仓库 / AI 直接生成的一组文件：

```text
my-todo-plugin/
├── manifest.json       # 元数据、入口声明、最小权限列表、快捷键/图标/默认固定位
├── logic.ts            # (可选) Goja 逻辑层：注册 LLM Tools、Cron、事件响应、数据校验
├── ui/                 # (可选) 自定义前端视图（模式 A）
│   ├── index.html
│   └── app.js
└── README.md
```

`manifest.json` 核心字段示例：

```json
{
  "id": "nex.builtin.todo",
  "name": "待办与看板",
  "version": "0.1.0",
  "description": "支持 AI 拆解与双向同步的轻量任务清单",
  "icon": "check-square",
  "entry": {
    "logic": "logic.ts",
    "ui": "ui/index.html",
    "placement": ["rail", "workbench_tab"]
  },
  "permissions": [
    "storage",
    "agent.tools",
    "agent.complete",
    "notes.read",
    "scheduler",
    "notify"
  ],
  "netAllowlist": [],
  "settingsSchema": {
    "defaultReminderHour": { "type": "number", "default": 9, "label": "每日汇总提醒时间" }
  }
}
```

### 4.3 存储单一事实源（Server SQLite + 实时事件同步）

为解决「多端同步（Web/Desktop/Mobile）」以及「用户在 UI 改数据 + AI 在 Runner 改数据」的一致性问题，所有结构化业务数据由 **Nex Server SQLite** 统一托管，按 `plugin_id` 严格隔离命名空间：

- **`plugin_kv`**：简单配置与键值状态（`plugin_id`, `scope`, `key`, `value_json`, `updated_at`）。
- **`plugin_records`**：通用类 NoSQL 文档集合，避免每个插件自行建表破坏迁移兼容性：
  - 字段：`id`, `plugin_id`, `collection`, `record_id`, `data_json`, `tags_json`, `status`, `sort_order`, `created_at`, `updated_at`
  - 索引：`(plugin_id, collection, status, updated_at)` + 可选 FTS 检索支撑 `⌘K`。
- **实时同步推送**：任意一侧（插件 `iframe` 通过 REST/WS 调用 `nex.storage.upsert`，或 AI 工具在 Runner 逻辑层调用 `nex.storage.upsert`）发生写入后，Server 通过 WebSocket 广播 `plugin.storage_changed { pluginId, collection, op, recordId }`；所有已打开该插件面板的客户端通过 `nex.storage.onChange(...)` **毫秒级无刷新更新 UI**。

---

## 5. 宿主能力矩阵与权限分级（Host Capabilities）

所有宿主能力遵循 **「默认最小权限、凭据绝不进沙箱、高危行为过审批」** 原则，划分为三个安全层级：

### 5.1 Tier 1：核心默认能力（免高危确认，安装即用）

| 能力域 | API 示例 | 说明与边界 |
| :--- | :--- | :--- |
| **结构化存储** | `nex.storage.kv.{get,set,del}`<br>`nex.storage.collection(name).{list,query,get,upsert,patch,remove,onChange}` | 严格限定在当前 `plugin_id` 命名空间内；单插件默认配额（如 50MB / 10 万条记录）。 |
| **注册 AI 工具** | `nex.agent.registerTool(name, schema, handler)` | 将插件操作暴露给全局 Chat 与 `/goal` / Teamwork，工具描述自动注入当前对话工具集。 |
| **轻量模型推理** | `nex.agent.complete({ prompt, system?, schema?, modelAlias? })` | 插件可请求 Server 代为调用轻量 LLM（如摘要、分类、提取 JSON），**插件拿不到 Provider API Key**，受配额与频率限制。 |
| **发起会话** | `nex.agent.startSession({ prompt, attachments?, openInWorkbench? })` | 从插件界面一键把某条任务/文章/告警丢给完整 Agent 会话深挖处理。 |
| **UI 与宿主交互** | `nex.ui.{toast,confirm,input,setBadge,openTab}`<br>`nex.ui.getTheme() / onThemeChange`<br>`nex.ui.getContext()` | 支持更新侧边栏图标未读角标（`setBadge`）、弹窗确认、获取当前活跃会话/选区/Workspace 上下文。 |
| **命令面板** | `nex.command.register({ id, title, shortcut?, run })` | 注册进全局 `⌘K` 面板与搜索索引。 |
| **数据导出** | `nex.export.download({ filename, mime, content })` | 在宿主受控下触发 CSV / JSON / Markdown 导出，避免沙箱 `iframe` 滥用弹窗下载。 |

### 5.2 Tier 2：需用户显式授权能力（安装或启用时弹窗确认）

| 权限标识 | 宿主能力描述 | 典型用途 |
| :--- | :--- | :--- |
| `scheduler` | `nex.scheduler.cron(id, expr, handler)` / `after(ms, handler)` | 定时抓取、每日早报推送、过期提醒（Server 统一托管调度，支持禁用/查看执行日志）。 |
| `notify` | `nex.notify({ title, body, channel?, actionUrl? })` | 桌面浏览器通知、移动端推送，或复用 Nex 已接入的 IM 通道（Telegram/飞书/企微等）。 |
| `notes.read` / `notes.write` | `nex.notes.{list,search,read,create,append,patch}` | 跨模块联动：插件读取笔记生成记忆卡片，或将会议纪要/网页剪藏自动沉淀为 Markdown 笔记。 |
| `fs.scoped` | `nex.fs.{list,read,write,stat,watch}`（绑定用户授权目录） | 仅能访问用户在授权框选定的 Runner 目录（强制 `filepath.EvalSymlinks` 校验防越狱）。 |
| `clipboard` | `nex.clipboard.readText()` / `writeText()` | 仅在用户主动点击插件内交互动作时允许读取剪贴板，支持一键复制格式化结果。 |
| `media.stt` / `media.upload` | `nex.media.recordAndTranscribe()` / `uploadAsset()` | 复用 Server/Runner 现有音频与多模态附件链路，支持语音转文字、OCR/图片解析。 |
| `ingest.webhook` | 生成带独立 Token 的插件专属入站 URL `/api/v1/plugins/{id}/ingest` | 接收外部 Webhook（GitHub/Gitea/监控告警）、浏览器插件剪藏、手机快捷指令分享。 |
| `events.subscribe` | `nex.events.on(topic, handler)` | 订阅 Nex 内部事件（如 `session.completed`、`runner.status_changed`、`goal.finished`）。 |

### 5.3 Tier 3：高危受限能力（白名单 + 运行时安全门禁）

| 权限标识 | 宿主能力描述 | 安全约束 |
| :--- | :--- | :--- |
| `net.fetch` | `nex.net.fetch(url, init)`（经 Server HTTP Proxy 转发） | 1. 必须在 `manifest.netAllowlist` 声明目标域名，支持运行时二次审批；<br>2. Server 侧强制拦截内网/回环 IP（防 SSRF，除非用户显式为局域网服务放行白名单）；<br>3. 如需认证 Header，通过 Vault 模板占位符 `{{vault:github_token}}` 由 Server 代注入，**插件永远看不到明文密钥**。 |
| `mcp.call` | `nex.mcp.call(serverName, toolName, args)` | 复用用户已配置的 MCP Server（如日历、数据库、Linear/Jira），需按 MCP Server 粒度授权。 |
| `runner.exec` | `nex.runner.exec(runnerId, cmd, opts)` | 仅允许在指定 Runner 执行白名单或经现有 **Approval 审批机制** 放行的命令，禁止后台静默任意执行。 |

---

## 6. 参考插件蓝图：`todo` 微应用插件

以最直观的 `todo` 插件为例，展示「UI 直接操作」与「AI 对话操控」如何零摩擦打通：

### 6.1 逻辑层（`logic.ts` — 运行于 Goja 沙箱）

```ts
export default function (nex: NexPluginAPI) {
  const todos = nex.storage.collection("todos");

  // 1. 注册给 AI 使用的 Tool
  nex.agent.registerTool("todo_list", {
    description: "查询当前待办列表（可按完成状态或优先级筛选）",
    parameters: {
      type: "object",
      properties: { status: { type: "string", enum: ["open", "done", "all"] } }
    },
    async execute({ status = "open" }) {
      const items = await todos.list(status === "all" ? {} : { where: { status } });
      return { count: items.length, items };
    }
  });

  nex.agent.registerTool("todo_add", {
    description: "添加一条或多条待办任务",
    parameters: {
      type: "object",
      required: ["items"],
      properties: {
        items: {
          type: "array",
          items: {
            type: "object",
            required: ["title"],
            properties: {
              title: { type: "string" },
              priority: { type: "string", enum: ["p0", "p1", "p2"] },
              dueDate: { type: "string" },
              sourceNote: { type: "string" }
            }
          }
        }
      }
    },
    async execute({ items }) {
      const created = [];
      for (const item of items) {
        created.push(await todos.upsert({
          status: "open",
          priority: item.priority ?? "p1",
          ...item
        }));
      }
      await refreshBadge();
      return { created };
    }
  });

  // 2. 定时早报提醒（Tier 2: scheduler + notify）
  nex.scheduler.cron("daily-digest", "0 9 * * 1-5", async () => {
    const open = await todos.list({ where: { status: "open" } });
    if (open.length > 0) {
      await nex.notify({
        title: `今日有 ${open.length} 项待办`,
        body: open.slice(0, 3).map(t => `• ${t.title}`).join("\n")
      });
    }
  });

  async function refreshBadge() {
    const open = await todos.list({ where: { status: "open" } });
    nex.ui.setBadge(open.length > 0 ? String(open.length) : "");
  }
}
```

### 6.2 视图层（`ui/index.html` — 运行于沙箱 `iframe`）

- 页面通过 `window.nex.storage.collection("todos")` 拉取列表并渲染看板/清单；
- 注册 `todos.onChange(() => reload())`：当用户在 Chat 中对 AI 说「把刚才讨论的 3 个上线检查项加到 TODO」，`todo_add` 写入 `plugin_records`，几毫秒内 TODO 面板自动出现这 3 条新卡片；
- 点击任务卡片上的 **「让 AI 拆解」** 按钮，调用 `window.nex.agent.startSession({ prompt: "请帮我把这条待办拆解为可执行步骤：" + item.title })`，直接切入 AI 对话继续执行。

---

## 7. 高价值插件场景全景与能力映射

除了基础 TODO，结合 Nex「**随时有 AI 内核 + 连接多台远程 Runner + 内置 Notes + 多端/IM 触达**」的独特优势，以下 **12 类日常办公、知识管理与研发运维场景** 非常适合作为首批或生态插件落地，并由此反推出一组必须补充的宿主能力。

### 7.1 场景目录（按高频使用域划分）

#### A. 日常办公与个人效率

1. **TODO 与轻量看板（Task & Kanban）**
   - **玩法**：列表/四象限/看板视图；在 Notes 选中段落或聊天消息一键提取为待办；AI 自动估算优先级并每天 9:00 推送当日 Top 3。
   - **独特价值**：点击任务直接发起 AI 子任务执行，执行完自动回勾状态。
2. **日程、习惯打卡与倒计时提醒（Habits & Reminders）**
   - **玩法**：每日打卡矩阵、连续天数统计、DDL 倒计时卡片；与 `mcp.call` 对接外部日历读取今日会议安排，早晨自动生成「今日时间块建议」。
3. **日报 / 周报与工作日志生成器（Daily Standup & Journal）**
   - **玩法**：自动订阅 `events.subscribe`（今天完成了哪些 AI 会话、改过哪些 Notes）+ 汇总今日已完成的 TODO + 可选读取指定项目 Git Commit（`runner.exec` 只读 `git log`），一键由 `agent.complete` 生成日报/周报草稿并写入 `notes.write`（`Journal/YYYY-WW.md`）。
4. **会议纪要与语音速记（Voice Memo & Meeting Minutes）**
   - **玩法**：手机端或电脑端一键录音（`media.stt` 转写逐字稿）→ AI 自动结构化为「背景结论 / 行动项 Action Items / 风险点」→ 一键存入 Notes，并把其中的 Action Items 同步插入 TODO 插件或飞书提醒。

#### B. 知识输入、整理与内化

5. **Web Clipper / 稍后阅读 / RSS 每日简报（Read-Later & Digest）**
   - **玩法**：通过浏览器书签脚本 / 手机捷径将文章 URL 推入 `ingest.webhook`，或定时订阅 RSS（`net.fetch` + 白名单）；后台自动抓取正文并用 `agent.complete` 生成中文三句话摘要 + 标签，支持高亮批注后一键归档到 Notes（`notes.write`）。
6. **间隔重复记忆卡片（Flashcards / Anki-lite）**
   - **玩法**：扫描 Notes 中带有 `#flashcard` 或特定标题块的笔记（`notes.read`），或直接让 AI 根据技术文档生成 Q&A 卡片；使用 SM-2 记忆曲线调度复习，每日推送 10 张卡片到主视图或手机。
7. **轻量结构化数据表 / 记账与报销（Mini-Notion DB & Expense Tracker）**
   - **玩法**：自定义字段的表格式微应用（如发票报销、读书清单、订阅服务到期追踪、外包付款记录）；支持拍照/传图 OCR（`media.upload` + `agent.complete`）自动识别金额/日期填表，以及 `export.download` 导出 CSV 给财务。

#### C. 研发工程、AI 辅助与 Homelab 运维

8. **Prompt 与代码片段库（Prompt & Snippet Vault）**
   - **玩法**：管理常用 System Prompt、调试脚本、SQL 模板、正则片段；支持变量占位符填充（`{{repo}}`），点击 **「发送到当前对话」** 或写入剪贴板（`clipboard`），并可通过 `⌘K` 瞬时呼出。
9. **Homelab / 远程 Runner 巡检与服务状态面板（Ops & Service Monitor）**
   - **玩法**：面向已连接的多台 Linux/macOS/Windows Runner 与家庭服务器，定时巡检磁盘、容器、内存、端口、SSL 证书到期时间（通过受控只读诊断脚本或 `net.fetch` 内网健康端点）；异常时自动 `notify` 告警，点击告警一键启动 AI 诊断会话排查日志。
10. **Git / PR / Issue 聚合收件箱（Dev Triage Inbox）**
    - **玩法**：接入 GitHub / Gitea Webhook（`ingest.webhook`）或定时拉取（`net.fetch` + `{{vault:github_token}}`），统一聚合待 Review 的 PR、指派给自己的 Issue 和失败的 CI；点击一条 CI 报错，直接拉起关联项目 Runner 的 Agent 分析原因并给出 Patch。
11. **API / Webhook 调试与通知中转站（Webhook Inspector & Relay）**
    - **玩法**：为外部系统提供一个随时可用的在线接收入口（`ingest.webhook`），实时展示请求 Header/Body JSON 树；支持写一小段 JS 过滤器，把杂乱告警经过 `agent.complete` 翻译成人话后转发到 Nex 通知通道。
12. **剪贴板历史与智能文本转换器（Clipboard & Quick Transform）**
    - **玩法**：手动触发粘贴或收集常用文本，一键做 JSON 格式化、报错翻译、英文邮件润色、SQL 提取，或直接沉淀进某篇 Note / TODO。

### 7.2 场景 × 宿主能力需求矩阵

| 插件场景 | `storage` | `agent.tools` | `agent.complete` / `startSession` | `scheduler` & `notify` | `notes.*` | `ingest.webhook` | `net.fetch` (+Vault) | `media` (STT/图) | `events.subscribe` | `fs.scoped` / `runner.exec` | `ui.badge` / `clipboard` / `export` |
| :--- | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| **1. TODO / 看板** | ✅ | ✅ | ✅ | ✅ | ✅ | - | - | - | - | - | `badge` |
| **2. 稍后阅读 / RSS** | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | - | - | - | `badge`, `export` |
| **3. 会议与语音速记** | ✅ | ✅ | ✅ | - | ✅ | - | - | ✅ | - | - | `export` |
| **4. 日报 / 周报生成器** | ✅ | ✅ | ✅ | ✅ | ✅ | - | - | - | ✅ | 可选只读 Git | `clipboard`, `export` |
| **5. 轻量结构化表 / 记账** | ✅ | ✅ | ✅ | ✅ | - | - | - | ✅ | - | - | `export` |
| **6. 日程与习惯打卡** | ✅ | ✅ | ✅ | ✅ | 可选 | - | 可选 / MCP | - | - | - | `badge` |
| **7. Prompt / 片段库** | ✅ | - | - | - | 可选 | - | - | - | - | - | `clipboard`, `⌘K` |
| **8. Homelab / Runner 巡检** | ✅ | ✅ | ✅ | ✅ | - | - | ✅ | - | ✅ | ✅ | `badge` |
| **9. Git / PR / Issue 收件箱** | ✅ | ✅ | ✅ | ✅ | - | ✅ | ✅ | - | - | 可选触发修补 | `badge` |
| **10. 记忆卡片 Flashcards** | ✅ | ✅ | ✅ | ✅ | ✅ | - | - | - | - | - | `badge` |
| **11. Webhook 调试中转站** | ✅ | - | ✅ | ✅ | - | ✅ | ✅ | - | - | - | `clipboard` |
| **12. 剪贴板智能转换** | ✅ | - | ✅ | - | ✅ | - | - | - | - | - | `clipboard` |

### 7.3 由场景反推的「新增关键宿主能力」清单

对照上表可见，若只提供基础的 KV 存储与工具注册，一半以上的日常办公微应用都会受阻。必须在设计期补齐以下 **7 项高杠杆宿主能力**：

1. **`notes.read / notes.write`（跨模块文档总线）**：让插件能读写内置 Notes（例如会议纪要沉淀、网页剪藏归档、闪卡抽取、周报写入），把「插件」与「知识库」真正连成闭环。
2. **`ingest.webhook`（专属入站端点）**：无需用户折腾公网端口映射即可拥有一个带独立 Token 的插件接收 URL，支撑浏览器剪藏、手机快捷指令分享、GitHub/监控 Webhook 推送。
3. **`agent.complete`（免密轻量模型调用）**：插件无需拥有完整的会话 UI，也能在后台调用 Server 配置的默认/轻量模型完成「摘要、分类、提取 JSON、OCR 结构化」，且全程不接触任何 API Key。
4. **`media.stt` / `media.upload`（复用多模态管道）**：支撑语音速记转写与发票/截图识别。
5. **`events.subscribe`（内部事件总线）**：让周报插件、监控插件能够响应「会话完成」「Runner 上下线」「笔记保存」事件自动触发统计。
6. **`ui.badge` + `command.register` + `clipboard` + `export.download`（桌面微应用体面四件套）**：提供未读数角标、`⌘K` 瞬时呼出、一键复制和 CSV/Markdown 导出，决定微应用日常好不好用。
7. **跨插件协作与共享（后续扩展 `shared_events` / 插件 Tool 互调）**：例如会议纪要插件解析出 Action Items 后，通过已注册的 `todo_add` Tool 直接写入 TODO 插件，无需硬编码耦合。

---

## 8. 安全边界与沙箱清单

| 风险面 | 强制防线 |
| :--- | :--- |
| **凭据泄露** | 模型 API Key、Nex 登录 Token、Vault 明文密钥（`15-credentials-and-env-spec.md`）**永不**传给 `goja` 或 `iframe`；`net.fetch` 的认证信息仅允许在 Server 代理层用 `{{vault:key}}` 模板注入。 |
| **前端 XSS 与主站接管** | 视图强制运行于 `<iframe sandbox="allow-scripts">`（**禁止 `allow-same-origin`**），搭配严格 CSP；所有能力经 `postMessage` 白名单通道 + 插件 ID 校验，不暴露主站 DOM 与本地存储。 |
| **数据越权读写** | `plugin_records` 与 `plugin_kv` 所有 SQLite 查询在 Go 存储层强制绑定 `WHERE plugin_id = ?`，无法跨插件窥探数据，且受单插件存储行数/字节配额限制。 |
| **SSRF 与任意外联** | `net.fetch` 必须命中 `manifest.netAllowlist`；Go 代理层对解析后的目标 IP 执行内网/回环/Metadata 地址（如 `169.254.169.254`）拦截，局域网巡检需用户显式开启该插件的局域网访问开关。 |
| **文件系统越狱** | `fs.scoped` 仅限用户授权的根目录，每次读写经 `filepath.EvalSymlinks` 解析后校验前缀仍在授权根内，防止符号链接逃逸。 |
| **Runner 命令注入** | `runner.exec` 不开放静默任意 Shell，必须走现有命令审批（Approval）或用户显式配置的只读命令白名单。 |
| **死循环与资源耗尽** | Goja 引擎强制单次执行超时（Interrupt）与内存限制；Cron 调度与 `agent.complete` 设每小时/每日频率上限，防止故障插件刷爆账单。 |

---

## 9. 分阶段演进路线

| 阶段 | 交付目标 | 核心验证标准 |
| :--- | :--- | :--- |
| **Phase 1: 工作台骨架 + Notes MVP** | 1. 左侧 Icon Rail（`Chat` / `Notes` / `Apps` / `Runners` / `Settings`）重构；<br>2. 右侧 Workbench 多 Tab 支持与 AI Companion 抽屉；<br>3. 内置 **Notes**（支持 Runner Vault + Server Vault、目录树、实时 Markdown 编辑、双链与反向链接、全文检索、`@note` + `notes_*` 工具）。 | 在 Web 端流畅编辑 Runner 上的 Markdown 笔记；Chat 中通过 `@note` 引用笔记并由 AI 修改写回磁盘；`go test ./...` 与前端测试/i18n 检查全绿。 |
| **Phase 2: Nex App Plugin 运行时 + `todo` 标杆插件** | 1. Server `plugin_kv` / `plugin_records` 表与 WebSocket 变更推送；<br>2. 扩展 `pkg/extension` 支持独立于会话的插件逻辑层（Tools + Storage API）；<br>3. 前端 `AppHostFrame`（沙箱 `iframe` + `window.nex` SDK + 主题注入 + 声明式 UI 回退）；<br>4. 内置官方参考插件 `todo`。 | 用户在 TODO 面板点击增删改查实时同步多端；在 Chat 让 AI 调用 `todo_add` 后，TODO 面板实时刷新且角标数字更新。 |
| **Phase 3: 高级能力总线 + AI 现场造插件** | 1. 补齐 Tier 2/3 能力（`notes.*`、`scheduler`、`notify`、`ingest.webhook`、`agent.complete`、`net.fetch` Vault 代理、`media.stt`）；<br>2. 落地 **「对话即开发」闭环**：用户向 Nex 描述需求（如「帮我做个订阅续费提醒小工具」），AI 直接生成 `manifest.json + logic.ts + ui/index.html`，经预览与权限确认后一键安装到工作台。 | 不依赖第三方构建环境，5 分钟内通过自然语言在 Nex 内生成一个可用并带持久化存储与定时提醒的个人微应用。 |
