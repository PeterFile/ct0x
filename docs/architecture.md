# 目标架构契约：Project 与 Channel 协作平台

本文档定义 `Workspace -> Project -> Channel` 目标架构的唯一工程契约，并结合 [系统不变量账本](invariants.md) 与 [PRD.md](../PRD.md) 约束全部后端与前端交付。被取代的历史冻结决策摘要见 [ADR-0001](adr/0001-architecture-convergence.md)，契约冻结与多轨并行实施安排见 [并行开发计划](plans/waves.md)。

系统面向 Darwin 与 Linux 单用户本地运行，后端保持单一本地 Go 进程与嵌入式 SQLite，不引入微服务或第二套执行系统。前端为原创自研 React + TypeScript + Vite 单壳 IM 应用，编译期由 Go 进程托管。

## 包边界与并行所有权划分

全仓先由单一阶段 0 契约切片冻结共享数据结构、Go 服务端口接口与 HTTP/SSE/MCP 类型定义，随后按互斥目录所有权并行重写并清理全部旧群组与旧执行双轨：

- `internal/domain`（阶段 0 冻结）：共享领域值类型、显式状态枚举（5 态 `Task`、`unknown` `Turn`、`handover` `Decision`、`PolicyTier`、`AgentProfile`）、核心 `Store` / `Provider` / `Service` 端口接口与统一中文领域错误映射。
- `internal/store`（轨道 A）：SQLite WAL 读写分离连接池、全新 `target_v1` 建库与旧库中文拒斥、单遍 `BEGIN IMMEDIATE` 事务读写、索引游标分页与持久化约束。
- `internal/provider`（轨道 B）：零付费 CLI 发现（按协议能力探测 `Pi >= 1.5.2` 与 `Codex >= 0.172.0`）、删除旧 ACP 与 `codex exec` 并行执行轨（仅在 `Adapter` 接口保留扩展契约）、临时只读 `0700` `PI_CODING_AGENT_DIR` 隔离、内嵌 24 行 `pi_thin_mcp.mjs`、Codex AppServer 传输与显式压缩、进程组与 `boot_id` 防 PID 复用采集，以及 `usage` / `cache_read_tokens` 回执解析。
- `internal/contextpack`、`internal/skills`、`internal/workspacefs`、`internal/artifactfs`、`internal/preflight`（轨道 C）：稳定前缀与增量 delta 缓存友好上下文构建、跨月 200 噪音隔离、四源 `SKILL.md` 扫描与快照钉选、多目录限域读写、Coding 可选 Git worktree 管理与不可变成果存储。
- `web`（轨道 D）：100% 原创自研极简 React IM 单壳（零第三方非商业衍生代码与双壳切换），对照冻结的 `web/src/api/types.ts` 一次性交付全部 `Project/Channel`、聊天与 SSE、成员与预设模板、策略与多目录授权、5 态任务、成果版本与 diff、全局“待我决定”、技能、项目经验、运行日志、Provider 四态及两级崩溃对账界面，同步删除旧群组页面、旧调试面板与轮询器。
- `internal/httpapi`、`internal/webassets`、`cmd/workspace`（轨道 E）：回环 HTTP 与有界 SSE `/api/v1/events` 服务（`127.0.0.1:7310` 默认）、统一会话绑定 Loopback Streamable HTTP MCP 端点（静态名 `aw_member` 与固定 16 工具 Schema）、两级崩溃对账 API、8 参数默认启动入口，同步删除全部旧群组与旧非 MCP HTTP 工具路由。
- `internal/coordination`、`internal/scheduler`、`internal/platform`（轨道 F）：统一单遍事务性 Engine、单一上下文准备管线、版本化 Policy 门槛与影子预览、零成员后台调度、投递与唤醒队列、双层并发锁、两级崩溃对账与长会话压缩协调。

## 存储、全新 target_v1 启动与并发控制

