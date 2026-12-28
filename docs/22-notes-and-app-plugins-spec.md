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
| **定位** | 知识库与长期记忆底座（Markdown-first） | 面向垂直场景的可安装扩展（涵盖「微应用 UI」与「无界面通道/服务」） |
| **典型功能** | 双向链接 `[[wikilink]]`、目录树、大纲、全文检索、`@note` 上下文引用、AI 直接读写/润色文档 | **微应用类**：TODO 看板、稍后阅读/RSS、记账、巡检面板；<br>**无 UI 服务/渠道类**：通知渠道（飞书/钉钉/Telegram/Bark/SMTP）、IM 双向机器人、Vault 远端同步后端 |
| **为何如此划分** | Markdown 笔记高度依赖编辑器体验、全文索引、附件粘贴、`workspace.fs_*` 与 Memory 打通，是平台级基础设施 | TODO 等微应用形态因人而异，而飞书/Bark 等通知渠道千差万别，统一收进插件系统后，用户只需在设置页填参数并测试即可复用全站能力 |

> **关键设计原则**：同一套插件包规范（`manifest.json + logic.ts + 可选 ui/`）统一覆盖三类形态——**① Agent 拦截/工具插件（`pkg/extension`）**、**② 无工作台 UI 的后台服务/渠道插件（`provides` 能力提供者，如通知渠道）**、**③ 带独立沙箱视图的微应用插件（`iframe` / 声明式 UI）**，共用统一的权限管控、Settings Schema 自动表单与 Server 托管存储。

---

## 2. UI 信息架构与交互组织

### 2.1 四栏式工作台布局（方案 A 定稿：模式 Rail + 自适应 Runner 筛选 + 工作台启动器）

基于 Nex 现有的四栏界面，将最左侧 **Icon Rail（52px 宽）** 升级为**纯粹的一级工作模式导航**，避免多台 Runner 徽章撑爆左栏：

```text
┌──────┬────────────────────────┬────────────────────────────────────┬──────────────────────┐
│ Rail │     Context List       │            Main Stage              │   AI / Workbench     │
│ 52px │        260px           │             (Flex)                 │     (Tab / 抽屉)      │
├──────┼────────────────────────┼────────────────────────────────────┼──────────────────────┤
│ 上区  │                        │                                    │                      │
│ 💬   │  [Chat 模式]           │  对话流 / 工具卡片 / Artifacts      │  右侧 Workbench Tab： │
│ 对话  │  - 新建/检索/自动化    │  （底部可停靠 Terminal）            │  • 新标签页宫格直接   │
│      │  - 自适应 Runner 筛选条 │                                    │    集成 Notes & Apps  │
│ 📝   │    (Pin 主力机+更多下拉) │                                    │  • 随时切 Tab 对照看 │
│ 笔记  │  - 任务列表(项目/最近) │                                    │                      │
│      │                        │                                    │  [Notes/App 伴随抽屉]│
│ ✅   │  [Notes 模式]          │  Markdown 实时编辑 / 预览           │  自动注入当前笔记/    │
│ TODO │  - Vault 树 / Tag / ⌘K │  大纲 + 反向链接 Backlinks          │  选区/插件记录上下文  │
│      │                        │                                    │  支持一键 Diff 改写   │
│ 🧩   │  [App Plugin 模式]     │  沙箱 iframe 渲染插件自定义 UI     │  或生成 TODO/纪要    │
│ 应用  │  - 插件子视图 / 筛选   │  （或宿主渲染 Declarative UI）       │                      │
├──────┼────────────────────────┼────────────────────────────────────┼──────────────────────┤
│ 下区  │                        │                                    │                      │
│ 🌐   │  切服务端（Desktop）    │                                    │                      │
│ ⚙    │  系统设置（含 Runners） │                                    │                      │
└──────┴────────────────────────┴────────────────────────────────────┴──────────────────────┘
```

### 2.2 Chat 侧栏多 Runner 自适应筛选（平铺 vs Pin + 搜索下拉）

将原本占用最左窄栏的 Runner 筛选下沉到「对话侧栏（Context List）→ 任务列表上方」，按接入 Runner 数量自适应呈现，兼顾少机器时的直觉操作与多机器（8~30+ 台）时的可扩展性：

