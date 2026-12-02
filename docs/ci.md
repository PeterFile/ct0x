# CI 与合入检查

开发收敛期停用历史双模式迁移门禁、后台巡检流程、周期全量与发布机脚本，仓内只维护单一工作流 `.github/workflows/ci.yml`。

## 本地与 CI 三项快检

每条并行轨道合回 `arch-convergence` 前，在其隔离工作树内执行对应快检并全部通过：

1. Go 静态检查：并行轨道期对所拥有及依赖的可编译包运行 `go vet`；集成门禁 M1 恢复全仓编译后切为 `go vet ./...`。
2. Go 并发测试：并行轨道期对所拥有的包运行 `go test -race`（`internal/provider` 清理旧 ACP 慢测后纳入分钟级预算）；集成门禁 M1 起切为全仓 `go test -race ./...`。
3. 前端检查：`cd web && npm run typecheck && npm test && npm run build`。

## 合入 `master` 时的受保护规则集处理

仓库 `Protect master` 规则集将 `Merge gate` 列为合入 `master` 的必需状态检查，开发期严禁擅自修改远端 GitHub 规则集：

1. 并行开发与集成期只在隔离轨道分支与 `arch-convergence` 运行上述三项快检，不改动远端规则集。
2. 集成门禁 M2（全仓 `-race`、跨轮缓存命中率验收与 6 条真实闭环）全部绿灯后，申请用户明确授权。
3. 取得授权后，由用户决定将 `Protect master` 必需检查切换为新版 `ci.yml` 作业，或将最终门禁作业名对齐为 `Merge gate` 后合入 `master`。
