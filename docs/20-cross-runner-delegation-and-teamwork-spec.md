# 20. 跨 Runner 子智能体委派与 Teamwork 协作规范 (Cross-Runner Delegation & Teamwork Spec)

- **状态**: Draft / Approved Architecture
- **更新日期**: 2026-04-16
- **关联文档**:
  - [01-architecture-spec.md](./01-architecture-spec.md)
  - [02-client-and-protocol-spec.md](./02-client-and-protocol-spec.md)
  - [05-subagent-concurrency-spec.md](./05-subagent-concurrency-spec.md)
  - [15-credentials-and-env-spec.md](./15-credentials-and-env-spec.md)
  - [16-goal-mode-spec.md](./16-goal-mode-spec.md)
  - [18-sidebar-and-teamwork-ui-spec.md](./18-sidebar-and-teamwork-ui-spec.md)
  - [19-webrtc-display-and-computer-use-spec.md](./19-webrtc-display-and-computer-use-spec.md)

---

## 1. 背景与核心定位

在多设备研发工作流中，开发者通常在主力机（如 macOS）编写代码，同时连接有 Windows 测试机、Linux 构建/GPU 服务器或内网跳板机等 `nex-runner`。典型高频需求包括：

- **跨平台桌面应用构建与真机测试**：在 macOS 上修改应用代码（尚未提交 Git）后，同时派发任务到 macOS、Windows、Linux 三台 Runner 并行编译、跑单测、甚至启动 GUI 做冒烟截图验证，最后将结果、报错定位、构建产物和可选修复补丁自动汇总回当前会话。
- **异构算力/环境借调**：将重型容器测试、GPU 推理、特定内网服务排查委派给具备对应硬件或网络边界的 Runner。
- **多 Agent 复杂工程协同（Teamwork）**：在大型需求中由 Coordinator 编排多个跨设备角色协同推进。

### 1.1 已确定的核心架构决策

1. **底座通用，模式解耦（Always Available Primitive）**：
   - 跨 Runner 委派是 Nex 的**通用底层原语**，在**普通开发对话**、**Goal Mode（`/goal`）** 和 **Teamwork 模式**中均直接可用，无需强制新建独立会话或提前切换模式。
   - **Teamwork 模式**是在该底座之上叠加的高层编排形态（Coordinator 角色定位、共享任务板 Task Board、成员间 Mailbox 通信、持久团队成员池）。
2. **统一采用 Subagent（子会话）形态，而非新建平级会话**：
   - 跨 Runner 任务在存储模型上复用了 `sessions` 表已有的 `parent_session_id`、`parent_tool_call_id`、`depth = 1` 与 `runner_id`（指向目标 Runner）字段。
   - 优势：结果自动闭环回流主 Agent 上下文、绝不污染主侧边栏（主列表仍只占父会话 1 行，展开见 [18-sidebar-and-teamwork-ui-spec.md](./18-sidebar-and-teamwork-ui-spec.md) Drill-Down）、主会话 Stop 可毫秒级跨机级联取消、远端高危命令审批直接冒泡至父会话 UI。
   - **逃生门**：UI 在子会话详情页提供可选的「转为独立会话 / Detach」操作，方便在发现深度平台问题时切到目标 Runner 单独排查。
3. **控制面与数据面严格分离（WS 信令 + HTTP 流式传输）**：
   - WebSocket（`/ws/runner`）仅承载控制信令、事件摘要与心跳；
   - 代码增量包（Bundle/Patch）与大体积构建产物（`.dmg` / `.exe` / `.AppImage` / 截图 / 完整日志）一律走 `nex-server` 的 **HTTP 流式暂存接口**，绝不阻塞 WebSocket 通道。
4. **保持 Prompt Prefix Cache 命中与零 CGO 铁律**：
   - 不把易变的在线 Runner 列表硬塞进静态 Core System Prompt，改用按需工具 `list_runners` 查询；
   - 全部服务端与 Runner 逻辑严守纯 Go（`CGO_ENABLED=0`）单二进制构建。

---

## 2. 端到端系统拓扑

