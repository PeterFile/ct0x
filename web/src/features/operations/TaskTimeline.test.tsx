import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { Member, TaskDetails, TaskEvent } from "../../api/types";
import { MemberWork } from "../members/MemberWork";
import { buildTimelineEntries, taskActivity, TaskParticipants, TaskTimeline } from "./TaskTimeline";
import { taskStatusLabel } from "./task-status";

const scope = { project_id: "p", channel_id: "c" };
const task: TaskDetails = {
  ...scope, id: "t", title: "核对共享权限", status: "running", assignee_member_id: "a",
  created_at: "2026-12-18T01:00:00Z", revision: 1, impacts: [], startable: false,
};
const event = (kind: string, actor?: string, fields?: Partial<TaskEvent>): TaskEvent =>
  ({ at: task.created_at, kind, actor, ...fields });

it("成员失败、再次委派和回报与任务状态分开，交接与续做不抹掉历史", () => {
  const failed = { ...task, activity: [
    event("assigned", "a"), event("started", "a", { run: "owner" }),
    event("delegated", "a", { target: "b" }), event("started", "b"), event("failed", "b", { body: "执行超时" }),
  ] };
  const first = taskActivity(failed);
  expect(first.members.get("a")).toBe("执行中");
  expect(first.members.get("b")).toBe("执行失败");
  expect(first.ownerRun).toBe("owner");
  expect(taskStatusLabel(failed)).toBe("进行中");
  const next = taskActivity({ ...task, assignee_member_id: "c", activity: [
    ...failed.activity, event("delegated", "a", { target: "b" }), event("started", "b"), event("delivered", "b"),
    event("succeeded", "b"), event("assigned", "c"), event("delivery", "c"), event("completed"),
    event("task_reopened", "user"), event("started", "c"), event("tool"), event("message"),
  ] });
  expect(next.members.get("b")).toBe("已回报");
  expect(next.members.get("c")).toBe("执行中");
  expect(next.rows.find(row => row.actor === "c" && row.kind === "assigned")?.previous).toBe("a");
  expect(next.rows.map(row => row.kind)).toEqual([
    "assigned", "started", "delegated", "started", "failed", "delegated", "retry", "delivered",
    "assigned", "delivery", "completed", "task_reopened", "started",
  ]);
});

