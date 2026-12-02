# 并行开发与验收计划

本计划取代已废止的旧水平瀑布路线图与串行波次方案，将 [PRD.md](../../PRD.md)、[系统不变量账本](../invariants.md) 与 [目标架构契约](../architecture.md) 组织为 **阶段 0 共享契约冻结、6 条文件互斥并行轨道、以及 2 个实机集成门禁**。所有功能按“一步到位、零 MVP、零旧方案并存”标准交付。

> **当前基线（`arch-convergence`）**：文档清洁、旧库中文拒斥、简洁 `ci.yml`、原创极简外壳 `web/src/shell/` 与 8 参数 `cmd/workspace/config.go` 已落地。当前 `internal/store` 尚无业务事务方法，`internal/domain` 仍为旧群组结构，`internal/provider` 残余 4,964 行旧 ACP 代码与约 500 秒慢测，上层 6 个 Go 包（19,293 行旧生产代码）无法编译，前端 27 个生产文件仍绑定旧 `/api/v1/groups` 与轮询。

## 一、统一完成定义（DoD）

任一功能项（`B01` 至 `B04`、`F01` 至 `F14`）必须同时满足以下 **5 条硬标准**：

1. **全生命周期一步到位**：创建、查看、编辑、撤销或退出、异常恢复五类操作一次闭环，不留只建不撤或只读不改半成品。
2. **具备真实 UI 入口**：通过原创极简 React IM 单壳提供完整中文交互界面，只展示服务端可证明状态，不依赖人工 curl 或改库。
3. **同轨道清除旧双轨**：新契约落地的同时物理删除对应的旧 `/api/v1/groups` 路由、旧非 MCP HTTP 工具路由、旧 ACP 与 `codex exec` 代码、旧调试面板与定时轮询器，绝不新旧并行。
4. **真实浏览器与双 CLI 验真**：在集成门禁中以真实 Playwright 浏览器加真实本地 `Pi >= 1.5.2` 与 `Codex >= 0.172.0` 跑通端到端闭环与跨轮 Prompt 缓存实测，不以 mock 或 `exit 0` 替代。
5. **不变量行为测试全绿**：命中 [系统不变量账本](../invariants.md) `INV-01` 至 `INV-19` 的单一主执法点与可观测行为测试，全仓 `go vet ./...`、`go test -race ./...`（`SQLITE_BUSY == 0`）与前端 `typecheck / test / build` 通过。

## 二、并行拓扑架构

通过阶段 0 一次性冻结数据库表结构、领域类型、Go 服务端口接口与 TypeScript API/SSE/MCP 契约，打破后端与前端、仓储与 HTTP、Provider 与 UI 之间的串行阻塞。批 1 的 **5 条轨道在各自独立 worktree 内完全并行施工，零文件交集**；批 2 随基础轨道合入即刻衔接，最后通过两道实机集成门禁收口。

```mermaid
flowchart TD
    S0["阶段 0：共享契约冻结（单一短切片）<br/>target_v1.sql + internal/domain + 端口接口 + web/src/api/types.ts"]

    S0 --> TA["轨道 A：数据仓储<br/>internal/store/"]
    S0 --> TB["轨道 B：双 CLI 提供方与缓存执行<br/>internal/provider/"]
    S0 --> TC["轨道 C：上下文、技能与文件底座<br/>contextpack / skills / workspacefs / artifactfs / preflight"]
    S0 --> TD["轨道 D：原创极简 IM 全量前端<br/>web/（按冻结契约并行，零等待后端）"]
    S0 --> TE["轨道 E：HTTP、SSE、统一 MCP 与启动入口<br/>internal/httpapi/ + internal/webassets/ + cmd/workspace/"]

    TA --> TF["轨道 F：单遍编排引擎、调度与双层锁<br/>internal/coordination/ + internal/scheduler/ + internal/platform/"]
    TB --> TF
    TC --> TF

    TD --> M1["集成门禁 M1：全仓编译绿灯与核心 IM 实机闭环"]
    TE --> M1
    TF --> M1

    M1 --> M2["集成门禁 M2：6 条真实闭环 + 跨轮缓存验收 + 全仓 -race"]
```

## 三、阶段 0：共享契约冻结（唯一串行锚点）