```text
┌──────────────────────────────────────────────────────────────────────────────┐
│ Web / Desktop / Mobile Client                                                │
│  • 主会话流：展示父对话 + 跨 Runner Subagent 状态卡片 + 审批冒泡 + 产物下载   │
│  • Sidebar Drill-Down (Spec 18)：按需点击进入团队视图查看 [Mac]/[Win]/[Linux] │
└──────────────────────────────────────┬───────────────────────────────────────┘
                                       │ /ws/client & /api/*
                                       ▼
┌──────────────────────────────────────────────────────────────────────────────┐
│ nex-server (Control Plane + Ephemeral Data Relay)                            │
│  1. Runner Registry：在线状态、延迟、自动探测环境画像、人工描述/标签/委派策略 │
│  2. Team Router：路由 team.spawn / team.steer / team.cancel / team.result     │
│  3. Approval & Event Bridge：子会话事件落库 + 摘要聚合推父流 + 审批双向冒泡   │
│  4. Ephemeral Transfer Store (HTTP, TTL 清理)：                               │
│     • /api/internal/teamwork/bundles   (源码增量快照 & Patch 回传)            │
│     • /api/internal/teamwork/artifacts (构建安装包 / 截图 / 日志产物)         │
└───────────────┬──────────────────────────────────────────┬───────────────────┘
                │ /ws/runner + HTTP                        │ /ws/runner + HTTP
                ▼                                          ▼
┌────────────────────────────────────┐    ┌────────────────────────────────────┐
│ Source Runner (例: run_macm4)      │    │ Target Runner (例: run_win11/linux)│
│  • 主会话 (depth=0)                │    │  • 子会话 (depth=1, 独立 Loop)     │
│  • list_runners() 发现可用节点     │    │  • WorkspaceSync Unpack 到持久槽位 │
│  • WorkspaceSync PackSnapshot()    │    │    (保留 node_modules/target 缓存) │
│    (git stash create 零污染打包)   │    │  • 执行编译/测试/GUI 冒烟验证      │
│  • RemoteSpawner 发起跨机委派      │    │  • publish_artifact() 上传产物     │
│  • 接收汇总结论 / Artifact / Patch │    │  • 可选生成 git diff Patch 回传    │
└────────────────────────────────────┘    └────────────────────────────────────┘
```

---

## 3. Runner 发现与能力画像（解决“有哪些 Runner、什么环境、干什么用”）

### 3.1 双层画像模型：自动探测 + 人工语义

光有 `os/arch` 无法让模型准确判断“哪台机器能编 Windows 安装包、哪台有 GPU、哪台连着公司内网”。Runner 画像由两层构成：

#### A. 自动探测层（Runner 侧采集，随 `runner.hello` 上报并在重连/定期刷新）

在 `pkg/protocol/frames.go` 的 `RunnerHelloPayload` 中新增可选 `Environment *RunnerEnvironmentProfile` 字段（缓存在 Server 内存的在线 Runner 状态中，不频繁写 SQLite）：

```go
type RunnerEnvironmentProfile struct {
	CPUCores       int               `json:"cpu_cores,omitempty"`
	MemoryGB       int               `json:"memory_gb,omitempty"`
	GPUs           []string          `json:"gpus,omitempty"`            // 如 ["Apple M4", "NVIDIA RTX 4090"]
	HasGUI         bool              `json:"has_gui,omitempty"`         // 是否具备可用桌面会话（可用于桌面应用冒烟/Computer Use）
	BrowserReady   bool              `json:"browser_ready,omitempty"`   // Browser Use 是否可用
	Toolchains     map[string]string `json:"toolchains,omitempty"`      // 白名单探针: {"go":"1.24.2","node":"22.14","cargo":"1.85","docker":"27.5","xcodebuild":"16.2","cl":"19.42"}
	LocalMCPs      []string          `json:"local_mcps,omitempty"`      // 仅装在本机的 MCP 命名空间，如 ["ida"]
	KnownRepos     []KnownRepoHint   `json:"known_repos,omitempty"`     // 已知 Git 仓库索引，用于代码同步加速与路径发现
	ProbedAt       int64             `json:"probed_at,omitempty"`
}

type KnownRepoHint struct {
	RemoteFingerprint string `json:"remote_fingerprint"` // 规范化后的 origin remote 标识（去除凭证），如 "github.com/nex-harness/nex"
	LocalPath         string `json:"local_path"`         // 本机工作区路径
	HeadSHA           string `json:"head_sha,omitempty"` // 最近一次观测到的 HEAD（仅作辅助路径提示，不直接用作持久构建槽位增量基线）
}
```