it("11 条原始活动收敛为 6 条业务时间轴节点，移除筛选排序与初始化折叠组", () => {
  const members = [
    { id: "owner", name: "产品经理", status: "active" },
    { id: "dev", name: "游戏开发", status: "active" },
    { id: "art", name: "视觉设计", status: "active" },
  ] as Member[];
  const work = { revision: 1, readOnly: false, onHistory: vi.fn(), onRun: vi.fn(), onUsage: vi.fn(),
    onQuestion: vi.fn(), onMention: vi.fn(), onTask: vi.fn() };
  const activity = taskActivity({
    ...task,
    assignee_member_id: "owner",
    activity: [
      event("created", "user", { at: "2026-12-22T08:46:01Z" }),
      event("assigned", "owner", { at: "2026-12-22T08:46:02Z" }),
      event("started", "owner", { run: "r-owner-1", at: "2026-12-22T08:46:05Z" }),
      event("delegated", "owner", { target: "dev", body: "冲浪小游戏玩法与物理系统\n请补全触控跳跃", at: "2026-12-22T08:46:10Z" }),
      event("started", "dev", { run: "r-dev-1", at: "2026-12-22T08:46:12Z" }),
      event("delegated", "owner", { target: "art", body: "像素风视觉素材与浪花动效\n保持高对比度", at: "2026-12-22T08:46:15Z" }),
      event("started", "art", { run: "r-art-1", at: "2026-12-22T08:46:18Z" }),
      event("started", "owner", { run: "r-owner-dup", at: "2026-12-22T08:46:20Z" }),
      event("unknown", "dev", { run: "r-dev-1", body: "已完成触控物理与计分板（含 2 份文件变更）", at: "2026-12-22T08:49:00Z" }),
      event("unknown", "art", { run: "r-art-1", body: "本轮已产生 3 份文件变更，等待核对终态", at: "2026-12-22T08:50:00Z" }),
      event("failed_reconciled", "owner", { run: "r-owner-1", body: "浏览器验收未通过：移动端触控跳跃事件无响应", at: "2026-12-22T08:52:00Z" }),
    ],
  });

  render(<MemberWork value={work}>
    <TaskTimeline context={{ members, request: vi.fn(), revision: 1 }} task={task} activity={activity} />
  </MemberWork>);

  const region = screen.getByRole("region", { name: "任务活动" });
  expect(within(region).queryByRole("group", { name: "活动筛选" })).toBeNull();
  expect(within(region).queryByRole("button", { name: "全部" })).toBeNull();
  expect(within(region).queryByRole("button", { name: /关键/ })).toBeNull();
  expect(within(region).queryByRole("button", { name: /最新优先|最早优先/ })).toBeNull();
  expect(within(region).queryByRole("button", { name: /^(展开|收起) \d+ 条$/ })).toBeNull();
  expect(within(region).queryByText("创建了任务")).toBeNull();
  expect(within(region).queryByText("成为负责人")).toBeNull();
  expect(within(region).getByRole("heading", { level: 4 })).toHaveTextContent("活动 6");

  const items = within(region).getAllByRole("listitem");
  expect(items).toHaveLength(6);
  expect(items.map(item => item.getAttribute("data-entry"))).toEqual([
    "trigger", "trigger", "trigger", "card", "card", "card",
  ]);
  expect(items.map(item => item.getAttribute("data-kind"))).toEqual([
    "started", "delegated", "delegated", "unknown", "unknown", "failed_reconciled",
  ]);

  expect(items[0]).toHaveTextContent(/产品经理.*开始执行/);
  expect(items[0].querySelector(".task-trigger-mark")).toBeTruthy();
  expect(items[0].querySelector(".avatar-art")).toBeNull();

  expect(items[1]).toHaveTextContent(/产品经理.*委派并启动.*游戏开发.*冲浪小游戏玩法与物理系统/);
  expect(items[1]).not.toHaveTextContent("请补全触控跳跃");
  expect(items[1].querySelector(".avatar-art")).toBeNull();

  expect(items[2]).toHaveTextContent(/产品经理.*委派并启动.*视觉设计.*像素风视觉素材与浪花动效/);

  for (const [index, runId, member, body] of [
    [3, "r-dev-1", members[1], "已完成触控物理与计分板（含 2 份文件变更）"],
    [4, "r-art-1", members[2], "本轮已产生 3 份文件变更，等待核对终态"],
  ] as const) {
    const li = items[index];
    expect(li.querySelector(".task-event-mark")).toBeNull();
    const card = li.querySelector(".task-timeline-card") as HTMLElement;
    expect(card).toHaveAttribute("data-card-tone", "warning");
    expect(card.querySelector(".task-timeline-card-identity .avatar-art")).toBeTruthy();
    expect(within(card).getByText("待核对")).toHaveAttribute("data-tone", "warning");
    expect(within(card).getByText(body)).toBeVisible();
    fireEvent.click(within(card).getByRole("button", { name: "核对" }));
    expect(work.onRun).toHaveBeenCalledWith(member, runId, "reconcile", task.id);
    fireEvent.click(within(card).getByRole("button", { name: "查看记录" }));
    expect(work.onRun).toHaveBeenCalledWith(member, runId, "timeline", task.id);
  }

  const failLi = items[5];
  expect(failLi.querySelector(".task-event-mark")).toBeNull();
  const failCard = failLi.querySelector(".task-timeline-card") as HTMLElement;
  expect(failCard).toHaveAttribute("data-card-tone", "danger");
  expect(failCard.querySelector(".task-timeline-card-identity .avatar-art")).toBeTruthy();
  expect(within(failCard).getByText("执行失败")).toHaveAttribute("data-tone", "danger");
  expect(failCard.querySelector(".ui-badge .status-mark[data-state=failed]")).toBeTruthy();
  expect(within(failCard).getByText("浏览器验收未通过：移动端触控跳跃事件无响应")).toBeVisible();
  fireEvent.click(within(failCard).getByRole("button", { name: "查看失败详情" }));
  expect(work.onRun).toHaveBeenCalledWith(members[0], "r-owner-1", "timeline", task.id);
});

