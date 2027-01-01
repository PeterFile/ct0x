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

普通本机私聊只有在成功收到原生会话标识、执行边界生效且进程可以独占暂停时才保留进程。每个驱动最多保留 8 个空闲进程，5 分钟后回收。空闲进程仍占用内存。在热续聊前，运行时核对会话、程序绑定、工作目录身份、模型、指令、配置和权限。新轮次必须重新通过启动许可，随后才恢复进程。

平台分别核验进程退出和会话暂停。只有真实退出才记录 `ProcessExitedAt`。交付失败按原认领退役暂停的进程，迟到的回收操作不能影响下轮。结果未知时沿用对账流程，不自动重发输入。

一次性操作、指定账号、压缩、额外工作树授权以及无法证明暂停的进程沿用退出流程。带成员工具的 Pi 保留逐轮重绑与确认。其余带工具令牌的内置协议重新启动。浏览器分享、文件接力、内核沙箱和独立机器模型保留各自的授权与回执要求。

## 复测

基线为 `dadbaa39`。在 Linux 上使用真实 CLI、临时配置目录和回环地址的合成模型。每组启动一个新会话，发送三条不同消息。首轮单独统计，后两轮核对当前输入、上一轮回复、进程身份与执行回执。每侧交替运行五组，表中为十个续轮的中位数及最小值至最大值，单位毫秒。

| Agent 与终点 | 基线中位数 | 基线范围 | 改后中位数 | 改后范围 |
| --- | ---: | ---: | ---: | ---: |
| Pi 1.5.2，Enter 到原生接收 | 429.8 | 401.2 至 510.3 | 22.6 | 17.3 至 48.0 |
| Pi，Enter 到平台首段 | 448.3 | 419.7 至 527.9 | 25.1 | 19.5 至 51.5 |
| Pi，Enter 到 Chrome 绘制 | 519.3 | 478.2 至 623.9 | 50.8 | 46.4 至 97.5 |
| Codex 0.180.0，首段 | 112.9 | 106.9 至 178.9 | 17.0 | 16.3 至 47.8 |
| Claude Code 2.1.331，首段 | 276.6 | 266.4 至 327.2 | 18.3 | 13.6 至 25.8 |
| OpenCode 2.5.1，首段 | 755.8 | 715.4 至 847.8 | 775.7 | 724.2 至 911.4 |

Pi、Codex、Claude 每组三轮的进程数由三个降至一个。Codex 从调用到原生接收的中位数由 93.9 毫秒降至 3.5 毫秒。Claude 从进程绑定到模型请求的中位数由 271.7 毫秒降至 14.7 毫秒。OpenCode 实测启动独立进程组的子服务，无法核验单进程暂停，继续逐轮退出。两侧耗时范围重叠，未证实提速。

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
