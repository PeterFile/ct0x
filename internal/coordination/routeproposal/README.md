# 频道分派回放样本

[`cases.jsonl`](testdata/cases.jsonl) 保存原消息和新版四类动作标注。引用中已有方案且尚无任务的开工请求标为 `new_work`。同轮直接提供意见、解释或补丁的请求标为 `discuss`。[`dispatch-rubric.jsonl`](testdata/dispatch-rubric.jsonl) 单列默认成员、结构化收件人与引用路径，并为模型兜底补充已建任务续办的样本。

[`workspace-outputs.jsonl`](testdata/workspace-outputs.jsonl) 保存旧版模型返回的目录提案。回放只比较目录需求、位置和限制。测试用新版提案形状承载这些历史字段。[`workspace-write-legacy.jsonl`](testdata/workspace-write-legacy.jsonl) 保留旧授权回归的输入和原断言。
