# 快速开发波次计划与功能清单

本计划对照当前工作树实测代码状态，将 [PRD.md](../../PRD.md)、[系统不变量账本](../invariants.md) 与 [目标架构契约](../architecture.md) 拆解为 **4 个可运行垂直波次** 与 **14 项 P0/P1/P2 功能清单**。每个波次均实现前后端端到端闭环，并按统一完成定义（DoD）交付。

> **当前代码基线实测**：底层 8 个 Go 包（`internal/domain`、`internal/store`、`internal/provider`、`internal/skills`、`internal/contextpack`、`internal/workspacefs`、`internal/artifactfs`、`internal/preflight`）可独立编译；上层 6 个 Go 包（`internal/coordination`、`internal/scheduler`、`internal/platform`、`internal/httpapi`、`internal/webassets`、`cmd/workspace`）因仍依赖旧 `Group/Conversation` 与旧 `store` 接口尚未编译，将随波次 1 至波次 4 重写并自然收敛包边界。前端已有 27 个非测试文件仍绑定旧 `/api/v1/groups` 路径。

## 一、统一完成定义（DoD）

任一功能或波次验收项必须同时满足以下 **5 条硬标准**，缺一不可：

1. **全生命周期齐全**：创建、查看、编辑、撤销或退出、异常恢复五类操作路径全部闭环可用，不留只建不撤或只读不改半成品。
2. **具备真实 UI 入口**：通过原创极简 React IM 单壳前端提供真实可交互入口，仅展示服务端可证明中文状态与错误，不依赖人工 curl 或改写 SQLite。
3. **前后端同波次交付**：SQLite 单遍事务、HTTP/SSE/MCP 契约与前端组件在同一波次联合落地，不保留旧群组兼容双轨。
4. **真实浏览器与双 CLI 跑通**：在真实 Playwright 浏览器与真实本地 `Pi >= 1.5.2`、`Codex >= 0.172.0` 双 CLI 驱动下通过该波次闭环场景，不以 mock 或 `exit 0` 替代。
5. **覆盖对应不变量行为测试**：命中 [系统不变量账本](../invariants.md) 中对应 `INV-*` 的单一主执法点与可观测行为测试，且受影响包 `go test -race` 与前端 `typecheck / test / build` 全部通过。

## 二、4 个可运行垂直波次

### 波次 1：单壳 IM 对话、统一 MCP 接入与 Tier 1 崩溃对账基座

- **前置依赖**：第 2 步文档与第 3 步减法完成（全新 `target_v1` 建库、旧库中文拒斥、原创极简前端壳、8 参数配置落地）。
- **用户闭环**：用户以单一默认 8 参数启动进程后，可在浏览器打开文件夹（默认 `chat_only`）或无目录建 `Project` 与 `Channel`；可在 0 成员新群直接发言由后台隐身拉预设或获准创员入群，也能手增、管理或退出固定/临时成员（临时成员退出自动冻结未完结任务为 `handover_pending` 并推送交接待决）；可进行带引用回复、结构化 `@member_id` 与仅公开消息的团队讨论，经 SSE `/api/v1/events` 实时同步；Pi 24 行薄壳（临时只读 `PI_CODING_AGENT_DIR`）与 Codex AppServer 经统一 Loopback MCP 调用消息/历史/成员类工具；若运行进入 `unknown` 且无未决写操作，可通过 UI 与 API 完成 Tier 1 一键对账释锁。
- **涉及路径**：
  - 后端：`internal/store/`、`internal/domain/`、`internal/provider/`、`internal/platform/`、`internal/coordination/`、`internal/scheduler/`、`internal/httpapi/`、`cmd/workspace/`
  - 前端：`web/src/`（单壳导航、Project/Channel 侧栏、聊天时间线、引用回复、`@` 选人、成员面板、运行日志、基础崩溃对账提示）