SQLite 运行在 `WAL` 模式，写连接池 `MaxOpenConns=1`（`_txlock=immediate`、`synchronous=FULL`、`fullfsync=0`、`foreign_keys=1`、`busy_timeout=5000`、`wal_autocheckpoint=1000`），只读连接池独立（`mode=ro`、`query_only=1`、`MaxOpenConns=4`），正常退出执行 `PRAGMA wal_checkpoint(TRUNCATE)`。运维可通过显式逃生参数 `--sqlite-sync=full|normal`（默认 `full`）在启动日志与 `GET /healthz` 中回显同步模式。

`store.Open` 只支持全新 `target_v1`（`PRAGMA user_version = 100`）数据库：

- 空路径、不存在路径或零字节文件时，按 `target_v1` DDL 直接建库并写入 `schema_meta`，校验 `integrity_check` 与 `foreign_key_check` 后返回可用实例。
- 已存在非空数据库时，先以只读连接检查 `PRAGMA user_version`、`schema_meta` 中的 `schema_family` / `schema_revision` 与完整性。遇到 `user_version != 100` 或元数据不匹配的旧库时，立即以清晰中文错误拒绝启动且绝不静默覆盖或自动迁移。

`target_v1` 域模型由 6 组 `STRICT` 表（含 `schema_meta`、工作空间级 `agent_profiles` 与只追加 `audit_events`）、核心单表防篡改/防反撤权触发器和部分唯一守卫索引组成（具体列定义以 [target_v1.sql](../internal/store/target_v1.sql) 为准，并在阶段 0 一次性补齐全部底座字段）：

| 域分组 | 目标表与关键底座扩展 |
| --- | --- |
| 元数据、模板与顶层作用域 | `schema_meta`、`workspaces`、`agent_profiles`（工作空间级可复用预设模板一等表）、`projects`、`channels`、`channel_members`、`channel_policies`（引用预设模板与开关，不再把全局目录塞进单频道 JSON） |
| 显式资源与成果授权 | `workspace_grants`、`artifact_read_grants` |
| 话题、消息、讨论、技能与执行 | `threads`、`thread_state_revisions`、`thread_corrections`、`messages`、`deliveries`、`wakeups`、`channel_dispatch_intents`、`channel_discussions`、`channel_discussion_events`、`sessions`（含压缩状态与覆盖锚点字段）、`skill_snapshots`、`turns`（`receipt_json` 固化结构化 `usage` 与 `cache_read_tokens`）、`turn_skill_bindings`、`run_explanations` |
| 任务、授权、依赖与协作 | `tasks`、`task_thread_links`、`mandates`、`task_dependencies`、`task_lineage`、`assignments`、`attempts`（含可选 Coding Git worktree 路径、基提交与状态字段）、`task_work_inputs`、`task_constraint_impacts`、`task_work_delegations`、`task_work_reports`、`task_work_handbacks`、`submissions`、`verifications`、`reviews` |
| 成果与待决 | `artifacts`、`artifact_versions`、`submission_artifacts`、`decisions` |
| 锁、写操作、经验、幂等与审计 | `resource_claims`、`workspace_operations`、`project_experiences`、`idempotency_keys`、`audit_events` |

并发与跨项目物理写互斥由双层锁在数据库与调度器共同保证：

1. **会话与话题成员单活**：`turns` 上的部分唯一索引 `idx_turns_active_session` 与 `idx_turns_active_thread_member` 强制同一 Session 以及同一 `(project_id, channel_id, thread_id, member_id)` 在任意时刻至多存在 1 个活跃 Turn（覆盖 `starting`、`running`、`cancel_requested` 与 `unknown`）。
2. **跨项目物理写资源互斥**：`projects.root_path` 允许非唯一以支持多项目指向同一目录，但共享写操作必须先获取按物理节点与规范化路径键控的排他 `resource_claims`（主键 `resource_key`），跨项目指向同一物理目录同样互斥；同 `cwd` 只读操作允许并发。

## 编排、授权与两级崩溃对账