it("失败与异常事件以最高权重危险卡片展示并区分查看失败详情与查看记录", () => {
  const members = [{ id: "a", name: "小林", status: "active" }] as Member[];
  const work = { revision: 1, readOnly: false, onHistory: vi.fn(), onRun: vi.fn(), onUsage: vi.fn(),
    onQuestion: vi.fn(), onMention: vi.fn(), onTask: vi.fn() };
  const activity = taskActivity({
    ...task,
    activity: [
      event("failed", "a", { run: "r1", body: "单元测试断言失败", at: "2026-12-22T09:00:00Z" }),
      event("failed_reconciled", "a", { run: "r2", body: "执行超时", at: "2026-12-22T09:05:00Z" }),
      event("not_started", "a", { run: "r3", body: "执行权限不足", at: "2026-12-22T09:10:00Z" }),
      event("aborted_after_crash", "a", { run: "r4", body: "本轮中断前已修改 2 份文件", at: "2026-12-22T09:15:00Z" }),
      event("truncated", "a", { run: "r5", body: "日志超过长度限制", at: "2026-12-22T09:20:00Z" }),
    ],
  });
  render(<MemberWork value={work}>
    <TaskTimeline context={{ members, request: vi.fn(), revision: 1 }} task={task} activity={activity} />
  </MemberWork>);

  const cards = Array.from(document.querySelectorAll<HTMLElement>(".task-timeline-card"));
  expect(cards).toHaveLength(5);
  for (const card of cards) {
    expect(card).toHaveAttribute("data-card-tone", "danger");
  }
  expect(within(cards[0]).getByText("执行失败")).toBeVisible();
  expect(within(cards[0]).getByText("单元测试断言失败")).toBeVisible();
  fireEvent.click(within(cards[0]).getByRole("button", { name: "查看失败详情" }));
  expect(work.onRun).toHaveBeenNthCalledWith(1, members[0], "r1", "timeline", task.id);

  expect(within(cards[1]).getByText("执行失败")).toBeVisible();
  expect(within(cards[1]).getByText("执行超时")).toBeVisible();
  fireEvent.click(within(cards[1]).getByRole("button", { name: "查看失败详情" }));
  expect(work.onRun).toHaveBeenNthCalledWith(2, members[0], "r2", "timeline", task.id);

  expect(within(cards[2]).getByText("未能启动")).toBeVisible();
  expect(within(cards[2]).getByText("执行权限不足")).toBeVisible();
  fireEvent.click(within(cards[2]).getByRole("button", { name: "查看失败详情" }));
  expect(work.onRun).toHaveBeenNthCalledWith(3, members[0], "r3", "timeline", task.id);

  expect(within(cards[3]).getByText("执行中断")).toBeVisible();
  expect(within(cards[3]).queryByRole("button", { name: "查看失败详情" })).toBeNull();
  fireEvent.click(within(cards[3]).getByRole("button", { name: "查看记录" }));
  expect(work.onRun).toHaveBeenNthCalledWith(4, members[0], "r4", "timeline", task.id);

  expect(within(cards[4]).getByText("输出截断")).toBeVisible();
  fireEvent.click(within(cards[4]).getByRole("button", { name: "查看记录" }));
  expect(work.onRun).toHaveBeenNthCalledWith(5, members[0], "r5", "timeline", task.id);
});

