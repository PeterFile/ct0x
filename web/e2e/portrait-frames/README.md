# 成员头像逐帧验收

用同一台机器、同一版 Chrome 和两个全新的浏览器上下文分别录制参考与项目。关闭 GPU 加速和局部光栅化，避免复用上一帧的边缘像素。计时器每次推进 1/60 秒，图像截取可以更慢。每帧包括 26 种造型及 72、40、36、28、22 像素五档尺寸。保持同一批成员挂载，按顺序经过空闲、执行、回复、思考、等待、待答、受阻、完成、断线，再回到空闲。第 36 至 131 帧的指针绕左上角头像移动，第 132 帧移开。帧号从 0 起。

参考使用 RongleCat 发布的 0.78.1 渲染器移植版，源码与应用分开取用。该版本的指针函数读取未随包发布的全局默认值 `la`。只有录制参考的独立页面提供该值，取 2，表示指针离中心两个头像宽度时视线达到上限。结果用于检查本项目对接该版本的行为，未覆盖原生桌面客户端或其他版本。

在仓库根目录执行以下步骤。用 Node 22.13 及以上版本，已安装 Chrome。先启动 Web 开发服务，等待依赖预构建完成。

```sh
npm --prefix web ci
npm --prefix web run dev -- --port 5203
```

在另一终端运行。把输出保存在工作树外，复查同一份基准时只执行最后一条命令，给它一个新的输出目录。

```sh
work=$(mktemp -d)
npm install --prefix "$work" --ignore-scripts playwright@1.67.0-alpha-2026-12-17 pngjs@7.0.0
export NODE_PATH="$work/node_modules"
mkdir "$work/reference"
curl -fLsS https://api.github.com/repositories/1422420684/tarball/a995c0675e36ba113de41ead3a5d9be3fcd567e3 -o "$work/source.tar.gz"
tar -xzf "$work/source.tar.gz" --strip-components=1 -C "$work/reference"
runner=web/e2e/portrait-frames/check.cjs
url=http://127.0.0.1:5203
node "$runner" record "$url" "$work/target" "$work/reference"
node "$runner" check "$url" "$work/result" "$work/target"
```

两次运行都保存 810 张 PNG、浏览器版本、事件表和逐帧 SHA-256。检查时先核对配置及基准文件摘要，再比较每个像素的 RGBA 值。`diff.tsv` 按帧列出状态和变化像素数。出现页面错误、画面缺少持续变化或任意像素差异时，命令返回非零退出码。请先调查差异，保留原始样本。
