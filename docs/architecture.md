# 目标架构契约：Project 与 Channel 协作平台

本文档定义 `Workspace -> Project -> Channel` 目标架构的唯一工程契约，并结合 [系统不变量账本](invariants.md) 与 [PRD.md](../PRD.md) 约束全部后端与前端交付。被取代的历史冻结决策摘要见 [ADR-0001](adr/0001-architecture-convergence.md)，契约冻结与多轨并行实施安排见 [并行开发计划](plans/waves.md)。

系统面向 Darwin 与 Linux 单用户本地运行，后端保持单一本地 Go 进程与嵌入式 SQLite，不引入微服务或第二套执行系统。前端为原创自研 React + TypeScript + Vite 单壳 IM 应用，编译期由 Go 进程托管。

## 包边界与并行所有权划分

全仓先由单一阶段 0 契约切片冻结共享数据结构、Go 服务端口接口与 HTTP/SSE/MCP 类型定义，随后按互斥目录所有权并行重写并清理全部旧群组与旧执行双轨：

- `internal/domain`（阶段 0 冻结）：共享领域值类型、显式状态枚举（5 态 `Task`、`unknown` `Turn`、`handover` `Decision`、`PolicyTier`、`AgentProfile`）、核心 `Store` / `Provider` / `Service` 端口接口与统一中文领域错误映射。
- `internal/store`（轨道 A）：SQLite WAL 读写分离连接池、全新 `target_v1` 建库与旧库中文拒斥、单遍 `BEGIN IMMEDIATE` 事务读写、索引游标分页与持久化约束。
- `internal/provider` 与 `internal/proc`（轨道 B）提供只读安装查找、Pi 与 Codex 的零付费协议探测、`domain.Provider` 原生执行、内嵌 `pi_thin_mcp.mjs`、原生压缩、进程身份和用量回执。通用 ACP 与非交互传输由 `provider.NewRegistry` 接收显式选择的描述符。
- `internal/contextpack`、`internal/skills`、`internal/workspacefs`、`internal/artifactfs`（轨道 C）负责稳定前缀与增量上下文、跨月噪音隔离、四源 `SKILL.md` 扫描与快照钉选、多目录限域读写、可选 Git worktree 与不可变成果存储。
- `web`（轨道 D）：100% 原创自研极简 React IM 单壳（零第三方非商业衍生代码与双壳切换），对照冻结的 `web/src/api/types.ts` 一次性交付全部 `Project/Channel`、聊天与 SSE、成员与预设模板、策略与多目录授权、5 态任务、成果版本与 diff、全局“待我决定”、技能、项目经验、运行日志、Provider 四态及两级崩溃对账界面，同步删除旧群组页面、旧调试面板与轮询器。
- `internal/httpapi`、`internal/webassets`、`cmd/workspace`（轨道 E）提供回环 HTTP、有界 SSE `/api/v1/events`、会话绑定的成员和验证者 MCP、两级崩溃对账 API 与 8 参数默认启动入口。默认监听 `127.0.0.1:7310`。
- `internal/coordination`、`internal/scheduler`、`internal/platform`（轨道 F）：统一单遍事务性 Engine、单一上下文准备管线、版本化 Policy 门槛与影子预览、零成员后台调度、投递与唤醒队列、双层并发锁、两级崩溃对账与长会话压缩协调。

## 存储、全新 target_v1 启动与并发控制

SQLite 运行在 `WAL` 模式，写连接池 `MaxOpenConns=1`（`_txlock=immediate`、`synchronous=FULL`、`fullfsync=0`、`foreign_keys=1`、`busy_timeout=5000`、`wal_autocheckpoint=1000`），只读连接池独立（`mode=ro`、`query_only=1`、`MaxOpenConns=4`），正常退出执行 `PRAGMA wal_checkpoint(TRUNCATE)`。运维可通过显式逃生参数 `--sqlite-sync=full|normal`（默认 `full`）在启动日志与 `GET /healthz` 中回显同步模式。

`store.Open` 使用 `target_v1` 的 `r7` 布局。`PRAGMA user_version` 为 `100`，`schema_meta` 中的 `schema_family` 为 `target_v1`。

