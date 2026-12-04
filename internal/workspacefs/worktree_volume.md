# macOS 私有工作树卷

`CreateWorktreeVolume` 在工作台独占的 0700 目录下为一个 attempt 建立 APFS sparse image。journal 固定规范目录、attempt、随机代次、映像 inode 与出生时间、APFS 卷 UUID。重复创建只接受相同 attempt 和容量，并复用已核验的同一卷。可写与审阅挂载路径分别由代次派生，在不同路径上使用。设备号只用于核对当前 `hdiutil`、`fstatfs` 和 `diskutil` 的观测。

`InspectWorktreeVolume` 返回持久阶段和当前可核验的挂载状态。附加但没有挂载点、挂载路径被占用、映像身份变化，均作为未知处理。调用方必须为私有祖先目录和原始 backing 提供访问隔离。这一合同沿用工作台既有的受信根要求。授予 native worker 的写范围应仅是可写挂载中的工作树，保护映像文件、卷控制目录、同卷 Git 管理目录、审阅路径以及工作树里的 `.git` 指针。

`SealWorktreeVolume` 先记录不可重新发放可写挂载的阶段，再执行普通分离。只有工具报告成功并复查该映像没有附件时才持久化 `sealed`。资源忙且复查仍是原卷，返回 `ErrWorktreeVolumeBusy`，可使用同一代次再次封存。分离结果含糊且无法核对正常成功时，返回 `ErrWorktreeVolumeUnknown`，调用方继续持有既有物理写锁。`RecoverWorktreeVolume` 可重新观察已进入封存的同代映像。确认其无附件时记录 `observed_detached`，与正常命令已经成功并复查的 `ordinary_detach` 分开。首次创建被中断且落下未固定的镜像时，仅在已确认无附件后轮换到一个新代次，保留旧镜像。

正常分离确认后，模块在新路径以只读模式附加同一映像，核对 APFS UUID、挂载来源和内核只读标志。若前一次只读附加留下了完全吻合的挂载，同代重试可认领该附件。`UnmountWorktreeVolumeReview` 以普通分离关闭审阅挂载，保留映像及封存凭证。同代可再次只读挂载。模块中的封存证据用于工作区授写撤回，执行器及其后代的终态由调用方单独证实。

## Git 布局

`MaterializeWorktreeVolume` 从受信本地源导入完整钉住提交。系统 Git 在只读、禁网的 Seatbelt 下流式打包源对象，并导入本卷的独立裸 mirror。新 mirror 无模板、源 Git 配置和对象硬链接。卷内 Git 相对拓扑为 `checkout/mirror/` 与 `checkout/worktree/`，通过 `git worktree add --relative-paths --detach` 创建。journal 将源根、钉住的 base 和实际 checkout inode/出生时间绑定到本卷代次。交接 native worker 后，调用者只把 checkout/worktree 中的授权路径授写，继续保护指向 Git 管理目录的 `.git` 文件。

`InspectWorktreeVolumeSnapshot` 仅消费已经核验的只读审阅挂载。它检查同卷相对指针与 worktree 登记、脱离分支的 HEAD、卷身份和工作树 inode，在卷外私有临时索引和对象区生成 tree 和完整 Git diff。根身份绑定卷 UUID、执行代次和工作树 inode 身份，快照身份再绑定 base 和新 tree。审阅时禁用外部 diff、textconv、外部 filter 配置及 Git 网络。对卷外共享仓库修复或合回须走调用方独立授权的流程。 运行中可经 `InspectWorktreeVolumeLiveSnapshot` 读取当前差异。Apple Git 同时受 Seatbelt 的文件和网络限制，只在独立临时索引及对象区写入。运行中预览无法授予合回。

## 验证

macOS 15.7.3 使用本机 Apple Git 2.50.1。定向单元测试覆盖繁忙、只读挂载副作用重认领、可写挂载异常消失、backing 替换与挂载冲突。真实测试只创建独占合成 APFS 映像，验证普通分离忙、可写句柄关闭后封存、内核只读、同卷 Git 审阅、正常分离与同代只读重挂。合成映像在最后一次普通分离后清理。

```sh
go test ./internal/workspacefs -run '^Test(WorktreeVolume|FindVolumeAttachment)'
AW_TEST_DARWIN_VOLUME=1 go test ./internal/workspacefs -run '^TestDarwinWorktreeVolumeReal$' -v
```