```mermaid
flowchart TD
    IM[本地 IM / 用户输入] --> Intake[Engine 单遍事务准入与分类]
    Intake --> Discussion[普通频道/话题讨论]
    Intake --> Follow[在途任务补充或约束变更]
    Intake --> Gate[确定性 Policy 门槛与影子预览]
    Gate --> Decision[不可变 Mandate 与 task_thread_links]
    Decision --> Task[Task 与活跃 Assignment]
    Follow --> Task
    Task --> Wake[投递与唤醒队列解耦]
    Discussion --> Wake
    Wake --> Runtime[双层锁与 Loopback MCP 执行]
    Runtime --> Receipt[执行回执、pgid/boot_id 与 usage/cache]
    Receipt --> Report[进度报告 / workspace_operations / Decision]
    Report --> Outbox[消息与投递落盘后 SSE 推送]
    Report --> Submission[版本化 Submission 与 ArtifactVersion]
    Submission -. "按任务约定或 Policy" .-> Verify[独立 Verification]
    Submission --> Review[独立 local-user Review]
    Verify -. "供终审参考" .-> Review
```

核心编排契约（改编自 MIT 许可的 `dsh-superagent-prototype`，见文末引用）：

- **讨论与策略三档**：新群允许 0 成员直接发言；后台以系统身份按“本群成员、工作空间 `agent_profiles` 预设目录、获准创员”顺序选人并隐藏系统身份（仅记入 `channel_dispatch_intents`、成员入群记录与原话题通知）。`projects.default_policy_tier` 默认 `chat_only`（打开文件夹不授予隐式读写），另有 `read_only_collab` 与 `authorized_write`；频道与话题覆写保存在版本化 `channel_policies`。越级动作弹出影子预览卡片，由用户确认本次或永久放行。
- **消息可见性、投递与唤醒分离**：仅公开消息与话题归属修订（`thread_corrections`）不唤醒模型。结构化 `@` 与头像右键绑定稳定 `member_id`，纯正文同名文本不触发定向投递；同消息既引用又 `@` 同一成员合并为 1 次投递（`deliveries` 唯一约束）；成员不因看见其他 Agent 的消息互相唤醒。
- **持久化原子性、幂等与执行代次**：指定收件人的消息与 `Delivery`、或零成员后台调度意图在单一 `BEGIN IMMEDIATE` Go 事务内提交；文件 I/O、模型调用与进程启动均在提交后执行。`idempotency_keys`（按 `operation, actor_id, scope_id, idempotency_key` 与 `payload_sha256`）保证重放返回原结果、载荷冲突返回 `409`。`turns.claim_token` 与执行代次阻止过期回执覆盖新运行。
- **成员退场交接**：成员退场不删除其历史消息、成果或执行证据。临时成员退场（`channel_members.status = 'left'`）时，原活跃 `assignments` 转为 `cancelled` 并保留历史，名下未完结任务冻结为 `tasks.status = 'handover_pending'`，并生成 `decisions(kind='handover')` 进入全局“待我决定”（已绑协调员时附一键转交建议；也可改派或取消任务至 `cancelled` 并不可恢复撤回 `Mandate`）。
- **提交、验证、终审与依赖修复链**：`Submission`、`Verification` 与 local-user `Review` 各自独立；CLI `exit 0`、文字总结或独立验证通过均不能替代人类终审。人工停止持久撤回 `Mandate`，普通 followup、重试或重关联不得恢复原授权，恢复须经新的有效授权决定。`task_dependencies` 钉选精确 `(pinned_submission_id, pinned_artifact_id, pinned_version_id)` 元组，聊天消息不能解除依赖，改绑仅能由 local-user 批准执行（`rebound_by = 'user'`）。`artifact_versions` 保留全部历史版本，共享文档替换校验基版本并在冲突时保留双方结果；拒收修复与续办记录于 `task_lineage`。
- **安全差异约束**：不采纳参考原型中基于超时的槽位释放或自动重启中断任务；任何取消请求或暂停调度均不是终态回执。
- **两级崩溃对账协议**：`POST /api/v1/projects/{project}/attempts/{attempt}/cancel` 返回 `202` 并保持锁与槽位。`unknown` 或崩溃运行经 `POST /api/v1/projects/{project}/attempts/{attempt}/reconcile` 释锁，先核验 `external_pgid`、`external_process_started_at` 与 `external_boot_id` 防 OS PID 复用（不匹配返回 `412` 保持锁）：
  - **Tier 1**：无未决 `workspace_operations` 的纯文本或只读崩溃允许一键释锁（`one_click_no_write_ops` 返回 `200`）。
  - **Tier 2**：存在 `pending`、`unknown` 或 `applied_sync_error` 写操作时，服务端返回 `428` 拦截一键释锁。用户逐项确认预像与当前磁盘的存在状态和 SHA-256，服务端再次核验两份证据（`secondary_write_hash_confirmed`）后方返回 `200`、追加不可变 `audit_events` 并释放 `resource_claims`。
