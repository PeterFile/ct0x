# 用量图表

[WorkspaceUsage](../features/usage/WorkspaceUsage.tsx) 持有日期、账号、分组与已选分类。切换分类时保留基础范围的完整分布，只有汇总与每日用量跟随选项更新。

- [Treemap](Treemap.tsx) 的 `labelMode="share"` 只在色块显示名称和占比。顶层按余数分配整数百分比，极小的正权重显示为 `<1%`。传入原始数值和稳定标识，使用 `format` 输出提示和可访问名称里的完整读数。零值由调用方在图外说明。图高由调用方根据正值数量决定。默认模式仍显示数值。参见 [Treemap 测试](Treemap.test.tsx)。
- [Chart](Chart.tsx) 在提供 `selection` 时可用 `variant="bars"` 绘制纵向柱状图。每项的 `label` 包含日期和完整读数。缺报日期标记 `missing`，保留日期位置与可访问说明，省略零值标记。调用方通过 `preview` 和 `select` 控制预览，传给 `format` 的数字只用于坐标轴。默认折线和预测行为不变。参见 [Chart 测试](Chart.test.tsx)。
- [StatCard](StatCard.tsx) 的 `as="definition"` 接受文本或 React 节点。需要读出精确值时可给读数元素加 `tokenHint`。缺失值传入本地化说明。参见 [StatCard 测试](StatCard.test.tsx)。
