# 25. Worktree Management & Isolation Spec

> Status: Design Spec (Approved Direction: Option C — First-Class Worktree Entity + Flat Sidebar + External Unified Storage + Full Landing Loop)

## 1. 背景与设计目标

随着并行多会话、Teamwork Subagent 以及外部 ACP Agent 在 Nex 中的普及，多个任务同时修改同一份主仓库工作目录极易产生文件覆盖、暂存区污染与分支切换冲突。此前 Nex 仅在 [pkg/harness/subagent/manager.go](../pkg/harness/subagent/manager.go) 中为 Subagent 提供了仓内临时 `.nex/worktrees/<subID>` 隔离，缺乏前端可视管理、统一环境引导、变更回流（Apply / Handoff / Merge / PR）以及主会话级的 Worktree 能力。

本规范定义 Nex-v3 统一的 **Git Worktree 一等资源体系**，目标如下：

1. **统一底座（Single Source of Truth）**：用户主动创建的 Worktree 会话、Agent 自主调用 `enter_worktree`、Subagent `isolation: "worktree"`、以及 ACP 外部 Agent 会话，全部共用同一套 Worktree 生命周期引擎与数据模型。
2. **仓外统一存储（Zero Main-Repo Pollution）**：所有托管 Worktree 统一落盘在 Runner 数据目录外置空间（默认 `~/.nex/worktrees/<repo-slug>-<hash8>/<wt-id>`），彻底避免污染主仓 `git status`、IDE 索引与文件监听器。
3. **方案 C：底层一等实体 + 侧边栏默认平铺**：
   - 底层 `Worktree` 是独立于 `Session` 的一等对象，支持 `1 Worktree ↔ 0..N Sessions`（既支持一键单会话隔离，也支持复用同一功能分支 Worktree 开多个并行对话）。
   - 侧边栏延续 [18-sidebar-and-teamwork-ui-spec.md](./18-sidebar-and-teamwork-ui-spec.md) 的两层空间稳定结构（`Project -> Session` 平铺），Worktree 会话通过轻量分支徽标区分，项目行提供 `[⎇ N]` 聚合管理与复用入口。
4. **多 Runner 原生适配**：Worktree 物理位于各 Runner 本地磁盘，Server 负责元数据持久化、跨客户端同步与状态聚合，Web / Desktop / Mobile 客户端远程无感操控任意在线 Runner 上的 Worktree。
5. **全链路闭环**：覆盖创建、`.worktreeinclude` 忽略文件复制、Setup/Teardown Hook、右侧 Diff 审查（支持相对 Base 完整分支 Diff）、**Apply 回主仓**、**Handoff（Local ↔ Worktree 双向切换）**、**本地 Merge / Sync Base**、**Push & Create PR + CI 跟踪**，以及安全清理与自动 GC。

---

## 2. 总体架构与核心不变量

```text
+-----------------------------------------------------------------------+
|                       Clients (Web / Desktop / Mobile)                |
|  - Composer [Local | Worktree]   - ProjectSidebar [⎇ N] Drill-Down   |
|  - Conversation Header Actions   - WorkbenchSidebar (Diff/Landing)    |
|  - Settings -> Worktrees                                              |
+-----------------------------------+-----------------------------------+
                                    | HTTP REST + WS Events
+-----------------------------------v-----------------------------------+
|                             Nex Server                                |
|  - SQLite `worktrees` table + `sessions.(worktree_id, project_path)`  |
|  - `ConfigSnapshot.WorktreeSettings` sync to all Runners              |
|  - Routing Worktree RPCs to target `runner_id`                        |
+-----------------------------------+-----------------------------------+
                                    | Runner WS RPC (`runner.worktree`)
+-----------------------------------v-----------------------------------+
|                           Nex Runner (per machine)                    |
|  - `pkg/harness/worktree.Manager`                                     |
|    * External storage: `<runner_data_dir>/worktrees/<repo>-<h1>/<id>` |
|    * Git engine: add / list / status / diff / apply / merge / push    |
|    * Bootstrap: `.worktreeinclude` + `.nex/worktrees.json` hooks      |
|    * Agent tools: `enter_worktree` / `exit_worktree`                  |
|    * Subagent integration + Periodic Safe GC                          |
+-----------------------------------------------------------------------+
```

### 核心路径与归属不变量（关键设计）

为保证既有工具链、ACP Agent、终端 PTY、文件树、Git Review 与侧边栏分组全部平滑兼容，确立以下四条不变量：

