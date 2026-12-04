# 通用 CLI 适配器契约

控制器在本地用户选定程序后调用 `provider.NewRegistry(base, descriptors...)`，并将 `Registry` 作为 `domain.Provider` 交给平台。描述符包含 Provider ID、绝对可执行路径、固定参数、传输、协商选项及正数 `Timeout`。传输值为 `acp` 或 `non-interactive`。控制器通过 `Env` 指定子进程的环境。省略 `Env` 或传入空列表时，子进程以空环境启动。所选 CLI 负责读取自己的账户凭据。

`Probe` 静态检查已注册的可执行文件，其他 ID 的状态由 `base` 提供。已注册程序的账户状态默认为 `unknown`。控制器可为无需账户的离线程序设置 `NoAccount: true`，声明独立于 `Version`。安装有效时，`Probe` 根据声明报告 `not_required`，无需运行认证探针。

控制器可通过 `Version` 声明选定离线程序的安装版本，用于绑定证据。更换文件时须以能区分新旧文件的版本重新注册。版本未知的程序可通过 `Run` 直接执行。版本已知时，经校验的答复建立连通性，同轮通过认证且成功响应的成员 MCP 请求可建立 MCP 能力。平台按 Provider ID、路径、版本与传输保存这些证据。默认启动入口装配原生 Pi 和 Codex。

## 执行与取消

两种传输每轮启动一个 `trusted_local` 子进程。`Run` 需要服务端 `SessionID`、当前 `ClaimToken`、绝对 `CWD` 和进程身份回调。启动门闩在回调成功后放行。取消依据原进程身份和执行代次，重复请求幂等。在放行检查时已收到取消，门闩保持关闭并返回 `aborted`。放行后的取消请求由传输处理，平台根据终态回执与写操作证据结算。

进程身份包括 PID、PGID、启动时间和 `boot_id`。正常终态需要传输回执、匹配的退出码和进程组消失的证明。有可信回执之前发生崩溃、超时、回执畸形或退出证据冲突时，返回 `unknown`，记录已获得的进程身份并等待平台对账。执行窗口包含协议处理，退出流程沿用现有有界清理。

两种传输均使用平台准备的上下文，每轮新建原生执行。能力默认全关，原生续接、追加输入、压缩、用量统计和 OS 沙箱没有接入。子进程 `stderr` 丢弃。回执描述本轮执行，提交、验证与 local-user 终审各自有独立记录。

## ACP v1

适配器通过 stdio 交换换行分帧的 JSON-RPC 2.0。`initialize` 协商版本 `1`，随后用绝对 `cwd` 与 `mcpServers` 调用 `session/new`。`session/prompt` 使用返回的 `sessionId`，把平台系统说明和本轮输入作为文本块发送。[ACP 传输规范](https://agentclientprotocol.com/protocol/v1/transports) · [初始化规范](https://agentclientprotocol.com/protocol/v1/initialization) · [会话规范](https://agentclientprotocol.com/protocol/v1/session-setup)

成员留空的模型和推理级别使用提供方默认值。成员指定值时填写 ACP 提供方公布的值 ID。适配器用 `configOptions` 中的 `model` 和 `thought_level` 选择器定位设置。未标注类别时，可用同名配置 ID。两项都指定时，适配器在同一会话先确认模型，再确认推理级别，以最新完整配置回执为准。遇到不支持的设置、明确拒绝或无法确认的配置回执时，适配器在 `session/prompt` 前停止。收到有效的 JSON-RPC 应答且进程如期退出后，配置错误记为 `not_started`。[ACP 会话配置规范](https://agentclientprotocol.com/protocol/v1/session-config-options)

描述符启用 `Capabilities.MCP` 且握手声明 `mcpCapabilities.http` 时，适配器按服务端给出的回环地址传入 MCP。成员工具使用 `aw_member` 和 `/api/v1/member-tools/mcp`，验证工具使用 `aw_verifier` 和 `/api/v1/verifier-tools/mcp`。Bearer 必须与服务端本轮 `ClaimToken` 一致。MCP 服务端解析身份与授权。客户端拒绝 ACP 文件和终端请求，权限请求只选择 `reject_once`，取消后返回 `cancelled`。[ACP 工具调用规范](https://agentclientprotocol.com/protocol/v1/tool-calls)

同会话 `agent_message_chunk` 文本按序拼接。首个匹配文本更新证明输入已受理，缺少文本更新时由匹配的终态回执确认。`session/cancel` 为无 ID 通知，已发出的 `session/prompt` 仍须返回 `stopReason`。收到 `cancelled` 前可继续接收同会话更新。`end_turn`、`max_tokens` 或 `max_turn_requests`、`refusal` 分别对应 `succeeded`、`truncated`、`failed`。本轮发出取消通知后收到 `cancelled` 对应 `aborted`。协议版本或能力不符，以及提交提示前收到明确 RPC 拒绝，在进程正常退出后返回 `not_started`。[ACP 提示轮次规范](https://agentclientprotocol.com/protocol/v1/prompt-turn)

## 非交互传输 v1

所选 CLI 或其本地封装从 stdin 读取一个 UTF-8 JSON 对象，之后收到 EOF。必填字段为 `version: 1` 与 `prompt`，可选字段为 `system_prompt`、`model`、`thinking_level`。stdout 保留一条终态记录。终态对象只包含 `version: 1`、`status` 与可选 `text`。

输入示例为 `{"version":1,"prompt":"问题"}`，成功回执为 `{"version":1,"status":"succeeded","text":"答复"}`。

| `status` | 退出码 | `ExecutionReceipt.State` |
| --- | --- | --- |
| `succeeded` | `0` | `succeeded` |
| `failed` | `1` | `failed` |
| `cancelled` | `2` | `aborted`，需收到本轮 `SIGTERM` |

适配器确认完整写入 stdin 后，仍需终态 JSON、退出码和进程组检查一致才确认输入受理。空 stdout、额外记录、未定义字段、版本错误、信号终止或退出码冲突均返回 `unknown`。该传输通过进程身份发送 `SIGTERM`，封装负责终止工作并写出取消回执。输入协议无平台 MCP 凭据。