- **跨月噪音隔离与经验沉淀**：有效约束、目标与决定随版本与 `covered_through_sequence` 持久保存在 `thread_state_revisions`；闲聊与无关话题正文及摘要不进入本轮上下文组装。可复用结论与停用出处保存于 `project_experiences` 并受项目与频道权限边界约束。

## Prompt 结构、缓存命中率与双 CLI 提供方契约

核心编排模块不判断 CLI 名称。首版支持按协议能力探测的 `Pi >= 1.5.2` 与 `Codex >= 0.172.0` 双主轨，本阶段仅支持本地执行节点（`node_id = 'local'`）。两套原生 CLI 统一实现 `domain.Provider`。

- **零付费发现与四态分离**：启动探测仅执行有界本地命令与协议握手，严禁发起付费模型调用、自动登录、登出或改写宿主机配置。安装、账户、连通性与能力四态分别存储；`AdapterCapabilities` 默认全部不支持，必须绑定可执行文件路径、版本与实际握手证据。
- **统一 Loopback MCP 与静态稳定契约**：所有平台成员工具通过单一端点 `POST /api/v1/member-tools/mcp`（Streamable HTTP MCP `2025-06-18`）暴露，覆盖消息/历史/成员类（`list_members`、`create_member`、`send_message`、`read_channel`、`search_history`、`read_history`、`publish_run_explanation`）、任务/协作/成果类（`create_task`、`propose_task_decision`、`delegate_work`、`handback_work`、`submit_result`、`publish_artifact`、`read_artifact`）与技能类（`search_skills`、`load_skill`）。MCP Server 名称固定为静态常量 `aw_member`（禁止每轮随机化击穿 `tools` 缓存前缀），工具 Schema 固定不变（禁止按条件动态变形），安全性由回环监听与每轮会话 bearer 令牌保障。
- **会话硬绑定与防伪造**：MCP 入口由服务端执行会话令牌解析调用方、`project_id`、`channel_id`、`thread_id`、`session_id`、执行代次与 grants；模型参数试图选择或覆盖作用域、身份或权限时直接返回 JSON-RPC `-32602`；重放保护要求显式 session 级 `idempotency_key` 与 write-unknown 熔断。
- **跨轮缓存友好上下文与增量续接**：淘汰碎片化多路准备器与 `map[string]json.RawMessage` 回写，统一使用单一确定性序列化管线。底层请求结构严格保持稳定前缀在前、易变载荷在后：
  1. 简洁静态平台 `SystemPrompt` 与固定 `aw_member` 工具定义位于最前部（Pi 不再附带无关本地文档索引与易变会话路径）。
  2. `ContextPack` 字段严格按 `scope`、`responsibility`（仅静态角色说明）、`permissions`、`thread_state`、`summary`、`history`（按持久 `messages.sequence` 稳定编号）、`overflow`、`pending`（本轮触发消息与引用元数据放末尾）顺序输出。
  3. 平台 Session 绑定稳定的原生会话。Pi 与 Codex 用同一原生会话生成稳定的 `prompt_cache_key`，后续轮次续接增量输入：仅在首轮、压缩/替换重建或约束版本变化时发送基线，后续轮只发送新增消息与变更提示，消除重复重发整份历史。
  4. `ExecutionReceipt` 与 `turns.receipt_json` 统一采集并落盘 `input_tokens`、`cache_read_tokens`、`output_tokens`，在运行日志中可观测。
