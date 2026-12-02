# 系统不变量账本

本文从 `PRD.md` 与 `AGENTS.md` 原文提炼全部不可违反的系统约束。后续所有文档条款、数据库守卫、代码校验与测试必须能追溯到本表中的某一条，或对应 `PRD.md` 的用户可见功能。同一条约束只在表中指定的单一主执法点强制执行，并由一项可观测行为测试验证。本文行号对齐当前 `PRD.md` 与 `AGENTS.md` 原文。

## 生效不变量

| ID | 约束内容 | 来源行号 | 主执法点 | 对应行为验证 |
| --- | --- | --- | --- | --- |
| `INV-01` | 后端保持单本地 Go 进程与本地 SQLite，不引入微服务或第二套执行系统。启动遇到非 `target_v1`（`user_version != 100` 或 `schema_meta` 不匹配）旧库时以中文报错拒绝，绝不静默覆盖。 | `PRD.md:3,42,196`; `AGENTS.md:3,12` | 边界校验（`store.Open` 版本与 `schema_meta` 核验） | `TestStoreOpenRejectsLegacyDatabaseWithChineseError` |
| `INV-02` | 跨项目与跨频道强隔离。Workspace、目录、跨话题、跨任务关联或技能转全局均不自动授予历史、资料、项目经验或成果的读取权限。展示、读取与作答按原范围核验权限，越权拒斥且零内容泄漏，不靠提示词代替隔离。 | `PRD.md:11,13,33,145,147,180,241,255,294,308,340,393`; `AGENTS.md:11` | 边界校验（统一平台操作与查询入口强制绑定 `project_id`、`channel_id` 与显式 grant 过滤） | `TestTypedRepositoryReadSnapshotAndScopedPages`、`TestArtifactConflictsPreserveVersionsAndScopes` |
| `INV-03` | 目录不等于项目归属、授权或操作系统沙箱。打开文件夹默认 `chat_only`，不授予隐式读写权限。成员执行目录不决定其项目归属、群可见性或回答对象。不把独立目录或 Git worktree 冒充为 OS 沙箱，不支持时如实显示信任级别。 | `PRD.md:1,35,67,116,249,258,268` | 边界校验（项目创建入口默认 `chat_only` 且不建隐式授权，工作区读写边界仅认有效 `workspace_grants` 并输出实际信任级别） | M1 打开本机目录、核对默认策略与授权 |
| `INV-04` | 创建者与生命周期分离。成员退出不删除其消息、成果或未决执行证据。临时成员退出时，其名下未完结任务自动冻结为 `handover_pending` 并生成待决交接项。 | `PRD.md:34,120,346` | 边界校验（成员退出单遍事务标记 `status='left'`、冻结任务并写入 `kind='handover'` 待决项） | `TestCreateTaskGrantsNothingAndTemporaryLeaveHasHandover` |
| `INV-05` | 服务端执行会话绑定工具身份。工具调用者、Project、Channel、Session、执行代次与 grants 由服务端会话决定，来源身份取自可信元数据。模型参数不得选择或覆盖调用方、作用域或权限，伪造请求返回 `-32602`。 | `PRD.md:67,120,145,219`; `AGENTS.md:9` | 边界校验（Loopback MCP 入口由会话令牌解析上下文并拒斥覆盖参数） | `TestMCPToolIdentityForgingRejected` |
| `INV-06` | 凭据留在原 CLI 且发现过程零付费、零副作用。平台不复制 token 到应用或项目数据区，不改写宿主机 CLI 认证、个人配置与原生指令文件。自动发现不发起付费模型调用，不弹窗登录，也不执行登出。 | `PRD.md:110,112,253,264,335-336`; `AGENTS.md:10` | 边界校验（Provider 发现探针与临时只读 `PI_CODING_AGENT_DIR` 隔离层） | `TestProviderDiscoveryZeroPaidProbesAndHostAuthUnmodified` |
| `INV-07` | CLI 能力默认不支持并按实证声明，核心编排不按 CLI 名称分支。配置文件存在、环境变量存在、ACP 返回登录方式或版本号，均不能单独证明已登录或具备某项能力。安装、账户、连通性与能力分开保存并绑定可执行路径、版本与实测证据。 | `PRD.md:80,89,98,108,110` | 类型（`AdapterCapabilities` 零值全不支持，仅由探针与握手回执填充） | `TestProviderCapabilitiesDefaultFalseWithoutProbeEvidence` |
| `INV-08` | 消息可见性、投递记录与模型唤醒分离。仅公开消息与话题归属修订不唤醒模型。结构化 `@` 绑定稳定 `member_id`，纯正文同名不触发定向投递。同消息既引用又 `@` 同一成员时合并为 1 次投递。成员不因看见其他 Agent 的消息互相唤醒。 | `PRD.md:19,151,153,155-158,164`; `AGENTS.md:7` | 边界校验（消息写入边界判定路由并按 `(message_id, recipient_member_id)` 去重生成投递与唤醒） | `TestVisibilityWakeupSeparationAndMentionQuoteDeduplication` |
| `INV-09` | 持久化原子性、显式幂等与执行代次围栏。指定收件人的消息与 `Delivery`、或零成员后台调度意图在单一 SQLite 事务内提交，外部调用、推送与进程启动均在提交后执行。同幂等键同载荷返回原结果，同键异载荷报冲突。重试、双入口并发作答与重启不产生重复建员、投递或决定，执行代次与 `claim_token` 阻止旧回执覆盖新运行。 | `PRD.md:182,219,241,393`; `AGENTS.md:7,11` | DB 约束（单遍 `BEGIN IMMEDIATE` 事务、`idempotency_keys` 载荷哈希校验与 `claim_token` 条件更新） | `TestAtomicPersistIdempotentRetryAndStaleClaimTokenFence` |
| `INV-10` | 零成员群后台调度隐身且不扩权。新群允许 0 成员直接发言。后台以系统身份按本群成员、预设目录、获准创员顺序选人，不出现在成员列表，不计入人数，不在前台发言。后台调度、建员与入群本身不扩大权限。 | `PRD.md:116,118,126,128-132,145,362,364` | 边界校验（后台调度器在已有授权与容量内选人并隐藏系统身份） | M1 两种空频道派发与可见成员核对 |
| `INV-11` | 授权与准入不可越权或复用过期判断。`Mandate` 与预授权仅来自 local-user 明确请求或已启用版本化 Policy。创建 Task、Agent 建议、共识、Skill 声明、任务关联或拆分均不是新授权。模型评估不能越过确定性门槛。Policy、候选代次变化或待决事项已撤回或被替代时，旧评估与旧答复均失效。 | `PRD.md:16,120,168,182,207,221,223-226,230,232,241,339-340,393` | 边界校验（Engine 准入与决定作答事务校验授权交集、Policy 版本与代次） | 任务准入与过期待决的行为验证，见 M2 场景 1 与 4 |
| `INV-12` | 任务提交、验证与人类终审分离，且保留修复链。`Submission`、`Verification` 与 local-user `Review` 各自独立。CLI `exit 0`、文字总结或独立验证通过均不能替代 local-user 接纳。失败与拒收记录不可覆盖，修复任务或新尝试须关联原目标、原版本与当前约束。 | `PRD.md:24,207,215,217,226,236`; `AGENTS.md:7` | DB 约束（`submissions`、`verifications`、`reviews`、`task_lineage` 分表及 `reviews` 不可覆盖触发器） | M2 场景 1 的提交、终审、修复与下游改绑 |
| `INV-13` | 约束变更可追溯且撤权不可恢复。授权约束变化生成新版本并使旧计划、评估与验证过时，在途执行不自动视为已读新约束。人工停止持久撤回 `Mandate`，普通 followup、重试或重关联不得恢复原授权，恢复工作须经新的有效授权决定。撤权本身不等于原进程已停止。 | `PRD.md:232,234` | DB 约束（`mandates` 禁删与 `revoked`/`superseded` 禁回滚单表触发器） | `TestDDLContractTaskCancelledAndMandateNoUnrevoke`、`TestConstraintInputIsConsumedOnlyBySuccessfulCurrentAttempt` |
| `INV-14` | 依赖版本钉选与成果冲突双留。任务间依赖绑定具体 `ArtifactVersion` 与来源，聊天消息不能解除依赖，改绑仅能由 local-user 批准执行。新成果版本保留旧版本，共享文档替换校验基版本并在冲突时保留双方结果。 | `PRD.md:230,236,260,346` | DB 约束（`task_dependencies` 钉选 `pinned_version_id` 与 `rebound_by='user'` CHECK，`artifact_versions` 基版本冲突双留 CHECK） | `TestDDLContractTaskThreadM2NAndPinnedArtifactRebind`、`TestArtifactConflictsPreserveVersionsAndScopes` |
| `INV-15` | 会话单活与跨项目物理写资源互斥。同一 Session 与同一话题成员同时至多运行 1 个活跃 Turn（包含 `unknown` 与 `cancel_requested`）。共享写资源按物理节点与路径加排他 `resource_claims`，跨项目指向同一物理目录同样互斥，同 `cwd` 只读允许并发。 | `PRD.md:240-241,262`; `AGENTS.md:11` | DB 约束（`turns` 双活跃部分唯一索引与 `resource_claims` 主键互斥） | `TestDDLContractActiveTurnUniqueness` 与 M2 物理写互斥 |
| `INV-16` | `unknown` 冻结与取消不提前释锁，须分级对账释放。请求取消或暂停调度不是终态回执。`cancel_requested` 与 `unknown` 持续占用会话与写锁，不得借新建 Task、Assignment、替代会话或修复任务绕过。释锁先核验进程组与 `boot_id`（不匹配返回 `412`）。无未决写操作可一键释锁（`200`），存在未决写操作返回 `428` 并须核对预像与磁盘哈希二次确认后落审计日志释锁。 | `PRD.md:243-244,266,401`; `AGENTS.md:8,11` | 边界校验（分级对账入口校验进程组与 `boot_id` 返回 `412`、未决写操作返回 `428`、确认后落审计日志释锁返回 `200`） | `TestDiscussionOnlyUnknownReconcileChecksIdentity`、`TestUnknownWriteUsesExactPreimageAndDiskEvidence` |
| `INV-17` | 跨月上下文噪音隔离与技能版本钉选。有效约束不因时间经过失效，无关群消息正文与摘要不混入本轮上下文。在途 Turn 固定已加载的 `skill_snapshots` 版本，技能更新仅对后续运行生效。Session 压缩或替换不删除平台持久事实。 | `PRD.md:36,280,294,304,338,382-385` | 边界校验（Turn 启动前上下文组装边界只按 `thread_state_revisions` 与授权范围取数，并写 `turn_skill_bindings` 钉选快照） | `TestCrossMonthNoiseIsolation`、`TestScopedSourceCollisionsAndPinnedArchive` |
| `INV-18` | 有界实时流、诚实服务端状态与中英文边界。服务端只输出可证明状态，不伪造已读、压缩完成或成功。事件流与历史读取有界，展示分页游标不充当消费确认或持久处理位点。产品界面与错误提示使用中文，代码、标识符与注释使用英文。 | `PRD.md:196,217,245,302`; `AGENTS.md:12` | 边界校验（HTTP 与 SSE 输出边界强制有界队列、索引游标分页与中文错误映射） | `TestBoundedSSEPaginationCursorNotAckAndChineseErrors` |
| `INV-19` | 前端单入口状态保持与非破坏性导航。界面只展示服务端可证明状态，切换项目、群或面板时保留草稿、阅读位置、未决写入及其原输入与幂等身份，关闭详情不等于取消执行。 | `PRD.md:194,196` | 边界校验（前端单壳状态控制器持久化草稿与未决写入幂等身份，关闭面板不触发取消接口） | `TestShellPreservesDraftPendingWritesAndNeverCancelsOnClose` |

## 明确排除的已废止前提

以下四项不再属于系统不变量，已从文档与方案中永久移除，后续并行开发严禁回流。

- **历史旧库自动升级链路**（原 `PRD.md:5,14,38,40,344,346,350,358`）：项目尚未对外发布，新架构直接以全新 `target_v1` SQLite 库启动，遇非目标版本旧库按 `INV-01` 以中文报错拒绝，不再保留旧 `Group/Conversation` 历史库自动升级代码与兼容分支。
- **Schema 对象精确计数门禁与超配 CI 编排**：不再维护断言精确表数、外键数、索引数或触发器数的脆弱测试，也不再维护双模式桥接门禁、后台巡检流程与发布机脚本。
- **第三方非商业衍生前端外壳与双壳回退入口**（原 `PRD.md:406`）：已移除外部非商业许可外壳代码与旧壳切换参数，统一使用原创极简 React IM 外壳。
- **旧水平瀑布路线图与旧多执行轨并存**：已废弃按技术层串行切分的旧路线图及旧工作树，同时在 `internal/provider` 收口阶段移除旧 ACP 与 `codex exec` 并行执行轨；首版直接按[并行开发计划](plans/waves.md)交付原生 `Project/Channel` 平台与 Pi/Codex 双主轨。
