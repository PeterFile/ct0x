# 会话、轮次与本机进程

工作台用会话保存上下文。每条输入有独立的执行轮次、认领令牌和回执。原生会话可以在进程退出后继续。只有另行验证通过的进程才能留到下一轮。

## 接入位置

| 需求 | 入口 | 场景或驱动负责 |
| --- | --- | --- |
| 新业务场景 | [turnEvents.execute](../platform/turn_execution.go) | 准备请求、复核业务授权、保存接收事件和最终结果。执行器串行处理事件与原生提问，回调出错时取消本轮，拒绝迟到事件。 |
| 新的标准协议 CLI | [NewAdapterDriver](adapters.md) | 登记协议、程序和能力。非交互、ACP 与 PTY 适配器共享进程认领、取消和关闭。 |
| 新的内置多轮协议 | [sessionPool](session_pool.go) | 提供启动配置、协议握手、每轮输入、终态判定和需要保留的协议状态。用 [独立行协议示例](session_driver_test.go) 验证。 |

行协议示例只实现 `Spec`、`Probe`、`Run`。嵌入的运行时提供 `Inspect`、`Cancel`、`Close`。同一会话只允许一个执行者，其他会话可同时运行。新协议无需自建进程表、取消令牌表和空闲计时器。协议专有的中断、压缩和追加输入仍由驱动处理。

## 续聊和回收

普通本机私聊只有在成功收到原生会话标识、执行边界生效且进程可以独占暂停时才保留进程。每个驱动最多保留 8 个空闲 Agent 进程，5 分钟后回收。空闲进程仍占用内存。在热续聊前，运行时核对会话、程序绑定、工作目录身份、模型、指令、配置和权限。新轮次必须重新通过启动许可，随后才恢复进程。

平台分别核验进程退出和会话暂停。只有真实退出才记录 `ProcessExitedAt`。交付失败按原认领退役暂停的进程，迟到的回收操作不能影响下轮。结果未知时沿用对账流程，不自动重发输入。

一次性操作、指定账号、压缩、额外工作树授权以及无法证明暂停的进程沿用退出流程。带成员工具的 Pi 保留逐轮重绑与确认。其余带工具令牌的内置协议重新启动。浏览器分享、文件接力、内核沙箱和独立机器模型保留各自的授权与回执要求。

## 提示缓存诊断

在启动工作台前设置 `AW_PROMPT_TRACE=1`。默认关闭。复现后从本机标准错误中筛选 `"msg":"prompt_trace"`，关闭变量并重启。日志含长度、时间和相等关系，应按本机运行日志管理。平台用进程内随机密钥计算 HMAC 摘要，重启后不可比对。不记录正文、路径、明文标识、令牌和错误详情。

1. 按 `provider_hash`、`model_hash` 和 `session` 分组。比较前一轮的 `native_out` 和本轮的 `native_in`。`resumed` 表示请求携带原生 ID。`session_reason` 区分新建、续接、压缩后补发、版本变化、身份冲突、无原生 ID、不支持续接和单次使用。身份冲突需先对账。
2. 先比较 `system_hash`，再按顺序对照 `segments`。首个字段或摘要不同的段给出变化范围。`start` 是字段名首个引号在提示中的 UTF-8 字节偏移，`bytes` 包含字段名和值。委派指令单独成段。浏览器选区只在授权派发时组装，预备请求不含选区。
3. `cache_key` 是平台拟传入键的摘要。`key_applied` 是驱动对平台键的应用回执，CLI 也可能自建键。CLI 会追加工具、原生历史和环境信息。平台分段相同不能证明模型读到了缓存。
4. `first_usage` 是本轮首次模型调用的用量，`usage` 是整轮用量。只对有首次回执且输入为正的续轮计算读缓存比例，用缓存读取量之和除以输入量之和。同时比较输入减去缓存读取量的差值。差值包括可能的缓存写入。缺失值为 `null`，单独报告覆盖率。成本核对还需查用量账本中的写入、输出、压缩及其他调用。
5. `first_text_us` 和 `elapsed_us` 从驱动调用开始计时，分别截至首个正文事件和驱动返回。对账和落库可能改变最终状态，`driver_state` 仅表示驱动回执。

### 复测已安装的 CLI

在仓库根目录运行下列命令。测试使用临时配置、合成凭据和本地回环模型。Pi 检查三轮私聊的请求中各有一份技能。Codex 检查冷续接时键不变、未重复追加技能、第三轮能看到新增的项目技能。