1. **`SessionRecord.workspace_path` 永远指向当前生效的物理工作目录**：
   - Local 会话：`workspace_path == repo_root_path`（或其子目录），`worktree_id == ""`。
   - Worktree 会话：`workspace_path == worktree.worktree_path`（如 `~/.nex/worktrees/nex-v3-a1b2c3d4/wt_9f2a1c`），`worktree_id == "wt_9f2a1c"`，`project_path == repo_root_path`。
   - 好处：Runner 内所有工具（Bash、文件读写、ACP cwd、终端 PTY、文件浏览器、Git Diff）无需改造即可直接作用于正确的 Worktree 物理路径。
2. **侧边栏项目归属按 `(runner_id, project_path || workspace_path)` 分组**：
   - Worktree 会话永远归属在其主仓库 Project（例如 `Nex-v3`）下，**不会**因为路径位于 `~/.nex/worktrees/...` 而被误拆为孤立项目。
   - 会话中途通过 `enter_worktree`、`exit_worktree` 或 `Handoff` 在 Local 与 Worktree 之间切换时，在侧边栏中的位置保持绝对稳定，不发生跳动。
3. **项目级配置与上下文自动共享**：
   - **记忆（Memories）**：[pkg/store/project_key.go](../pkg/store/project_key.go) 已通过 `.git` 文件的 `commondir` 将 Worktree 解析为主仓同一 `project_key`，天然共享项目记忆。
   - **凭据 / 审批 / 项目技能 / 工作流**：当 `worktree_id != ""` 时，`ResolveEffectiveEnv`、Approval Grants、Project Workflows 与本地 Skills 优先检查 `workspace_path`，并自动回退匹配 `project_path`（主仓路径），确保按主仓路径绑定的环境变量与凭据在 Worktree 内同样生效。
4. **Git 根目录归一化**：
   - 无论用户从主仓根目录、子目录还是已有 Worktree 内发起创建，Runner 均通过 `git rev-parse --git-common-dir` 解析出真正的**主仓根目录 `repo_root_path`**，杜绝嵌套 Worktree 或重复 Repo 映射。

---

## 3. 仓外目录规范与命名策略

### 3.1 目录布局

默认位于 Runner 数据目录下的 `worktrees/`（可通过 `WorktreeSettings.BaseDir` 覆盖）：

```text
~/.nex/worktrees/
  └── <repo-slug>-<repo-hash8>/
        ├── wt_a1b2c3d4/          # Worktree 实际检出目录
        ├── wt_e5f6g7h8/
        └── .locks/               # 并发创建/GC 文件锁（可选）
```

* **`<repo-slug>`**：主仓目录名转小写并过滤非 `[a-z0-9-_]` 字符（如 `Nex-v3` → `nex-v3`）。
* **`<repo-hash8>`**：对规范化后的 `repo_root_path` 做 SHA-256 取前 8 位十六进制，防止同一台 Runner 上不同路径的同名仓库冲突。
* **`<wt-id>`**：`wt_<8位随机id>`，全局唯一、路径短且不含特殊字符，避免 Windows/macOS 路径长度与 shell 转义问题。

### 3.2 分支与 BaseRef 策略

支持两种分支模式（全局可配，新建时亦可单次覆盖）：

| 模式 | 行为 | 适用场景 |
|---|---|---|
| `branch`（默认） | 基于 `base_ref` 创建命名分支 `<prefix><slug>`（默认前缀 `nex/`，如 `nex/feat-auth`；重名自动追加短后缀） | 绝大多数功能开发、随时可 Push/PR、外部 IDE 识别清晰 |
| `detached` | 基于 `base_ref` 的 commit 以 `git worktree add --detach` 创建（Codex 风格），不占用本地分支名；在 Commit/Push/PR 时一键物化命名分支 | 轻量实验、Best-of-N 对比，零分支列表污染 |

* **`base_ref` 解析策略**：
  * 创建弹窗默认列出：远端默认分支（如 `origin/main`）、`HEAD`（当前检出分支）、以及本地/远端分支列表。
  * 全局默认策略 `default_base_ref_mode` 默认设为 **`'remote_head'`**（优先 `origin/HEAD` → 回退 `origin/main` / `origin/master` → 无远端时回退本地 `HEAD`），同时支持在 Settings 切为 `'local_head'`，或在新建弹窗单次切换 Base。
  * **特例规则**：Subagent `isolation: "worktree"` 与对话中途调用 `enter_worktree` 时，若调用方未显式传入 `base_ref`，始终基于父/当前会话此刻的 **`HEAD`（`local_head`）** 分叉，保证子任务继承当前会话上下文而非倒退回远端主干。
  * 创建瞬间记录精确的 **`base_commit` SHA**，作为后续 `Branch vs Base` 完整 Diff 与 Merge/PR 的稳定锚点。

