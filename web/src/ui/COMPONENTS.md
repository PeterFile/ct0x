# 工作区共享组件

从下表的实现文件直接导入所列名称。页面负责数据读取、权限和提交，控件负责交互、样式和键盘行为。滚动、悬停、级联菜单、内容布局、流式输出和入场参数见[阅读与交互规范](INTERACTIONS.md)。调用列链接到项目中使用该控件的代码。

## 输入与操作

| 组件 | 导出与实现 | 调用 | 选用要点 | 验证 |
| --- | --- | --- | --- | --- |
| Button | [`Button`](Button.tsx) | [提交与操作](FormControls.tsx) | 默认是普通按钮。提交表单时明确传入 `type="submit"`，纯图标按钮提供可访问名称。 | [测试](Button.test.tsx) |
| Input | [`Input`](Input.tsx) | [表单与搜索](FormControls.tsx) | 单行文字或搜索。需要监听字符串时用 `onValueChange`，原生事件用 `onChange`。 | [测试](Input.test.tsx) |
| Textarea | [`Textarea`](Textarea.tsx) | [成员角色](../features/members/People.tsx) | 多行输入。固定行数和独立滚动可以设置 `rows` 并关闭 `autoGrow`。 | [测试](Textarea.test.tsx) |
| TagInput | [`ChipInput`](TagInput.tsx) | [成员技能](../features/members/ProfileEditor.tsx) | 以字符串数组保存标签。配置分隔符、建议项和校验，组合输入结束后再分词。 | [测试](TagInput.test.tsx) |
| NumberInput | [`NumberInput`](NumberInput.tsx) | [预算和价格](../features/usage/BudgetEditors.tsx) | 用 `min`、`max`、`step` 表达输入范围。金额精度和单位由业务定义。 | [测试](NumberInput.test.tsx) |
| Switch | [`Switch`](Switch.tsx) | [额度提醒](../features/accounts/QuotaSettings.tsx) | 用 `checked` 与 `onCheckedChange` 控制一项开关，保留明确的名称。 | [测试](Switch.test.tsx) |
| Select | [`Select`](Select.tsx) | [连接与模型](../features/ConnectionModelSelect.tsx) | 单选下拉支持选项、分组与禁用项，继续使用原生表单值和校验。 | [测试](Select.test.tsx) |
| DateRangePicker | [`DateRangePicker`](DateRangePicker.tsx) | [用量日期](../features/usage/WorkspaceUsage.tsx) | 单日用 `mode="single"`，区间用 `mode="range"`。日期按本地日历处理。 | [测试](DateRangePicker.test.tsx) |
| FilterBar | [`FilterBar`](FilterBar.tsx) | [死信中心](../features/chat/DeadLetters.tsx) | 传入筛选定义和当前条件，区分临时选择与已应用的条件。 | [测试](FilterBar.test.tsx) |

## 导航与列表

| 组件 | 导出与实现 | 调用 | 选用要点 | 验证 |
| --- | --- | --- | --- | --- |
| PageHeader | [`PageHeader`](PageHeader.tsx) | [Bot 文档](../features/members/BotDocuments.tsx) | 组合标题、徽章、元信息和操作。调用方用合适的标题级别表达层次。 | [测试](PageHeader.test.tsx) |
| Breadcrumb | [`Breadcrumbs`](Breadcrumb.tsx) | [目录层级](../features/directories/DirectoryField.tsx) | 路径项可导航。长路径通过折叠菜单访问中间层级。 | [测试](Breadcrumb.test.tsx) |
| Tabs | [`Tabs`](Tabs.tsx) | [引用文件与任务](../features/chat/References.tsx) | 切换关联的内容面板。需要按键确认后才选中时用手动激活。 | [测试](Tabs.test.tsx) |
| SegmentedControl | [`SegmentedControl`](SegmentedControl.tsx) | [日期预设](../features/usage/WorkspaceUsage.tsx) | 在一组互斥值中切换。使用稳定的选项值，允许没有匹配项。 | [测试](SegmentedControl.test.tsx) |
| Pagination | [`Pagination`](Pagination.tsx) | [记忆列表](../features/members/MemoryOrganization.tsx) | 已知总量时显示页码。只有前后游标时用同文件的 `CursorPagination`。 | [测试](Pagination.test.tsx) |
| DataTable | [`DataTable`](DataTable.tsx) | [运行用量](../features/operations/RunUsage.tsx) | 为行提供稳定键。按需组合列、排序、选择、行操作和分页。 | [测试](DataTable.test.tsx) |