- 不存在路径或零字节文件按 `target_v1` DDL 直接建库，在同一事务写入 `schema_meta` 和默认本机执行节点，校验 `integrity_check` 与 `foreign_key_check` 后返回可用实例。
- 已存在非空数据库时，先以只读连接检查版本与完整性。合法 r6 在单一写入事务中迁移到 r7，保留原有的节点身份、项目归档字段和未结执行证据。旧 r5、缺少必要表的早期 r6 和未知布局以中文错误拒绝启动并原样保留文件。

`target_v1` 域模型由 6 组 `STRICT` 表（含 `schema_meta`、工作空间级 `agent_profiles` 与只追加 `audit_events`）、核心单表防篡改/防反撤权触发器和部分唯一守卫索引组成（具体列定义以 [target_v1.sql](../internal/store/target_v1.sql) 为准，并在阶段 0 一次性补齐全部底座字段）：

| 域分组 | 目标表与关键底座扩展 |
| --- | --- |
| 元数据、模板与顶层作用域 | `schema_meta`、`workspaces`、`provider_binary_choices`（规范路径、版本及可执行文件的 SHA-256）、`provider_observations`（最近检测）、`provider_status_snapshots`（绑定路径、版本与传输的证据）、`agent_profiles`（工作空间级可复用预设模板）、`projects`、`channels`、`channel_members`、`channel_policies`（引用预设模板与开关） |
| 显式资源与成果授权 | `workspace_grants`、`artifact_read_grants` |
| 话题、消息、讨论、技能与执行 | `threads`、`thread_state_revisions`、`thread_corrections`、`messages`、`deliveries`、`wakeups`、`channel_dispatch_intents`、`channel_discussions`、`channel_discussion_events`、`sessions`（含压缩状态、覆盖锚点与平台后备摘要）、`skill_snapshots`、`turns`（`receipt_json` 保存结构化 `usage` 与 `cache_read_tokens`）、`turn_skill_bindings`、`run_explanations` |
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
- **普通消息的结构化路由**：轻量 Codex App Server 仅产出严格 JSON 的意图、话题、目标和发言提案。模型看见的目录和用户原文由工作台按当前可见范围给出短引用。Engine 复核 Policy、Mandate、物理目录授权、结构化收件人及逐字验收来源。消息持久化与外部路由生命周期独立。模型不可用或输出无效时保留原话，界面明确显示无法安排执行。
- **持久化原子性、幂等与执行代次**：指定收件人的消息与 `Delivery`、或零成员后台调度意图在单一 `BEGIN IMMEDIATE` Go 事务内提交；文件 I/O、模型调用与进程启动均在提交后执行。`idempotency_keys`（按 `operation, actor_id, scope_id, idempotency_key` 与 `payload_sha256`）保证重放返回原结果、载荷冲突返回 `409`。`turns.claim_token` 与执行代次阻止过期回执覆盖新运行。
- **成员退场交接**：成员退场不删除其历史消息、成果或执行证据。临时成员退场（`channel_members.status = 'left'`）时，原活跃 `assignments` 转为 `cancelled` 并保留历史，名下未完结任务冻结为 `tasks.status = 'handover_pending'`，并生成 `decisions(kind='handover')` 进入全局“待我决定”（已绑协调员时附一键转交建议；也可改派或取消任务至 `cancelled` 并不可恢复撤回 `Mandate`）。
- **提交、验证、终审与依赖修复链**：`Submission`、`Verification` 与 local-user `Review` 各自独立；CLI `exit 0`、文字总结或独立验证通过均不能替代人类终审。人工停止持久撤回 `Mandate`，普通 followup、重试或重关联不得恢复原授权，恢复须经新的有效授权决定。`task_dependencies` 钉选精确 `(pinned_submission_id, pinned_artifact_id, pinned_version_id)` 元组，聊天消息不能解除依赖，改绑仅能由 local-user 批准执行（`rebound_by = 'user'`）。`artifact_versions` 保留全部历史版本，共享文档替换校验基版本并在冲突时保留双方结果；拒收修复与续办记录于 `task_lineage`。
- 任务开工与队列认领各自在事务内核对当前授权和依赖就绪条件。同群依赖在上游只有一个成果时自动钉选，多成果时由用户选择。跨群或跨项目依赖须登记完整版本钉选，负责人还须拥有绑定接收频道、话题、成员和确切版本的成果授权。目录与成果授权撤回后立即约束后续读取和认领。
- 只读准备规则按话题接收可信成员线索，沿用当前 Policy 与既有目录授权。任务内委派限定同任务的获准成果及固定版本。独立验证轮次绑定当前提交、任务版本、验证成员和执行代次，验证者只读取该提交的固定成果并登记证据。原负责人保有原执行关联与资源。
- 获得项目根目录写授权的 Coding 执行在该目录恰为 Git 仓库根目录时自动使用独立工作树。平台在创建前保存当前基提交，创建完成后把该目录的写锁转移到对应工作树。其它授权目录保留独立的锁。跨项目的原仓库写入与工作树合回共享物理目录校验。
- 工作树差异可在执行中查看。只有已验收提交和成功终态都指向同一工作树版本时才能确认合回。合回前平台持久化确认记录并复核有效写权限、分支、源提交和工作目录状态。Git 已快进而 SQLite 回执尚未写入时，重试按目标分支的提交证据补齐记录。清理合回后的工作树时复核目标分支仍包含该提交，并保留后来新增的本地改动。
- **安全差异约束**：不采纳参考原型中基于超时的槽位释放或自动重启中断任务；任何取消请求或暂停调度均不是终态回执。
- 仅记录启动 `boot_id` 的轮次在无进程身份、受理证据及回执时可确认启动门未打开。即使重启后 `boot_id` 改变，未取消的投递也可重新排队。已请求取消的同类轮次关闭并抑制唤醒。已有进程身份的未决执行继续占用原资源，等待对账。
- **两级崩溃对账协议**：`POST /api/v1/projects/{project}/attempts/{attempt}/cancel` 返回 `202` 并保持锁与槽位。`unknown` 或崩溃运行经 `POST /api/v1/projects/{project}/attempts/{attempt}/reconcile` 释锁，先核验 `external_pgid`、`external_process_started_at` 与 `external_boot_id` 防 OS PID 复用（不匹配返回 `412` 保持锁）：
  - **Tier 1**：无未决 `workspace_operations` 的纯文本或只读崩溃允许一键释锁（`one_click_no_write_ops` 返回 `200`）。
  - **Tier 2**：存在 `pending`、`unknown` 或 `applied_sync_error` 写操作时，服务端返回 `428` 拦截一键释锁。用户逐项确认预像与当前磁盘的存在状态和 SHA-256，服务端再次核验两份证据（`secondary_write_hash_confirmed`）后方返回 `200`、追加不可变 `audit_events` 并释放 `resource_claims`。