it("人工决策卡片采用 brand 卡片样式，答复与交接决定引用前序问题或请求", () => {
  const members = [{ id: "a", name: "小林", status: "active" }] as Member[];
  const activity = taskActivity({
    ...task,
    activity: [
      event("question", "a", { body: "是否允许移动端使用震动反馈？", at: "2026-12-22T10:00:00Z" }),
      event("answer", "user", { body: "先默认关闭，留一个开关即可。", at: "2026-12-22T10:02:00Z" }),
      event("handover_request", "a", { body: "需要美术接手精修浪花动画", at: "2026-12-22T10:05:00Z" }),
      event("handover_response", "user", { body: "同意转交给视觉设计继续。", at: "2026-12-22T10:06:00Z" }),
      event("input", "user", { body: "请补充深色主题配色兼容。", at: "2026-12-22T10:08:00Z" }),
      event("task_reopened", "user", { body: "再补一轮 iOS Safari 触控验收。", at: "2026-12-22T10:10:00Z" }),
    ],
  });
  render(<TaskTimeline context={{ members, request: vi.fn(), revision: 1 }} task={task} activity={activity} />);

  const items = screen.getAllByRole("listitem");
  expect(items.map(item => item.getAttribute("data-kind"))).toEqual([
    "question", "answer", "handover_request", "handover_response", "input", "task_reopened",
  ]);

  const answerCard = items[1].querySelector(".task-timeline-card") as HTMLElement;
  expect(answerCard).toHaveAttribute("data-card-tone", "brand");
  expect(within(answerCard).getByText("你的答复")).toHaveAttribute("data-tone", "brand");
  expect(within(answerCard).getByText("你")).toBeVisible();
  expect(answerCard.querySelector(".task-timeline-card-identity .avatar-art")).toBeTruthy();
  const answerQuote = answerCard.querySelector(".task-timeline-quote") as HTMLElement;
  expect(answerQuote).toHaveTextContent("小林：是否允许移动端使用震动反馈？");
  expect(within(answerCard).getByText("先默认关闭，留一个开关即可。")).toBeVisible();

  const handoverReq = items[2];
  expect(handoverReq).toHaveAttribute("data-entry", "trigger");
  expect(handoverReq).toHaveAttribute("data-tone", "warning");
  expect(handoverReq).toHaveTextContent(/小林.*发起了交接请求.*需要美术接手精修浪花动画/);

  const handoverRespCard = items[3].querySelector(".task-timeline-card") as HTMLElement;
  expect(handoverRespCard).toHaveAttribute("data-card-tone", "brand");
  expect(within(handoverRespCard).getByText("交接决定")).toHaveAttribute("data-tone", "brand");
  expect(handoverRespCard.querySelector(".task-timeline-quote")).toHaveTextContent("小林：需要美术接手精修浪花动画");
  expect(within(handoverRespCard).getByText("同意转交给视觉设计继续。")).toBeVisible();

  const inputCard = items[4].querySelector(".task-timeline-card") as HTMLElement;
  expect(inputCard).toHaveAttribute("data-card-tone", "brand");
  expect(within(inputCard).getByText("补充要求")).toBeVisible();

  const reopenCard = items[5].querySelector(".task-timeline-card") as HTMLElement;
  expect(reopenCard).toHaveAttribute("data-card-tone", "brand");
  expect(within(reopenCard).getByText("继续工作")).toBeVisible();
});

