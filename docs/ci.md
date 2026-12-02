# CI 与合入检查

开发收敛期停用历史双模式迁移门禁、后台巡检流程、周期全量与发布机脚本，仓内只维护单一工作流 `.github/workflows/ci.yml`。

## 本地与 CI 三项快检

各轨道在隔离工作树上检查所属包。集成分支与 CI 运行全仓检查。

1. `go vet ./...` 检查全仓 Go 代码。
2. `go test -race ./...` 检查全仓 Go 行为与数据竞态。
3. 在 `web` 运行 `npm run typecheck && npm test && npm run build`。打包本地进程前先构建前端，随后 `go build ./cmd/workspace` 会嵌入 `web/dist`。

## 合入 `master` 时的受保护规则集处理

仓库 `Protect master` 规则集将 `Merge gate` 列为合入 `master` 的必需状态检查，开发期严禁擅自修改远端 GitHub 规则集：

1. 并行开发与集成期只在隔离轨道分支与 `arch-convergence` 运行上述三项快检，不改动远端规则集。
2. 集成门禁 M2（全仓 `-race`、跨轮缓存命中率验收与 6 条真实闭环）全部绿灯后，申请用户明确授权。
3. 取得授权后，由用户决定将 `Protect master` 必需检查切换为新版 `ci.yml` 作业，或将最终门禁作业名对齐为 `Merge gate` 后合入 `master`。