| 接入 Runner 总数 | 展示形态 | 交互规则 |
| :--- | :--- | :--- |
| **`≤ 3` 台** | **全平铺（无下拉）**：<br>`[ 全部 ] [ M4 ] [ Corp ] [ Loc ]  [ ⚡ 1 ]` | 直接横向单行平铺展示全部机器，不出现冗余「更多 ▾」折叠菜单。 |
| **`> 3` 台** | **Pin 主力机 + 带搜索下拉**：<br>`[ 全部 ] [ 📌 M4 ] [ 📌 Corp ] [ 🖥 更多(6) ▾ ]  [ ⚡ 2 ]` | 1. 已 Pin 的主力机器常驻单点切换（建议 1~3 台，超出自动横向滚动或换行收纳）；<br>2. 其余机器收进 **`更多(N) ▾`** 浮层：顶部带关键字即时搜索，按「在线 / 离线」分组显示完整机器名与运行任务数，每行带 **`📌`** 一键 Pin / 取消 Pin；<br>3. 若从下拉中临时选中未 Pin 机器，筛选条临时展示 `[ × 机器名 ]`，点 `×` 即可恢复；<br>4. 最右侧 **`[ ⚡ N ]`** 一键过滤当前所有运行中会话。 |

- **跨端持久化**：Pin 列表持久化在 `UserPreferences.pinned_runner_ids: string[]`（与现有的 `runner_order` 同级），随 Config/Preferences 在 Web 与 Desktop 端自动同步。

### 2.3 三种互不割裂的使用路径

1. **沉浸式主视图（Full-Stage Mode）**：
   - 点击最左 Rail 上的 `📝 Notes` 或已固定的某个 App（如 `✅ TODO`），主舞台切换为对应的编辑器或微应用页面。
   - 右侧保留一个可一键折叠/唤出的 **AI Companion Drawer（伴随对话抽屉）**，打开后自动注入当前上下文（如正在编辑的笔记路径、鼠标选中的段落、当前插件的可见列表状态）。
2. **对话侧边工作台（Chat-First + 右侧新标签页启动器）**：
   - 在 `💬 Chat` 主视图中，右侧工作台（现已承接 文件 / 审查 / 终端 / 浏览器 / 桌面控制 / 辅助对话）的新标签页宫格中**直接纳入 `📝 Notes` 与已安装的微应用卡片（如 `✅ TODO`）**；用户无需离开当前对话，即可在右侧 Tab 中顺手对照查看与编辑，也可点卡片右上角一键切换为全屏主视图。
   - 若 AI 在对话中调用了某个插件工具（如 `todo_add`）或创建了笔记，工具卡片提供 **「在工作台打开」** 快捷跳转按钮。
3. **全局统一命令面板（`⌘K` / `Ctrl+K`）**：
   - 统一检索：**历史会话**、**Runner 快速切换**、**Notes 文件名与全文**、**插件结构化记录（如 TODO 标题）**、**插件注册的快捷动作（`command.register`）**。

### 2.4 移动端（Mobile / 窄屏）自适应

- 窄屏模式下，Icon Rail 收起为底部导航栏（`Chat` / `Notes` / `Apps` / `Runners`）或抽屉菜单；
- App Plugin iframe 遵循响应式视口与注入的 Nex 主题 CSS 变量，保障手机浏览器同样可用。

---

## 3. 内置核心模块：Notes（简版 Obsidian）

### 3.1 存储与 Vault 模型：纯 Markdown + 混合同步

遵循 **「零厂商锁定、文件即事实」** 原则，Vault 支持三种绑定形态：

1. **Runner 本地 Vault（首选研发模式）**：
   - 将任意在线 Runner 上的目录（例如 `~/Vault` 或项目的 `docs/`）设为 Vault；
   - 复用现有 Runner 的 `workspace.fs_*` RPC 读写文件与目录树，天然支持 Git 版本管理、本地 Obsidian/VS Code 协同打开。
2. **Server 托管 Vault（随时随地轻量模式）**：
   - 存放在 `nex-server` 数据目录（如 `$DATA_DIR/notes/<vault_id>/`），不依赖某台特定 Runner 在线，手机端或纯网页端随时可读可写；
   - 可选配置定期导出到 Runner。
