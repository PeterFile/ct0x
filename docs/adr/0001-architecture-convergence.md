# ADR-0001：架构收敛冻结决策摘要

- **状态**：已被取代（Superseded）。旧水平瀑布收敛路线图已永久废止删除；长期有效契约收口至 [系统不变量账本](../invariants.md)、[目标架构契约](../architecture.md) 与 [并行开发计划](../plans/waves.md)，本地与 CI 检查见 [CI 检查说明](../ci.md)。
- **已废止前提**：历史旧库自动升级链路、Schema 对象精确计数门禁与第三方非商业衍生前端外壳已从规划与代码中移除，项目直接以全新 `target_v1` SQLite 数据库启动，遇旧库以中文报错拒绝。

## 已冻结核心决策摘要

| 决策项 | 拍板结果 | 现行契约要点 |
| --- | --- | --- |
| **产品决策 1C**（死亡进程人工对账） | 按写副作用分级确认 | `turns` 记录 `external_pgid`、`external_process_started_at` 与 `external_boot_id` 防 OS PID 复用（不匹配返回 `412` 保持锁）。无未决 `workspace_operations` 时 Tier 1 允许一键释锁（`200`）；存在 `pending`/`unknown`/`applied_sync_error` 写操作时 Tier 2 返回 `428`，核对预像与磁盘实测 SHA-256 二次确认后返回 `200` 并追加不可变 `audit_events` 释锁。 |
| **产品决策 2C**（统一策略与影子预览） | 项目三档模板 + 频道覆盖 + 越级影子预览 | `projects.default_policy_tier` 默认 `chat_only`，另支持 `read_only_collab` 与 `authorized_write`。频道与话题通过版本化 `channel_policies` 覆写；越级只读调查或写操作弹出影子预览卡片，支持本次或永久放行。 |
| **产品决策 3C**（临时成员退出交接） | 冻结任务进“待我决定”，附一键转协调员建议 | 临时成员退出（`channel_members.status='left'`）时保留其历史消息、成果与原指派记录（`assignments` 转为 `cancelled`），名下未完结任务冻结为 `tasks.status='handover_pending'` 并生成 `decisions(kind='handover')` 进入全局“待我决定”（可一键转协调员、改派他人或取消任务并不可恢复撤回 `Mandate`）。 |
| **产品决策 4A**（旧群组路由退场） | 同波次直接移除旧路由 | 上线 `/api/v1/projects/{project}/channels/{channel}/*` 的同一波次彻底删除全部旧群组路由、兼容 DTO 与对应旧测试，零双轨滞留。 |
| **工程偏好 1B**（SQLite `synchronous` 开关） | 默认 `FULL`，保留 `--sqlite-sync=full\|normal` | 默认启用 `synchronous=FULL`（配 `fullfsync=0`）；针对慢速外接存储或特定文件系统提供显式 `--sqlite-sync=full\|normal` 参数，并在启动日志与 `GET /healthz` 回显。 |
| **工程偏好 2B**（Pi 宿主机隔离） | 临时只读 `PI_CODING_AGENT_DIR` | 每次 Pi 执行前创建临时 `0700` 目录作为 `PI_CODING_AGENT_DIR`，以只读符号链接挂载宿主机 `auth.json`、`models.json` 与 `settings.json`，并写入空 `mcp.json`（`{"mcpServers":{}}`）阻止拉起宿主机 MCP。 |

相关产品要求见 [PRD.md](../../PRD.md)。