- **跨月噪音隔离与经验沉淀**：有效约束、目标与决定随版本与 `covered_through_sequence` 持久保存在 `thread_state_revisions`；闲聊与无关话题正文及摘要不进入本轮上下文组装。可复用结论与停用出处保存于 `project_experiences` 并受项目与频道权限边界约束。


### 本机原生 Coding 执行

经授权的 Codex 0.172.0 Coding 轮次使用独立的控制进程和执行端。控制进程只读访问原 CLI 凭据和项目目录，通过固定本机 MCP 路径与工作台通信，通过受限代理连接模型服务。执行端不挂载凭据或控制端套接字，使用 bubblewrap 私有命名空间和 Landlock 约束目录访问。匿名标准流和匿名 IPC 可用，宿主命名服务不可达。

Linux Code Mode 使用同一发行包内的官方工具宿主。控制进程的受信中继通过匿名标准流连接宿主。工具宿主与执行端共用同一 PID 命名空间和租约，使用独立的文件与网络限制。工作台核验工具宿主和执行端启动之后才提交运行。缺少同版宿主或无法核验工具文件时，原生执行状态显示不可用。

Linux amd64 上安装目录和文件摘要已核验的官方 Pi 1.5.2，也使用独立的控制进程和执行端。控制进程只读挂载原 CLI 登录文件，由固定代理连接 OpenAI Codex 模型出口。执行端单独挂载本轮物理授权目录。每轮需要核验受信扩展的激活回执和同代执行端租约，才提交提示。登录凭据过期时由原 CLI 重新授权。