- **探测约束**：
  - 工具链探测限定在轻量白名单（`git`, `go`, `node`, `npm`, `pnpm`, `bun`, `python3`, `uv`, `cargo`, `rustc`, `docker`, `podman`, `xcodebuild`, `swift`, `cl`, `msbuild`, `cmake`, `gcc`, `clang`, `flutter`, `adb`, `xvfb-run`），单命令超时 `<= 500ms`，并发探测总耗时 `< 1.5s`，异步执行不阻塞 Runner 上线。
  - `KnownRepos` 仅扫描 `workspace_default` 下一级目录及最近活跃会话的工作目录（上限 50 个），绝不全盘递归扫描；上报前强制剥离 URL 中的用户名/Token。

#### B. 人工语义层（Server SQLite 持久化，Settings UI 可编辑）

在 `runners` 表（`pkg/store/schema.go`）新增两列（沿用现有 `tags_json` 列）：

| 字段 | 类型 | 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| `description` | `TEXT` | `''` | 自然语言角色说明，例如 `"Windows 11 真机，带 MSVC/NSIS，用于桌面端打包与 GUI 冒烟验证"` |
| `delegation_policy` | `TEXT` | `'allow'` | 跨 Runner 委派策略：`allow`（允许读写委派）/ `read_only`（仅允许只读类子智能体）/ `deny`（禁止被其他 Runner 自动委派，适用于生产机） |

> 实践原则：一句清晰的 `description` + 几个 `tags` + 探测到的 `toolchains`，对 LLM 路由决策的准确度远高于堆砌原始系统日志。

### 3.2 面向 LLM 的暴露方式（不破坏 Prompt Cache）

1. **System Prompt 侧**：在稳定的 Harness 提示中仅增加一句话引导（不写入动态 Runner 列表，保证前缀缓存 100% 稳定）：
   - 当任务涉及特定 OS、硬件、跨平台构建测试或用户明确要求跨设备执行时，先调用 `list_runners` 查询在线 Runner 及其环境画像，再通过 `subagent(target_runner_id=...)` 委派。
2. **新增内置工具 `list_runners`**：
   - 入参：`include_offline?: boolean`、`tag?: string`、`os?: string`。
   - 执行：当前 Runner 通过 `CallServerRPC` 发送 `team.runners_list` 帧给 `nex-server`（自动附带当前工作区的 `remote_fingerprint`）。
   - 返回紧凑 JSON 列表：每个节点包含 `id`, `name`, `is_local`, `online`, `os`, `arch`, `latency_ms`, `description`, `tags`, `delegation_policy`, `toolchains`, `gpus`, `has_gui`, `local_mcps`, `matched_repo_path`（若目标机已有当前仓库的本地路径或缓存槽位）。
   - **槽位基线协商**：`git_snapshot` 打包前不依赖 `KnownRepos.HeadSHA`，而是通过 `team.sync_probe`（或 `team.runners_list` 附带查询）向目标 Runner 获取 `~/.nex-runner/teamwork-slots/<repo-hash>/` 内各槽位已有的最近快照 commit 列表（`slot_heads`）与缓存基线，确保 `merge-base` 计算精确可靠。

---

## 4. 代码与工作区同步方案（解决“编程类工作代码怎么同步”）

跨 Runner 编程协作切忌一开始就做“全天候双向实时文件同步”（跨 OS 文件锁、大小写、换行符、`node_modules` 极易污染工作区）。本规范采用**按任务粒度触发、零污染源工作区、保留远端依赖缓存**的分级同步策略。

### 4.1 同步模式矩阵 (`sync_mode`)

`subagent` 工具在跨 Runner 委派时支持 `sync_mode` 参数，默认 `auto`：

| 模式 | 适用场景 | 同步机制 |
| :--- | :--- | :--- |
| `auto`（默认） | 绝大多数编程/构建/测试任务 | 当前工作区是 Git 仓库 → 自动选 `git_snapshot`；非 Git 目录 → 选 `files_cas`；若调用方显式传了 `target_workdir` 且未要求同步 → 选 `none` |
| `git_snapshot` | 主力机改了一半未 commit 的代码，需去多端构建/测试/验证 | **核心默认机制**：零污染快照 + 增量 Bundle/Patch 经 Server HTTP 中转 + 远端持久槽位检出 |
| `git_branch` | 两台机器共享同一内网/云端 Git Remote（如 Gitea/GitHub）的大仓协作 | 推送至专用命名空间 `refs/nex-team/<session>/<subagent>`，目标机 fetch 检出，结束后可自动清理 |
| `files_cas` | 非 Git 仓库（临时脚本、实验目录、配置文件集） | 遵循忽略规则计算文件 Manifest（路径 + SHA256），差量打包 `.tar.zst` 经 Server 中转 |
| `none` | 直接操作目标 Runner 本机已有目录（如运维、内网私有仓、共享 NFS/SMB） | 零同步，直接使用 `target_workdir`（或目标机 `matched_repo_path` / `workspace_default`） |

