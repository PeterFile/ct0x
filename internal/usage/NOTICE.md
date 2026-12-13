# Magpie

工作区用量统计移植自 [Magpie 3e5d6c0](https://github.com/yetone/magpie/tree/3e5d6c017baca9132da41f349a7cca3a47e0c835)。

- `internal/sessions/rollup.go` 的日期汇总与维度分组用于 `rollup.go`。
- `internal/usage/ledger.go` 的逐行统计、用量合计和排行用于 `ledger.go` 与 `rollup.go`。
- `internal/usage/usage.go` 与 `internal/catalog/catalog.go` 的回执优先计价和分项费率计算用于 `price.go`。
- `internal/sessions/calls_pi.go` 的消息解析和 `internal/usage/codex_identity.go` 的标识与用量去重方法用于工作区的 Pi 运行器。

数据源限定为工作区运行与压缩回执。工作区按项目、频道、任务、成员、模型和会话分组，无需扫描用户的 CLI 会话文件。
