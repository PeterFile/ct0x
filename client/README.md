# ct0x 客户端

客户端使用 Go 1.27.3 和独立的 MyGo 模块。主机仍从仓库根目录的 Go 模块构建，运行主机无需安装 MyGo。

在仓库根目录构建网页，再启动桌面客户端。

```sh
npm --prefix web ci
npm --prefix web run build
cd client
go test ./...
go run .
```

每次修改网页后重新构建。客户端从安装包载入网页，只允许打开自己的回环首页。桌面和 iOS 使用独立的内存会话。Android 的 WebView 共享应用内的 Cookie，因此只打开一个客户端页面。

移动端使用与 `go.mod` 对应的 MyGo CLI，在 `client` 目录运行 `mygo build -platform android/arm64` 或 `mygo build -platform ios`。发布需要相应的 SDK 和签名配置。Android 的明文例外只允许回环，iOS 和 macOS 只为 `127.0.0.1` 配置例外。
