# 通用 CLI 适配器契约

## 本地工作台启动配置

`workspace` 可以在 Pi 和 Codex 之外登记由本机操作者审核的适配器。启动前设置 `AW_PROVIDER_ADAPTERS` 为 JSON 数组，每项必须包含 `id`、绝对 `path`、`version`、小写十六进制 `sha256` 和 `transport`。`transport` 支持 `acp`、`non-interactive` 和 `pty`。ID 必须唯一，且不能占用内置或仅用于发现的提供方 ID。以下配置中的文件路径、版本和摘要由操作者以实际值替换。

```sh
export AW_PROVIDER_ADAPTERS='[{"id":"offline-review","path":"/absolute/path/to/approved-adapter","version":"1.0.0","sha256":"<64 lowercase hex characters>","transport":"acp"}]'
workspace
```

离线适配器仅在启动时登记。程序必须自行以默认参数讲所声明的协议，macOS 接受本机 Mach-O 可执行文件，Linux amd64/arm64 接受不含动态解释器的本机 ELF。工作台在启动时核验文件并在每轮复制前重新核验摘要。安装检查缺失、文件更换、摘要不符或 OS 隔离不可用时，状态显示不可运行。操作者更新文件、版本或摘要后须重启工作台。

每轮使用独立的工作目录，`HOME`、临时文件和 XDG 配置均指向同一受限目录。macOS 由 Seatbelt 执行隔离，Linux 要求非特权进程、Landlock ABI 6 和 seccomp。程序收到本轮提示和上下文文本，文件读取限于隔离目录和必要的系统运行文件，写入限于本轮私有目录。网络、派生进程和工作台 MCP 均关闭，工作台也不传递宿主环境、CLI 认证或项目工作目录。独立离线适配器可作为频道成员回复消息。核验通过的成功回执才记录 `provider_sandbox` 和连通性证据。`os_kernel_sandbox` 由平台在绑定项目工作目录的原生执行器完成终态核验后授予。

### Linux OpenCode ACP 与本地模型

Linux amd64 上可登记 OpenCode 2.4.1。运行要求非特权进程、bubblewrap 和 Landlock ABI 6 或更高版本，操作者须提供已安装官方 CLI 的绝对路径、摘要和已就绪的本地模型。`model_endpoint` 必须是无路径的 `http://127.0.0.1:<port>`。服务应接收无认证的 OpenAI 兼容流式 `POST /v1/chat/completions`，并支持读取工具所需的 tool calls。macOS 上该配置显示不可运行。

```sh
export AW_PROVIDER_ADAPTERS='[{"id":"opencode-local","path":"/absolute/path/to/opencode","version":"2.4.1","sha256":"<64 lowercase hex characters>","transport":"acp","profile":"opencode-local-model","model_endpoint":"http://127.0.0.1:8371","model_id":"local-model-name"}]'
workspace
```