3. **WebDAV / S3 同步 Vault（Local-First 本地镜像 + 双向增量同步）**：
   - **本地镜像零延迟**：在 `$DATA_DIR/notes/<vault_id>/` 维护一份本地 Markdown 镜像，目录树、FTS5 全文检索、`[[wikilink]]` 反向链接与 AI `@note` / `notes_*` 工具全在本地毫秒级完成，断网同样可读可写（不直接每次请求透传远端 HTTP）；
   - **双向增量同步**：编辑保存防抖 1~2 秒后台异步 `PUT` 回 WebDAV（或 S3），并定期 / 打开 Vault 时按 `PROPFIND` + `ETag` / `Last-Modified` 增量拉取远端变更，无缝兼容 **坚果云、群晖 NAS、Nextcloud、Alist 与原版 Obsidian Remotely Save 插件**；
   - **冲突保护**：远端 `ETag` 变更且本地也有未同步修改时绝不静默覆盖，自动保留冲突副本（`xxx (conflict).md`）并支持一键交给 AI 合并 Diff；账号密码由 Server 加密 Vault 托管，同步底层抽象为统一的 `SyncProvider` 接口（也可由无 UI 同步插件扩展）。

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
│  │  • 注入 Nex 主题 CSS 变量 (--color-background, --color-foreground…) │  │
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
2. **视图层（View，按需存在的三渲染模式）**：
   - **模式 A：沙箱 HTML/JS 微应用（`iframe` + `window.nex` SDK）**
     - 插件打包静态资源 `ui/index.html` + `ui/app.js`（可由原生 HTML/JS、Preact/React/Tailwind 构建）。
     - 宿主通过 `<iframe sandbox="allow-scripts">` 渲染，**不授予 `allow-same-origin`**，确保插件脚本完全无法读取主站 `localStorage`、Cookie 或操控主页面 DOM。
     - 宿主向 `iframe` 注入统一主题样式变量（浅/深色/皮肤自适应，见 6.3）及轻量内联主题 SDK（`window.NexPlugin.theme` / `window.nex.ui.{getTheme,onThemeChange}`），支持实时切换；保持 `.dark` / `.theme-dark` / `data-theme` 对旧插件的兼容。
   - **模式 B：声明式 JSON UI（零前端极简模式）**
     - 针对简单插件，允许复用并扩展 `ctx.ui` 的声明式组件 Schema（列表、表单、统计卡片、按钮动作），无需自带 HTML，由客户端原生 React 组件直接渲染，天然适配桌面与移动端，且非常适合让 AI 即兴生成小工具。
   - **模式 C：无工作台 UI（Headless Service / Channel Plugin，如通知渠道）**
     - `entry.ui` 留空、`entry.placement: []`，**不在最左 Rail、右侧新标签页和 `⌘K` 应用列表占位**；
     - 通过 `manifest.provides` 声明自己向系统贡献的能力（如 `notify.channel`），并通过 `settingsSchema` 自动生成 **「设置 → 插件 / 通知渠道」配置表单**（支持 `string` / `secret` / `boolean` / `select`）与内置 **`测试发送（test）`** 按钮；
     - 用户配置并启用后，即可直接作为系统通知、Cron 任务告警或其它插件 `nex.notify(...)` 的投递目标。

### 4.2 插件包结构（`Plugin Bundle`）

一个完整的 Nex App Plugin 可以是一个本地目录、`.nexapp.zip` 压缩包，或由 Git 仓库 / AI 直接生成的一组文件：

```text
my-todo-plugin/
├── manifest.json       # 元数据、入口声明、最小权限列表、快捷键/图标/默认固定位
├── logic.ts            # (可选) Goja 逻辑层：注册 LLM Tools、Cron、事件响应、通知渠道、数据校验
├── ui/                 # (可选) 自定义前端视图（模式 A；无 UI 渠道类插件省略此目录）
│   ├── index.html
│   └── app.js
└── README.md
```

**示例 1：微应用插件（`todo`）**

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

**示例 2：无 UI 通知渠道插件（`feishu-bot` / `bark`）**

