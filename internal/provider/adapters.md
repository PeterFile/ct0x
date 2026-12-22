# 登记本地 CLI 适配器

将示例中的路径、版本和摘要替换为已审核程序的实际值，然后启动工作台。更改登记后重新启动。

```sh
export AW_PROVIDER_ADAPTERS='[{"id":"offline-review","path":"/absolute/path/to/approved-adapter","version":"1.0.0","sha256":"<64 lowercase hex characters>","transport":"acp"}]'
workspace
```

启动时可用 `--provider-path <id>=<path>` 指定可执行文件的绝对路径。每个已登记的服务商可指定一次。内置 CLI 优先使用工作台中已保存的安装选择，其次使用命令行路径，最后才自动查找。外部适配器的命令行路径覆盖登记的 `path`，已配置的 `sha256` 仍须与实际文件一致。

## 选择执行方式和能力

默认启用隔离。程序只收到工作台为它准备的环境和本次需要的输入。未指定 `sha256` 时，工作台会在登记时计算程序摘要。指定摘要后必须与实际文件一致。程序更换后需要重新登记。

| 配置 | 用途 |
| --- | --- |
| `args`、`env` | 分别传入参数数组和 `NAME=value` 数组。参数按原值传递，不经 shell 展开。不要把凭据写入配置。 |
| `workspace` | 在本轮授权的项目目录中启动，允许程序读写工作文件。关闭时使用私有目录。 |
| `mcp` | 把本轮成员工具入口和令牌交给程序。只交给可信程序，令牌不得写入会话、日志或命令行。 |
| `network` | 启用隔离环境的公网代理。单轮明确要求离线时会关闭公网代理，成员工具仍按其独立授权提供。 |
| `direct` | 以当前系统用户的权限直接启动。程序可以访问该用户能访问的文件和网络，`workspace` 和 `network` 无法限制宿主权限。仅对可信程序启用。 |
| `resume`、`compact` | 分别启用续接和压缩。普通适配器的私有主目录按服务商、账号及其版本、工作台会话保存。重启工作台后可用原生会话标识继续。 |
| `native_skill_dir` | 在用户主目录下扫描指定的相对目录，例如 `.review/skills`。 |
| `protected_home_env_vars` | 列出指向私有配置目录的环境变量名称。工作目录选择器会保护这些位置。 |

隔离环境无法启动时，工作台会报告错误。需要直接运行时显式设置 `"direct":true`，移除该设置并重启即可恢复隔离。状态中的 `capabilities` 表示登记的能力，每次执行使用的权限以该次回执为准。

在 Go 中通过 `NewAdapterDriver` 创建适配器时，提供绝对路径 `RuntimeDir`，然后将驱动传给 `DriverRegistry.Register`。直接运行也需要显式声明 `Capabilities.Direct`。仅当直接运行并由调用方负责环境与会话存储时，才可省略 `RuntimeDir`。

## 账号与模型

以下示例只适用于支持该登录命令、凭据格式和非交互协议的程序。

```json
[{
  "id": "review-cli",
  "name": "Review CLI",
  "path": "/absolute/path/to/review",
  "version": "1.0.0",
  "transport": "non-interactive",
  "args": ["--json"],
  "env": ["LANG=C"],
  "accounts": true,
  "account_spec": {
    "home_env_var": "REVIEW_HOME",
    "credential_file": "ticket",
    "login_command_template": "REVIEW_HOME=\"$PWD\" review login"
  },
  "models": [{"id": "standard", "name": "标准", "is_default": true}],
  "workspace": true,
  "mcp": true,
  "resume": true,
  "compact": true
}]
```

在“账号与额度”中添加账号，按页面提示在指定的账号目录中运行登录命令。工作台检查当前用户独占的账号目录和其中非空的凭据文件。凭据文件须为普通文件，不能是链接。工作台把选中账号的目录通过 `home_env_var` 指定的变量传给程序，并自动保护这个位置。检查通过只表示本机存在凭据，远端是否接受凭据由实际调用确认。

需要在多轮间读写历史时，优先使用 `AW_SESSION_DIR`。启用续接或压缩后，工作台为每个会话提供不同的私有目录。普通适配器默认把 `HOME` 指向该位置。如果登录需要占用 `HOME`，或配置通过 `env` 指定了其他主目录，请用 `AW_SESSION_DIR` 保存各会话的数据。只认 `HOME` 的程序应为凭据使用独立变量，以免将多个会话保存在同一账号目录。

## 非交互和终端协议

非交互程序从标准输入读取一行 [JSON 请求](noninteractive.go)。新会话的回复可携带 `native_session_id`。续接时请求和回复必须提供同一标识。启用成员工具后，请求的 `mcp` 对象提供 `url` 和 `token`。

```json
{"version":1,"prompt":"继续","native_session_id":"run-42"}
{"version":1,"status":"succeeded","native_session_id":"run-42","text":"已继续"}
```

压缩时只提交会话操作。程序完成后须返回同一会话的确认。

```json
{"version":1,"prompt":"","operation":"compact","native_session_id":"run-42"}
{"version":1,"status":"compacted","native_session_id":"run-42"}
```

人工终端使用 `"transport":"pty"`。将实现[终端 Agent 协议](pty_agent.go)的程序登记为频道成员时，加上 `"profile":"pty-agent-v1"`。终端成员使用同样的会话和操作字段，在 `done` 帧中确认会话标识和状态。账号、会话、工作区和成员工具授权需要该成员协议。人工终端仍可独立选择隔离、网络或本机直跑。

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

先启动支持工具调用的流式模型服务。默认隔离模式需要 Linux amd64、bubblewrap 与 Landlock。明确启用本机直跑时，程序通过本机回环地址访问模型代理。

```sh
export AW_PROVIDER_ADAPTERS='[{"id":"opencode-local","path":"/absolute/path/to/opencode","version":"2.4.1","sha256":"<64 lowercase hex characters>","transport":"acp","profile":"opencode-local-model","model_endpoint":"http://127.0.0.1:8371","model_id":"local-model-name"}]'
workspace
```

上例的 `model_endpoint` 可填写 `http://localhost:8371` 或带 IPv4、IPv6 地址的 HTTP 服务。省略端口时使用 80。省略路径时请求 `/v1/chat/completions`。填写 `/custom/api` 时请求 `/custom/api/chat/completions`。若选中账号使用 `XDG_DATA_HOME`，启用续接或压缩后，工作台会通过 [`OPENCODE_DB`](https://opencode.ai/docs/cli/providers/) 单独指定会话数据库。此适配器不会把工作台授权传给模型服务。HTTP 明文传输消息，请仅使用可信服务和网络。
