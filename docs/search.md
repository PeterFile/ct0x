# 历史、技能和经验检索

历史检索沿用项目、频道及当前有效话题的权限条件，以消息序号分页。技能检索匹配名称和描述，在原范围内返回快照。经验检索匹配问题、决定、组件、适用版本、条件、替换版本和关联话题的事项编号。经验可以用多个词缩小结果，每个词都要匹配记录中的一个字段。

三字符及以上使用 FTS5 trigram 产生候选。一到两个字符使用编码后的单字符及相邻双字符词项，支持中英文、符号和 emoji。历史与经验索引携带范围词项缩小候选集合，查询仍核验原记录的项目、频道、话题和字面匹配。技能和频道经验使用短词命中数估算扫描工作量。高命中率时先用源表索引保持分页顺序，再核对 FTS5 候选。历史按消息 ID 查询时使用主键。历史和技能仍在有效范围内处理含零字节或无效 UTF-8 的长查询。

兼容的 r6 数据库通过完整性校验后，应用在一个事务内升级派生索引、重新回填并记录完成版本。应用内写入在同一事务同步派生索引。应用停止期间直接写 SQLite 时，触发器登记变更，重新打开时补齐索引。话题事项编号变化时，触发器登记关联经验。迁移和回填使用内置 SQLite 函数。 [SQLite FTS5](https://www.sqlite.org/fts5.html#the_trigram_tokenizer)

技能目录扫描每轮完成后等待两秒。后续加载时使用可见的最新快照，执行轮次已绑定的快照和资源仍可按原版本读取。目录临时读取失败时保留上次可确认的状态。

## 复跑验证

```sh
go test -race ./internal/store -run 'Test(HistorySearchPlans|SearchIndex|SkillSearch|ExperienceSearch|SkillAndExperienceSearchPlans)' -count=1 -v
AW_RUN_SEARCH_BENCHMARK=1 go test ./internal/store -run '^TestThreeTableSearchBenchmark$' -count=1 -v
go test ./internal/store -run '^$' -bench '^BenchmarkHistorySearch$' -benchtime=10x -count=3
go test ./internal/store -run '^$' -bench '^BenchmarkHistoryIndexBackfill$' -benchtime=1x -count=3
go test -race ./internal/platform -run '^TestSkillCatalogRefresh' -count=1 -v
go test ./internal/platform -run '^$' -bench '^BenchmarkSkillCatalogRefresh$' -benchtime=5x -count=3
```

消息基准在同一份文件 SQLite 数据库上比较搜索结果和游标，再分别计时。数据组为 1 万和 5 万条中英文消息，包含稀有及高频词、其他项目和频道的高频负例、话题纠偏与回改。首次打开基准复制无全文索引的 r6 数据库，复制用时排除在计量之外。查询计划应从 FTS5 取得候选，按项目、频道和消息序号查询关系索引，并沿 FTS 行号分页。 [SQLite 查询计划](https://www.sqlite.org/eqp.html)


三表对照基准在每张表装载 1 万或 5 万条数据。每组交替执行五轮字面查询和索引查询，校验返回项、可见范围和下一页游标。字面查询沿用原有的关系索引。每轮报告每次读取用时和命中行数。