### 4.2 核心机制详解：`git_snapshot` + 持久构建槽位（Persistent Build Slot）

以“Mac 上未提交代码同步到 Windows / Linux 做桌面应用构建测试”为例：

#### 阶段 1：源 Runner 零污染快照（绝不修改用户当前工作区）

1. 使用临时索引文件 `GIT_INDEX_FILE=<tmp>` 复制当前 `.git/index`，执行 `git add -A`（遵循 `.gitignore`）后，**必须立即执行 `git rm --cached --ignore-unmatch`** 对敏感文件硬黑名单（`.env`, `.env.*`, `*.pem`, `*.key`, `*.p12`, `*.mobileprovision` 等）进行二次强制剔除（防止已被 track 或遗漏 ignore 的凭据被打包），最后通过 `git write-tree` + `git commit-tree` 创建一个**游离临时快照 commit `S`**（不创建分支、不修改 `HEAD`、不改动用户的 staged/unstaged 状态）。
2. **基线协商与增量/全量降级**：通过 `team.sync_probe` 向目标 Runner 查询同 `remote_fingerprint` 持久槽位的 `slot_heads`，并在源 Runner 本地逐一验证 `git merge-base --is-ancestor` / 共同祖先 `B`：
   - **找到共同祖先 `B`（95% 复测场景）**：执行 `git bundle create delta.bundle B..S`（只打包极小的增量 commit 与未提交改动，通常几 KB ~ 几百 KB）。
   - **无共同祖先 / 槽位为空 / 本地曾 rebase 导致浅历史断链**：直接由源 Runner 生成浅层全量包（`git bundle create full.bundle --depth=50 S` 或 `git archive` + 精简 `.git` 包），不采用“目标机单独 shallow clone 后再叠 `delta.bundle`”的脆弱链路（避免 shallow boundary mismatch 失败），限制最大体积（默认 `100 MB`，可在 Server 配置）。
   - **子模块与大文件边界**：Phase 2 默认不同步 Git Submodule 的未提交脏改动及 Git LFS 未拉取的外部大对象；如有需要需显式提示或通过 `files_cas` / Artifact 传递。
3. 源 Runner 将打包文件通过 HTTP `POST /api/internal/teamwork/bundles` 上传至 `nex-server`，获得 `bundle_id`、`sha256` 和元数据。

#### 阶段 2：目标 Runner 持久构建槽位检出（秒级增量编译的关键）

桌面应用（Electron / Tauri / Flutter / Go+WebUI）每次冷安装 `node_modules` 或冷编译 Rust `target/` 动辄数分钟。因此目标 Runner **不每次创建空目录**，而是维护按仓库隔离、有槽位上限（默认每仓库最多 `2–3` 个槽位，防止无限制复制依赖目录撑爆磁盘）的持久槽位池：

```text
~/.nex-runner/teamwork-slots/<repo-hash>/
  ├── slot-0/    (主构建槽位，由 Runner 进程内 sync.Mutex 槽位池管理)
  └── slot-1/    (仅当同一仓库同时有并发任务占用了 slot-0 时自动按需派生)
```