- **Pi 24 行薄壳与只读凭据隔离**：Go 通过 `//go:embed` 内嵌 24 行 `pi_thin_mcp.mjs`，以 SHA-256 校验落盘至私有 `0700` 目录并以 `-e builtin:mcp` 加载。每次 Pi 运行前生成临时 `0700` `PI_CODING_AGENT_DIR`。宿主机认证保留在原处，由运行隔离层限制写入。macOS 在可用时使用同卷链接与 Seatbelt，Linux 使用只读绑定挂载与 Landlock。临时目录中的空 `mcp.json`（`{"mcpServers":{}}`）阻止拉起宿主机其它 MCP，确保宿主机认证文件 `mtime` 与内容零修改。
- **Codex AppServer 接入与显式压缩**：Codex 通过 AppServer（`turn/start`、`thread/resume`、`thread/compact/start` 与原生事件流）直连固定名 `aw_member` Loopback MCP。短间隔续接时保留同一会话的 AppServer，提交新一轮前轮换 bearer 并等待 MCP 就绪；空闲进程最多保留 8 个，单进程最多空闲 2 分钟，退出服务时回收。
- **进程组身份与防 PID 复用**：Unix 启动统一 `Setpgid`，落盘 `external_pid`、`external_pgid`、`external_process_started_at` 与 `external_boot_id` 供两级崩溃对账核验。
- **技能版本钉选**：`SKILL.md` 采用“元数据 -> 正文 -> 附属资源”渐进披露，运行时快照登记至 `skill_snapshots` 并由 `turn_skill_bindings` 钉选至在途 Turn，技能更新仅对后续运行生效。

## HTTP v1、SSE 实时流与 8 参数启动档案

所有 HTTP 接口采用 `/api/v1` 前缀、JSON `snake_case`、不透明字符串 ID、UTC RFC3339 时间戳与中文错误格式 `{ "error": { "code": "...", "message": "..." } }`。列表接口返回 `{ "items": [], "next_cursor": "" }`（默认 `limit=50`，上限 `200`；展示用 `before` 游标不充当消费确认或处理位点）。变更请求支持 `Idempotency-Key`（载荷不一致返回 `409`），同源校验拒绝泛滥 CORS。

实时同步通过 `GET /api/v1/events` 有界 SSE 事件流推送消息、投递、轮次状态、任务、待决变更与写操作回执，彻底取代前端定时轮询（仅保留断线重连游标补齐，不扫描全量历史）。

| 领域 | 目标路由 |
| --- | --- |
| 系统、发现、技能、模板与 SSE | `GET /healthz`（回显 `sqlite_sync`）、`GET /api/v1/providers`、`POST /api/v1/providers/reprobe`、`GET/POST /api/v1/skills`、`GET/POST/PUT/DELETE /api/v1/agent-profiles`、`GET /api/v1/events` |
| 项目与频道 | `GET/POST /api/v1/projects`、`GET /api/v1/projects/{project}`、`GET/POST /api/v1/projects/{project}/channels`、`GET /.../channels/{channel}`、`GET /.../channels/by-name/{name}` |
| 成员、话题、消息与历史 | `GET/POST/PATCH/DELETE /.../channels/{channel}/members`、`GET /.../threads`、`GET /.../threads/{thread}/state`、`POST /.../threads/corrections`、`GET/POST /.../messages`、`GET /.../history?q=...` |
| 策略、显式授权与会话压缩 | `GET/PUT /.../channels/{channel}/policy`、`GET/POST/PATCH/DELETE /.../channels/{channel}/workspace-grants`、`POST /.../channels/{channel}/artifact-read-grants`、`POST /.../sessions/{session}/compact` |
| 任务、依赖、验证与成果 | `GET/POST /.../channels/{channel}/tasks`、`POST /.../tasks/{task}/cancel`、`POST /.../tasks/{task}/dependencies/{dep}/rebind`、`GET/POST /.../tasks/{task}/{attempts,work-inputs,submissions,verifications,reviews}`、`GET/POST /.../artifacts`、`GET /.../artifacts/{artifact}/versions/{version}/content` |
| 取消与分级对账 | `POST /api/v1/projects/{project}/attempts/{attempt}/cancel`、`POST /api/v1/projects/{project}/attempts/{attempt}/reconcile` |
| 项目经验 | `GET/POST /api/v1/projects/{project}/project-experiences`、`POST /.../project-experiences/{experience}/retire` |
| 全局待办与运行日志 | `GET /api/v1/me/pending-decisions`、`POST /api/v1/me/decisions/{decision}/answer`、`GET /api/v1/me/unknown-attempts`、`GET /api/v1/me/agent-runs`、`GET /api/v1/me/agent-runs/{run}` |
| 统一成员工具 | `POST /api/v1/member-tools/mcp` |

