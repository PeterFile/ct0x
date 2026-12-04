# 普通消息的模型提案边界

`Build` 接受平台已经核验可见性的消息、引用和候选。提交给模型时，将 `Instructions()` 放在可信指令位置，`Request.Prompt()` 作为用户侧 JSON 数据，`Schema()` 作为输出约束。调用方应禁用执行环境和工具。工具身份、权限或模型失联由调用方处理。

使用生成这次请求的同一个 `Request` 调用 `Decode`。只有本次快照中的话题、成员、预设和目录候选能解析到稳定 ID。给模型的 T、S、R 短引用只在请求内有效，不能作为数据库 ID 或跨请求复用。已绑定的引用话题需要由调用方纳入本次候选。反序列化失败不返回部分提案。

| 结果 | 提交时由平台核验的事实 |
| --- | --- |
| `Topic.ThreadID` 和 `Speaker.ID` | 仍属于当前项目和频道，关联话题有效，成员或预设当前可用。已有显式话题、引用和结构化指定收件人按产品规则优先。 |
| `Workspace.Target` 和 `Workspace.RootID` | 当前项目只匹配其明确的项目根。候选目录只匹配当前快照中的确切资源。外部或未确定目录无自动文件访问。 |
| `Workspace.Limit` | 只收紧既有权限。unchanged 不移除已确认的限制。 |
| `Intent`、`GoalSummary` 和 `Clarification` | 仅为语义推断。绑定可信原话、当前 Policy、Mandate、成员和 grant 后由 Engine 决策。 |

平台应在对外调用前持久化原消息与幂等身份，并在最终事务内复核当前作用域、版本和候选。候选过期、模型不可用、输入过大或提案非法都要交由平台记录实际路由结果。不得将解码成功视为派工、权限批准或外部执行。包内不访问 Policy、数据库、文件系统或供应商。

输入消息上限为 8 KiB，引用为 2 KiB，完整输入 JSON 为 24 KiB。候选为至多 12 个话题、12 个发言人、8 个目录。输出最多 16 KiB，候选引用、枚举、必要键、嵌套对象和目录字段互斥关系均严格校验。

`testdata` 保存 30 条冻结中英文样本和 8 条目录目标复测。后者精确回放曾经由真实模型返回的 JSON 对象，不包含真实身份、用量、认证或执行日志。回放覆盖当前目录、外部目录、歧义、只读和仅聊天。包级测试只证明所记录结果的结构和范围绑定。端到端权限仍需实际 Engine 入口测试。

`testdata/workspace-write-legacy.jsonl` 保留原 `workspace_write_test.go` 的 227 条历史输入、相关前文和原断言，供绑定同一模型配置的对照测量。`TestWorkspaceWriteLegacyCorpus` 验证这些原始输入能完整送入新提案接口。Go 授权回归使用实际 HTTP、SQLite、MCP 与临时文件，模型端使用逐例指定的已校验 JSON。

```sh
go test -race -run 'TestWorkspaceWriteLegacyCorpus|TestReplayMeasuredWorkspaceProposals' ./internal/coordination/routeproposal
go test -race -run 'TestChatComposesWorkspaceWriteLimits|TestChatWriteAdmissionRespectsRequestedScope|TestRouteDirectoryAuthority|TestRouted' ./internal/platform
```