Engine 按本次 Mandate、Policy、目录授权与有效写锁生成物理范围。平台先持久化原生写根的基线摘要，再核对 PIDFD 与内核启动回执。SQLite 提交本轮执行租约后才允许执行端运行。仅查到安装版本或收到模型终态不能升级运行信任等级。Linux 执行端使用相同启动代次内的命名空间排空证据。

macOS 通过 Seatbelt 隔离 Codex 0.172.0 控制进程与独立执行端。控制进程只读原认证并通过固定本机模型代理与 MCP 端点访问服务。执行端只有授权工作树及私有临时目录可写，禁止访问模型出口和宿主凭据。工作树使用独占 APFS 卷，保存卷身份与两进程组。运行中可读取当前多 hunk 差异。只有两组终态核验、普通卸载与异名只读重挂后，平台才登记可验收的提交和可合回的版本。繁忙或证据缺失时保留写锁。

macOS 上通过空账户 Seatbelt 控制握手的独立 Pi 安装复用同一 APFS 工作树和 Seatbelt 生命周期。平台绑定当前可执行文件及安装目录中所需资源的物理身份和内容摘要，启动前再次核验。受信 Pi 控制进程只读查看本次授权工作树并通过私有文件视图使用原账户。原生工具经带绑定令牌的流式桥委派给独立执行端，模型出口限于 OpenAI Codex，凭据刷新由原 CLI 处理。

设备、目录、执行代次或基线无法核验时保留既有执行锁。原生写入的崩溃对账同样需要原进程身份，磁盘存在差异时须重新读取目录并确认同一次观察的证据。该确认不接纳任务成果，也不合回 Git 工作树。

## Prompt 结构、缓存命中率与 CLI 提供方契约

核心编排模块不判断 CLI 名称。首版支持按协议能力探测的 `Pi >= 1.5.2` 与 `Codex >= 0.172.0` 双主轨。两套原生 CLI 统一实现 `domain.Provider`。应用启动时将持久化的默认本机执行节点绑定到本机传输，项目沿用其创建时的节点绑定。资源锁按节点和物理目录键索引，逻辑目录的包含关系也在同一节点内比较。多个本机映射落到同一物理目录时仍需互斥。启动、取消、压缩、终端与对账从原项目绑定选择传输，模型参数无法选择执行节点。