```sh
AW_TEST_DIRECT_PI_BINARY="$(command -v pi)" AW_PROMPT_TRACE=1 \
  go test -count=1 -v ./internal/platform -run '^TestDirectInstalledPiSkillContinuation$'
AW_NATIVE_CODEX_EXECUTABLE="$(realpath "$(command -v codex)")" \
  go test -count=1 -v ./internal/provider -run '^TestInstalledCodexColdContinuation$'
```

### 对照结果

基线为 `0d6dcd4d`。在 Linux 上交替运行五组，每组使用新会话和相同合成输入。下表列出中位数及最小值至最大值。Pi 统计模型端收到的 `messages` JSON，Codex 统计解码后重新编码的 `input` JSON。两者不含独立的工具定义。每轮均收到预期回答，所有续轮都保留了上一轮回答。

| 场景 | 基线字节 | 改后字节 |
| --- | ---: | ---: |
| Pi 1.5.2，3 轮累计 | 41,307（41,301 至 41,307） | 28,452（28,449 至 28,452） |
| Pi 1.5.2，16 轮累计 | 722,595（722,581 至 722,600） | 208,395（208,385 至 208,407） |
| Codex 0.180.0，每个冷续轮新增 | 3,592.5（3,591 至 3,593） | 248（248 至 248） |

Pi 样本中，工作区技能含 100 行检查规则。16 轮的最后一次请求中，技能从 16 份降至 1 份。两侧各 75 个续轮的首段中位数为 19.4 和 21.0 毫秒，回执中位数为 21.4 和 24.0 毫秒。测量从平台发送开始。首段范围分别为 12.9 至 45.4 和 14.5 至 56.5 毫秒，回执范围为 14.4 至 48.9 和 16.1 至 59.6 毫秒。两侧范围重叠，未证实提速。Codex 的会话目录名使首轮中位数多 22 字节。回环模型无法验证在线命中率和计费。

另做一次 310 秒空闲对照。两侧的 Pi 进程均在下一轮前退出，新进程沿用原生会话。三轮请求中技能份数从 1、2、3 降为 1、1、1。

私聊只在同一版本的原生会话成功接收后记录已发送的技能。旧会话首次升级会补发一次。回退时需保留 `DirectSession.SkillSentMask` 的读写兼容性，因为存储层按整个会话 JSON 比较更新。Claude 自定义端点明确拒绝平台键时，本轮保留失败和用量，后续请求停用该键，避免平台重放。

## Linux 多进程会话

