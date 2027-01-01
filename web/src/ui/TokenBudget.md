# Token 用量显示

保留接口原始整数，先汇总再显示。排序、图表面积、计费、预算和表单都使用原值。任务数、调用次数和失败次数沿用各自的计数格式。

从 [format.ts](format.ts) 直接导入显示函数。中英文使用相同的十进制 K、M、B。默认保留最多两位小数，坐标轴最多一位。进位后切换单位，例如 999,995 显示为 1M。缺失、负数和不安全的整数显示为“暂不可用”。

```tsx
<span {...tokenHint(total)}>{formatTokens(total)}</span>
```

- 坐标轴使用 `formatTokens(total, 1)`。图表的可访问名称和精确预览使用 `exactTokens(total)`。
- `tokenHint(total)` 只为缩写值添加焦点、读屏说明和提示。已挂载 [useIconTips](useIconTips.ts) 的页面可悬停、聚焦或点按查看完整数量。可选的 `data-tip-on-click="also"` 同时支持这三种操作。原有布尔属性仍只响应点击。
- 比较两个数量时使用 `tokenHint([used, limit])`。第二个参数可传带业务说明的完整文本。
- 只有下限时使用 `const { text, hint } = tokenReading(total, true)`，将 `hint` 展开到显示 `text` 的元素。已记录 1,250 显示为 ≥ 1.25K，读屏说明为“至少 1,250 Token”。缺报且没有正值时显示为“暂不可用”。

[TokenBudget](TokenBudget.tsx) 的 `summary.tokens` 接收原始数量数组。会话窗口传 `[used, limit]`，累计消耗传 `[tokens]`。[Sessions.tsx](../features/operations/Sessions.tsx) 同时保留进度条的完整读数。构成中的 `TokenDistribution` 接收可选的 `parts[].lowerBound`，只知下限的项不显示精确占比。

[格式测试](format.test.ts) 覆盖中英文和进位。[提示测试](useIconTips.test.tsx) 覆盖刷新、触摸、焦点和 Esc。[配额测试](TokenBudget.test.tsx) 验证阈值与下限显示。