检出步骤（`preserve_cache` 默认 `true`）：
1. 从目标 Runner 进程内 **`sync.Mutex` 槽位池**获取空闲槽位（单机单 `nex-runner` 进程模型下避免依赖 Windows 不支持的 POSIX `flock`；优先复用上次用过的 `slot-0`）。
2. 通过 HTTP `GET /api/internal/teamwork/bundles/{bundle_id}` 拉取增量包并在槽位内 `git bundle unbundle` / `git fetch`。
3. 执行 `git checkout --detach <S>` + `git reset --hard <S>`。
4. 清理多余未跟踪源码文件，但**显式保护依赖与构建缓存目录**（`git clean -fd -e node_modules/ -e target/ -e .cargo/ -e .venv/ -e vendor/ -e build/ -e dist/ -e .gradle/ -e .next/`，并支持读取仓库内 `.nex-sync-keep` 自定义保留列表）。
5. 跨 OS 卫生处理与进程树回收：远端检出遵循目标机 Git `core.autocrlf` / `.gitattributes`，避免 Windows 换行符干扰构建脚本；每个跨机子会话结束或被取消时，**强制清理其派生子进程树**（Unix Process Group / Windows Job Object），防止冒烟启动的 `.exe` 残留句柄导致下一轮 `git checkout` / `git clean` 文件占用失败。

#### 阶段 3：远端改动回传（只传 Patch，绝不盲盖主工作区）

如果远端 Subagent 是 `worker` 且修改了代码（例如顺手修复了一个 Windows 编译错误并验证通过）：
1. 任务结束时，目标 Runner 对比起始快照 `S` 与结束状态，生成标准 Unified Diff（含新增文本文件，排除忽略目录与超大二进制）。
2. 若存在变更，将 Patch 上传至 `bundles` 接口，随任务结果返回 `{ patch_id, files_changed, additions, deletions, diff_preview }`。
3. **冲突裁决权归主 Agent 与用户**：主 Runner 绝不自动覆盖用户正在编辑的脏工作区；主 Agent 可读取 `diff_preview` 后决定在本机用 `edit` / `git apply` 合入，或交由用户在 UI 中审查确认。

### 4.3 同步安全红线

1. **绝不随代码同步本地密钥**：严格遵守 `.gitignore`，并额外内置硬排除规则（`.env`, `.env.*`, `*.pem`, `*.key`, `*.p12`, `*.mobileprovision`, `.npmrc` 含 token 等默认禁止打包）。远端构建所需的签名密钥/环境变量必须走目标机本地环境或 Nex 现有 Credentials 体系（[15-credentials-and-env-spec.md](./15-credentials-and-env-spec.md)）。
2. **禁止越界写目标机主仓库**：跨 Runner 同步任务永远只落在 `~/.nex-runner/teamwork-slots/` 隔离槽位中，绝不覆写目标机用户在自己项目目录里正在开发的代码（除非 `sync_mode: "none"` 且显式指定目标路径）。
3. **体积与清理保护**：单次同步包默认上限 `100 MB`；Server 侧临时 Bundle 默认 TTL `24h` 自动回收；Runner 侧槽位支持按 LRU 上限与 Settings 页面一键清理缓存。

---

## 5. 跨 Runner Subagent 协议与生命周期

### 5.1 扩展 `subagent` 工具与新增 `publish_artifact` 工具

1. **`subagent` 工具参数扩展**（兼容现有单机参数，全部新增字段可选）：
   ```json
   {
     "agent_type": "worker",
     "prompt": "Build the desktop app on Windows, run unit tests and launch smoke check.",
     "target_runner_id": "run_win11",
     "sync_mode": "auto",
     "target_workdir": "",
     "preserve_cache": true,
     "run_in_background": true,
     "model": ""
   }
   ```
   - 当 `target_runner_id` 为空或等于本机 `RunnerID` 时，沿用现有 `LocalExecutor` 协程路径（100% 离线可用）；
   - 当 `target_runner_id` 为其他 Runner 时，由 `subagent.Manager` 分发至新增的 `RemoteExecutor`；跨 Runner 委派**默认 `run_in_background: true`**（或对同步调用设置超时后自动转后台），避免数分钟的多端编译/测试长期阻塞父会话单轮 tool；
   - **Model / Provider 可见性处理**：若父会话指定的 Provider 因 `AllowedRunnerIDs` 对目标 Runner 不可见，优先匹配目标 Runner 上同名/同源的可用模型，其次回退到目标 Runner 默认启用模型；若目标 Runner 无任何可用模型，则在 `team.spawn` 阶段快速拒绝并给出明确错误。