it("严格按时间正序分组展示日期分割线，超过 30 条收敛活动时在顶部提供查看更早的活动", ({ onTestFinished }) => {
  vi.useFakeTimers({ toFake: ["Date"], now: new Date("2026-12-23T12:00:00Z") });
  onTestFinished(() => { vi.useRealTimers(); });
  const members = [
    { id: "a", name: "小林", status: "active" },
    { id: "b", name: "小陈", status: "active" },
  ] as Member[];
  const dated = taskActivity({
    ...task,
    activity: [
      event("created", "user", { at: "2025-12-22T08:05:00Z" }),
      event("input", "user", { body: "跨年早期要求", at: "2025-12-22T08:10:00Z" }),
      event("assigned", "a", { at: "2026-12-21T09:10:00Z" }),
      event("started", "a", { at: "2026-12-21T09:15:00Z" }),
      event("delegated", "a", { target: "b", body: "核对边界条件", at: "2026-12-22T10:20:00Z" }),
      event("assigned", "b", { at: "2026-12-22T10:25:00Z" }),
      event("failed", "b", { at: "2026-12-22T10:30:00Z", body: "脚本失败" }),
    ],
  });
  const view = render(<TaskTimeline context={{ members, request: vi.fn(), revision: 1 }} task={task} activity={dated} />);
  const headings = screen.getAllByRole("heading", { level: 5 });
  expect(headings.map(heading => heading.textContent)).toEqual(["2025/12/22", "12/21", "12/22"]);

  const rows = screen.getAllByRole("listitem");
  expect(rows.map(row => row.getAttribute("data-kind"))).toEqual(["input", "started", "delegated", "assigned", "failed"]);
  const times = screen.getAllByRole("button", { name: /^发生于 / });
  expect(times).toHaveLength(5);
  for (const button of times) {
    expect(button.querySelector("time")?.textContent).toMatch(/^\d{2}:\d{2}$/);
    expect(button).toHaveAttribute("data-tip-on-click");
    expect(button.getAttribute("data-tip")).toMatch(/\d{4}\/\d{2}\/\d{2}/);
  }
  view.unmount();

  const paged = taskActivity({
    ...task,
    activity: Array.from({ length: 37 }, (_, index) =>
      event("input", "user", { body: "补充 " + index, message: String(index), at: `2026-12-22T08:${String(index).padStart(2, "0")}:00Z` })),
  });
  render(<TaskTimeline context={{ members: [], request: vi.fn(), revision: 1 }} task={task} activity={paged} />);
  const initialRows = screen.getAllByRole("listitem");
  expect(initialRows).toHaveLength(30);
  expect(initialRows[0]).toHaveTextContent("补充 7");
  expect(initialRows.at(-1)).toHaveTextContent("补充 36");
  expect(screen.queryByText("补充 0")).toBeNull();
  const moreTop = screen.getByRole("button", { name: "查看更早的活动" });
  expect(moreTop.compareDocumentPosition(initialRows[0]) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

  fireEvent.click(moreTop);
  const allRows = screen.getAllByRole("listitem");
  expect(allRows).toHaveLength(37);
  expect(allRows[0]).toHaveTextContent("补充 0");
  expect(allRows.at(-1)).toHaveTextContent("补充 36");
  expect(screen.queryByRole("button", { name: "查看更早的活动" })).toBeNull();
});

it("卡片内成员资料弹窗、报告展开收起与交接流转及参与成员状态保持准确", () => {
  const members = [
    { id: "a", name: "小林", status: "active" },
    { id: "b", name: "小陈", status: "left" },
  ] as Member[];
  const context = { members, request: vi.fn(), revision: 1, onMessageJump: vi.fn() };
  const work = { revision: 1, readOnly: false, onHistory: vi.fn(), onRun: vi.fn(), onUsage: vi.fn(),
    onQuestion: vi.fn(), onMention: vi.fn(), onTask: vi.fn() };
  const activity = taskActivity({
    ...task,
    assignee_member_id: "b",
    activity: [
      event("created", "user"),
      event("assigned", "a"),
      event("started", "a"),
      event("question", "a", { body: "允许共享吗？", message: "question" }),
      event("answer", "user", { body: "可以" }),
      event("failed", "b", { run: "test", body: "第一行\n第二行\n第三行" }),
      event("delivered", "b", { run: "rep-1", body: "登录验证通过" }),
      event("succeeded", "b", { run: "rep-1", body: "登录验证通过" }),
      event("assigned", "b"),
      event("succeeded", "a", { run: "disc-1", body: "已同步接口字段说明" }),
      event("tool", "b", { body: "工具参数" }),
    ],
  });
  const current = { ...task, assignee_member_id: "b" };
  render(<MemberWork value={work}>
    <TaskParticipants context={context} task={current} activity={activity} />
    <TaskTimeline context={context} task={current} activity={activity} />
  </MemberWork>);

  fireEvent.click(within(screen.getByRole("group", { name: "参与成员" })).getByRole("button", { name: "查看参与成员，共 2 人" }));
  const popover = screen.getByRole("dialog", { name: "参与成员" });
  expect(within(popover).getByText("小林").closest("button")?.querySelector(".status-mark")).toHaveAttribute("data-state", "transferred");
  fireEvent.click(within(popover).getByText("小陈"));
  expect(screen.getByRole("menu", { name: "小陈" })).toBeVisible();
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
  fireEvent.keyDown(popover, { key: "Escape" });

  const region = within(screen.getByRole("region", { name: "任务活动" }));
  expect(region.queryByText("工具参数")).toBeNull();
  expect(region.getAllByText("登录验证通过")).toHaveLength(1);
  expect(region.getByText("已同步接口字段说明")).toBeVisible();
  expect(region.getByText("阶段产出")).toBeVisible();
  expect(region.getByText(/负责人交接/)).toHaveTextContent(/小林.*→.*小陈/);

  const questionCard = region.getByText("待确认").closest(".task-timeline-card") as HTMLElement;
  expect(within(questionCard).getByText("允许共享吗？")).toBeVisible();
  fireEvent.click(within(questionCard).getByRole("button", { name: "查看成员 小林" }));
  expect(screen.getByRole("menu", { name: "小林" })).toBeVisible();
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });

  const answerCard = region.getByText("你的答复").closest(".task-timeline-card") as HTMLElement;
  expect(answerCard.querySelector(".task-timeline-quote")).toHaveTextContent("小林：允许共享吗？");

  const reportBody = region.getByText("登录验证通过");
  expect(reportBody).toHaveAttribute("data-clamped", "true");
  const reportBtn = region.getByRole("button", { name: "查看报告" });
  fireEvent.click(reportBtn);
  expect(reportBody).toHaveAttribute("data-clamped", "false");
  const reportCard = reportBody.closest(".task-timeline-card") as HTMLElement;
  expect(within(reportCard).getByRole("button", { name: "收起" })).toHaveAccessibleDescription(/小陈.*已回报/);
  fireEvent.click(within(reportCard).getByRole("button", { name: "查看记录" }));
  expect(work.onRun).toHaveBeenCalledWith(members[1], "rep-1", "timeline", task.id);

  const failBody = region.getByText(/第一行/);
  expect(failBody).toHaveAttribute("data-clamped", "true");
  const expandBtn = region.getByRole("button", { name: "展开全文", expanded: false });
  fireEvent.click(expandBtn);
  expect(failBody).toHaveAttribute("data-clamped", "false");
  expect(expandBtn).toHaveTextContent("收起");
  fireEvent.click(region.getByRole("button", { name: "查看失败详情" }));
  expect(work.onRun).toHaveBeenCalledWith(members[1], "test", "timeline", task.id);
});