- **分支与工作树**：`plan/s0-contract-freeze`（基于 `arch-convergence`）。
- **独占写范围**：`internal/store/target_v1.sql`、`internal/domain/`、`docs/contracts/api-v1.md`（新增）、`web/src/api/types.ts`（新增）。
- **一步到位交付物**：
  1. 在 `internal/store/target_v1.sql` 一次补齐 3 处结构缺口并清理注释漂移：新增工作空间级 `agent_profiles` 一等表（替换单频道内嵌 JSON 预设目录）、`sessions` 长会话压缩状态与覆盖锚点列、`attempts` 可选 Coding Git worktree 绑定列，并固化 `turns.receipt_json` 的 `usage` / `cache_read_tokens` 结构约定。
  2. 彻底删除 `internal/domain/` 下 28 个旧群组文件，替换为精简的 `target_v1` 值类型、状态枚举、错误码，以及供并行轨道解耦编译的核心 Go 端口接口（`Store`、`Provider`、`Service`、`EventBus`）。
  3. 冻结 `docs/contracts/api-v1.md` 与 `web/src/api/types.ts`，明确全部 REST 路径、JSON `snake_case` 载荷、有界 SSE `/api/v1/events` 事件帧、以及静态名 `aw_member` 的 16 个 MCP 工具输入输出契约。
- **退出验证**：`go vet ./internal/domain/... ./internal/store/...`、`go test -race ./internal/domain/... ./internal/store/...`（含新 DDL 与旧库中文拒斥测试）与 `cd web && npm run typecheck` 全绿，快进合回 `arch-convergence`。

## 四、6 条文件完全互斥的并行轨道

每条轨道严格从完成阶段 0 后的 `arch-convergence` 拉出独立 worktree，**严禁跨轨道修改他方独占路径**。

### 批 1（阶段 0 合入后 5 条轨道同时开工）