- 安装、账户、连通性与能力分别保存。Pi 与 Codex 的探测限于有界本地命令和只读协议握手，原生 CLI 继续管理登录和凭据。能力从零值开始，以路径、版本、传输和实际证据为准。`internal/proc` 从 PATH、已知安装路径与包元数据查找候选并提取版本。查找 Claude Code、OpenCode、Gemini CLI 和 GitHub Copilot CLI 时只读静态安装证据，缺少版本证据时保留未知。默认启动只装配 Pi 与 Codex。控制器显式注册离线 ACP 或非交互适配器时，可通过 `Version` 提供用于绑定证据的静态版本。离线适配器的账户状态默认为 `unknown`。安装有效且控制器声明 `NoAccount: true` 时，状态为 `not_required`。`Registry.Probe` 合并静态安装状态与基础 Provider 的状态。更换可执行文件时，控制器须以能区分新旧文件的版本重新注册。平台按 Provider ID、可执行路径、版本和传输保存证据。连通性来自经校验的成功答复，MCP 能力来自成功终态所属轮次中通过认证且得到成功响应的成员 MCP 请求。
- Linux OpenCode ACP 可通过 [启动登记](../internal/provider/adapters.md) 接入一个无账号本机模型。每轮使用独立的文件、PID 和网络边界。ACP 私有服务保留自身随机回环端口，单独的 Unix 通道仅转发已绑定模型的流式请求。工作台持久记录 PID 命名空间身份，凭内核排空和 ACP 终态结算。设备凭据和项目根目录无须交给该适配器。
- 没有静态版本元数据的独立原生程序，首次检测由运维人员通过 `--pi-path` 或 `--codex-path` 指定路径。每次保存选择时，服务端将可执行文件的规范绝对路径、版本及 SHA-256 一起写入 SQLite。REST 选择请求只接收 `path` 和 `version`。重启先核对文件摘要，再确认当前版本及协议握手。当前包元数据已经提供版本时，直接使用该版本。摘要缺失或文件内容变更时，即使包元数据仍匹配，原选择也会标记为不兼容。文件内容变更后可恢复原文件再重新检测。需要原地升级或重新保存缺少摘要的选择时，先核实当前文件和启动参数，再清除旧选择以重新检测并保存。也可直接选择另一处已验证的安装。
- `aw_member` 通过 `POST /api/v1/member-tools/mcp` 提供 21 项固定工具。消息、历史和成员工具包括 `list_members`、`create_member`、`send_message`、`read_channel`、`search_history`、`read_history`、`publish_run_explanation`。任务、协作与成果工具包括 `create_task`、`propose_task_decision`、`delegate_work`、`handback_work`、`submit_result`、`publish_artifact`、`read_artifact`。工作区工具 `list_workspace_directory` 列出任命允许的相对目录。`read_artifact` 也可分块读取任命允许的相对文件路径。列表和文件续读使用同一轮次的目录授权与返回的版本。`edit_workspace_file` 用该版本或整文件哈希核对预像，以字节偏移局部替换文件，也可新建文件。技能和经验工具包括 `search_skills`、`load_skill`、`search_project_experiences`、`record_project_experience`、`create_skill_draft`。写入经验和技能草稿需要显式工具授权。
- `submit_result` 只接收摘要、幂等键和可选成果版本引用。任务、尝试和提交人由绑定的执行会话确定。工作树的原生修改随工作树提交进入验收，`publish_artifact` 用于发布额外成果。
- `aw_verifier` 通过 `POST /api/v1/verifier-tools/mcp` 提供 `read_artifact` 和 `record_verification`。两个端点均使用 Streamable HTTP MCP `2025-06-18`，依据服务端轮次令牌区分成员和验证者。
- **会话硬绑定与防伪造**：MCP 入口由服务端执行会话令牌解析调用方、`project_id`、`channel_id`、`thread_id`、`session_id`、执行代次与 grants；模型参数试图选择或覆盖作用域、身份或权限时直接返回 JSON-RPC `-32602`；重放保护要求显式 session 级 `idempotency_key` 与 write-unknown 熔断。
- **跨轮缓存友好上下文与增量续接**：淘汰碎片化多路准备器与 `map[string]json.RawMessage` 回写，统一使用单一确定性序列化管线。底层请求结构严格保持稳定前缀在前、易变载荷在后：
  1. 简洁静态平台 `SystemPrompt` 与固定 `aw_member` 工具定义位于最前部（Pi 不再附带无关本地文档索引与易变会话路径）。
  2. `ContextPack` 字段严格按 `scope`、`responsibility`（仅静态角色说明）、`permissions`、`thread_state`、`summary`、`history`（按持久 `messages.sequence` 稳定编号）、`overflow`、`pending`（本轮触发消息与引用元数据放末尾）顺序输出。
  3. 平台 Session 绑定稳定的原生会话。平台为 Pi 生成会话级缓存键，单次唤醒使用自己的键。Pi 扩展仅在原生请求已包含字符串 `prompt_cache_key` 时替换该字段，运行回执记录本轮是否应用。Codex 和 ACP 沿用 CLI 自己的缓存策略。仅在首轮、压缩或替换重建、约束版本变化时发送基线，续接轮次只发送新增消息与变更提示。
  4. `ExecutionReceipt` 与 `turns.receipt_json` 统一采集并落盘 `input_tokens`、`cache_read_tokens`、`output_tokens`，在运行日志中可观测。