it("重名成员在委派与缺人卡片中可区分展示，仅含头部冗余事件时不渲染时间轴", () => {
  const members = [
    { id: "a", name: "林", role: "审校", status: "active" },
    { id: "b", name: "林", role: "校对", status: "left" },
  ] as Member[];
  const activity = taskActivity({
    ...task,
    activity: [
      event("delegated", "a", { target: "b", body: "请核对" }),
      event("not_started", "gone", { run: "old", body: "权限不足" }),
    ],
  });
  const view = render(<TaskTimeline context={{ members, request: vi.fn(), revision: 1 }} task={task} activity={activity} />);
  expect(screen.getByRole("button", { name: "查看成员 林 审校" })).toHaveTextContent("林 审校");
  expect(screen.getByRole("button", { name: "查看成员 林 校对" })).toHaveTextContent("林 校对");
  expect(screen.getByText("请核对")).toBeVisible();
  const missingCard = screen.getByText("未能启动").closest(".task-timeline-card") as HTMLElement;
  expect(missingCard).toHaveTextContent("成员不可见");
  expect(missingCard.querySelector(".avatar-art")).toBeTruthy();
  expect(screen.queryByText("查看失败详情")).toBeNull();

  const headerOnly = taskActivity({
    ...task,
    activity: [event("created", "user"), event("assigned", "a")],
  });
  view.rerender(<TaskTimeline context={{ members, request: vi.fn(), revision: 1 }} task={task} activity={headerOnly} />);
  expect(screen.queryByRole("region", { name: "任务活动" })).toBeNull();
});

it("最终产出后的完成收敛为轻量触发行，无前序交付的完成渲染为成功卡片", () => {
  const withDelivery = buildTimelineEntries(taskActivity({
    ...task,
    activity: [
      event("delivery", "a", { body: "已合并 PR 并通过回归" }),
      event("completed"),
      event("task_reopened", "user", { body: "补充移动端适配" }),
      event("completed"),
    ],
  }).rows);
  expect(withDelivery.map(entry => [entry.kind, entry.sourceKind])).toEqual([
    ["card", "delivery"],
    ["trigger", "completed"],
    ["card", "task_reopened"],
    ["card", "completed"],
  ]);
  expect(withDelivery[1]).toMatchObject({ kind: "trigger", actionLabel: "任务已完成", tone: "success" });
  expect(withDelivery[3]).toMatchObject({ kind: "card", badge: "已完成", title: "任务已完成", tone: "success" });
});

it("成功退出不覆盖已交付，其他参与者不可见时保留其流转状态", () => {
  const activity = taskActivity({ ...task, activity: [
    event("delegated", "a", { target: "former" }), event("delivery", "a"), event("succeeded", "a"),
  ] });
  const members = [{ id: "a", name: "小林", status: "active" }] as Member[];
  render(<TaskParticipants task={task} activity={activity} context={{ members, request: vi.fn(), revision: 1 }} />);
  fireEvent.click(screen.getByRole("button", { name: "查看参与成员，共 2 人" }));
  const popover = within(screen.getByRole("dialog", { name: "参与成员" }));
  expect(popover.getByRole("button", { name: "负责人 小林 已交付" })).toBeVisible();
  expect(popover.getByText("协作成员 成员不可见 待执行")).toBeVisible();
  expect(popover.getAllByRole("button", { name: /^(负责人|协作成员)/ })).toHaveLength(1);
});
