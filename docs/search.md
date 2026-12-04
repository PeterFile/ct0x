# 历史和技能检索

历史检索沿用项目、频道及当前有效话题的权限条件，以消息序号分页。三字符及以上使用 FTS5 trigram 产生候选，一到两个纯汉字使用单字及相邻双字词项。频道词项缩小候选范围。最终仍以原文校验字面匹配。按消息 ID 查询、短非汉字查询和含零字节或无效 UTF-8 的查询直接在有效范围内查找。

技能检索使用技能名称与描述生成候选，再按原快照作用域读取。目录扫描每轮完成后等待两秒。此后加载的技能使用可见的最新版本，已绑定到执行轮次的快照及其资源仍可按原版本读取。目录临时读取失败时保留上次可确认的状态。

首次打开兼容的 r6 数据库时，先完成原有只读完整性校验，再在单个 SQLite 事务中创建派生索引、回填并记录完成版本。应用内写入在同一事务更新来源与索引。已处理过的数据库由旧版应用离线写入时，SQLite 触发器登记变更，重新打开时补齐索引。切换 Go 工具链若改变了 Unicode 字符分类版本，会在启动时原子重建派生索引。更新和回填都不要求数据库装载 Go 自定义 SQL 函数。 [SQLite FTS5](https://www.sqlite.org/fts5.html#the_trigram_tokenizer)

## 复跑验证

```sh
go test -race ./internal/store -run 'Test(HistorySearchPlans|SearchIndex|SkillSearch)' -count=1 -v
go test ./internal/store -run '^$' -bench '^BenchmarkHistorySearch$' -benchtime=10x -count=3
go test ./internal/store -run '^$' -bench '^BenchmarkHistoryIndexBackfill$' -benchtime=1x -count=3
go test -race ./internal/platform -run '^TestSkillCatalogRefresh' -count=1 -v
go test ./internal/platform -run '^$' -bench '^BenchmarkSkillCatalogRefresh$' -benchtime=5x -count=3
```

消息基准在同一份文件 SQLite 数据库上比较搜索结果和游标，再分别计时。数据组为 1 万和 5 万条中英文消息，包含稀有及高频词、其他项目和频道的高频负例、话题纠偏与回改。首次打开基准复制无全文索引的 r6 数据库，复制用时排除在计量之外。查询计划应从 FTS5 取得候选，按项目、频道和消息序号查询关系索引，并沿 FTS 行号分页。 [SQLite 查询计划](https://www.sqlite.org/eqp.html)