```json
{
  "id": "nex.channel.feishu",
  "name": "飞书机器人通知",
  "version": "0.1.0",
  "description": "将任务完成、审批请求与定时巡检结果推送至飞书群聊",
  "icon": "bell",
  "provides": ["notify.channel"],
  "entry": {
    "logic": "logic.ts",
    "placement": []
  },
  "permissions": ["net.fetch", "storage"],
  "netAllowlist": ["open.feishu.cn"],
  "settingsSchema": {
    "webhookUrl": { "type": "secret", "required": true, "label": "Webhook 地址（加密存储）" },
    "signSecret": { "type": "secret", "required": false, "label": "签名密钥（可选）" },
    "atAllOnError": { "type": "boolean", "default": false, "label": "失败告警时 @所有人" }
  }
}
```

其 `logic.ts` 只需注册 `nex.provider.registerNotifyChannel(...)`（密钥字段通过 `{{secret:webhookUrl}}` 占位符由 Server 在发包时注入，插件 JS 拿不到明文密钥）：

```ts
export default function (nex: NexPluginAPI) {
  nex.provider.registerNotifyChannel({
    id: "feishu",
    name: "飞书机器人",
    async send({ title, body, level, actionUrl }) {
      const text = actionUrl ? `${title}\n${body}\n${actionUrl}` : `${title}\n${body}`;
      const res = await nex.net.fetch("{{secret:webhookUrl}}", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ msg_type: "text", content: { text } })
      });
      if (!res.ok) throw new Error(`Feishu webhook failed: ${res.status}`);
    },
    async test() {
      await this.send({ title: "Nex 通知测试", body: "飞书渠道配置成功 🎉", level: "info" });
    }
  });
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
| `ingest.webhook` | 生成带独立 Token 的插件专属入站 URL `/api/v1/plugins/{id}/ingest` | 接收外部 Webhook（GitHub/Gitea/监控告警）、浏览器插件剪藏、手机快捷指令分享、IM 机器人回调。 |
| `events.subscribe` | `nex.events.on(topic, handler)` | 订阅 Nex 内部事件（如 `session.completed`、`runner.status_changed`、`goal.finished`、`approval.requested`）。 |
| `provider.notify` / `provider.*` | `nex.provider.registerNotifyChannel(...)` / `registerSyncProvider(...)` / `registerMediaProvider(...)` / `registerSecretProvider(...)` | 允许无 UI 服务插件向 Nex 注入标准化扩展点（通知渠道、WebDAV/S3 同步后端、STT/OCR/TTS 多模态引擎、外部密钥库），自动在设置页以 `settingsSchema` 渲染配置与测试按钮，密钥统一 `type: "secret"` 加密存储并通过 `{{secret:field}}` 代注入。 |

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

### 6.3 插件主题变量与实时切换 API

宿主（`PluginHostFrame.tsx`）与 Server 资源代理（`/api/v1/app-plugins/{id}/assets/*.html`）共同向所有内置与第三方插件的 `iframe` 注入主题，且只传递**固定字段 + 校验过的 CSS 颜色值**，不接受任意属性名或样式文本。

**CSS 变量（注入到插件文档根节点，随主题/皮肤实时更新）**

| CSS 变量 | 说明 |
| :--- | :--- |
| `--color-background` | 主背景 |
| `--color-foreground` | 主前景文字 |
| `--color-card` | 卡片背景 |
| `--color-sidebar` | 侧栏背景 |
| `--color-border` | 边框色 |
| `--color-accent` | 强调色 |
| `--color-accent-soft` | 强调色浅底 |

根节点同时保留 `html.dark` / `html.theme-dark` / `data-theme="dark|light"`（旧插件兼容）、`data-nex-theme="<skin>"` 与 `color-scheme`。插件内的 `:root` 或 `html` 可直接 `var(--color-background)` 等消费；`body` 默认已套用背景/前景。

插件 UI 默认跟随宿主，使用语义变量而不是按 `skin` 枚举颜色或只判断深浅色。已有私有变量可以直接改为别名，**同时移除深色规则中对同名变量的覆盖**。例如：

```css
:root { --bg: var(--color-background); --text: var(--color-foreground); }
body { background: var(--bg); color: var(--text); }
.sidebar { background: var(--color-sidebar); }
.card { background: var(--color-card); border: 1px solid var(--color-border); }
.selected { background: var(--color-accent-soft); color: var(--color-accent); }
```

宿主只为旧版 `nex-plugin-notes`、`nex-plugin-kanban`、`nex-plugin-im-host` 补充特定变量别名，不改写任意插件 CSS；品牌色、状态色和图表配色仍由插件决定。Canvas 等非 CSS 渲染应先调用 `get()`，再通过 `onChange()` 重绘。同一个主题 ID 的颜色也可能因预览或强调色发生变化，不能只比较 ID。

**宿主消息（`window.postMessage`）**

- `nex.host.init`：`{ type, pluginId, slot, theme: 'light' | 'dark', skin, tokens, locale }`，加载、语言或明暗模式变化时下发（兼容旧版只读 `theme` 的插件）。
- `nex.theme.change`：`{ type, pluginId, slot, theme, skin, tokens }`，主题/皮肤/强调色实时切换时下发。
- `tokens` 仅包含固定键：`background`、`foreground`、`card`、`sidebar`、`border`、`accent`、`accentSoft`，值为通过校验的颜色字符串。
- RPC 方法 `host.theme` 返回 `{ theme, skin, tokens }`；`host.context` 同样附带这些字段。

**iframe 内 SDK（Server 在 HTML 资源注入，零构建可用）**

```js
// 读取当前主题快照：{ theme: 'dark', skin: 'default', tokens: { background, foreground, ... } }
const { theme, skin, tokens } = window.NexPlugin.theme.get();

// 仅取固定 token 对象（副本）
const accent = window.NexPlugin.theme.tokens().accent;

// 实时订阅主题/皮肤切换，返回取消订阅函数
const off = window.NexPlugin.theme.onChange((next) => {
  document.documentElement.dataset.skin = next.skin;
});
// off();

// 兼容文档约定的 window.nex.ui 命名空间
window.nex.ui.getTheme();               // 等价于 NexPlugin.theme.get()
const offUi = window.nex.ui.onThemeChange((next) => { /* ... */ });
```

也可直接在 iframe 内监听 `window.addEventListener('nex-theme-change', (e) => e.detail)`，`detail` 与 `getTheme()` 结构一致。首次渲染所需颜色由 URL 固定查询参数（`theme`、`skin`、`t_background`…`t_accent_soft`）在首帧前注入，服务端会校验字段与颜色语法，非法值自动回退到当前明/暗默认色，避免白色闪烁。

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

#### D. 无界面基础设施与渠道插件（Headless Service / Channel Plugins）

这类插件不占工作台空间（`placement: []`），只在设置页提供表单配置与连通性测试，通过 `provider.*`、`events.subscribe`、`ingest.webhook` 与核心 Hook 在后台默默赋能全站：

13. **多渠道通知推送（飞书 / 钉钉 / 企业微信 / Telegram / Bark / ntfy / 邮件 SMTP）**
    - **形态**：通过 `provider.notify` 注入通知通道，设置页配置 Webhook/Token（`type: "secret"` 自动加密不回显）并提供 **「发送测试消息」**；统一承接任务完成、审批卡点、Cron 巡检告警及其他微应用 `nex.notify()`。
14. **IM 双向遥控与远程审批网关（Telegram / 飞书 / 企微 Bot Bridge）**
    - **玩法**：`ingest.webhook` 接收群聊或私聊 `@机器人` 消息 + `agent.startSession` 拉起指定 Runner 会话执行 + `approval.resolve` 直接在手机聊天窗口点击批准/拒绝 Runner 高危操作；把任意聊天软件变成零前端的 Nex 移动遥控器。
15. **Vault 与备份远端同步适配器（WebDAV / S3 / 私有 Git / 阿里云盘）**
    - **玩法**：通过 `provider.sync` 对接坚果云、群晖 NAS、Nextcloud 或 S3，以 Local-First 本地镜像模式双向增量同步 Notes Markdown 与加密配置备份，无需官方为每家网盘写死客户端。
16. **静默内容入站沉淀器（微信转发 / 邮件收件 / 浏览器剪藏直落 Notes）**
    - **玩法**：开启 `ingest.webhook` 生成专属接收地址，收到 URL、转发文章或邮件转发后，后台静默用 `agent.complete` 提取摘要、打好标签，直接通过 `notes.write` 写入 `Inbox/YYYY-MM-DD.md` 并在飞书回一句确认，全程无需打开插件页面。
17. **自定义语音 / 多模态能力适配器（Whisper / 阿里云 STT / 矿工 OCR / TTS / Reranker）**
    - **玩法**：把本地内网部署的 Faster-Whisper、PaddleOCR 或第三方语音合成接口封装为 `provider.media` 插件，自动赋能对话语音输入、会议速记与截图识别。
18. **审计日志与用量遥测导出器（OpenTelemetry / Loki / 数据看板同步）**
    - **玩法**：订阅 `events.subscribe` 监听会话完成、Token 消耗、Runner 报错与工具审批记录，按批推送到 Prometheus/Loki/企业审计库或个人多维表格。
19. **外部企业密钥库对接（1Password / Bitwarden / HashiCorp Vault）**
    - **玩法**：通过 `provider.secrets` 挂接团队现有密钥管理系统，AI 执行命令或插件 `net.fetch` 读取 `{{vault:xxx}}` 时由服务端按需动态拉取，密钥不落 Nex 数据库，且全程对 LLM 保持红线脱敏（Redactor）。
20. **策略守卫与合规脱敏拦截器（Guardrail / DLP Plugin）**
    - **玩法**：复用 Agent Pre/Post Tool Hook（`pkg/extension`），统一禁止将内网机密文件名、生产库连接串或手机号/身份证号发送给外部公有云模型，设置页仅需开关正则规则与白名单。

### 7.2 场景 × 宿主能力需求矩阵

| 插件场景 | `storage` | `agent.tools` | `agent.complete` / `startSession` | `scheduler` & `notify` | `notes.*` | `ingest.webhook` | `net.fetch` (+Vault/Secret) | `media` (STT/图) | `events.subscribe` | `fs.scoped` / `runner.exec` | `provider.*` / `badge` / `clipboard` / `export` |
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
| **13. 多渠道通知推送** | ✅ | - | - | 自身即渠道 | - | - | ✅ | - | ✅ | - | `provider.notify` |
| **14. IM 双向遥控与审批** | ✅ | - | `startSession` | ✅ | - | ✅ | ✅ | 可选 STT | ✅ | - | `provider.notify` |
| **15. WebDAV / S3 同步适配器** | ✅ | - | - | 可选 | ✅ | - | ✅ | - | ✅ | 可选 | `provider.sync` |
| **16. 静默内容入站沉淀** | ✅ | - | ✅ | ✅ | ✅ | ✅ | ✅ | - | - | - | - |
| **17. STT / OCR / TTS 适配器** | ✅ | - | - | - | - | - | ✅ | 自身即引擎 | - | 可选本地 | `provider.media` |
| **18. 审计日志与遥测导出** | ✅ | - | - | - | - | - | ✅ | - | ✅ | - | `provider.*` |
| **19. 1Password / Vault 对接** | ✅ | - | - | - | - | - | ✅ | - | - | 可选 CLI | `provider.secrets` |
| **20. DLP 脱敏与策略守卫** | ✅ | Hook | - | 可选 | - | - | - | - | ✅ | - | - |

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

## 8. 插件打包、存储与 `api.nex.xnure.com` 分发规范

### 8.1 插件包格式（`.nexapp` 预编译归档）

市场分发的插件统一打包为单文件 `.nexapp`（标准 Zip 格式，纯 Go `archive/zip` 原生解析，零 CGO、用户环境无需安装 Node.js）：

```text
nex.channel.feishu-0.1.0.nexapp
├── manifest.json     # 元数据、minNexVersion、provides、permissions、netAllowlist、settingsSchema
├── dist/logic.js     # 预编译单文件 JS（Runner/Server Goja 直接加载，毫秒启动）
├── ui/               # (可选) 预构建前端静态资源（无 UI 插件省略）
│   ├── index.html
│   └── app.js
└── README.md
```

- **市场安装**：直接下载预编译 `.nexapp`，数十 KB 秒级完成校验与激活；
- **本地开发 / AI 现场造插件**：仍支持提交源码 `logic.ts` / 目录，由 Server 内置 `esbuild` 转译为 `dist/logic.js` 后落盘，运行期流程完全统一。

### 8.2 `api.nex.xnure.com` 市场分发协议与多源机制

市场后端设计为极简、静态友好、可直接套 OSS/R2 + CDN 的只读协议，核心仅 3 个端点：

1. **`GET https://api.nex.xnure.com/v1/plugins/index.json`**（支持 `?q=&kind=&provides=`）
   - 返回插件目录索引：`id`、`name`、`kind`（`app` / `channel` / `hook`）、`provides`、`latest_version`、`permissions`、`verified`、`icon_url`、`downloads`。
