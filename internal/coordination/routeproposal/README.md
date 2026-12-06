# 普通消息的模型提案边界

`Build` 接受平台已经核验可见性的消息、引用和候选。提交给模型时，将 `Instructions()` 放在可信指令位置，`Request.Prompt()` 作为用户侧 JSON 数据，`Request.Schema()` 作为与本次候选绑定的输出约束。调用方应禁用执行环境和工具。工具身份、权限或模型失联由调用方处理。

使用生成这次请求的同一个 `Request` 调用 `Decode`。只解析本次快照中的话题、成员、预设、目录和原文候选。给模型的 T、S、R、U 短引用只在请求内有效。已绑定的引用话题需要由调用方纳入本次候选。反序列化失败时返回空提案。

| 结果 | 提交时由平台核验的事实 |
| --- | --- |
| `Topic.ThreadID` 和 `Speaker.ID` | 仍属于当前项目和频道，关联话题有效，成员或预设当前可用。已有显式话题、引用和结构化指定收件人按产品规则优先。 |
| `Workspace.Target` 和 `Workspace.RootID` | 当前项目只匹配其明确的项目根。候选目录只匹配当前快照中的确切资源。外部或未确定目录无自动文件访问。 |
| `Workspace.Limit` | 只收紧既有权限。unchanged 不移除已确认的限制。 |
| `Intent`、`GoalSummary` 和 `Clarification` | 仅为语义推断。绑定可信原话、当前 Policy、Mandate、成员和 grant 后由 Engine 决策。 |
| `ObjectiveMessageID` 和 `Acceptance` | 目标来源仅用于开始已有工作。验收文字须逐字匹配本次用户原话。U0 指当前消息，其余仅指平台提供的历史原文候选。Engine 提交与后续审批时仍须核对项目、频道、实际话题、原作者和完整原文。 |

平台在对外调用前持久化待路由的原消息与幂等身份，并在最终事务内复核当前作用域、版本和候选。候选过期、模型不可用、输入过大或提案非法都要交由平台记录实际路由结果。语义上下文只读到本轮预留时的序号，来源更正仍须复核。升级前已完成的路由保留结果。升级前尚未完成且缺少该序号的请求因快照不匹配，保留原消息并记录无法安排执行。不得将解码成功视为派工、权限批准或外部执行。包内不访问 Policy、数据库、文件系统或供应商。

输入消息上限为 8 KiB，引用为 2 KiB，完整输入 JSON 为 24 KiB。候选最多包含 12 个话题、12 个发言人和 8 个目录。近期原话与对话摘录按序列分页，使用编码后的混合文本 token 估算控制预算。估算按每 3 个 ASCII 字符计 1 token，每个非 ASCII 字符计 2 token。模型只可用当次话题的本机用户原话作目标或验收来源。成员回复与其他开放话题的线索只提供语义上下文。验收引文最多 1 KiB。输出最多 16 KiB，严格校验候选引用、枚举、必要键、嵌套对象和目录字段互斥关系。

`testdata` 保存 30 条冻结中英文样本和 8 条目录目标复测。目录复测保留真实模型返回的原始 JSON。回放时只为后来增加的目标引用和验收字段补入合成的 null，用于复验已有目录结论。独立合成测试验证新增字段、逐字原文和候选绑定。端到端权限由 Engine 入口测试覆盖。

`testdata/workspace-write-legacy.jsonl` 保留原 `workspace_write_test.go` 的 227 条历史输入、相关前文和原断言，供绑定同一模型配置的对照测量。`TestWorkspaceWriteLegacyCorpus` 验证这些原始输入能完整送入新提案接口。Go 授权回归使用实际 HTTP、SQLite、MCP 与临时文件，模型端使用逐例指定的已校验 JSON。

```sh
go test -race -run 'TestWorkspaceWriteLegacyCorpus|TestReplayMeasuredWorkspaceProposals' ./internal/coordination/routeproposal
go test -race -run 'TestChatComposesWorkspaceWriteLimits|TestChatWriteAdmissionRespectsRequestedScope|TestRouteDirectoryAuthority|TestRouted' ./internal/platform
```

macOS 可以使用本机 Codex 0.172.0 重放实际 TLS 出口、严格 JSON Schema 和纯模型轮次。夹具使用合成账户，需要系统安装 `zstd`。

```sh
AW_ROUTE_CODEX_EXECUTABLE="$(command -v codex)" \
  go test -race -run '^TestDarwinInstalledMessageRoute$' ./internal/provider
```