- **真实浏览器 + 双 CLI 验收场景与通过判据**：
  1. 用旧库文件启动报错中文拒绝且原文件字节零修改；用新目录 8 参数启动访问 `http://127.0.0.1:7310` 首屏可用。
  2. 0 成员频道发出首条消息，后台分别命中预设目录与获准创员路径拉入实际成员（成员列表不出现系统身份），分别由 Pi 与 Codex 回复同一话题；同消息引用加 `@` 同一成员经数据库核验仅生成 1 条 `deliveries`，纯正文同名与“仅公开”消息唤醒数为 0，退出临时成员生成 `handover_pending` 与 `decisions(kind='handover')`。
  3. 切换频道与面板时草稿与阅读位置保持，SSE 实时推送新消息；制造伪造 MCP `project_id` 返回 `-32602`；杀掉只读 `unknown` 进程后核验 `412` 防复用与 Tier 1 一键 `200` 释锁，宿主机 Pi 认证文件 `mtime` 与 SHA-256 零变动。

### 波次 2：三档策略授权、自然聊天开工、限域读写与 5 态任务交付闭环

- **前置依赖**：波次 1 验收通过。
- **用户闭环**：用户在项目/频道管理 `chat_only` / `read_only_collab` / `authorized_write` 三档策略与多目录显式授权（增查改撤）；在聊天中对超出当前档位的动作通过影子预览放行，并直接说“按刚才讨论的开始做”通过单遍 Engine 事务生成 `Task`、`Mandate` 与 `Assignment`；执行者通过任务与成果类 MCP 工具在授权目录内读写文件并触发 `resource_claims` 物理路径互斥，发布带文件哈希的 `ArtifactVersion` 与 `Submission`（前端展示成果版本与 diff 面板）；支持 `open`/`handover_pending`/`submitted`/`accepted`/`cancelled` 5 态任务详情操作（取消不可恢复撤权、独立 `Verification` 证据、`task_dependencies` 钉选与人类批准改绑、`Review` 拒收生成修复链 `task_lineage`）；未决写入崩溃时触发 Tier 2 `428` 哈希二次确认释锁；全局“待我决定”可跨项目跨频道精准回送决定并支持交接单键转派。
- **涉及路径**：
  - 后端：`internal/workspacefs/`、`internal/artifactfs/`、`internal/coordination/`、`internal/platform/`、`internal/httpapi/`、`internal/store/`
  - 前端：`web/src/`（策略与影子预览卡片、多目录授权设置、任务详情 5 态面板、成果版本与 diff 查看器、全局“待我决定”收件箱、Tier 2 写哈希对比确认弹窗）
- **真实浏览器 + 双 CLI 验收场景与通过判据**：
  1. 两项目指向同一物理目录均默认 `chat_only`：跨项目读/写返回 `404`/`403` 零泄漏；写任务并发触发 `resource_claims` 互斥，同 `cwd` 只读并发通过；在聊天触发越级动作后通过影子预览放行。
  2. 自然聊天开工由 Pi/Codex 在授权目录写入文件并发布版本成果，浏览器 diff 面板核对前后版本与基版本冲突双留；人工拒收生成修复任务并关联原版本，下游任务通过 UI 批准依赖改绑后才解除阻塞。
  3. 在全局“待我决定”同时看到两项目同名群待决项并原地作答，仅目标任务收到唯一决定；人为在 `workspace_operations` 未决写期间强杀进程，点击一键释锁收到 `428`，核对预像与磁盘 SHA-256 确认后返回 `200` 落审计日志释锁。

### 波次 3：技能库渐进加载、跨月无噪音上下文、项目经验与 Provider 四态管理