2. **`GET https://api.nex.xnure.com/v1/plugins/{id}/versions/{version}.json`**
   - 返回指定版本的完整 `manifest`、`changelog`、`min_nex_version`、`bundle_url`、`sha256` 以及 **Ed25519 签名 `signature`**。
3. **`GET /download/{id}-{version}.nexapp`**（或 302 跳转 CDN 对象存储）
   - 下载不可变版本归档包。

**多安装源统一支持**：
- **官方市场源**：默认内置 `https://api.nex.xnure.com`；
- **私有 Registry**：支持用户在设置中追加自建/企业内部市场地址；
- **离线/本地包**：支持 Web 设置页拖拽上传 `.nexapp`；
- **AI 对话生成**：在 Chat 里让 Nex 现场生成插件源码并一键转译安装。

### 8.3 `nex-server` 端双层存储（SQLite 控制面 + 磁盘不可变版本库）

不将前端静态资源或 `.nexapp` 归档塞入 SQLite BLOB，拆分为两层：

1. **SQLite（控制面、配置与插件业务数据）**：
   - 扩展 `plugins_registry`：记录 `id`、`active_version`、`source_registry`、`bundle_sha256`、`manifest_json`、`granted_permissions_json`、`settings_json`、`enabled`、`pinned_rail`；
   - `settingsSchema` 中标记 `"type": "secret"` 的字段不入 `settings_json`，自动写入 Server **加密 Vault**（key 为 `plugin:<id>:<field>`）；
   - 插件运行时数据存入 `plugin_kv` 与 `plugin_records`（按 `plugin_id` 强制隔离）。
