# CI 与合入检查

开发收敛期停用历史双模式迁移门禁、后台巡检流程、周期全量与发布机脚本，仓内只维护单一工作流 `.github/workflows/ci.yml`。

## 本地与 CI 检查

各轨道在隔离工作树上检查所属包。集成分支与 CI 运行全仓检查。

1. `go vet ./...` 检查全仓 Go 代码。
2. `go test -race -p 1 -count=1 -timeout 40m ./...` 在本地串行检查全仓 Go 行为与数据竞态。CI 在独立 runner 上并行运行分片，每个分片保留原有 race 检测和包内执行顺序。`platform`、`httpapi` 和 `provider` 按顶层测试名分片并保留全部子测试。其余分片通过 `go list` 覆盖其他 Go 包，包括新增包。
3. 在 `web` 运行 `npm run typecheck && npm test && npm run build`。打包本地进程前先构建前端，随后 `go build ./cmd/workspace` 会嵌入 `web/dist`。

## 合入 `master`

`Protect master` 要求 PR 基于最新主干且 `go`、`web` 均通过。`go` 汇总 `go vet`、全部 race 分片、Linux 实机内核用例、真实 Pi 与 OpenCode 执行夹具和 PR 守卫。GitHub 仓库只开放 squash 合并。

PR 守卫按目标与源分支的合并基点统计 Git diff。文档、已知依赖锁文件、测试和测试桩的新增行分开统计，删除行和二进制文件单列。生产新增最多 5,000 行。超限 PR 须有 `pr-size-exception` 标签，并在正文 `## Scope` 小节填写 `Size waiver: <原因>`。编辑正文或变更标签会重跑守卫，守卫读取 GitHub 当前的 PR 元数据和合并配置。

用 `python3 .github/scripts/go_race.py matrix` 查看分片，用 `python3 .github/scripts/go_race.py test <分片>` 重跑指定分片。`TestChatComposesWorkspaceWriteLimits`、`TestChatComposesWorkspaceWriteLimitsApprovalsAndCoordination`、写准入用例组（`TestChatWriteAdmissionRespectsRequestedScope`、`TestParentheticalWorkspaceWriteAdmission`）与读排除用例组（`TestChatWorkspaceReadExclusion`、`TestChatReadExclusionFencesReadWriteGrant`）分别占用 `platform-write-limits-1`、`platform-write-limits-2`、`platform-write-admission` 与 `platform-read-exclusion` 四个专用分片，防止高耗时场景拖慢同包测试。CI 性能以 GitHub Actions 创建 PR 运行至必需检查完成的耗时为准，目标在 10 分钟内完成。

## 工作树浏览器验收

先构建 `web/dist`。在仓库根目录运行下列命令，由实际 Go HTTP 服务和 Chromium 内核浏览器审阅并合回测试仓库。测试只使用临时 Git 仓库和离线 Provider 桩。

```sh
AW_RUN_WORKTREE_E2E=1 go test -count=1 -run '^TestWorktreeWriteUsesPrivateAttemptRoot$' ./internal/platform
```

可用 `AW_WORKTREE_E2E_EVIDENCE` 指定截图和浏览器日志目录，也可用 `AW_PLAYWRIGHT_CLI` 指定已有 Playwright CLI 包装脚本。浏览器默认为 Chrome，通过 `AW_WORKTREE_BROWSER` 可选择其他浏览器通道。


### 流式聊天浏览器验收

先在 `web` 目录运行 `npm run build`，再从仓库根目录运行 `AW_RUN_LIVE_CHAT_E2E=1 go test -v -run '^TestLiveChatBrowser$' ./internal/platform`。测试使用真实 Go 服务、随机本机回环端口、真实 Chromium 和离线 Provider 夹具。使用 `AW_PLAYWRIGHT_CLI` 指定已安装的 Playwright CLI。使用 `AW_LIVE_CHAT_E2E_EVIDENCE` 保存桌面、窄屏及浏览器回执。

`web-e2e` 与 `web` 并行。它独立构建前端，使用 Go 夹具和 Chromium 检查流式聊天、策略预览、按固定版本读取并撤回跨频道成果授权、附件、工作树合回与丢弃。截图、浏览器回执及测试日志归档到该次 CI 的 `web-e2e` 产物。


## macOS 内核工作树验收

在实机使用 Seatbelt、APFS 和支持相对路径工作树的系统 Git。夹具使用已安装的 Codex 0.172.0、私有回环合成模型和认证文件，可重放 Code Mode 调用原生 Shell 与补丁、普通封卷、忙卷保锁、运行中 diff、无 worker 与租约拒绝两类启动收尾。`TestDarwinNativeCodexHelperKernelBoundary` 使用同一生产 Seatbelt 规则与 Go 测试探针直接核验内核拒绝，不依赖 Codex 安装或额外 C 编译器。