---

## 4. 数据模型与持久化

### 4.1 Server SQLite Schema（`pkg/store/schema.go`）

新增 `worktrees` 表，并扩展 `sessions` 表两列：

```sql
CREATE TABLE IF NOT EXISTS worktrees (
    id                    TEXT PRIMARY KEY,
    runner_id             TEXT NOT NULL,
    project_key           TEXT NOT NULL DEFAULT '',
    repo_root_path        TEXT NOT NULL,
    worktree_path         TEXT NOT NULL,
    name                  TEXT NOT NULL DEFAULT '',
    branch_mode           TEXT NOT NULL DEFAULT 'branch',   -- 'branch' | 'detached'
    branch_name           TEXT NOT NULL DEFAULT '',
    base_ref              TEXT NOT NULL DEFAULT '',
    base_commit           TEXT NOT NULL DEFAULT '',
    origin                TEXT NOT NULL DEFAULT 'user',     -- 'user' | 'agent' | 'subagent' | 'external'
    status                TEXT NOT NULL DEFAULT 'creating', -- 'creating' | 'ready' | 'setup_failed' | 'merged' | 'pr_open' | 'removing' | 'removed' | 'orphaned'
    keep_policy           TEXT NOT NULL DEFAULT 'auto',     -- 'auto' | 'pinned'
    setup_status          TEXT NOT NULL DEFAULT 'none',     -- 'none' | 'running' | 'ok' | 'failed'
    setup_log             TEXT NOT NULL DEFAULT '',
    changed_files         INTEGER NOT NULL DEFAULT 0,
    additions             INTEGER NOT NULL DEFAULT 0,
    deletions             INTEGER NOT NULL DEFAULT 0,
    ahead_count           INTEGER NOT NULL DEFAULT 0,
    behind_count          INTEGER NOT NULL DEFAULT 0,
    pr_url                TEXT NOT NULL DEFAULT '',
    pr_number             INTEGER NOT NULL DEFAULT 0,
    pr_state              TEXT NOT NULL DEFAULT '',         -- '' | 'draft' | 'open' | 'merged' | 'closed'
    ci_status             TEXT NOT NULL DEFAULT '',         -- '' | 'pending' | 'success' | 'failure'
    created_by_session_id TEXT NOT NULL DEFAULT '',
    created_at            INTEGER NOT NULL,
    updated_at            INTEGER NOT NULL,
    last_used_at          INTEGER NOT NULL,
    archived_at           INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_worktrees_runner_repo ON worktrees(runner_id, repo_root_path, status);
CREATE INDEX IF NOT EXISTS idx_worktrees_project_key ON worktrees(project_key, status);
CREATE UNIQUE INDEX IF NOT EXISTS idx_worktrees_runner_path ON worktrees(runner_id, worktree_path) WHERE status != 'removed';
```

`sessions` 表增量迁移（兼容既有数据）：

```sql
ALTER TABLE sessions ADD COLUMN worktree_id  TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN project_path TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_sessions_worktree_id ON sessions(worktree_id);
```