2. **不可变版本目录（磁盘静态资产）**：
   - 每个版本按 `$DATA_DIR/plugins/<plugin_id>/<version>/` 不可变解压存放；
   - `nex-server` 将 `ui/` 挂载于 `/api/v1/plugins/{id}/ui/{version}/*`（强制严格 CSP、`sandbox="allow-scripts"` 与 `Cache-Control: immutable`）；
   - **原子升级与秒级回滚**：升级时先解压并验签到新 `<version>` 目录，通过后原子切换 `active_version`；发生兼容问题可一键切回旧版，用户业务数据与 Vault 配置零丢失。

### 8.4 Server 侧 vs Runner 侧执行分流与差量同步

| 执行位置 | 适用插件类型 | 同步与运行策略 |
| :--- | :--- | :--- |
| **Server 侧 Goja 沙箱（推荐默认）** | 通知渠道（`feishu` / `bark`）、WebDAV 同步、纯操作 `plugin_records` 的 TODO 工具、Ingress Webhook | 直接在 `nex-server` 执行，无需下发 Runner；所有 Runner 离线时通知、剪藏与 TODO 工具仍正常可用。 |
| **Runner 侧 Goja 沙箱（贴近工作区）** | Agent Loop Hook（如 `auto-continue`）、需要 `fs.scoped` / `runner.exec` 的本地工具 | `ConfigSnapshot` 仅下发轻量索引（`id + active_version + sha256`）；Runner 比对本地 `$RUNNER_DATA_DIR/plugins/<id>/<version>/` 缺失或哈希变更时，才经 HTTP `/api/internal/plugins/{id}/{version}/logic.js` 按需拉取缓存，避免大包塞爆 WebSocket 快照。 |

