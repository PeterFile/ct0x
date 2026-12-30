# 工作区内置技能来源

ct0x 仅随程序分发下列技能的文本快照。技能随程序版本更新。启用技能需要在 Bot 配置中选择名称或版本。内置技能没有附带工具授权。

| 工作区名称 | 上游和固定版本 | 上游 SKILL.md 的 SHA-256 |
| --- | --- | --- |
| `ct0x-skill-creator` | [chindden/skill-creator 0.1.0](https://clawhub.ai/chindden/skills/skill-creator) | `b2e3d83f60425c2d0b9d4162efb8f9aa322b45843497340f2289f42be422801c` |
| `ct0x-darwin-skill` | [alchaincyf/darwin-skill 1.0.0](https://clawhub.ai/alchaincyf/skills/darwin-skill) | `76aabab5026cfc821112ac94a37ee530d2c5abc91b532de2ed4bd44a77ef9c56` |

## 许可和修改

- 创建技能保留了 [Apache License 2.0](bundled/ct0x-skill-creator/LICENSE.txt) 和两个按需读取的参考文件。ct0x 精简了草稿流程，用中文验收和分支示例替换原版教程，移除了初始化、校验和打包脚本。用户可在工作区核对草稿并决定是否共享。
- 优化技能使用 [MIT-0](https://github.com/openclaw/clawhub/blob/main/docs/skill-format.md#license)。ct0x 用任务验收结果替代固定评分和权重，保留无技能、原稿、修订稿的对照与逐轮复测。适配版只诊断或起草用户指定的技能，移除了目录扫描、自动写入、版本控制操作和展示网页。

## 版本选择

2026 年 12 月 29 日按 [ClawHub 下载量](https://clawhub.ai/skills?sort=downloads) 降序检查公开目录。分别选取首个以创建通用技能为主的条目，以及首个专门评估、修改和复测已有 SKILL.md 的条目。自动安装新版本、自学习框架、安全扫描和通用写作工具不属于后者。分类由项目按公开说明判断，下载量会变化。

可用 [目录接口](https://github.com/openclaw/clawhub/blob/main/docs/http-api.md) 的 `GET /api/v1/skills?sort=downloads&limit=200` 查询，并将每页的 `nextCursor` 作为下一页的 `cursor`。按发布者和版本核对文件清单，避免选到同名技能。