> **重要实现注记**：[pkg/store/entities.go](../pkg/store/entities.go#L397) 的 `CreateOrUpdateSession` 当前 `ON CONFLICT` 不会覆盖已有 `workspace_path`。需提供显式的 `BindSessionWorktree(ctx, sessionID, worktreeID, worktreePath, projectPath)` 方法，在 `enter_worktree` / `exit_worktree` / `Handoff` 时原子更新三列并广播 `session.updated`。

### 4.2 全局配置与 `ConfigSnapshot` 同步

在 `pkg/protocol/frames.go` 的 `ConfigSnapshot` 新增 `WorktreeSettings *WorktreeConfigSync`：

```go
type WorktreeConfigSync struct {
    Enabled                 bool     `json:"enabled"`
    BaseDir                 string   `json:"base_dir,omitempty"`                  // 空则默认 <runner_data_dir>/worktrees
    DefaultBaseRefMode      string   `json:"default_base_ref_mode,omitempty"`     // "remote_head" (默认) | "local_head"
    DefaultBranchMode       string   `json:"default_branch_mode,omitempty"`       // "branch" (默认) | "detached"
    BranchPrefix            string   `json:"branch_prefix,omitempty"`             // 默认 "nex/"
    CopyIgnoredFiles        bool     `json:"copy_ignored_files"`                  // 默认 true（读取 .worktreeinclude）
    GlobalIncludePatterns   []string `json:"global_include_patterns,omitempty"`   // 全局额外复制规则（如 [".env.local"]）
    RunSetupHooks           bool     `json:"run_setup_hooks"`                     // 默认 true
    SetupTimeoutSec         int      `json:"setup_timeout_sec,omitempty"`         // 默认 180
    AutoCleanupCleanOnExit  bool     `json:"auto_cleanup_clean_on_exit"`          // 默认 true
    AutoGCEnabled           bool     `json:"auto_gc_enabled"`                     // 默认 true
    GCMaxCountPerRunner     int      `json:"gc_max_count_per_runner,omitempty"`   // 默认 25
    GCIdleHours             int      `json:"gc_idle_hours,omitempty"`             // 默认 168（7天）
    GCIntervalHours         int      `json:"gc_interval_hours,omitempty"`         // 默认 6
}
```

---

## 5. 环境引导：`.worktreeinclude` 与生命周期 Hooks

新检出的 Worktree 默认只包含 Git 追踪文件，缺少 `.env`、本地配置、依赖缓存。Nex 采用**两层引导机制**，并原生兼容行业事实标准：

### 5.1 第一层：声明式忽略文件复制（`.worktreeinclude`）

* 读取 `<repo_root>/.worktreeinclude`（与 Claude Code / Codex 语法完全一致，标准 `.gitignore` glob 规则，可提交到仓库团队共享），并叠加全局 `WorktreeSettings.GlobalIncludePatterns`。
* 创建 Worktree 后，扫描主仓匹配规则的**未追踪 / ignored 文件**复制到目标 Worktree 对应相对路径：
  * 保留文件权限位（可执行脚本、私钥 0600 权限等）。
  * 安全防护：禁止 `..` 路径逃逸、跳过指向主仓外部的软链接、单文件大小上限保护（默认 50MB，防误拷贝巨型构建目录）、绝不覆盖已追踪文件。
  * 如果创建时开启 `carry_dirty: true`（如从 Local Handoff 到 Worktree），额外将主仓已修改/未追踪代码以 patch 形式迁移至新 Worktree。

### 5.2 第二层：项目生命周期脚本（`.nex/worktrees.json`）

读取 `<repo_root>/.nex/worktrees.json`（若不存在则兼容降级读取 `.cursor/worktrees.json` 的 `setup-worktree*` 字段）：

```json
{
  "setup": [
    "pnpm install --frozen-lockfile --prefer-offline"
  ],
  "setup_unix": [],
  "setup_windows": [],
  "teardown": [
    "docker compose -p nex-$NEX_WORKTREE_ID down || true"
  ],
  "copy_files": [
    ".env.local",
    "config/dev.secret.json"
  ],
  "symlink_dirs": []
}
```

* **注入环境变量**：
  * `NEX_ROOT_WORKTREE_PATH`（同时注入别名 `ROOT_WORKTREE_PATH` 以兼容 Cursor 脚本）
  * `NEX_WORKTREE_PATH`
  * `NEX_WORKTREE_ID`
  * `NEX_WORKTREE_NAME`
  * `NEX_WORKTREE_BRANCH`
  * `NEX_WORKTREE_BASE_REF`
* **非阻塞流式反馈**：
  * `git worktree add` 与 `.worktreeinclude` 复制完成后，Worktree 即可立即可见（`setup_status: "running"`），`setup` 脚本在后台执行并实时流式推送日志事件 `worktree.setup_log`。
  * 若 `setup` 失败（超时或非零退出码），状态置为 `setup_failed` 并保留完整日志，用户/Agent 可查看报错并点击 **重试 Setup**，不阻塞进入该 Worktree 排查问题。
* **Teardown 保证**：销毁 Worktree 前优先执行 `teardown` 命令（超时 60s），即使 `teardown` 失败也允许用户通过 `force: true` 强删目录。

---

## 6. 全链路生命周期与回流操作（RPC & REST 契约）

### 6.1 Runner RPC（扩展 `runner.worktree` 或 `pkg/harness/worktree`）

| Action | 关键入参 | 行为说明 |
|---|---|---|
| `create` | `repo_path`, `name?`, `base_ref?`, `branch_mode?`, `checkout_branch?`, `carry_dirty?`, `origin` | 归一化主仓 → 计算仓外路径 → `git worktree add` → 复制 `.worktreeinclude` → 异步/同步跑 Setup Hook |
| `list` | `repo_path?`, `include_external?` | 结合 `git worktree list --porcelain` 与 Server 记录做**对账（Reconcile）**：刷新各 Worktree 的 `changed_files/+/-`、`ahead/behind`、标记磁盘已失踪项为 `orphaned`、识别外部手工创建的 Worktree |
| `status` | `worktree_id` | 返回单 Worktree 详细 Git 状态、分支、Base 偏差、Setup 日志、PR/CI 状态 |
| `retry_setup` | `worktree_id` | 重新执行 `.worktreeinclude` 补齐与 `setup` Hook |
| `materialize_branch` | `worktree_id`, `branch_name` | 将 `detached` HEAD 状态的 Worktree 物化为命名分支 |
| `diff_base` | `worktree_id`, `mode: "working" \| "branch_vs_base"` | 复用 [pkg/harness/workspace/service.go](../pkg/harness/workspace/service.go) Diff 渲染引擎，新增 `branch_vs_base`（`git diff <base_commit>` 合并已提交与未提交变更，并支持 `base...HEAD` 纯提交视图） |
| `apply` | `worktree_id`, `scope: "all" \| "committed" \| "working"`, `remove_after?` | 预检 `git apply --check` → 生成补丁并以 `git apply --3way` 应用到主仓 `repo_root_path`；冲突时返回冲突文件清单而不破坏主仓 |
| `handoff` | `session_id`, `direction: "to_local" \| "to_worktree"`, `carry_dirty?`, `remove_worktree?` | 双向转移当前会话与未提交改动，原子更新 `sessions.(worktree_id, workspace_path)` 并刷新前端工作台 |
| `sync_base` | `worktree_id`, `strategy: "rebase" \| "merge"`, `fetch?` | 拉取/合并最新 `base_ref` 到当前 Worktree；若冲突则中断并提示用户/Agent 在该 Worktree 内解决 |
| `merge` | `worktree_id`, `target_branch?`, `strategy: "squash" \| "merge" \| "ff"`, `commit_message?`, `remove_after?` | 将 Worktree 分支合并回目标分支（自动检测目标分支是否被主仓检出并安全执行；支持先将脏工作区自动提交） |
| `push` | `worktree_id`, `remote?`, `set_upstream?`, `force_with_lease?` | 若处于 `detached` 先自动建分支；执行 `git push`（复用 Runner Git 凭据 / Nex Vault） |
| `create_pr` | `worktree_id`, `title`, `body`, `base_branch?`, `draft?` | 若未 Push 则自动 Push；优先检测 `gh` (GitHub) / `glab` (GitLab) / 仓库远程平台创建 PR 并回填 `pr_url / pr_number / pr_state`；若无 CLI 则返回推送成功与平台对比创建链接 |
| `pr_status` | `worktree_id` | 查询当前 PR 状态与 CI checks 摘要，更新缓存字段 |
| `remove` | `worktree_id`, `delete_branch?`, `force?` | 销毁前安全检查（未提交改动 / 未合并提交）；先跑 `teardown` → 终止绑定该目录的后台终端 PTY → `git worktree remove` + `git worktree prune` → 可选删临时分支 |
| `prune` | `repo_path?`, `scope: "orphaned" \| "merged" \| "clean_stale"` | 批量清理已合并、失踪或超期且干净的未 Pin Worktree |

### 6.2 Server HTTP API

* `GET /api/worktrees?runner_id=&project_key=&repo_root_path=&include_removed=false`
* `POST /api/worktrees`（创建 Worktree，可选 `attach_session_id`）
* `GET /api/worktrees/:id`
* `PATCH /api/worktrees/:id`（修改 `name`、`keep_policy: "auto" | "pinned"`）
* `DELETE /api/worktrees/:id?force=false&delete_branch=true`
* `POST /api/worktrees/:id/retry-setup`
* `POST /api/worktrees/:id/branch`（`materialize_branch`）
* `POST /api/worktrees/:id/apply`
* `POST /api/worktrees/:id/sync-base`
* `POST /api/worktrees/:id/merge`
* `POST /api/worktrees/:id/push`
* `POST /api/worktrees/:id/pr` / `GET /api/worktrees/:id/pr`
* `POST /api/sessions/:id/handoff`（`to_local` / `to_worktree`）
* `POST /api/worktrees/prune`
* `GET/PUT /api/settings/worktrees`（读写 `WorktreeSettings` 并触发 `ConfigSnapshot` 广播）

### 6.3 实时事件（WebSocket Broadcast）

* `worktree.created` / `worktree.updated` / `worktree.removed`
* `worktree.setup_log`（`{ worktree_id, chunk, status }`）
* `session.updated`（携带最新的 `worktree_id`、`workspace_path`、`project_path`）

---

## 7. Agent 自主工具与 Subagent / ACP 统一

### 7.1 内置 LLM 工具：`enter_worktree` 与 `exit_worktree`

注册在主会话工具集中（当 `WorktreeSettings.Enabled` 且当前目录位于 Git 仓库内时自动暴露）：

1. **`enter_worktree`**：
   * 参数：`{ name?: string, base_ref?: string, branch_mode?: "branch"|"detached", carry_dirty?: boolean }`
   * 行为：
     * 若当前会话已在 Worktree 内，返回当前 Worktree 信息（幂等，防套娃）。
     * 未显式指定 `base_ref` 时默认取当前会话的 `HEAD`（确保不丢当前上下文）；调用 `worktree.Manager.Create` 创建外置 Worktree，并立即**动态切换当前 Agent Loop 的 `workDir`**，同时持久化 `BindSessionWorktree` 并通知前端。
     * 返回新 `worktree_id`、`worktree_path`、`branch_name` 与 Setup 状态。
2. **`exit_worktree`**：
   * 参数：`{ action: "keep" | "remove" | "apply_and_remove", force?: boolean }`
   * 行为：
     * `keep`：将当前会话切回主仓 `repo_root_path`，保留 Worktree 与分支供用户审查/PR。
     * `remove`：若存在未提交改动或未合并提交且 `force != true`，拒绝删除并返回变更摘要，要求 Agent 向用户确认或改用 `keep`。
     * `apply_and_remove`：在 `interactive` 权限模式下需经过用户审批，成功后把补丁应用回主仓并销毁 Worktree。

### 7.2 Subagent 隔离升级

重构 [pkg/harness/subagent/manager.go](../pkg/harness/subagent/manager.go#L618-L645)：
* 移除旧的仓内 `.nex/worktrees/<subID>` 逻辑，统一改为调用 `worktree.Manager.Create(..., origin="subagent")`。
* 带来四大收益：
  1. Subagent Worktree 自动迁出仓外，不再弄脏主仓；
  2. 自动享受 `.worktreeinclude` 与 `setup` Hook（Subagent 终于能直接跑依赖 `.env` 和 `node_modules` 的测试！）；
  3. 若 Subagent 产生代码变更并保留，该 Worktree 自动出现在前端 `[⎇ N]` 列表（标注 `Subagent` 来源），用户可直接点击 Diff 审查、Apply、Merge 或删除；
  4. 若 Subagent 零改动结束且 `AutoCleanupCleanOnExit=true`，依然自动静默清理。

### 7.3 ACP 外部 Agent 兼容

[pkg/runner/execute.go](../pkg/runner/execute.go#L400) 的 `executeACPPrompt` 直接使用 `workDir = session.workspace_path`。因此当用户用 Claude Code / Codex / OpenCode 等 ACP Agent 开启 Worktree 会话时，ACP 进程天然运行在 Nex 托管的隔离 Worktree 目录内，右侧 Diff / Apply / Merge / PR 闭环同样完整可用。

---

## 8. 清理机制与安全 GC

为防止长期并行开发导致磁盘膨胀，同时**绝对防止误删用户未保存代码**：

1. **退出/归档联动**：
   * Subagent 结束且零未提交/零新增提交 → 自动静默移除 Worktree 及临时 `nex/*` 分支。
   * 用户归档（Archive）绑定了 Worktree 的会话时：若该 Worktree 无其他活跃会话且完全干净/已合并，自动清理；若存在未提交或未合并改动，弹窗询问「保留 Worktree / 强制删除」。
2. **后台定时安全 GC（Runner 侧）**：
   * 按 `gc_interval_hours`（默认 6 小时）扫描本 Runner 托管的 Worktree。
   * **豁免规则（满足任一绝不自动清理）**：
     * `keep_policy == "pinned"`；
     * 存在 `running` / `waiting_approval` 会话，或有活跃终端 PTY；
     * 存在未提交改动（dirty）或未合并/未推送的新增提交（除非明确标记 `status == "merged"` 且无本地脏文件）。
   * 仅针对**已合并 / 干净且空闲超过 `gc_idle_hours` / 超出 `gc_max_count_per_runner` 上限的最旧可清理项**执行 teardown + remove + `git worktree prune`。

---

## 9. UI / UX 交互设计（方案 C 完整视图）

### 9.1 左侧边栏（`ProjectSidebar.tsx`）— 默认平铺 + `[⎇ N]` 聚合下钻

```text
+--------+-----------------------------------+
|  Rail  |         Session List Pane         |
+--------+-----------------------------------+
| [All]  | Task List    [Project|Recent] [Q] |
| [⚡2]  | --------------------------------- |
| ------ | Projects                          |
| [M4]•  |   v Nex-v3  [M4]       [⎇ 2] [+] |  <-- 点击 [⎇ 2] 下钻管理所有 Worktree
| [Corp] |     • 修复 runner 认证        6m  |  <-- Local 主仓会话
|        |     • 实现后端鉴权            2m  |
|        |       ⎇ nex/feat-auth  +42 -8     |  <-- Worktree 会话（平铺，带轻量副行）
|        |     • 补齐登录单测            1m  |
|        |       ⎇ nex/feat-auth             |  <-- 复用同一 Worktree 的第二个会话
|        |     • 实验缓存策略           10m  |
|        |       ⎇ detached       +15 -3     |
|        |   > hecate  [Corp]                |
| [⚙]    |                                   |
+--------+-----------------------------------+
```

点击项目行的 `[⎇ 2]` 后，采用与 [18-sidebar-and-teamwork-ui-spec.md](./18-sidebar-and-teamwork-ui-spec.md) 一致的**单列下钻视图**（不挤占主对话区）：

```text
+--------------------------------------------+
| < Back   Nex-v3 · Worktrees    [+ New] [🧹] |
+--------------------------------------------+
| ⎇ nex/feat-auth            [PR #128 ●] [📌] |
|   from main · +42 -8 · 2 sessions          |
|   [+ 新建会话] [Diff] [Merge] [···]        |
| ------------------------------------------ |
| ⎇ detached (wt_e5f6)         [Subagent]    |
|   from main · +15 -3 · 1 session           |
|   [+ 新建会话] [Diff] [Apply] [删除]       |
| ------------------------------------------ |
| ⎇ nex/old-fix                [Merged ✓]    |
|   clean · 0 sessions                       |
|   [清理]                                   |
+--------------------------------------------+
```

* `[🧹]`（清理按钮）：一键清理该项目下所有 `Merged` / `Orphaned` / 干净无主 Worktree。
* `+ 新建会话`：直接基于该 Worktree 启动一个新的对话线程，轻松实现多会话共享同一分支 Worktree。

### 9.2 新建会话入口（Composer / New Task Modal）

当所选 Runner 与工作目录识别为 Git 仓库时，Composer 工具栏呈现轻量运行环境选择器：
* **`[⌂ Local | ⎇ Worktree]`** 分段切换器。
* 选 `Worktree` 时展开紧凑选项行：
  * **模式**：`新建隔离 Worktree`（选 Base 分支 + 可选自定义名称）或 `复用已有 Worktree`（下拉选择活跃 Worktree）。
  * 可选勾选：`携带当前未提交改动`。

### 9.3 会话顶栏状态胶囊与快捷菜单

* **Worktree 会话顶栏**：显示 `⎇ nex/feat-auth` 交互胶囊（带 Setup 状态灯 / `+42 -8` / `PR #128` 徽标），点击展开操作菜单：
  * `查看分支完整 Diff`（一键聚焦右侧 Review 面板）
  * `Apply 到主仓` / `Merge 到 main` / `同步 Base (Rebase / Merge)`
  * `Push & 创建 PR`（已有 PR 则显示打开链接 + 刷新 CI）
  * `Handoff 切回 Local 主仓`
  * `复制 Worktree 路径` / `打开终端` / `Pin 防清理` / `删除 Worktree`
* **Local 会话顶栏**：提供 `转入 Worktree（Handoff）` 入口，随时把正在主仓进行的任务无痛隔离出去。

### 9.4 右侧工作台（`WorkbenchSidebar.tsx`）增强

1. **自动绑定路径**：Files、Git Review、Terminal 均自动指向当前会话的 `workspace_path`。
2. **Setup 状态条**：若当前 Worktree 正在执行 Setup Hook 或失败，在工作台顶部显示进度条/报错日志展开抽屉与「重试」按钮。
3. **Git Review 面板升级**：
   * 顶部增加 Diff 范围切换：`工作区变更 (Working)` vs `相对 Base 全部变更 (Branch vs Base)`。
   * 底部/顶部集成 **Worktree Landing 工具条**：`Commit` | `Apply` | `Merge` | `Push / PR`（若处于 `detached` HEAD，提交或推送前弹出简短分支名输入框自动物化分支）。

### 9.5 设置页（`SettingsPage` → Worktrees）

* **全局策略配置**（实时保存并经 `ConfigSnapshot` 同步到所有在线 Runner）：
  * 启用开关、仓外根目录模板、默认 BaseRef 策略、默认分支模式（`branch`/`detached`）与前缀；
  * `.worktreeinclude` 开关 + 全局额外拷贝规则列表；
  * Setup/Teardown Hook 开关与超时秒数；
  * 退出自动清理开关 + 定时 GC 开关、单 Runner 最大保留数、空闲天数阈值。
* **跨 Runner Worktree 磁盘总览表**：按 Runner 查看托管 Worktree 数量、状态与一键 Prune。

### 9.6 前端规范对齐（遵循 `AGENTS.md`）

* 所有新增文案严格双语同步至 `clients/shared/src/i18n/locales/en-US.ts` 与 `zh-CN.ts`（及 `clients/web/src/i18n/` 若独立维护），100% key 与 `{placeholder}` 对齐，禁止任何硬编码 locale 判断。
* 所有自定义 CSS 类名与变量使用 `nex-*` 前缀。

---

## 10. 分阶段实施路线图（Milestones）

为保证每个阶段都可独立编译、测试与验收，建议拆分为 5 个里程碑顺序落地：

| 阶段 | 交付内容 | 核心验收标准 |
|---|---|---|
| **M1：存储、核心引擎与基础协议** | SQLite `worktrees` 表 + `sessions` 扩展列；`ConfigSnapshot.WorktreeSettings`；Runner `pkg/harness/worktree`（仓外目录、create/list/reconcile/remove/prune/materialize_branch）；Server HTTP API + Runner RPC + WS 广播 | 单元测试覆盖外部目录隔离、重名仓库哈希隔离、detached/branch 双模式、对账与安全删除校验 |
| **M2：环境引导与安全 GC** | `.worktreeinclude` 解析与安全拷贝；`.nex/worktrees.json`（含 `.cursor/worktrees.json` 兼容）Setup/Teardown Hook 流式日志与重试；Runner 后台安全 GC | 单测验证路径逃逸拦截、环境变量注入、Setup 失败重试、Pinned/Dirty/Unmerged 绝不被 GC 误删 |
| **M3：回流闭环（Diff / Apply / Handoff / Merge / Push & PR）** | `diff_base`（`Branch vs Base`）；`apply`（3-way + 冲突预检）；`handoff`（双向迁移 + `BindSessionWorktree`）；`sync_base`；`merge`（squash/merge/ff）；`push` + `create_pr` + `pr_status` | 真实临时 Git 仓库集成测试覆盖全部 4 条回流路径与冲突保护 |
| **M4：Agent 工具与 Subagent 统一** | 内置 `enter_worktree` / `exit_worktree` 工具（含 live `workDir` 切换与审批）；重构 `subagent/manager.go` 全面切至 `worktree.Manager`；确认 ACP 与项目凭据回退 `project_path` | `subagent_test.go` 与新增 `worktree_tool_test.go` 全绿，Subagent 产生的 Worktree 在 Server 可查询 |
| **M5：前端全链路 UI、Settings 与 E2E** | `ProjectSidebar` 分组修正 + 分支副标 + `[⎇ N]` 下钻面板；Composer `Local/Worktree` 切换；会话顶栏 Landing 菜单；`WorkbenchSidebar` `Branch vs Base` Diff + Landing 条 + Setup 日志条；Settings Worktrees 页面；双语 i18n + 前端单测 | `go test ./...`、`npm --prefix clients/web test`、`npm --prefix clients/web run build` 全部通过 |