| 轨道 | 分支命名 | 独占写路径（零重叠） | 同轨道必须物理删除的旧方案 | 一步到位交付物 | 独立验收门禁 |
| --- | --- | --- | --- | --- | --- |
| **轨道 A** 数据仓储 | `track/a-store` | `internal/store/` | 无残留旧群组/旧迁移逻辑，严禁复制与 SQLite 重复的 Go 防御校验 | 按领域拆分单遍 `BEGIN IMMEDIATE` 事务仓储（`tx_scopes.go`、`tx_messaging.go`、`tx_execution.go`、`tx_tasks.go`、`tx_grants_claims.go`、`tx_artifacts_skills.go`、`tx_decisions_handover.go`、`tx_idempotency.go`），完整实现 `domain.Store` 接口与索引游标分页 | `go test -race ./internal/store/...`（含 16 并发写零 `SQLITE_BUSY` 与全部 DB 不变量测试） |
| **轨道 B** 双 CLI 提供方与缓存执行 | `track/b-provider` | `internal/provider/` | 删除全部 4,964 行旧 ACP 代码（`adapter_acp.go`、`execution_acp*.go` 及测试）与 `codex exec --ephemeral` 路径；删除冗余超慢子进程测试 | 落地内嵌 24 行 `pi_thin_mcp.mjs` 加临时只读 `0700` `PI_CODING_AGENT_DIR`；Codex AppServer 接入固定静态名 `aw_member` MCP 与 `thread/compact/start`；默认稳定会话 `prompt_cache_key` 与原生增量续接；Unix `Setpgid` 与 `external_pgid`/`started_at`/`boot_id` 采集；解析并回传 `input_tokens`/`cache_read_tokens`/`output_tokens`；实现 `domain.Provider` | `go test -race ./internal/provider/...`（零付费探针、宿主机认证只读、四态隔离，单包耗时压至分钟级） |
| **轨道 C** 上下文、技能与文件底座 | `track/c-core-libs` | `internal/contextpack/`、`internal/skills/`、`internal/workspacefs/`、`internal/artifactfs/`、`internal/preflight/` | 删除 `ContextPack` 局部重排逻辑与 `pending` 前置序列化 | 重写 `contextpack` 为稳定前缀在前、持久 `messages.sequence` 编号、增量 delta 模式与 200 噪音跨月隔离；补齐 `skills` 四源扫描、同名冲突解析与快照钉选；扩展 `workspacefs` 支持可选 Coding Git worktree 生命周期与诚实信任级别；完善 `artifactfs` 版本内容读取与基版本冲突双留 | `go test -race ./internal/contextpack/... ./internal/skills/... ./internal/workspacefs/... ./internal/artifactfs/... ./internal/preflight/...` |
| **轨道 D** 原创极简 IM 全量前端 | `track/d-web` | `web/`（不改 `web/src/api/types.ts` 冻结签名） | 物理删除 `Groups.tsx`、4 个旧调试面板（`CoordinationSettings`、`ChatPolicySettings`、`ChatDiscussionPolicySettings`、`ChatInvestigationSettings`）、`useActiveRefresh.ts` 轮询器与全部 `/api/v1/groups` 引用 | 基于 `AppShell` 与冻结 `api/types.ts`（配契约桩测试）一次交付完整中文界面：左侧 `Project/Channel` 树与打开文件夹、SSE 实时聊天（引用回复、结构化 `@member_id`、话题归属纠偏）、成员全生命周期与预设模板管理、三档策略与越级影子预览、多目录授权增查改撤、5 态任务详情（取消撤权、独立验证、依赖钉选改绑、修复链）、成果版本与 diff 面板、全局“待我决定”、技能库管理页、项目经验管理页、运行日志升级（技能快照、token 与缓存命中率、对账入口）、Provider 四态页、Tier 1/2 崩溃对账弹窗、会话压缩与 Coding worktree 控件 | `cd web && npm run typecheck && npm test && npm run build` 全绿，且源码中 `/api/v1/groups` 与 `group_id` 为 0 |
| **轨道 E** HTTP、SSE、统一 MCP 与启动入口 | `track/e-http-mcp` | `internal/httpapi/`、`internal/webassets/`、`cmd/workspace/` | 物理删除全部 14 个 `/api/v1/groups` 路由文件与 5 个旧非 MCP `/api/v1/member-tools/*` 文件 | 对照 `domain.Service` 接口与 `docs/contracts/api-v1.md` 一次落地全部 `/api/v1/projects/...` REST 路由、`/api/v1/agent-profiles`、`/api/v1/skills`、`/api/v1/providers`、有界 SSE `/api/v1/events`、统一静态 Schema 的 `POST /api/v1/member-tools/mcp`（全部 16 工具与 `-32602` 身份防伪造）、Tier 1/2 `/cancel` 与 `/reconcile` 接口，以及 8 参数 `cmd/workspace` 主入口装配 | `go test -race ./internal/httpapi/... ./internal/webassets/... ./cmd/workspace/...`（基于接口契约桩），且 `httpapi` 中 `/api/v1/groups` 为 0 |

> **可选前端二次并行**：若同时投入 2 名 前端执行代理，轨道 D 可再无冲突拆分为 `D1`（`web/src/features/workspace/`、`chat/`、`members/`、`inbox/` 含 SSE 与预设模板）和 `D2`（`web/src/features/policy/`、`tasks/`、`artifacts/`、`skills/`、`experiences/`、`runs/`、`providers/`、`reconcile/`），只在 `App.tsx` 导航注册表做一次极小汇聚。

### 批 2（轨道 A、B、C 合回 `arch-convergence` 后立即启动，与轨道 D、E 尾段重叠）

| 轨道 | 分支命名 | 独占写路径（零重叠） | 同轨道必须物理删除的旧方案 | 一步到位交付物 | 独立验收门禁 |
| --- | --- | --- | --- | --- | --- |
| **轨道 F** 单遍编排引擎、调度与双层锁 | `track/f-engine` | `internal/coordination/`、`internal/scheduler/`、`internal/platform/` | 物理删除全部 15 个碎片 `prepare_*.go`、31 个薄转发 `member_*.go` 与旧 `Group/Conversation` 逻辑 | 实现 `domain.Service` 统一入口：单一缓存友好上下文准备管线、零成员隐身后台调度（读 `agent_profiles`）、三档策略版本门槛与影子预览、自然聊天开工单遍事务、5 态任务/子协作/约束冲击/依赖改绑/修复链、临时成员退出冻结交接、跨月 200 噪音隔离组装、双层并发锁与 Tier 1/2 两级崩溃对账、同群多任务并发与受控讨论预算、长会话压缩与 Coding 可选 Git worktree 协调，以及 SSE 事件发布 | `go test -race ./internal/coordination/... ./internal/scheduler/... ./internal/platform/...` 覆盖全部编排与不变量行为测试 |