## 指标与图表

| 组件 | 导出与实现 | 调用 | 选用要点 | 验证 |
| --- | --- | --- | --- | --- |
| ProgressBar | [`Progress`](Progress.tsx) | [剩余额度](../features/accounts/QuotaSettings.tsx) | 支持条形、分段与环形。使用 `role="meter"` 表示额度这类数值。 | [测试](Progress.test.tsx) |
| StatCard | [`StatCard`](StatCard.tsx) | [用量汇总](../features/usage/UsageFacts.tsx) | 显示一项指标。只有数据源提供比较值时才展示变化。 | [测试](StatCard.test.tsx) |
| Chart | [`Chart`](Chart.tsx) | [按日用量](../features/usage/UsageTrend.tsx) | 时段选择和预测是两种独立用法。预测需要调用方提供序列和边界。 | [测试](Chart.test.tsx) |
| Treemap | [`Treemap`](Treemap.tsx) | [用量排行](../features/usage/WorkspaceUsage.tsx) | 用稳定标识映射面积与选择，保留榜单以便读取精确值和零值。 | [测试](Treemap.test.tsx) |

## 反馈与弹层

| 组件 | 导出与实现 | 调用 | 选用要点 | 验证 |
| --- | --- | --- | --- | --- |
| Alert | [`AlertBanner`](Alert.tsx) | [读取失败](ReadState.tsx) | 提供错误原因和可用操作。让重试按钮与错误描述相关联。 | [测试](Notices.test.tsx) |
| Badge | [`Badge`](Badge.tsx) | [任务状态](../features/operations/TaskOverview.tsx) | 标出状态。确需读屏播报的变化再启用 `live`。 | [测试](Notices.test.tsx) |
| EmptyState | [`EmptyState`](EmptyState.tsx) | [读取空态](ReadState.tsx) | 用标题说明当前结果，按需提供主操作与次操作。 | [测试](Notices.test.tsx) |
| Toast | [`Toast`](Toast.tsx) | [写入回执](../features/operations/shared.tsx) | 短时反馈按 `id` 更新。同一操作从进行中变为完成时沿用原标识。 | [测试](Toast.test.tsx) |
| Dialog | [`Dialog`](Dialog.tsx)、[`DialogSurface`](Dialog.tsx) | [放弃任务草稿](../features/operations/CreateTaskForm.tsx) | 确认和编辑用 `Dialog`，自定义内部布局用 `DialogSurface`。受控时传入 `open`、`onDismiss` 和回焦所需的触发元素。 | [测试](Dialog.test.tsx) |
| Drawer | [`Drawer`](Drawer.tsx) | [编辑仓库](../features/workspace/RepositorySettings.tsx) | 侧边编辑面板，与对话框共用模态、忙碌和回焦行为。 | [测试](Dialog.test.tsx) |
| Popover | [`Popover`](Popover.tsx) | [任务参与成员](../features/operations/TaskParticipants.tsx) | 通过按钮打开补充信息或小表单。内部菜单用 `isNestedOverlay` 区分，按 Esc 先关闭最上层。 | [测试](Popover.test.tsx) |
| HoverCard | [`HoverCard` / `HoverCardGroup`](HoverCard.tsx) | [消息实体预览](../features/chat/MessageHoverCards.tsx)、[消息正文](../features/chat/MessageContent.tsx)、[消息流](../features/chat/Chat.tsx)、[变更预览](../features/changes/ChatChanges.tsx) | 悬停或聚焦触发的只读预览卡，支持组内快速切换。触发元素滚出视口时关闭，拖动选择文字时不弹出。简短图标提示用 `data-tip`。 | [测试](HoverCard.test.tsx) |
| DropdownMenu | [`DropdownMenu`](DropdownMenu.tsx) | [输入栏文件菜单](../features/chat/Chat.tsx)、[添加成员](../features/members/People.tsx)、[子区操作](../features/chat/Subareas.tsx)、[任务操作](../features/operations/TaskOverview.tsx) | 用按钮打开操作菜单，可分组并用 `describedBy` 关联说明。需要按右击位置打开时使用 `ContextMenu`。 | [测试](DropdownMenu.test.tsx) |
| Accordion | [`Accordion`](Accordion.tsx)、[`Disclosure`](Accordion.tsx) | [技术详情](RecordDisplay.tsx) | 单个折叠区用 `Disclosure`。多项互斥时用 `Accordion`，`value` 指定展开项，`null` 表示全部收起。 | [测试](Accordion.test.tsx) |

