# 频道分派回放样本

[`cases.jsonl`](testdata/cases.jsonl) 保存原消息和新版四类动作标注。引用中已有方案且尚无任务的开工请求标为 `new_work`。同轮直接提供意见、解释或补丁的请求标为 `discuss`。[`dispatch-rubric.jsonl`](testdata/dispatch-rubric.jsonl) 单列默认成员、结构化收件人与引用路径，并为模型兜底补充已建任务续办的样本。

回放只判断接话、任务目标和原文引用。工作副本由平台按任务分配，读写和命令权限由运行器处理。
