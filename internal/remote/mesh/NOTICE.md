# 公网连接的依赖与重新构建

主机和客户端链接 [EasyTier Go 绑定](https://github.com/EasyTier/EasyTier/tree/2a1d058095a2dc265343efb611beaace529c5f2d/easytier-go)。它包含[另一提交构建的核心](https://github.com/EasyTier/EasyTier/tree/469614084533781d4352668042a31594718f604a)。两者均采用 LGPLv3。[版本锁](easytier.lock)记录已验证客体的源提交和 SHA-256。网络默认关闭，编译产物仍包含该库。[声明和许可文本](../../../web/public/assets/licenses/NOTICE.txt)随网页打包。

## 从源码替换库

1. 准备同一版 ct0x 的完整源码和网页资源。分别检出上述 Go 绑定和 Rust 核心。按绑定目录的 README 和 script 中的构建步骤准备客体。更改核心时同步更新嵌入文件、来源声明和相应的协议代码。
2. 在 ct0x 的工作副本根目录执行以下命令。把路径换成修改后的 Go 模块目录。主机和客户端是独立模块，两者都要替换。

```sh
binding=/absolute/path/to/EasyTier/easytier-go
go mod edit -replace=github.com/easytier/easytier/easytier-go="$binding"
(cd client && go mod edit -replace=github.com/easytier/easytier/easytier-go="$binding")
npm --prefix web ci
npm --prefix web run build
go build ./cmd/workspace
(cd client && go build .)
```

3. 重新验证设备认证、引导连接的数据限制、撤销和断流恢复。更换版本时，先在隔离环境核对客体摘要、实际收发与转发计数，再同步版本锁和声明。移动版另见[客户端构建步骤](../../../client/README.md)。

## 分发

分发组合包时须核对 [LGPLv3 第 4 节](../../../web/public/assets/licenses/LGPL-3.0.txt)和 [GPLv3 第 6 节](../../../web/public/assets/licenses/GPL-3.0.txt)。随对应版本提供显著声明、许可与版权、相应库源码和修改、构建脚本、可重新组合的应用材料及相应授权。适用时还须提供安装信息。保留修改库和为调试这些修改而逆向工程的权利。根据实际依赖、签名和商店渠道核对重新构建和安装。上述命令只覆盖源码构建。