## 任务与记忆

| 组件 | 导出与实现 | 调用 | 选用要点 | 验证 |
| --- | --- | --- | --- | --- |
| AgentTodos | [`AgentTodos`](AgentTodos.tsx) | [频道待办](../features/operations/tasks.tsx) | 在频道任务列表中用 `compact` 显示待办，关联任务可点击查看详情，独立待办为只读行，标出完成状态。 | [测试](AgentTodos.test.tsx) |
| MemoryList | [`MemoryList`](MemoryList.tsx) | [成员记忆](../features/members/MemoryEntries.tsx) | 显示记忆条目、搜索和分页。由页面按权限提供编辑和撤销操作，筛选时重置页码。 | [测试](MemoryList.test.tsx) |
| WorkflowStudio | [`WorkflowStudio`](WorkflowStudio.tsx) | [任务依赖](../features/operations/TaskDependencyMap.tsx) | 用箭头从前置任务指向下游任务。进度按已完成的直接前置任务数计算，页面负责权限和保存。 | [测试](WorkflowStudio.test.tsx) |

## 用量与收件箱

| 组件 | 导出与实现 | 调用 | 选用要点 | 验证 |
| --- | --- | --- | --- | --- |
| TokenBudget | [`TokenBudget`](TokenBudget.tsx)、[`TokenDistribution`](TokenBudget.tsx) | [侧栏会话消耗](../features/operations/Sessions.tsx) | 窗口占用按当前上下文与窗口上限计算。累计消耗用 `TokenDistribution` 展示回执构成，缺少回执时显示空态。 | [测试](TokenBudget.test.tsx) |
| SpendBreakdown | [`SpendBreakdown`](SpendBreakdown.tsx) | [预算支出](../features/usage/Budgets.tsx) | 分别显示实际费用、估算和预留。剩余额度和金额格式沿用页面传入的值。 | [测试](SpendBreakdown.test.tsx) |
| InboxTriage | [`InboxTriage`](InboxTriage.tsx) | [收件箱](../features/inbox/Inbox.tsx) | 按项目和私聊筛选未读消息。切换来源保留原有已读范围，已读状态以服务回执为准。 | [测试](InboxTriage.test.tsx) |

## 维护与验证

- 主题值集中在 [tokens.css](../tokens.css)，组件工具类在 [components.css](components.css)。表单组合见 [FormControls](FormControls.tsx)，读取、空态和错误分支见 [ReadState](ReadState.tsx)。
- 动画使用 [useReduce](useReduce.ts) 响应减少动态效果的偏好。宽度变化、键盘操作和焦点恢复需要在调用页面复验。
- 在 `web` 目录执行 `npm test -- src/ui` 运行组件测试，执行 `npm run build` 验证类型和生产构建。涉及读写的修改还要运行对应业务测试。
