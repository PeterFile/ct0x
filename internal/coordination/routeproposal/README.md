# 路由回放语料来源

[`workspace-outputs.jsonl`](testdata/workspace-outputs.jsonl) 保存当时模型返回的目录提案。回放时新增的目标来源和验收字段填入合成的 null。[`workspace-write-legacy.jsonl`](testdata/workspace-write-legacy.jsonl) 保存旧授权回归的输入、上下文和原断言。比较模型表现时使用同一模型配置。