- **前置依赖**：波次 2 验收通过。
- **用户闭环**：系统统一管理兼容 `SKILL.md` 的内置、用户、原生与项目草稿技能，并通过 `search_skills` / `load_skill` MCP 工具按需加载、借助 `turn_skill_bindings` 为在途 Turn 钉选不可变快照版本；通过 `thread_state_revisions` 与 `thread_corrections` 在 200 条无关噪音消息与话题纠偏中隔离无关正文及摘要，支持跨月新 Session 无噪音接手；用户可在项目经验管理页沉淀、检索与带出处停用复盘经验；在升级后的“Agent 运行日志”与 Provider 四态管理页查看 `public_explanation` 时间线，以及按安装、账户、连通性、能力四态分离展示的双 CLI 实时状态。
- **涉及路径**：
  - 后端：`internal/skills/`、`internal/contextpack/`、`internal/provider/`、`internal/platform/`、`internal/httpapi/`
  - 前端：`web/src/`（技能目录与版本视图、项目经验沉淀与停用面板、运行日志完整时间线、Provider 四态诊断页）
- **真实浏览器 + 双 CLI 验收场景与通过判据**：
  1. 装入 `SKILL.md` 后在途运行加载 v1 快照期间更新为 v2，核对在途 Turn 仍使用 v1、下一轮起使用 v2；技能声明权限不能绕过频道策略门槛。
  2. 同一频道插入 200 条跨话题/闲聊噪音消息与 1 次话题纠偏后，以全新 Session 接手旧导出 BUG：核对交给 Pi/Codex 的上下文仅含有效约束与匹配经验出处，0 条噪音正文/摘要混入，已停用方案标注取代依据与成果版本。
  3. Provider 管理页触发探测零付费调用、宿主机配置零改动；四态字段互不混同。

### 波次 4：同群多任务并发讨论、长会话压缩、可选 Git Worktree 与总验收

- **前置依赖**：波次 3 验收通过。
- **用户闭环**：同一频道可并行推进 3 项获准工作并受控执行多跳讨论预算（`channel_discussions` / `channel_discussion_events` 记录轮数与耗尽暂停）；长会话支持适配器协商压缩或平台摘要替代重建（压缩与替代不删除持久任务、授权或 Review 事实）；Coding 并行修改场景提供可选 Git worktree 隔离且明确标注“非 OS 沙箱”信任级别；`.github/workflows/ci.yml` 定稿并跑通全仓 `go vet ./...`、`go test -race ./...` 与 6 条真实端到端总验收闭环，随后在用户授权下完成 `Protect master` 合入准备。
- **涉及路径**：
  - 后端：`internal/coordination/`、`internal/scheduler/`、`internal/provider/`、`internal/workspacefs/`、`internal/httpapi/`、`cmd/workspace/`
  - 前端与 CI：`web/src/`（多工作并发指示、会话压缩触发与状态、Coding worktree 选项与信任级别提示）、`.github/workflows/ci.yml`
- **真实浏览器 + 双 CLI 验收场景与通过判据**：
  1. 同频道 3 项任务并发推进（其中 1 项触发越界待决），用户无需催办或切屏，其余 2 项独立交付，回答单项待决后仅续跑对应工作。
  2. 长会话触发压缩并在重启恢复后回溯完整消息、任务、授权与 Review 历史，且压缩未完成前不伪造完成状态。
  3. 运行全仓 `go vet ./...`、`go test -race ./...`（`SQLITE_BUSY == 0`）、前端构建，以及真实 Playwright + Pi/Codex 6 条闭环总验收全绿。

---

## 三、P0 / P1 / P2 14 项功能清单（实测缺口与一步到位标准）