- Go 内嵌 `pi_thin_mcp.mjs`，以 SHA-256 校验落盘至私有 `0700` 目录并以 `-e builtin:mcp` 加载。每次 Pi 运行前生成临时 `0700` `PI_CODING_AGENT_DIR`。宿主机认证保留在原处，由运行隔离层限制写入。macOS 在可用时使用同卷链接与 Seatbelt，Linux 使用只读绑定挂载与 Landlock。临时 `mcp.json` 使用空服务器目录。
- **Codex AppServer 接入与显式压缩**：Codex 通过 AppServer（`turn/start`、`thread/resume`、`thread/compact/start` 与原生事件流）直连固定名 `aw_member` Loopback MCP。短间隔续接时保留同一会话的 AppServer，提交新一轮前轮换 bearer 并等待 MCP 就绪；空闲进程最多保留 8 个，单进程最多空闲 2 分钟，退出服务时回收。
- 平台用已确认终态的 Pi 或 Codex 同会话、同上下文代次窗口观测触发自动压缩。默认预留下轮所需的 30% 窗口空间，当前占用达到窗口的 65% 时触发。缺少可信窗口时不以累计用量推算占用。原生压缩和摘要请求与成员轮次、验证轮次及 PTY 共用 `--max-active`。
- 原生压缩完成须有绑定原生会话的真实回执，Provider 压缩能力随该回执的实际执行版本记录。平台后备压缩保留原会话，将已确认投递且当前授权的同话题原文交给受保护的 Codex 模型端口。模型只返回结构化提案，Engine 重新验证原文、作用域和权限，再为后继会话记录覆盖锚点与可回查来源。
- 压缩终态缺失或错配时保留 `requested`，由显式恢复处理。恢复可复用此前已验证且仍授权的摘要。同一会话的旧版摘要继续按来源核验后读取。
- **进程组身份与防 PID 复用**：Unix 启动统一 `Setpgid`，落盘 `external_pid`、`external_pgid`、`external_process_started_at` 与 `external_boot_id` 供两级崩溃对账核验。
- **技能版本钉选**：`SKILL.md` 采用“元数据 -> 正文 -> 附属资源”渐进披露，运行时快照登记至 `skill_snapshots` 并由 `turn_skill_bindings` 钉选至在途 Turn，技能更新仅对后续运行生效。

## HTTP v1、SSE 实时流与 8 参数启动档案

所有 HTTP 接口采用 `/api/v1` 前缀、JSON `snake_case`、不透明字符串 ID、UTC RFC3339 时间戳与中文错误格式 `{ "error": { "code": "...", "message": "..." } }`。列表接口返回 `{ "items": [], "next_cursor": "" }`（默认 `limit=50`，上限 `200`；展示用 `before` 游标不充当消费确认或处理位点）。变更请求支持 `Idempotency-Key`（载荷不一致返回 `409`），同源校验拒绝泛滥 CORS。

实时同步通过 `GET /api/v1/events` 有界 SSE 事件流推送消息、投递、轮次状态、任务、待决变更与写操作回执，彻底取代前端定时轮询（仅保留断线重连游标补齐，不扫描全量历史）。

| 领域 | 目标路由 |
| --- | --- |
| 系统、发现、技能、模板与 SSE | `GET /healthz`（回显 `sqlite_sync`）、`GET /api/v1/providers`、`POST /api/v1/providers/reprobe`、`GET/POST /api/v1/skills`、`GET/POST/PUT/DELETE /api/v1/agent-profiles`、`GET /api/v1/events`、同源 `GET /api/v1/fs/directories` |
| 项目与频道 | `GET/POST /api/v1/projects`、`GET /api/v1/projects/{project}`、`GET/POST /api/v1/projects/{project}/channels`、`GET /.../channels/{channel}`、`GET /.../channels/by-name/{name}` |
| 成员、话题、消息与历史 | `GET/POST/PATCH/DELETE /.../channels/{channel}/members`、`GET /.../threads`、`GET /.../threads/{thread}/state`、`POST /.../threads/corrections`、`GET/POST /.../messages`、`GET /.../history?q=...` |
| 策略、显式授权与会话压缩 | `GET/PUT /.../channels/{channel}/policy`、只读 `POST /.../policy/preview`、`GET/POST/PATCH/DELETE /.../workspace-grants`、`GET/POST /.../artifact-read-grants`、`DELETE /.../artifact-read-grants/{grant}`、`POST /.../sessions/{session}/compact`、`POST /.../sessions/{session}/recover-compaction` |
| 任务、依赖、验证与成果 | `GET/POST /.../channels/{channel}/tasks`、`POST /.../tasks/{task}/cancel`、`POST /.../tasks/{task}/dependencies/{dep}/rebind`、`GET/POST /.../tasks/{task}/{attempts,work-inputs,submissions,verifications,reviews}`、`GET/POST /.../artifacts`、`GET /.../artifacts/{artifact}/versions/{version}/content` |
| 任务内协作与独立验证 | `GET/POST /.../tasks/{task}/delegations`、`GET /.../tasks/{task}/reports`、`POST /.../tasks/{task}/handbacks`、`POST /.../tasks/{task}/verification-requests` |
| 取消与分级对账 | `POST /api/v1/projects/{project}/attempts/{attempt}/cancel`、`POST /api/v1/projects/{project}/attempts/{attempt}/reconcile` |
| 项目经验 | `GET/POST /api/v1/projects/{project}/project-experiences`、`POST /.../project-experiences/{experience}/retire`、`POST /.../project-experiences/{experience}/share` |
| 全局待办与运行日志 | `GET /api/v1/me/pending-decisions`、`POST /api/v1/me/decisions/{decision}/answer`、`GET /api/v1/me/unknown-attempts`、`GET /api/v1/me/agent-runs`、`GET /api/v1/me/agent-runs/{run}` |
| 成员与验证者工具 | `POST /api/v1/member-tools/mcp`、`POST /api/v1/verifier-tools/mcp` |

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