2. **新增 `publish_artifact` 工具（供 Subagent / 主 Agent 回传文件产物）**：
   - 入参：`path`（本地文件路径）、`name?`（展示名）、`kind?`（`binary` | `screenshot` | `log` | `report` | `other`）。
   - **路径沙箱校验**：执行前必须通过 `filepath.EvalSymlinks` 解析真实路径，强制校验文件位于当前 Subagent 的 `workDir`（或持久构建槽位目录）内，严禁通过相对路径或软链接越界上传 `~/.ssh/*` 等宿主机敏感文件。
   - 执行：Runner 通过 HTTP `POST /api/internal/teamwork/artifacts` 流式上传至 `nex-server`，返回轻量元数据 `{ artifact_id, name, kind, size_bytes, sha256, download_url }`。
   - 效果：大安装包（`.dmg`/`.exe`/`.AppImage`）和截图不会塞进 LLM 上下文，但主 Agent 可以引用下载链接、按需查看失败截图（若为图片且体积合适），用户在 Web/Desktop UI 中可直接预览或下载。

### 5.2 新增 WebSocket 协议帧（控制面）

参照现有 `mcp_relay_v1`（`CapabilityMCPRelay`）范式，新增能力标识 `const CapabilityTeamworkV1 = "teamwork_v1"`，并在 `pkg/protocol/frames.go` 中定义以下帧类型（中止与运行中纠偏直接复用现有 `session.abort` / `session.steer` 协议，避免维护重复状态机）：

| 帧类型 | 方向 | 说明 |
| :--- | :--- | :--- |
| `team.runners_list` | Runner → Server (RPC) | 查询全部可用 Runner 实时状态、环境画像、委派策略与仓库匹配提示 |
| `team.sync_probe` | Source Runner → Server → Target Runner (RPC) | 查询目标 Runner 持久槽位中指定 `remote_fingerprint` 的已有快照列表（`slot_heads`），用于精确计算最小增量 `bundle` |
| `team.spawn` | Source Runner → Server → Target Runner | 发起跨 Runner 子会话创建（含 `parent_session_id`、`child_session_id`、`agent_type`、`prompt`、`permission_mode`、`sync_spec`、`bundle_id`、`model`） |
| `team.spawn_ack` | Target Runner → Server → Source Runner | 确认子会话已启动（返回生效的 `work_dir` 与槽位状态）或同步/策略拒绝错误 |
| `team.steer` | Source Runner → Server → Target Runner | 对应 `send_message`：运行中直接复用 `session.steer` 语义即时注入；若目标子会话已结束，则薄封装唤醒 Resume |
| `session.abort`（复用） | Source Runner / Server → Target Runner | 级联中止或单任务停止（父会话 Stop 时 Server 按各活跃子会话的 `child.RunnerID` 广播 `session.abort`，无需独立 `team.cancel` 状态机） |
| `team.progress` | Target Runner → Server → Source Runner | 低频聚合状态心跳（`syncing` / `running` / `waiting_approval` + 当前工具摘要），驱动父流状态卡片防刷屏 |
| `team.result` | Target Runner → Server → Source Runner | 终态回传：`status`（`completed`/`failed`/`canceled`）、`summary`、`artifacts[]`、`patch_ref`、`duration_ms`、`usage` |

### 5.3 HTTP 数据面端点（大文件传输）

- **地址推导**：Runner 侧访问 Server HTTP 数据面端点一律复用现有的 `serverHTTPOrigin(n.cfg.ServerWSURL)` 推导，不强依赖用户手动配置 `PublicBaseURL`。

| 端点 | 鉴权 | 用途 |
| :--- | :--- | :--- |
| `POST /api/internal/teamwork/bundles` | Runner `AuthToken` | 流式上传代码快照包或回传 Patch（`Content-Encoding: zstd/gzip`，校验大小上限） |
| `GET /api/internal/teamwork/bundles/{id}` | Runner `AuthToken` | 目标 Runner 流式下载快照包 / 源 Runner 拉取回传 Patch |
| `POST /api/internal/teamwork/artifacts` | Runner `AuthToken` | 流式上传构建产物/日志/截图（默认单文件上限可配置，如 `512 MB`，TTL `72h`） |
| `GET /api/artifacts/{id}` | Client Auth / Runner Token | Web/Desktop/Mobile 用户下载安装包或预览测试截图；**安全响应头**：强制 `X-Content-Type-Options: nosniff`，对非安全图片白名单（包括 `.html` / `.svg` 等可执行类型）一律下发 `Content-Disposition: attachment`，杜绝同源 XSS |

### 5.4 权限交集、审批冒泡与故障恢复