OpenCode 的原生控制服务在每轮私有网络中分配回环端口。工作台只经本轮 Unix 通道向登记端口转发指定模型的流式请求。HTTP 方法、路径、租约和模型 ID 都须匹配。转发移除租约令牌，不使用宿主代理或 CLI 凭据，不跟随重定向。成员可留空模型，或填写已登记模型的 ID。会话握手须确认 OpenCode 版本与实际选中模型后才发送提示。原生读取工具可读取本轮私有文件，进程信息通过只读的私有 PID 命名空间 procfs 提供。项目目录、MCP 以及工作台和宿主认证均不挂载。 [OpenCode 2.4.1 私有服务源码](https://github.com/anomalyco/opencode/blob/6f0514052a3c859894ad01bb14cc14dda1e44b96/packages/cli/src/services/standalone.ts#L313-L346)

启动门闩先绑定工作台记录的进程，再持久写入已核验的 PID 命名空间身份，最后放行 CLI。成功回执须有完整模型流、ACP 终态和进程组与 PID 命名空间排空证据。重启对账在外层进程消失后还需核验持久记录的内层身份。

## 人工终端

`pty` 登记的程序在频道「终端」页面由本地用户显式启动。程序收到键盘输入和窗口尺寸。同一授权只适用于当前运行，切换频道或关闭面板不会取消进程。页面可重新连接并恢复有界输出，输出截断时显示提示。运行状态包含启动、运行、取消、异常退出、退出与待对账。

终端只使用每轮私有目录，不继承宿主环境、CLI 凭据、项目目录或 MCP 路由。macOS 的 Seatbelt 仅开放本轮分配的 slave 设备控制。Linux 使用 bubblewrap 私有命名空间和私有 devpts，在限制后的子进程上允许本轮 slave FD 的固定终端控制。Linux 需要 `/usr/bin/bwrap`、Landlock ABI 6 及 seccomp。未经隔离核验的程序不能启动。

人工终端的输出和退出码只记录在终端运行中。取消请求及流中断会继续占用运行容量，确认进程或命名空间已结束后才释放。终端输入和滚动缓冲保存在有界内存中，SQLite 保留经核验的运行状态与对账身份。

### 终端 Agent 协议 v1

操作员为熟悉该协议的 `pty` 程序登记 `"profile":"pty-agent-v1"` 后，可将它配置为群成员的运行器。普通 `pty` 登记继续提供人工控制。Agent 轮次使用同样的内核隔离和独立私有目录。程序通过终端获得平台准备的文本上下文。

程序先把终端切换到无回显的逐字节输入模式，然后输出一行 `{"version":1,"type":"ready"}`。平台随后送入一行 JSON，包含非交互 v1 的输入字段和本轮随机 `request_id`。程序可按序返回多条增量，每条格式为 `{"version":1,"type":"delta","request_id":"本轮编号","text":"文本片段"}`。结束时发送唯一一条 `{"version":1,"type":"done","request_id":"本轮编号","status":"succeeded"}` 并以 0 退出，或发送 `failed` 并以 1 退出。

平台核对同轮编号、完整输出、协议终态、退出码和进程排空。已请求取消并收到经核验的系统取消与排空回执时记录取消。普通输出、断连、截断或矛盾的回执进入待对账。未绑定进程身份时启动门闩保持关闭。

## 库调用

控制器在本地用户选定程序后调用 `provider.NewRegistry(base, descriptors...)`，并将 `Registry` 作为 `domain.Provider` 交给平台。描述符包含 Provider ID、绝对可执行路径、固定参数、传输、协商选项及正数 `Timeout`。传输值为 `acp` 或 `non-interactive`。控制器通过 `Env` 指定子进程的环境。省略 `Env` 或传入空列表时，子进程以空环境启动。所选 CLI 负责读取自己的账户凭据。

`Probe` 静态检查已注册的可执行文件，其他 ID 的状态由 `base` 提供。已注册程序的账户状态默认为 `unknown`。控制器可为无需账户的离线程序设置 `NoAccount: true`，声明独立于 `Version`。安装有效时，`Probe` 根据声明报告 `not_required`，无需运行认证探针。

控制器可通过 `Version` 声明选定离线程序的安装版本，用于绑定证据。更换文件时须以能区分新旧文件的版本重新注册。版本未知的程序可通过 `Run` 直接执行。版本已知时，经校验的答复建立连通性，同轮通过认证且成功响应的成员 MCP 请求可建立 MCP 能力。平台按 Provider ID、路径、版本与传输保存这些证据。

## 执行与取消

通过 `NewRegistry` 登记的库程序每轮以 `trusted_local` 启动。`Run` 需要服务端 `SessionID`、当前 `ClaimToken`、绝对 `CWD` 和进程身份回调。启动门闩在回调成功后放行。取消依据原进程身份和执行代次，重复请求幂等。在放行检查时已收到取消，门闩保持关闭并返回 `aborted`。放行后的取消请求由传输处理，平台根据终态回执与写操作证据结算。

进程身份包括 PID、PGID、启动时间和 `boot_id`。正常终态需要传输回执、匹配的退出码和进程组消失的证明。有可信回执之前发生崩溃、超时、回执畸形或退出证据冲突时，返回 `unknown`，记录已获得的进程身份并等待平台对账。执行窗口包含协议处理，退出流程沿用现有有界清理。

两种传输均使用平台准备的上下文，每轮新建原生执行。能力默认全关，两种传输均不支持原生续接、追加输入、原生压缩和用量统计。子进程 `stderr` 丢弃。回执描述本轮执行，提交、验证与 local-user 终审各自有独立记录。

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