### 8.5 供应链安全与升级权限门禁

1. **SHA256 + Ed25519 验签**：`nex-server` 内置 `api.nex.xnure.com` 官方发布公钥；验签通过的插件展示「官方验证」标识，本地 `.nexapp` 或第三方未签名源明确标注来源风险，并校验 `min_nex_version`。
2. **权限膨胀二次审批（Permission Diff Gate）**：
   - 同权限小版本升级（如 `0.1.0 → 0.1.1`，`permissions` 与 `netAllowlist` 未扩大）允许平滑一键更新；
   - 若新版**新增了权限或外联域名**（如新增 `net.fetch`、`fs.scoped` 或新域名），系统自动挂起激活并弹窗展示权限 Diff，必须经用户显式确认授权后才切换 `active_version`。

---

## 9. 安全边界与沙箱清单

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

## 10. 分阶段演进路线

| 阶段 | 交付目标 | 核心验证标准 |
| :--- | :--- | :--- |
| **Phase 1: 工作台骨架 + Notes MVP** | 1. 左侧 Icon Rail（`Chat` / `Notes` / `Apps` / `Runners` / `Settings`）重构；<br>2. 右侧 Workbench 多 Tab 支持与 AI Companion 抽屉；<br>3. 内置 **Notes**（支持 Runner Vault + Server Vault、目录树、实时 Markdown 编辑、双链与反向链接、全文检索、`@note` + `notes_*` 工具）。 | 在 Web 端流畅编辑 Runner 上的 Markdown 笔记；Chat 中通过 `@note` 引用笔记并由 AI 修改写回磁盘；`go test ./...` 与前端测试/i18n 检查全绿。 |
| **Phase 2: Nex App Plugin 运行时 + `todo` 标杆插件** | 1. Server `plugin_kv` / `plugin_records` 表与 WebSocket 变更推送；<br>2. 扩展 `pkg/extension` 支持独立于会话的插件逻辑层（Tools + Storage API）；<br>3. 前端 `AppHostFrame`（沙箱 `iframe` + `window.nex` SDK + 主题注入 + 声明式 UI 回退）；<br>4. 内置官方参考插件 `todo`。 | 用户在 TODO 面板点击增删改查实时同步多端；在 Chat 让 AI 调用 `todo_add` 后，TODO 面板实时刷新且角标数字更新。 |
| **Phase 3: 高级能力总线 + AI 现场造插件** | 1. 补齐 Tier 2/3 能力（`notes.*`、`scheduler`、`notify`、`ingest.webhook`、`agent.complete`、`net.fetch` Vault 代理、`media.stt`）；<br>2. 落地 **「对话即开发」闭环**：用户向 Nex 描述需求（如「帮我做个订阅续费提醒小工具」），AI 直接生成 `manifest.json + logic.ts + ui/index.html`，经预览与权限确认后一键安装到工作台。 | 不依赖第三方构建环境，5 分钟内通过自然语言在 Nex 内生成一个可用并带持久化存储与定时提醒的个人微应用。 |

