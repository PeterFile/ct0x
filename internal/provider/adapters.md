# 登记本地 CLI 适配器

将示例中的路径、版本和摘要替换为已审核程序的实际值，然后启动工作台。更改登记后重新启动。

```sh
export AW_PROVIDER_ADAPTERS='[{"id":"offline-review","path":"/absolute/path/to/approved-adapter","version":"1.0.0","sha256":"<64 lowercase hex characters>","transport":"acp"}]'
workspace
```

启动时可用 `--provider-path <id>=<path>` 指定可执行文件的绝对路径。每个已登记的服务商可指定一次。内置 CLI 优先使用工作台中已保存的安装选择，其次使用命令行路径，最后才自动查找。外部适配器的命令行路径覆盖登记的 `path`，已配置的 `sha256` 仍须与实际文件一致。

## ACP 续接和压缩

只有支持恢复现有会话的程序才应声明 `resume`。需要单独压缩会话时，开启 `compact` 并把 `compact_method` 设为该程序实现的 ACP 扩展方法。

```json
[{
  "id": "review-agent",
  "path": "/absolute/path/to/approved-adapter",
  "version": "1.0.0",
  "transport": "acp",
  "resume": true,
  "compact": true,
  "compact_method": "_workspace/compact"
}]
```

工作台按 [ACP 会话协议](https://agentclientprotocol.com/protocol/v1/session-setup)协商恢复方式。支持 `session/resume` 时优先使用它，支持 `session/load` 时也可通过加载原会话恢复。加载的历史不会追加到本轮回复。恢复失败会保留原会话，工作台不会自动创建空白会话。

压缩方法是[适配器扩展](https://agentclientprotocol.com/protocol/v1/extensibility)。示例中的方法名可按实现替换。工作台发出 `{"sessionId":"run-42"}`，仅当返回结果包含 `{"sessionId":"run-42","status":"completed"}` 才确认完成。会话标识不一致或下发后未取得有效回复时，工作台保留待核对状态。

## OpenCode 本地模型

Linux amd64 的 OpenCode 本地模型需要先启动支持工具调用的流式模型服务。

```sh
export AW_PROVIDER_ADAPTERS='[{"id":"opencode-local","path":"/absolute/path/to/opencode","version":"2.4.1","sha256":"<64 lowercase hex characters>","transport":"acp","profile":"opencode-local-model","model_endpoint":"http://127.0.0.1:8371","model_id":"local-model-name"}]'
workspace
```

上例的 `model_endpoint` 可填写 `http://localhost:8371` 或带 IPv4、IPv6 地址的 HTTP 服务。省略端口时使用 80。省略路径时请求 `/v1/chat/completions`。填写 `/custom/api` 时请求 `/custom/api/chat/completions`。此适配器不会把工作台授权传给模型服务。HTTP 明文传输消息，请仅使用可信服务和网络。

人工终端使用 `"transport":"pty"`。将实现[终端 Agent 协议](pty_agent.go)的程序登记为频道成员时，加上 `"profile":"pty-agent-v1"`。开发其他适配器可查阅 [ACP 会话协议](acp.go)和[非交互 JSON 字段](noninteractive.go)。
