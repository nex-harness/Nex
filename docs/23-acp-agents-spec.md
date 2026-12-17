# 23. Nex 的外部 ACP Agent

## 交付场景

用户在当前 Runner 上启用已经安装的 Grok Build 或 Antigravity CLI，在对话框的渠道菜单选择 API 或 ACP。没有配置任何原生模型时仍可发送 ACP 消息。用户可以在工作台里看回复、工具、审批和历史，继续上一次会话，询问以前的 Nex 会话，将一次性任务分发给指定 Runner，或在指定 Runner 上创建定时任务。首轮以 M4 上的 Grok 做真实验收，agy 验证 v1 握手。实现保留原生 Agent，二者不共享模型调用循环。

### 选择和安全边界

- 每台 Runner 单独配置。固定预设 `grok` → `grok agent stdio`，`agy` → `agy acp --process-per-session`。优先查 PATH，也查用户的 `.local/bin`、`.grok/bin`。使用直接 argv 启动，不接受浏览器传来的命令、任意参数、环境变量或二进制路径。继承 CLI 登录所需的最小环境，隔离 Runner 机密。已有官方 CLI 登录直接复用，登录缺失时明确提示在相应 Runner 使用官方 CLI 登录。Nex 不提取、不跨机同步第三方登录令牌，不做裸模型代理或账号轮询。
- 沿用 `provider_id` 的持久化和网络字段，以 `acp:grok`、`acp:agy` 标识独立执行后端。保留 `model_id`，无公开模型时用 `default` 表示由 Agent 选择。`acp:` 保留给 ACP，禁止走原生模型解析、模型组、LLM Proxy 及原生侧的隐式计费请求。原生会话不需要迁移。禁止已建立的会话静默跨后端、跨 Runner 或丢失历史，切换到另一引擎时需开新会话。未启用、离线、登录过期或版本不匹配时明确报错。
- 设置按 Runner 展示版本、协商结果、认证方式、模型和可用能力。启用后自动探测，支持手动刷新。探测可建空会话获得 `configOptions` 与 `modes`，不得发测试提示词。按 `category` 识别 `model`、`thought_level` 和 `mode`，使用实际 `id` 写入配置，兼容旧 `models.availableModels` 与 `modes.availableModes`。工具授权和协议探测分离，默认所有 Nex 工具组关闭。权限模式通过 ACP `session/set_config_option`（`mode`）或旧版 `session/set_mode` 控制，按会话持久化 `acp_mode`；Agent 未声明模式时沿用 CLI 默认规则并显示 CLI 权限，Agent 声明的模式不在列表中时 fail-closed，不能静默降级。对未通过 ACP 暴露完整权限模式的 CLI，补充启动参数级模式（agy 的 full-access/turbo 使用 `--dangerously-skip-permissions`，grok 使用 `--permission-mode`），切换模式时自动剥离旧参数，避免界面模式与实际权限不一致。没有等价保证时拒绝 Nex 只读和计划模式，不能把 CLI 已自行放行的操作描述成 Nex 可以全程拦截。

## 接口约定