---

## 11. 2026-12-11 架构收敛补充：一切功能皆外部 `.nexapp` 插件

> **核心修正**：原本计划将 `Notes` 与 `WebDAV` 作为内置核心模块，现收敛为**全部业务逻辑外置到独立插件仓库（`nex-plugins`）**。Nex 主仓库仅保留通用 **Plugin Host 底座**，实现彻底解耦：

1. **Zero Business Logic in Core**：Nex Server 与 Web UI 不硬编码 Notes、WebDAV 或 Telegram 任何业务代码。
2. **纯 Go 无 Native 二进制底座**：
   - 后端无 UI / 后台服务插件使用 `runtime: "js"`（基于纯 Go `goja` + `esbuild`），零 CGO，一次打包（`.nexapp` zip）跨平台运行；预留 `runtime: "wasm"` 字段供未来按需接入纯 Go `wazero`，无需维护 Go Native（`.so`/多平台二进制）矩阵。
   - 前端微应用运行于受限 `iframe` 沙箱，通过 `postMessage` (`nex.rpc`) 调用宿主能力与 `capabilities` 发现（例如 `notes` 插件自动发现并触发已安装的 `sync.provider` 插件 `webdav-sync`）。
3. **五大通用受权原语（Primitives）**：`fs`（按声明的 `fs:scope:<name>` 隔离沙箱）、`http`（含标准 HTTP 方法、WebDAV `PROPFIND`/`MKCOL` 与大文件流式直传 `downloadToFS`/`uploadFromFS`）、`secrets`（AES-256-GCM 密文托管，不回传明文）、`kv`（插件隔离键值存储）、`events & scheduler`（系统通知事件总线分发给 `notify.channel` 插件，定时任务触发带 `scheduler` 权限插件）。
4. **独立插件仓库拆分**：首批三个官方插件 `nex-plugin-telegram-notify`、`nex-plugin-webdav-sync`、`nex-plugin-notes` 均独立存放于 `nex-plugins` 仓库并打包为 `.nexapp`，支持本地目录实时挂载调试与归档安装。