`cmd/workspace` 收敛至单一默认启动档案与 **8 个运维参数**（移除所有实验特性开关，运行时能力与授权完全由数据库中的 Project 模板与 `channel_policies` 控制）：

| 参数 | 默认值 / 取值域 | 用途 |
| --- | --- | --- |
| `--listen` | `127.0.0.1:7310` | 回环 HTTP 监听地址与端口 |
| `--data-dir` | 用户配置目录 `agent-workspace`（`0700`） | 私有 SQLite 数据库与运行时目录 |
| `--web-dir` | 内嵌静态资源 | 可选外部静态前端覆盖目录 |
| `--dev-origin` | 空 | 本地开发期允许的回环来源 |
| `--max-active` | `4`（`1..8`） | 全局最大并发活跃执行数 |
| `--sqlite-sync` | `full`（`full\|normal`） | SQLite `synchronous` 开关 |
| `--pi-path` | `PATH` 探测 | 可选 Pi 可执行文件绝对路径 |
| `--codex-path` | `PATH` 探测 | 可选 Codex 可执行文件绝对路径 |

## 原创极简 React IM 外壳契约

前端完全采用原创自研 React + TypeScript 代码实现单一 IM 入口，仅依赖本地 `tokens.css` 样式变量与简洁属性契约，严禁包含任何第三方非商业衍生代码、第三方许可声明或双壳切换参数。

- 界面结构由最左侧全局导航栏（聊天、待我决定含实时未决角标、Agent 运行日志、技能库、Provider 运行器与预设模板管理）、项目与频道列表（含“打开文件夹”与无目录新建）、主聊天时间线与输入框（SSE 实时同步、选择性引用回复、结构化 `@member_id`、话题归属按需查看与纠偏）以及按需展开的上下文右侧栏（成员与多目录授权、三档策略与影子预览、5 态任务与依赖/验证/修复链、成果版本与 diff、项目经验、历史搜索、崩溃对账）构成。
- 界面严禁伪造已读回执、活动进度或成功状态，全部状态仅由服务端持久事实与 SSE 事件驱动。切换项目、频道或上下文面板时必须完整保留草稿、阅读位置与未决写入及其原输入和幂等键，关闭详情面板绝不触发取消执行请求。

## 外部设计参考

- [DSH Super-agent prototype（MIT）](https://raw.githubusercontent.com/deepseek-ai/dsh-superagent-prototype/6337fc823ce20251c8de8085948165c81aaa701e/docs/007-architecture.md)：编排 Engine、Policy、Ticket、Mandate 与 followup 结构参考，适配代码保留 MIT 许可署名，不采纳其非终态释锁与自动重启语义。
- [Orca 投递实现](https://github.com/stablyai/orca/blob/9470b4618c7a494254ab9e1ec81c52bd5994256b/src/main/runtime/orchestration/db/messages/role-mailbox-delivery.ts)：持久化投递与代次围栏局部参考；消息与投递同事务原子提交属本产品明确约束。
- [Paseo](https://github.com/getpaseo/paseo)：适配器运行态与不确定启动对账局部参考。
- [Agent Skills 规范](https://agentskills.io/specification)：渐进式技能元数据与按需正文加载标准。
- [ACP 初始化规范](https://agentclientprotocol.com/protocol/v1/initialization) 与 [Codex AppServer 接口](https://learn.chatgpt.com/docs/app-server#auth-endpoints)：协议能力协商与原生会话压缩/认证接口参考。
- [Go database/sql 事务文档](https://go.dev/doc/database/execute-transactions)：单连接事务边界规范。