## 五、两道实机集成门禁（零 Mock 收口）

### 集成门禁 M1：全仓编译绿灯与核心 IM 实机闭环

- **触发条件**：轨道 A 至 F 全部合回 `arch-convergence`。
- **集成动作**：在 `cmd/workspace` 接通真实 `Store`、`Provider`、`Engine`、`HTTP/SSE/MCP` 与内嵌 `web/dist` 静态产物，清除全部契约过渡桩。
- **通过判据**：
  1. `go vet ./...`、`go test -race ./...`（`SQLITE_BUSY == 0`）与 `cd web && npm run typecheck && npm test && npm run build` 全部通过。
  2. 全仓源码与前端产物中 `/api/v1/groups`、旧 ACP、`codex exec --ephemeral` 与禁用词检索均为 0。
  3. 用旧库文件启动中文报错拒绝且原文件零字节修改；用新目录 8 参数默认启动访问 `http://127.0.0.1:7310` 首屏可用。
  4. 真实 Playwright + 真实 Pi/Codex 跑通核心 IM 冒烟：打开文件夹（默认 `chat_only`）、0 成员频道自动命中 `agent_profiles` 与获准创员入群、引用加 `@` 去重 1 次投递、SSE 实时同步、伪造 MCP 参数返回 `-32602`、以及 Tier 1 崩溃 `412`/`200` 释锁，宿主机 Pi 认证 `mtime` 与 SHA-256 零变动。

### 集成门禁 M2：6 条 PRD 真实闭环、缓存实测与发布准备

- **触发条件**：集成门禁 M1 通过。
- **通过判据（全部真实浏览器 + 真实 Pi `>= 1.5.2` + 真实 Codex `>= 0.172.0`，`manual_sqlite_edits == 0`，`leaked_pids == []`）**：
  1. **零成员调度与自然聊天开工**：双路径拉人隐身入群，确认开工后在授权目录限域写文件、触发跨项目同目录写互斥、发布版本成果与 diff 验收，拒收生成修复链，下游经 UI 批准依赖改绑。
  2. **引用回复、运行日志与成员退场交接**：验证引用取消保草稿、点击跳原文、运行日志完整展示 `public_explanation` + 技能快照 + token 用量与缓存命中率；临时成员退出冻结任务并在“待我决定”单键转派。
  3. **200 条噪音跨月无噪音接手与项目经验**：插入 200 条无关消息与 1 次话题纠偏，新 Session 接手导出 BUG 时 0 条噪音正文/摘要混入，准确命中有效约束与带出处停用的项目经验。
  4. **同群 3 项工作并行、跨项目决定精准回送与两级崩溃对账**：3 项任务并发推进（1 项越界待决），全局“待我决定”同时展示两项目同名群待决并精准回送；强杀未决写进程触发 `428`，比对预像与磁盘实测哈希二次确认后 `200` 释锁。
  5. **技能快照钉选、长会话压缩与可选 Git worktree**：在途 Turn 钉选 v1 技能期间更新 v2 不污染本轮；触发长会话压缩后重启不丢持久事实；Coding 并行修改启用可选 Git worktree 且界面如实标注非 OS 沙箱。
  6. **跨轮 Prompt 缓存命中率实测回归**：对比历史基线（跨轮 Call #1 命中率 `0.85%`），核验固定名 `aw_member` + 稳定前缀 + 增量 delta 续接下，同会话第 2 轮及之后 Call #1 缓存命中率显著跃升且无重复 87.5% 历史重传。
- **合入准备**：M2 全绿后，按 [CI 检查说明](../ci.md) 申请用户授权对齐 `Protect master` 规则集并合入 `master`。

## 六、全量底座优化与 14 项功能追踪总表