前端采用原创 React 和 TypeScript 界面，提供单一 IM 入口。Markdown、代码高亮及 Git 差异呈现使用许可证兼容的开源库。禁止采用第三方非商业衍生代码。

- 界面结构由最左侧全局导航栏（聊天、待我决定含实时未决角标、Agent 运行日志、技能库、Provider 运行器与预设模板管理）、项目与频道列表（含“打开文件夹”与无目录新建）、主聊天时间线与输入框（SSE 实时同步、选择性引用回复、结构化 `@member_id`、话题归属按需查看与纠偏）以及按需展开的上下文右侧栏（成员与多目录授权、三档策略与影子预览、5 态任务与依赖/验证/修复链、成果版本与 diff、项目经验、历史搜索、崩溃对账）构成。
- 当前轮次的文字增量、思考状态和可折叠工具进度位于输入区上方。平台通过同一个 SSE 连接发送有界活动帧，活动帧使用每轮版本号，持久事实保留原有重连游标。成功回复由消息事务归档，原始运行证据留在独立的 Agent 运行日志页。聊天附件只预览当前频道中钉选并获准读取的成果版本。
- 项目可在同一事务中建立默认「日常」频道并直接进入，保持原有默认聊天策略和目录授权规则。任务、成果、授权和运维使用可供审阅的全宽页面。成员、历史和频道待决在需要时展开上下文。
- 界面严禁伪造已读回执、活动进度或成功状态，全部状态仅由服务端持久事实与 SSE 事件驱动。切换项目、频道或上下文面板时必须完整保留草稿、阅读位置与未决写入及其原输入和幂等键，关闭详情面板绝不触发取消执行请求。

## 外部设计参考

- [DSH Super-agent prototype（MIT）](https://raw.githubusercontent.com/deepseek-ai/dsh-superagent-prototype/6337fc823ce20251c8de8085948165c81aaa701e/docs/007-architecture.md)：编排 Engine、Policy、Ticket、Mandate 与 followup 结构参考，适配代码保留 MIT 许可署名，不采纳其非终态释锁与自动重启语义。
- [Orca 投递实现](https://github.com/stablyai/orca/blob/9470b4618c7a494254ab9e1ec81c52bd5994256b/src/main/runtime/orchestration/db/messages/role-mailbox-delivery.ts)：持久化投递与代次围栏局部参考；消息与投递同事务原子提交属本产品明确约束。
- [Paseo](https://github.com/getpaseo/paseo)：适配器运行态与不确定启动对账局部参考。
- [Agent Skills 规范](https://agentskills.io/specification)：渐进式技能元数据与按需正文加载标准。
- [ACP 初始化规范](https://agentclientprotocol.com/protocol/v1/initialization) 与 [Codex AppServer 接口](https://learn.chatgpt.com/docs/app-server#auth-endpoints)：协议能力协商与原生会话压缩/认证接口参考。
- [Go database/sql 事务文档](https://go.dev/doc/database/execute-transactions)：单连接事务边界规范。