```sh
fixture=$(mktemp -d /private/tmp/aw-codex-volume.XXXXXX)
AW_TEST_DARWIN_VOLUME=1 AW_DARWIN_CODEX_FIXTURE_ROOT="$fixture" \
  AW_NATIVE_CODEX_EXECUTABLE="$(command -v codex)" \
  go test -p=1 -count=1 -v \
  -run '^(TestDarwinNativeCodex.*|TestDarwinWorktreeVolumeReal|TestProductMacOSVolume.*|TestRegistryForwardsWorktreeVolumeExecution)$' \
  ./internal/workspacefs ./internal/platform ./internal/provider
```

## Linux 内核执行验收

在 amd64 或 arm64 Linux 上使用 bubblewrap 和 Landlock ABI 4 或更高版本。CI 要求实际启用内核边界，测试凭据、模型回环服务与仓库都是合成夹具。

```sh
AW_REQUIRE_LINUX_SANDBOX=1 go test -race -count=1 -run '^Test(LinuxSandboxScopeAndDrain|LinuxLandlockDenyVisiblePaths|Native(Codex|ExecutionScope|Inventory|ModelEgress|Reconcile))' ./internal/localsandbox ./internal/provider ./internal/platform ./internal/workspacefs
```

### Linux PTY Agent 内核验收

准备 bubblewrap 和 Landlock ABI 6 或更高版本。夹具验证实际 PTY 输入输出、启动许可、越权拒绝和受控取消，并从工作台 HTTP 入口调度成员直至保存回复。

```sh
AW_REQUIRE_OFFLINE_SANDBOX_TEST=1 go test -race -count=1 -v -run '^Test(RestrictedPTYAgent|RestrictedTerminalDriver|WorkspaceSchedulesRestrictedPTYAgent)$' ./internal/provider ./cmd/workspace
```

### Linux Pi 真实执行验收

CI 在同一个 Linux 内核工作中校验并安装 [Pi 1.5.2 官方 Linux x86-64 归档](https://github.com/earendil-works/pi/releases/download/v1.5.2/pi-linux-x64.tar.gz)，随后运行真实 Pi 与合成模型的完整工具测试。归档 SHA-256 为 `811c6f2c9e7aaee252b5404252e556fb713aa209c1f7f924226aa77d4ef70cb5`。

在 amd64 Linux 重放时，准备 bubblewrap、Landlock ABI 4 或更高版本及 `/usr/bin/zstd`，校验归档并将整个 `pi` 目录解包到临时安装的 `.local/share/pi/1.5.2` 后运行下列命令。夹具使用临时凭据和本机合成模型，覆盖授权目录读取、编辑、Go 测试与构建、越界访问拒绝，以及凭据过期和 worker 租约拒绝。

```sh
AW_TEST_NATIVE_PI_BINARY=/tmp/pi-fixture/.local/share/pi/1.5.2/pi \
  AW_REQUIRE_LINUX_SANDBOX=1 \
  go test -race -count=1 -v -timeout 5m -run '^TestPiNative' ./internal/provider
```

### Linux OpenCode ACP 实机验收

工作台测试使用 [OpenCode 2.4.1 官方 Linux amd64 归档](https://github.com/anomalyco/opencode/releases/download/v2.4.1/opencode-linux-x64.tar.gz) 和无账号的合成回环模型。测试从 `cmd/workspace` 启动、登记成员并发消息，经实际 HTTP SSE 判断文本增量和读取工具回执，再核对持久终态及宿主凭据负对照。

```sh
fixture=$(bash .github/scripts/install_opencode_acp_fixture.sh /tmp/aw-opencode-acp-fixture)
AW_TEST_OPENCODE_ACP_BINARY="$fixture" \
  go test -race -count=1 -v -run '^TestWorkspaceRunsOpenCodeThroughPrivateModel$' ./cmd/workspace
```

### Linux Codex Code Mode 真实执行验收

Linux 必需检查校验官方 Codex 0.172.0 Linux x86-64 musl 完整包，并用真实 Codex、官方工具宿主和本机合成模型核对授权 shell、补丁、凭据保护和拒绝运行后的清退。归档 SHA-256 为 `63e3b00065ed7f62166d0522e17f663cb866a31d80d03e63365482ed34a1d991`。 [Codex 官方归档](https://github.com/openai/codex/releases/download/rust-v0.172.0/codex-package-x86_64-unknown-linux-musl.tar.gz)

Linux ARM64 使用同版本官方 musl 完整包，归档 SHA-256 为 `faf17b8071927f33346a805dc8cb45de4e08c0d75cf0e5e68cecddca28b8861e`。本节命令可在 ARM64 主机上使用对应安装路径重放。 [Codex ARM64 官方归档](https://github.com/openai/codex/releases/download/rust-v0.172.0/codex-package-aarch64-unknown-linux-musl.tar.gz)

```sh
AW_NATIVE_CODEX_EXECUTABLE=/tmp/codex-fixture/bin/codex \
  AW_REQUIRE_LINUX_SANDBOX=1 \
  go test -race -count=1 -v -timeout 5m -run '^Test(LinuxSandboxIsolatedCompanion|NativeCodexInstalled)' ./internal/localsandbox ./internal/provider
```