| 编号 | 优先级与波次 | 功能项 | 当前工作树实测缺口 | 一步到位标准 | 对应不变量 |
| --- | --- | --- | --- | --- | --- |
| `F01` | `P0` / 波次 1 | `Project/Channel` 建域、打开文件夹与 8 参数启动 | `httpapi` 仅 `projects.go` 骨架且与 27 个文件旧 `/api/v1/groups` 共存；`cmd/workspace` 仍为 28 参数并无法编译 | 彻底删除旧 `/groups` 路由，全面切至 `/api/v1/projects/{project}/channels/{channel}`；`projects.root_path` 非唯一且默认 `chat_only`；`cmd/workspace` 收敛为 8 参数默认启动并集成 `store.Open` 旧库中文拒斥 | `INV-01`, `INV-02`, `INV-03` |
| `F02` | `P0` / 波次 1 | 成员全生命周期与临时成员退出交接 | 缺失 `target_v1` `channel_members` 上层读写、退出冻结 `handover_pending` 及交接 API/UI（当前 `httpapi` 无 `handover_pending` 实现） | 固定/临时成员增查改退全通；退出保留全部消息、成果与原指派历史；临时成员退出单遍事务置 `tasks.status='handover_pending'` 并推送 `decisions(kind='handover')` 到“待我决定” | `INV-04`, `INV-09` |
| `F03` | `P0` / 波次 1 | 零成员群后台隐身调度 | `target_v1.sql` 已有 `channel_dispatch_intents` 守卫，`cmd/workspace/background_dispatch.go` 等仍指向旧 `group` 且未编过 | 新群 0 成员可发首条消息；后台以系统身份按“本群成员 -> 预设目录 -> 获准创员”单遍落盘 `channel_dispatch_intents` 与唤醒，不入成员表不扩权，重放零重复 | `INV-08`, `INV-10`, `INV-09` |
| `F04` | `P0` / 波次 1 | 原创极简 IM 单壳与 SSE `/api/v1/events` | 原创外壳待在减法步骤替换完成；服务端无 `/api/v1/events` SSE 推送（前端仍 25 秒轮询）；`App.tsx` 仍绑定旧 `/groups` | 上线有界 SSE 推送 `/api/v1/events` 与游标分页；支持引用回复（取消保留草稿、点击短摘跳原文）、结构化 `@member_id`（同消息引用+`@` 合并 1 次投递）与切换保持草稿/未决写状态 | `INV-08`, `INV-18`, `INV-19` |
| `F05` | `P0` / 波次 1 | 统一 Loopback MCP 与 Pi 24 行薄壳 / Codex AppServer | 源码中尚无 `pi_thin_mcp.mjs` 与临时只读 `PI_CODING_AGENT_DIR`；`httpapi/member_mcp.go` 未连入新 `store`；`provider` 仍含 legacy 桥接测试 | 落地内嵌 24 行 `pi_thin_mcp.mjs` 与临时只读 `PI_CODING_AGENT_DIR` 隔离；Codex AppServer 与 Pi 共用 `POST /api/v1/member-tools/mcp` 消息/历史/成员工具，服务端绑定身份并对伪造返回 `-32602` | `INV-05`, `INV-06`, `INV-07` |
| `F06` | `P0` / 波次 1 | 双层并发锁与 Tier 1 崩溃一键对账 | `target_v1` 已建双活跃索引与 `resource_claims` 表，但上层 `scheduler` 未编过，`/reconcile` 端点与 UI 实测为 0 | 强制每会话及每话题成员单活跃 Turn；`cancel` 返回 `202` 保持锁；`/reconcile` 核验 `pgid`/`boot_id`（不匹配 `412`），无未决写操作支持一键 `200` 释锁并写审计事件 | `INV-15`, `INV-16` |
| `F07` | `P1` / 波次 2 | 三档策略模板、频道覆盖与越级影子预览 | `channel_policies` 表已就位，但 `httpapi` 与 `web/src/` 无三档模板接口及越级影子预览卡片 | 项目默认 `chat_only`、支持 `read_only_collab` 与 `authorized_write` 及频道/话题覆盖；越级操作弹出影子预览并支持本次或永久放行，Engine 严校验策略版本与代次 | `INV-03`, `INV-11` |
| `F08` | `P1` / 波次 2 | 多目录显式授权增查改撤、限域读写与 Tier 2 写哈希对账 | `WorkspaceGrantSettings.tsx` 与 `workspace_grant.go` 仍按旧 `group` 编写；无跨项目物理目录写互斥联动及 Tier 2 `428` 写哈希二次确认弹窗 | 成员支持多目录增查改撤与不可恢复撤权；跨项目同物理目录 `resource_claims` 互斥、同 `cwd` 只读并发；存在未决写操作时 `/reconcile` 返回 `428`，前端比对预像与磁盘实测哈希二次确认后 `200` 释锁 | `INV-02`, `INV-03`, `INV-15`, `INV-16` |
| `F09` | `P1` / 波次 2 | 自然聊天开工、5 态任务详情、依赖钉选改绑与拒收修复链 | `internal/httpapi/` 与 `web/src/` 缺失 `/tasks/{task}/cancel`、`/dependencies/{dep}/rebind` 及修复链管理交互 | 聊天确定开工单遍建 `Task/Mandate/Assignment`；5 态任务详情支持不可恢复撤权取消、独立 `Verification`、`task_dependencies` 钉选 `ArtifactVersion` 与人类批准改绑、拒收生成 `task_lineage` 修复链 | `INV-11`, `INV-12`, `INV-13`, `INV-14` |
| `F10` | `P1` / 波次 2 | 成果版本链、diff 面板与任务/成果类 MCP 工具 | `Tasks.tsx`/`PendingReviews.tsx` 仅显示简单成果字段，缺少多版本切换、diff 视图与共享文档冲突双留处理 UI | 补齐 `create_task`、`propose_task_decision`、`delegate_work`、`handback_work`、`submit_result`、`publish_artifact`、`read_artifact` MCP 工具；前端可浏览历史版本、diff 及基版本冲突双留结果 | `INV-05`, `INV-12`, `INV-14` |
| `F11` | `P1` / 波次 2 | 全局“待我决定”跨项目精准回送 | `PendingDecisions.tsx` 与 `PendingReviews.tsx` 仍挂载在旧 `/groups` 契约，缺少统一交接处理、双入口防重及 SSE 即时提醒 | 全局侧栏一次列出本人跨项目跨群待办（含 `handover`、`rebind`、越权授权、待验收 `Submission`），原地作答精确回送原任务/原话题并同步更新原群与撤回失效校验 | `INV-02`, `INV-09`, `INV-11`, `INV-12` |
| `F12` | `P2` / 波次 3 | `SKILL.md` 技能库、版本钉选与技能 MCP 工具 | `internal/skills/` 已解析 frontmatter 与快照，但未联调 `turn_skill_bindings` 在途钉选，且缺少 Web 管理与 MCP 工具接入 | 打通内置/用户/原生/项目草稿 `SKILL.md` 渐进加载、`search_skills`/`load_skill` MCP 工具、在途 `turn_skill_bindings` 钉选及项目草稿与全局技能可见性隔离 | `INV-02`, `INV-11`, `INV-17` |
| `F13` | `P2` / 波次 3 | 跨月上下文噪音隔离、项目经验管理、运行日志与 Provider 四态页 | `contextpack`、`project_experience.go`、`AgentRunLogPage.tsx` 与 `providers.go` 存在雏形，但缺端到端纠偏隔离联调、经验停用管理 UI 与 Provider 四态分离页面 | 实现 `thread_state_revisions` + `thread_corrections` 200 噪音隔离组装、项目经验沉淀检索与带出处停用 UI、运行日志含 `public_explanation` 时间线，以及 Provider 安装/账户/连通/能力四态零付费管理页 | `INV-06`, `INV-07`, `INV-17`, `INV-18` |
| `F14` | `P2` / 波次 4 | 同群多任务并发、受控讨论预算、长会话压缩与可选 Git worktree | `channel_discussions` 表已就位，但源码中尚无 `thread/compact/start` 压缩实现及可选 Coding Git worktree 管控（实测 0 匹配） | 同群多工作并发与多跳预算停顿可观测；按适配器真实能力执行压缩或平台摘要替换重建且保留持久事实；Coding 并行提供可选 Git worktree 且诚实标注信任级别；通过全仓 `-race` 与 6 条闭环总验收 | `INV-03`, `INV-15`, `INV-17`, `INV-18` |