1. **三重权限收敛**：
   - 远端 Subagent 最终有效权限 = **`父会话权限模式` ∩ `子角色允许工具集` ∩ `目标 Runner 的 delegation_policy`**。
   - 若目标 Runner 设为 `deny`，Server 在 `team.spawn` 阶段直接拒绝；若设为 `read_only`，仅允许 `explore`/`reviewer` 等只读角色执行。
2. **跨机审批冒泡与精准回包**：
   - 当远端 Runner 在 `interactive` 模式下触发高危命令审批或 UI 交互请求时，其 `approval_requested` / `ui_prompt_requested` 事件携带 `session_id = child_session_id`、`parent_session_id`、`runner_id = target_runner_id` 和 `subagent_meta`。
   - **双路推流**：`nex-server` 在 `ingestRunnerSessionEvent` 中除推送给 `child_session_id` 订阅者外，还同步冒泡推送给正在查看 `parent_session_id` 的前端客户端；前端审批卡片明确展示目标 Runner 名称/徽章（如 `[Win11]`），防止用户误批。
   - **精准路由**：前端发送 `approval.resolve` / `ui.resolve` 时显式携带 `child_session_id`（或由 Server 维护 `approval_id -> target_runner_id` 索引），`forwardControlToRunner` 据此准确路由回目标 Runner，避免按父 `session_id` 错发给源 Runner。
3. **断网与超时治理**：
   - 若目标 Runner 在执行中途离线，Server 保留宽限期（默认 `60s`）等待重连；超时未重连或源会话中止时，Server 合成 `team.result(status="failed", error="target runner disconnected")` 回传给父会话，避免父会话无限挂起。
   - 硬锁定 `max_depth = 1` 不变：远端 Subagent 物理剥离 `subagent` 与 `list_runners` 工具，彻底杜绝跨机链式套娃。

---

## 6. 旗舰场景端到端走查：桌面应用三端构建与测试

> 场景：用户在 `run_macm4`（macOS）开发一个跨平台桌面应用，代码修改完成尚未 `git commit`，在**普通开发对话**中输入：
> “帮我在 macOS、Windows 和 Linux 上把当前代码都构建一遍，跑完单测并做启动冒烟检查，把结果、失败原因和安装包整理给我。”

1. **发现节点**：主 Agent 调用 `list_runners()`，识别出 3 个在线目标：`run_macm4`（local，darwin/arm64）、`run_win11`（online，windows/amd64，带 GUI + MSVC）、`run_linux_dev`（online，linux/amd64，带 xvfb + Docker）。
2. **一次快照，多端复用**：主 Runner 生成 1 份零污染临时快照 commit `S`；针对 `run_win11` 和 `run_linux_dev` 分别计算相对各自缓存基线的差量包上传至 Server（若两者基线一致，直接复用同一个 `bundle_id`）。
3. **并行扇出**：主 Agent 同轮发起 3 个并发 `subagent` 调用：
   - 本地 `run_macm4`：在本地 worktree 执行 macOS 构建、单测，并发布 `.dmg` 产物；
   - 远端 `run_win11`：在持久构建槽位增量更新源码（保留 `node_modules`/`target`），跑 Windows 构建与单测，启动生成的 `.exe` 截一张窗口图调用 `publish_artifact` 上传；
   - 远端 `run_linux_dev`：在持久构建槽位跑 Linux 构建、单测及 `xvfb` 冒烟启动，上传 `.AppImage` 和测试报告。
4. **过程观测与纠偏**：主会话流展示一张紧凑的三端并行进度卡片（`[Mac] 完成` / `[Win] 测试中` / `[Linux] 构建中`）；用户可随时点进 Sidebar Drill-Down 查看任意一端的实时日志，或通过 `send_message` 中途纠偏。
5. **结果汇总与自动闭环**：
   - 三端完成后，主 Agent 收到各自精炼总结 + 产物链接（`.dmg`/`.exe`/`.AppImage` 与冒烟截图）+ 若 Windows 报错，同时收到 Windows Worker 定位出的具体文件行号或验证过的修复 Patch。
   - 若用户使用 `/goal`（Goal Mode），主 Agent 可自动在 Mac 上修复跨平台问题，再次发起秒级增量三端复测，直至三端全绿。

---

## 7. Settings UI、Sidebar 与多端体验

遵循项目端到端规范（Server 持久化 + `ConfigSnapshot` 同步 + Settings UI + 双语 i18n）：