| 编号 | 归属轨道与门禁 | 项目名称 | 当前实测缺口 | 一步到位完成标准 | 对应不变量 |
| --- | --- | --- | --- | --- | --- |
| `B01` | 阶段 0 / 轨道 A | `target_v1` 缺口补齐与单遍事务仓储 | `internal/store` 业务方法 0 行；缺 `agent_profiles`、压缩、worktree、usage 持久结构 | 阶段 0 一次补齐表结构与 `domain`；轨道 A 交付全部单遍 `BEGIN IMMEDIATE` 事务与零 `SQLITE_BUSY` 并发测试 | `INV-01`, `INV-09`, `INV-15` |
| `B02` | 轨道 B / C / E / F | Prompt 结构与跨轮缓存命中率重构 | 实测跨轮 Call #1 命中率仅 `0.85%`；Codex 随机 MCP 名、Pi 随机 `--session-id`、`pending` 前置、15 个 `prepare_*` 键序漂移、续接重发 87.5%、零 usage 采集 | 固定 `aw_member` 与 16 工具 Schema；稳定前缀 `ContextPack` + 持久序号；稳定 `prompt_cache_key` + 增量 delta 续接；落盘并展示 `input_tokens`/`cache_read_tokens`/`output_tokens` | `INV-05`, `INV-17`, `INV-18` |
| `B03` | 轨道 B | `internal/provider` 去双轨与慢测根治 | 残留 4,964 行旧 ACP 与 `codex exec`；无 `pi_thin_mcp.mjs` 与 `pgid`/`boot_id`；`-race` 耗时 ~500s | 物理删除旧 ACP 与 `codex exec`；落地 24 行 Pi 薄壳 + 只读 `PI_CODING_AGENT_DIR` + Codex AppServer + `Setpgid`/`boot_id`；`-race` 压至分钟级 | `INV-06`, `INV-07`, `INV-16` |
| `B04` | 轨道 D / E / F | 整块替换旧群组双轨与轮询 | 上层 6 个 Go 包 19,293 行旧 `Group` 代码不编译；前端 27 文件绑 `/api/v1/groups` 与轮询 | 各轨道同步删除全部 `/api/v1/groups`、旧非 MCP HTTP 工具、`Groups.tsx`、4 个旧调试面板与 `useActiveRefresh.ts` | `INV-01`, `INV-02`, `INV-18` |
| `F01` | 轨道 A/D/E/F → M1 | `Project/Channel`、打开文件夹与 8 参数启动 | `httpapi` 仅骨架，`Groups.tsx` 仍是扁平群组，无打开文件夹入口 | 完整 `Workspace -> Project -> Channel` 导航、打开已有文件夹（默认 `chat_only`）或无目录新建、跨项目隔离与 8 参数启动 | `INV-01`, `INV-02`, `INV-03` |
| `F02` | 轨道 A/D/E/F → M1 | 成员全生命周期与临时成员退出交接 | `Members.tsx` 只建不退；无 `handover_pending` 接口与 UI | 固定/临时成员增查改退全通；退出保历史成果；临时成员退出冻结任务至 `handover_pending` 并推送交接待决 | `INV-04`, `INV-09` |
| `F03` | 轨道 A/D/E/F → M1 | 零成员群后台隐身调度与预设模板 | 旧 preview 文件已删；缺工作空间级预设目录与管理 UI | 基于 `agent_profiles` 与 `channel_dispatch_intents` 实现零成员自动选人/拉预设/获准创员，前端支持模板管理，后台隐身不扩权 | `INV-08`, `INV-09`, `INV-10` |
| `F04` | 轨道 D/E/F → M1 | 原创单壳聊天与有界 SSE `/api/v1/events` | 服务端无 SSE；前端仍轮询且缺话题归属查看与纠偏 UI | 上线有界 SSE `/api/v1/events` 与断线游标补齐；干净聊天支持引用回复（保草稿、跳原话）、结构化 `@member_id` 去重与话题纠偏 | `INV-08`, `INV-18`, `INV-19` |
| `F05` | 轨道 B/E/F → M1 | 统一 Loopback MCP 与双 CLI 对等工具 | 无 `pi_thin_mcp.mjs` 与只读 `PI_CODING_AGENT_DIR`；MCP 未接入新存储 | 唯一 `POST /api/v1/member-tools/mcp`（静态名 `aw_member`）覆盖全部 16 工具，Pi 与 Codex 对等调用，服务端绑定身份并对伪造返回 `-32602` | `INV-05`, `INV-06`, `INV-07` |
| `F06` | 轨道 A/B/D/E/F → M1 | 双层并发锁与 Tier 1 崩溃一键对账 | `scheduler` 未编过；无 `/cancel`、`/reconcile` 路由与对账 UI | 会话单活与跨项目物理写互斥；`cancel` 返回 `202` 持锁；`/reconcile` 核验 `pgid`/`boot_id`（`412` 防复用），无写操作一键 `200` 释锁 | `INV-15`, `INV-16` |
| `F07` | 轨道 A/D/E/F → M2 | 三档策略模板、频道覆盖与越级影子预览 | `Tasks.tsx` 塞 4 个旧调试面板；无三档策略与影子预览弹窗 | `chat_only`/`read_only_collab`/`authorized_write` 模板加频道/话题覆盖；越级操作弹出影子预览卡片支持单次或永久放行 | `INV-03`, `INV-11` |
| `F08` | 轨道 A/C/D/E/F → M2 | 多目录授权增查改撤、限域读写与 Tier 2 写对账 | `WorkspaceGrantSettings.tsx` 写死不可改撤；无 Tier 2 `428` 哈希弹窗 | 多目录授权完整增查改撤与不可恢复撤权；跨项目同物理目录写互斥、只读并发；未决写崩溃返回 `428`，核对预像与磁盘 SHA-256 确认后 `200` 释锁 | `INV-02`, `INV-03`, `INV-15`, `INV-16` |
| `F09` | 轨道 A/D/E/F → M2 | 自然聊天开工、5 态任务、依赖改绑与拒收修复链 | `Tasks.tsx` 仅 3 态；缺取消撤权、独立验证、依赖改绑与修复链 UI | 聊天开工单遍建 `Task`/`Mandate`/`Assignment`；5 态任务详情覆盖取消撤权、中途补约束冲击、子协作、独立验证、`task_dependencies` 钉选改绑与 `task_lineage` 修复链 | `INV-11`, `INV-12`, `INV-13`, `INV-14` |
| `F10` | 轨道 A/C/D/E/F → M2 | 成果版本链、diff 面板与任务/成果类 MCP 工具 | 前端无成果列表、版本链、预览、diff 与授权读取 UI | 补齐任务与成果类 MCP 工具；前端成果面板支持历史版本切换、内联预览与 diff、基版本冲突双留及一键 `artifact_read_grants` | `INV-05`, `INV-12`, `INV-14` |
| `F11` | 轨道 A/D/E/F → M2 | 全局“待我决定”跨项目精准回送 | 仍绑旧 `/groups` 且缺 `handover`/`rebind`/越级授权卡片与 SSE | 单一全局收件箱合并 5 类待决，SSE 即时提醒，原地作答精确回送原任务/话题，双入口防重与撤回失效校验 | `INV-02`, `INV-09`, `INV-11`, `INV-12` |
| `F12` | 轨道 A/C/D/E/F → M2 | `SKILL.md` 技能库、版本钉选与技能 MCP | 无 `/api/v1/skills` 路由；前端 Skill 代码 0 行；未联调在途钉选 | 四源 `SKILL.md` 扫描、同名冲突标注、`search_skills`/`load_skill` MCP、在途 `turn_skill_bindings` 钉选、草稿转全局与技能管理页 | `INV-02`, `INV-11`, `INV-17` |
| `F13` | 轨道 A/B/C/D/E/F → M2 | 跨月上下文隔离、项目经验、运行日志与 Provider 四态页 | 项目经验前端 0 行；运行日志缺技能与缓存用量；Provider 缺独立四态管理页 | 200 噪音隔离与有效约束视图；项目经验沉淀检索与带出处停用 UI；运行日志展示 `public_explanation` + 技能快照 + usage/cache + 对账入口；Provider 安装/账户/连通/能力四态页 | `INV-06`, `INV-07`, `INV-17`, `INV-18` |
| `F14` | 轨道 A/B/C/D/E/F → M2 | 同群多任务并发、受控讨论预算、长会话压缩与可选 Git worktree | 无显式压缩闭环；无 Coding 可选 Git worktree（源码 0 匹配） | 同群多任务并发与多跳预算停顿可观测；显式压缩或摘要替换且不丢持久事实；Coding 可选 Git worktree 并诚实标注非 OS 沙箱 | `INV-03`, `INV-15`, `INV-17`, `INV-18` |