OpenCode 2.5.1 的 ACP 入口在握手阶段启动独立的 `serve --stdio` 服务，服务另建进程组。实测只停止入口时，模拟服务和已由其他进程接管的孙进程仍会写入心跳。因此平台用[私有 PID 命名空间](https://man7.org/linux/man-pages/man7/pid_namespaces.7.html)界定整个会话，按进程描述符发送信号。这样也能覆盖调用过 `setsid` 的服务。

1. 对符合本机复用条件的会话，平台尝试用 [bubblewrap](https://man.archlinux.org/man/bwrap.1.en) 创建独立的进程视图。原有文件权限规则生效后，平台通过启动许可通道确认工作进程身份，固定私有 procfs 和负责回收的 PID 1，才允许执行 Agent。若环境缺少相应能力，只有在尚未绑定或发送输入、也没有不确定的启动结果时才可回到原启动路径。原有强制隔离条件仍须满足。
2. 协议在第一次发送用户输入前调用 `wire.captureSession()`。平台只考虑此时已经存在的成员。初始化用的临时进程可以在首次停放前退出。没有标记输入边界的协议只允许保留入口进程。
3. 成功后，平台核对进程描述符、可执行文件和整个命名空间。遇到额外进程、已自行暂停的任务或身份变化，沿用结束和读取尾帧流程。平台逐一停止成员，核实所有线程均已停止后才签发暂停证明。后续每轮重新授权，再次核验整组后先恢复服务、再恢复入口。
4. 子服务在两轮间死亡会使暂停证明失效。平台回收旧组后，通过原生会话标识继续。取消、拒绝启动和回收都不重发消息。无法确认进程全部退出时保留待核实状态。宿主被强制终止时，依靠父进程死亡信号和命名空间的 PID 1 退出回收后代。

暂停保留内存。每个 Agent 进程和子服务各占一个空闲名额，超过预算时按最近使用时间淘汰整个会话。暂停操作逐个执行，无法防止同一主机上有发信号权限的外部程序主动唤醒进程。该能力仅用于受信本机执行，不能替代文件隔离或不受信程序的沙箱。

## OpenCode 续聊实测

对照版本为 `a2519a59`，环境为 Linux 7.3.11、bubblewrap 0.13.1、OpenCode 2.5.1。两版交替运行五组，每组一轮新会话、两轮续聊。每侧各十个续轮，单位毫秒，括号内为最小值至最大值。

| 测量区间 | 基线中位数（范围） | 改后中位数（范围） |
| --- | ---: | ---: |
| 续轮，绑定进程到模型请求 | 687.6（667.9 至 713.6） | 28.9（22.9 至 43.1） |
| 续轮，Enter 到平台首段正文 | 834.4（790.2 至 864.7） | 157.2（148.7 至 193.1） |
| 续轮，Enter 到 Chrome 绘制正文 | 920.6（883.6 至 950.2） | 247.5（230.5 至 278.5） |
| 续轮，驱动调用到首段正文，独立实验 | 704.7（674.3 至 744.2） | 30.7（27.7 至 43.5） |
| 首轮，Enter 到 Chrome 绘制正文，每侧五轮 | 942.7（931.7 至 975.8） | 946.2（941.9 至 959.9） |

每组三轮的入口进程数从三个降到一个。续轮可见正文的中位等待时间缩短 73.1%。首轮未测出改善。浏览器测试让回环模型在发送首段后延迟一秒再发送终态，30 轮均在终态前绘制了本轮匹配正文。驱动测试用立即结束的流单独计时。两项实验均使用真实 CLI 和本地合成回复，不含公网或远程推理时间。

[实机验收](opencode_continuation_installed_linux_test.go)让原生工具读取每轮更新的临时文件。前两轮读到不同文本且复用了入口和服务进程。第三轮收紧目录权限后两者均更换，读取被拒绝。杀掉已暂停的服务后，第四轮恢复同一原生会话，读取仍被拒绝。四轮各两次对话模型请求，历史、用量、令牌和回执均逐轮核对。另测在续轮首段输出时取消，确认中断回执和整组退出。

从仓库根目录运行以下命令。浏览器步骤需要已构建的 `web/dist`、Chrome 和 `AW_PLAYWRIGHT_CLI` 指向的 Playwright CLI。做对照时，在 `a2519a59` 的独立工作树中复制当前的 `internal/platform/direct_installed_test.go` 和相同的前端构建产物，运行同一浏览器测试。驱动基线可直接运行原有的 `TestInstalledStreamingContinuation/opencode`。

```bash
out=$(mktemp -d)
oc=$(realpath "$(command -v opencode)")
go test ./internal/provider -count=1 -v -run '^Test(SessionGroup|StreamingContinuation)'
go test -c -o "$out/driver.test" ./internal/provider
env -i HOME="$out" PATH=/usr/bin:/bin AW_TEST_DIRECT_OPENCODE_BINARY="$oc" \
  unshare -Urn sh -ec 'ip link set lo up
    "$1" -test.v -test.run "^TestInstalledStreamingContinuation$/^opencode$"
    "$1" -test.v -test.run "^TestInstalledOpenCode(IsolationAndRecovery|Cancel)$"' -- "$out/driver.test"
go test -c -o "$out/platform.test" ./internal/platform
(cd internal/platform && env -i HOME="$out" PATH="$PATH" AW_TEST_DIRECT_OPENCODE_BINARY="$oc" \
  AW_PLAYWRIGHT_CLI="$AW_PLAYWRIGHT_CLI" AW_DIRECT_CHAT_EVIDENCE="$out" AW_RUN_DIRECT_LATENCY=1 \
  unshare -Ucn --keep-caps sh -ec 'ip link set lo up
    exec setpriv --inh-caps=-all --ambient-caps=-all "$1" -test.v -test.run "^TestDirectInstalledOpenCodeLatency$"' -- "$out/platform.test")
cat "$out/direct-latency/browser-receipt.txt"
```

浏览器回执的 `sendMS` 是 Enter 到绘制的耗时。按轮次将平台日志中的 `start_us / 1000` 减去回执的 `sentMS`，再加上该轮的 `first` 毫秒值，得到 Enter 到平台首段正文的耗时。`model - bound` 是绑定进程到模型请求的耗时。

## 单进程版本的历史对照

基线为 `dadbaa39`。在 Linux 上使用真实 CLI、临时配置目录和回环地址的合成模型。每组启动一个新会话，发送三条不同消息。首轮单独统计，后两轮核对当前输入、上一轮回复、进程身份与执行回执。每侧交替运行五组，表中为十个续轮的中位数及最小值至最大值，单位毫秒。

| Agent 与终点 | 基线中位数 | 基线范围 | 改后中位数 | 改后范围 |
| --- | ---: | ---: | ---: | ---: |
| Pi 1.5.2，Enter 到原生接收 | 429.8 | 401.2 至 510.3 | 22.6 | 17.3 至 48.0 |
| Pi，Enter 到平台首段 | 448.3 | 419.7 至 527.9 | 25.1 | 19.5 至 51.5 |
| Pi，Enter 到 Chrome 绘制 | 519.3 | 478.2 至 623.9 | 50.8 | 46.4 至 97.5 |
| Codex 0.180.0，首段 | 112.9 | 106.9 至 178.9 | 17.0 | 16.3 至 47.8 |
| Claude Code 2.1.331，首段 | 276.6 | 266.4 至 327.2 | 18.3 | 13.6 至 25.8 |
| OpenCode 2.5.1，首段 | 755.8 | 715.4 至 847.8 | 775.7 | 724.2 至 911.4 |

Pi、Codex、Claude 每组三轮的进程数由三个降至一个。Codex 从调用到原生接收的中位数由 93.9 毫秒降至 3.5 毫秒。Claude 从进程绑定到模型请求的中位数由 271.7 毫秒降至 14.7 毫秒。当时 OpenCode 启动独立进程组的子服务，无法核验单进程暂停，仍逐轮退出。两侧耗时范围重叠，未证实提速。

Pi 首轮绘制的中位数为 529.9 和 538.7 毫秒，未测出改善。每轮首次可见正文或工具活动会触发一次刷新通知，通知只携带会话标识和事件元数据。

Chrome 用可信 Enter 事件及视口内匹配正文的 Element Timing 记录绘制时间。模型先发送第一段文字，隔一秒再发终态，以区分流式内容与完整消息。其余 CLI 的首段从 `DriverRegistry.Run` 开始计时。结果不含远端推理或公网往返。

在装有这些 CLI 的主机上，从仓库根目录执行。浏览器路径需要已构建的 `web/dist`、Chrome 和项目使用的 Playwright CLI。实机测试按环境变量启用。可用下列命令跑一组。

```bash
out=$(mktemp -d)
go test -c -o "$out/driver.test" ./internal/provider
env -i PATH=/usr/bin:/bin AW_NATIVE_CODEX_EXECUTABLE="$(realpath "$(command -v codex)")" \
  "$out/driver.test" -test.run '^TestInstalledCodexContinuation$' -test.v
env -i PATH=/usr/bin:/bin HOME="$out" \
  AW_TEST_DIRECT_CLAUDE_BINARY="$(realpath "$(command -v claude)")" \
  AW_TEST_DIRECT_OPENCODE_BINARY="$(realpath "$(command -v opencode)")" \
  unshare -Urn sh -ec 'ip link set lo up; "$1" -test.run "^TestInstalledStreamingContinuation$" -test.v' -- "$out/driver.test"
(cd web && npm ci && npm run build)
AW_TEST_DIRECT_PI_BINARY="$(command -v pi)" AW_RUN_DIRECT_LATENCY=1 \
  AW_DIRECT_CHAT_EVIDENCE="$out" go test -count=1 -v ./internal/platform -run '^TestDirectInstalledPiLatency$'
cat "$out/direct-latency/browser-receipt.txt"
```

对照实验在单独的基线工作树中使用同样的三个 Go 测试文件和浏览器脚本。可用 `git worktree add --detach "$out/base" dadbaa39` 创建基线，再从当前版本复制 `internal/platform/direct_installed_test.go`、`internal/provider/codex_continuation_installed_test.go`、`internal/provider/streaming_continuation_installed_test.go` 和 `web/e2e/direct-latency.js`，保持相对路径。浏览器记录中的 `sendMS` 是发送至绘制的耗时。关闭 `AW_RUN_DIRECT_LATENCY` 可单独测量平台入口到首段正文的时间。