1. **Settings → Runners（`clients/web/src/features/SettingsRunners.tsx`）**：
   - 每台 Runner 卡片新增可编辑项：**角色描述（Description）**、**标签（Tags）**、**跨机委派策略（Allow / Read-only / Deny）**。
   - 展开详情展示自动探测到的只读环境画像（CPU/RAM/GPU、工具链版本标签、GUI/Browser 可用性、本机 MCP 列表），以及「清理 Teamwork 构建缓存」操作按钮。
2. **对话流与 Sidebar Drill-Down（衔接 Spec 18 Phase 2）**：
   - 普通会话一旦产生 Subagent（本地或跨 Runner），侧边栏该行出现 `⚡ active/total` 徽标；点击进入 Drill-Down 列表，每个成员行清晰展示目标 Runner 徽章（`[M4]` / `[Win]` / `[Linux]`）与实时状态。
   - 产物（Artifact）在主对话和子会话中渲染为结构化附件卡片（安装包显示文件名、体积、SHA256 与一键下载；截图支持内联预览）。
   - 子会话详情页右上角提供「转为独立会话（Detach）」入口，按需将其脱离父子关系或 Fork 到目标 Runner 继续深聊。
3. **i18n 要求**：所有新增 UI 文案严格同步添加到 `en-US.ts` 与 `zh-CN.ts`，零硬编码语言判断。

---

## 8. 分阶段落地路线图

### Phase 1：Runner 画像、发现与无同步跨机委派（MVP）
- **目标**：先跑通“看得见、派得出、停得住、能审批”。
- **交付**：
  1. `runners` 表新增 `description`、`delegation_policy`；`RunnerHelloPayload` 增加 `Environment` 轻量探针；Settings UI 支持编辑描述/标签/委派策略并查看环境画像。
  2. 新增 `list_runners` 工具与 `team.runners_list` RPC。
  3. `subagent.Manager` 接入 `RemoteExecutor`，实现 `team.spawn` / `team.steer` / `session.abort`（跨机级联复用）/ `team.progress` / `team.result` 与审批跨机冒泡（暂只支持 `sync_mode: "none"`），并处理 `AllowedRunnerIDs` 模型回退策略。
  4. 端到端集成测试（Mock 2 个 Runner + 1 个 Server 验证跨机 spawn、steer、cascade cancel、delegation policy 拦截、approval bubbling）。

### Phase 2：零污染代码同步与 Artifact 产物通道（跑通三端桌面构建闭环）
- **目标**：完整跑通“Mac 改未提交代码 → 三端并行增量构建测试 → 拿结果/截图/安装包/Patch”。
- **交付**：
  1. 新增 `pkg/harness/workspacesync` 包，实现 `git_snapshot`（临时索引零污染打包 + 敏感文件二次剔除 + `team.sync_probe` 差量 bundle 与降级全量包）、目标机 `sync.Mutex` 持久构建槽位池（保留依赖缓存 + 上限控制 + 进程树强清理）、Patch 回传，以及 `files_cas` / `git_branch` 模式。
  2. `nex-server` 新增 HTTP 流式 `/api/internal/teamwork/bundles` 与 `/api/internal/teamwork/artifacts`（含 TTL 清理、体积限流与 `/api/artifacts/{id}` 安全下载响应头）。
  3. 新增带路径沙箱校验的 `publish_artifact` 工具；前端渲染 Artifact 卡片与 Patch 预览。
  4. 覆盖 macOS / Linux / Windows 路径分隔符、换行符、`.gitignore` 敏感文件过滤与缓存保留的单元测试。

### Phase 3：Teamwork 高层编排与 Sidebar Drill-Down UI
- **目标**：在通用跨 Runner 底座上叠加完整 Teamwork 协作模式。
- **交付**：
  1. 落地 [18-sidebar-and-teamwork-ui-spec.md](./18-sidebar-and-teamwork-ui-spec.md) Phase 2 侧边栏单列 Drill-Down 视图与「Detach 为独立会话」。
  2. 推出 Teamwork 编排模式（`/teamwork` 或模式切换）：引入 Coordinator 系统提示词、共享 Task Board（依赖与认领）、成员间 Mailbox（允许 QA Worker 直接向 Dev Worker 投递缺陷并触发协作）。
  3. 配合 Goal Mode（`/goal`）支持跨平台验证闭环。