- `pkg/acp` 为独立纯 Go 包。`Config {RunnerID string, AgentID string, Enabled bool, Tools []string, Probe *ProbeResult}`，JSON 使用 `runner_id,agent_id,enabled,tools,probe`。可授权 `sessions`、`runners`、`delegate`、`schedule`、`memory`、`codemode`、`browser`、`computer`、`image`、`artifact`、`team`、`todo`、`questions`。`ProbeResult {Name,Version string, ProtocolVersion int, AuthMethods []string, Image,Audio,HTTP,Resume,Load bool, Models,Efforts []Option, Error string}`，JSON 蛇形命名，HTTP 为 `http`。`Option {Value,Name string}`。`acp.ValidAgent(id string) bool`，`acp.Probe(ctx context.Context, agentID, cwd string) (ProbeResult,error)`。
- `GET /api/v1/acp/agents` 返回 Config 数组。`PUT /api/v1/acp/agents` 写单项，按 runner_id 和 agent_id upsert，返回该 Config。`POST /api/v1/acp/probe` 接受 `{runner_id,agent_id}`，通过 Server 的 Runner RPC 执行，返回 ProbeResult，保存非敏感探测结果。Server SQLite KV 持久化，`protocol.ConfigSnapshot.ACPAgents []acp.Config` 只下发目标 Runner 的配置，Runner 本地持久化。`(*Node).acpAgentConfig(ctx context.Context, id string) (acp.Config, bool)` 只返回当前节点已启用项。远端探测只允许固定预设，限时清理进程。
- `pkg/acp` 的进程 API 为 `Start(ctx context.Context, agentID, cwd string, handler Handler) (*Client, error)`，返回已协商 v1 的客户端。`type Handler func(ctx context.Context, method string, params json.RawMessage) (any, error)` 处理通知和反向请求。`(*Client).Call(ctx,method,params,result) error`（method string，params 与 result 为 any）、`Notify(method string, params any) error`、`Close() error`、`Capabilities() ProbeResult`。并发调用按 JSON-RPC id 关联，按序处理通知，反向审批不阻塞读循环，未知方法安全拒绝。限制帧大小，异常、取消、EOF 唤醒等待者，关闭时回收进程。v2 Preview 不进入默认路径。

## Runner 执行与工具

- 在 `ExecutePrompt` 获得同会话排队权后、`resolveProviderAndModel` 前分流。ACP 运行独立于 `ai.Provider`。发送 `session/new`，后续 `session/resume` 或 `session/load`。持久化 Nex 与外部 ID 绑定，禁止向空白会话偷偷重发、重复回放或复用其他用户的会话。`session/cancel` 后回收客户端。转为现有 agent/message/tool/turn 事件，复用 SQLite、Outbox、UI，保证成功、取消和出错均终止一次。文字、可用的图片和思考片段、工具结果、Diff、权限询问、追加消息和后台结果需要走完同一会话。不能执行 ACP 上报的工具通知。原生 `/goal` 和 `/compact` 不应被误路由到原生 Provider。
- `(*Node).startACPMCP(ctx context.Context, sess store.SessionRecord, cfg acp.Config, hasUI bool) (servers []map[string]any, cleanup func(), err error)` 仅在已授权时启动 Runner 回环 HTTP MCP，使用 SDK，随机会话令牌、请求鉴权、短生命周期、关闭回收。向 new/resume/load 的 `mcpServers` 注入地址与授权头，绝不改全局 MCP 文件。过滤未授权工具，父会话、工作区、目标节点策略、深度和权限来自 Nex，不可信参数不能提权。工具调用继续校验参数及执行审批。CLI 内置工具受其自身策略控制。
- `sessions` 提供 `list_sessions`、`search_sessions`、`read_session_context`，默认当前工作区，支持 `#sess_` 引用，按需读取。`runners` 提供 `list_runners`，`delegate` 提供 `subagent(target_runner_id,...)` 和 `send_message`，保留工作区同步及目标 deny/read_only 策略。明确区分同步结果和后台任务 ID。`schedule_task` 增加可选 `target_runner_id`，未给时保留当前 Runner。显式目标要校验权限，不能把源机器路径、凭据直接复制到其他机器，执行时使用目标可用的引擎。复用现有工具、Code Mode 与团队协作服务，避免重复暴露 shell 和编辑工具。

## 验收

1. 假 Agent 与进程测试覆盖初始化、双向 JSON-RPC、模型配置、错误/断线、取消、重连和历史去重。无原生 Provider 的新会话和后续会话均能执行。工具桥测试使用真实 SDK 客户端验证授权、隔离、查会话、列 Runner、远程任务与定时参数。测试不得依赖开发者真实凭据。
2. Web 测试覆盖设置保存、两个渠道切换、无模型默认项、设备过滤和国际化。运行 `CGO_ENABLED=0 go test ./...`、`npm --prefix clients/web test` 和 `npm --prefix clients/web run build`。
3. 隔离数据目录和临时工作区，使用真实 Grok 登录态进行小额测试。验证浏览器中新建会话、模型和工具调用、续聊以及重载后的历史。远程委派用受控测试 Runner，避免修改现有服务和用户项目。只用 agy 做无模型消费的兼容检查。记录实测范围和遗留限制。
