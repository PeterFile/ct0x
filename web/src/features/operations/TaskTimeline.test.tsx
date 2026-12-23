import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { Member, TaskDetails, TaskEvent } from "../../api/types";
import { MemberWork } from "../members/MemberWork";
import { taskActivity, TaskParticipants, TaskTimeline } from "./TaskTimeline";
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

it("成员就地打开资料，报告按需展开，常规事件不提供跳转", () => {
  const members = [{ id: "a", name: "小林", status: "active" }, { id: "b", name: "小陈", status: "left" }] as Member[];
  const context = { members, request: vi.fn(), revision: 1, onMessageJump: vi.fn() };
  const work = { revision: 1, readOnly: false, onHistory: vi.fn(), onRun: vi.fn(), onRuns: vi.fn(),
    onQuestion: vi.fn(), onMention: vi.fn(), onTask: vi.fn() };
  const activity = taskActivity({ ...task, activity: [
    event("created", "user"), event("question", "a", { body: "允许共享吗？", message: "question" }),
    event("answer", "user", { body: "可以" }), event("failed", "b", { run: "test" }),
    event("delivered", "b", { body: "登录验证通过" }), event("tool", "b", { body: "工具参数" }),
  ] });
  render(<MemberWork value={work}>
    <TaskParticipants context={context} task={task} activity={activity} />
    <TaskTimeline context={context} task={task} activity={activity} />
  </MemberWork>);
  fireEvent.click(within(screen.getByRole("group", { name: "参与成员" })).getByRole("button", { name: "查看参与成员，共 2 人" }));
  const participantsPopover = screen.getByRole("dialog", { name: "参与成员" });
  fireEvent.click(within(participantsPopover).getByText("小陈"));
  expect(screen.getByRole("menu", { name: "小陈" })).toBeVisible();
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
  fireEvent.keyDown(participantsPopover, { key: "Escape" });
  const events = within(screen.getByRole("region", { name: "任务活动" }));
  fireEvent.click(events.getByText("小林"));
  expect(screen.getByRole("menu", { name: "小林" })).toBeVisible();
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
  expect(work.onHistory).not.toHaveBeenCalled();
  const preview = events.getByText("登录验证通过");
  expect(preview).toHaveClass("task-event-preview");
  expect(preview).toHaveAttribute("data-expanded", "false");
  const reportBtn = screen.getByRole("button", { name: "查看报告" });
  expect(reportBtn).toHaveClass("task-event-action");
  expect(preview.compareDocumentPosition(reportBtn) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  expect(events.queryByRole("button", { name: "查看本次执行" })).toBeNull();
  expect(screen.queryByText("工具参数")).toBeNull();
  fireEvent.click(reportBtn);
  const fullBody = screen.getByText("登录验证通过");
  expect(fullBody).toHaveClass("task-event-full");
  expect(fullBody).toHaveAttribute("data-expanded", "true");
  const report = fullBody.closest("li")!;
  expect(report.querySelector("time")).toHaveTextContent(/2026\/12\/18 .*:00:00/);
  expect(report.querySelectorAll("time")).toHaveLength(1);
  expect(screen.queryByText(/报告正文/)).toBeNull();
  expect(within(report).getByRole("button", { name: "收起" })).toHaveAccessibleDescription(/小陈.*交回了报告/);
  const failedBtn = screen.getByRole("button", { name: "查看失败详情" });
  expect(failedBtn).toHaveClass("task-event-action");
  fireEvent.click(failedBtn);
  expect(work.onRun).toHaveBeenCalledWith(members[1], "test", "timeline");
  expect(events.queryByRole("button", { name: "查看原文" })).toBeNull();
});

it("头像和姓名共用一个操作，重名的委派双方与缺人记录分别展示", () => {
  const members = [
    { id: "a", name: "林", role: "审校", status: "active" },
    { id: "b", name: "林", role: "校对", status: "left" },
  ] as Member[];
  const activity = taskActivity({ ...task, activity: [
    event("delegated", "a", { target: "b", body: "请核对" }),
    event("not_started", "gone", { run: "old", body: "权限不足" }),
  ] });
  render(<TaskTimeline context={{ members, request: vi.fn(), revision: 1 }} task={task} activity={activity} />);
  const sender = screen.getByRole("button", { name: "查看成员 林 · 审校" });
  expect(sender.querySelector(".avatar-art")).toBeTruthy();
  expect(sender).toHaveTextContent("林 · 审校");
  expect(screen.getByRole("button", { name: "查看成员 林 · 校对" })).toHaveTextContent("林 · 校对");
  expect(screen.getAllByRole("button", { name: /^查看成员/ })).toHaveLength(2);
  expect(screen.getByText("请核对")).toBeVisible();
  expect(screen.getByText("未能启动").closest("li")).toHaveTextContent("成员不可见");
  expect(screen.queryByText("查看失败详情")).toBeNull();
});

it("同一刻的阻碍与结果分别保留原文、展开状态和时间，失败无需先展开", () => {
  const members = [{ id: "a", name: "小林", status: "active" }] as Member[];
  const activity = taskActivity({ ...task, activity: [
    event("blocked", "a", { body: "未授权" }), event("outcome_blocked", "a", { body: "未授权" }),
    event("failed", "a", { body: "第一行\n第二行", run: "run" }),
  ] });
  const work = { revision: 1, readOnly: false, onHistory: vi.fn(), onRun: vi.fn(), onRuns: vi.fn(),
    onQuestion: vi.fn(), onMention: vi.fn(), onTask: vi.fn() };
  render(<MemberWork value={work}>
    <TaskTimeline context={{ members, request: vi.fn(), revision: 1 }} task={task} activity={activity} />
  </MemberWork>);
  expect(screen.getAllByText("报告了阻碍")).toHaveLength(2);
  const blockedBodies = screen.getAllByText("未授权");
  expect(blockedBodies).toHaveLength(2);
  expect(blockedBodies.some(el => el.classList.contains("task-event-preview") && el.getAttribute("data-expanded") === "false")).toBe(true);
  expect(blockedBodies.some(el => el.classList.contains("task-event-full") && !el.hasAttribute("data-expanded"))).toBe(true);
  const report = screen.getByRole("button", { name: "查看报告" });
  fireEvent.click(report);
  expect(screen.getAllByText("未授权").every(el => el.classList.contains("task-event-full"))).toBe(true);
  expect(screen.queryByText("查看本次执行")).toBeNull();
  const plainPreview = screen.getByText(/第一行/);
  expect(plainPreview).toHaveClass("task-event-preview");
  expect(plainPreview).toHaveAttribute("data-expanded", "false");
  const plain = screen.getByRole("button", { name: "展开全文", expanded: false });
  expect(plain).toHaveClass("task-event-action");
  expect(plainPreview.compareDocumentPosition(plain) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "查看失败详情" }));
  expect(work.onRun).toHaveBeenCalledExactlyOnceWith(members[0], "run", "timeline");
  fireEvent.click(plain);
  const expandedPlain = screen.getByText(/第一行/);
  expect(expandedPlain).toHaveClass("task-event-full");
  expect(expandedPlain).toHaveAttribute("data-expanded", "true");
  expect(expandedPlain.textContent).toBe("第一行\n第二行");
  fireEvent.click(report);
  expect(plain).toHaveAttribute("aria-expanded", "true");
  expect(screen.getAllByRole("button", { name: /^发生于/ })).toHaveLength(3);
});

it("长任务默认倒序展示最近三十项，支持切换正序并按方向加载更早活动", () => {
  const context = { members: [], request: vi.fn(), revision: 1 };
  const activity = taskActivity({ ...task, activity: Array.from({ length: 37 }, (_, index) =>
    event("input", "user", { body: "补充 " + index, message: String(index) })) });
  render(<TaskTimeline context={context} task={task} activity={activity} />);
  const initialRows = screen.getAllByRole("listitem");
  expect(initialRows).toHaveLength(30);
  expect(initialRows[0]).toHaveTextContent("补充 36");
  expect(initialRows.at(-1)).toHaveTextContent("补充 7");
  expect(screen.queryByText("补充 0")).toBeNull();
  const moreDesc = screen.getByRole("button", { name: "查看更早的活动" });
  expect(initialRows.at(-1)!.compareDocumentPosition(moreDesc) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

  const sortBtn = screen.getByRole("button", { name: /最新优先/ });
  expect(sortBtn).toHaveTextContent("最新优先");
  fireEvent.click(sortBtn);
  expect(sortBtn).toHaveTextContent("最早优先");
  const ascRows = screen.getAllByRole("listitem");
  expect(ascRows[0]).toHaveTextContent("补充 7");
  expect(ascRows.at(-1)).toHaveTextContent("补充 36");
  const moreAsc = screen.getByRole("button", { name: "查看更早的活动" });
  expect(moreAsc.compareDocumentPosition(ascRows[0]) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

  fireEvent.click(moreAsc);
  const allAsc = screen.getAllByRole("listitem");
  expect(allAsc).toHaveLength(37);
  expect(allAsc[0]).toHaveTextContent("补充 0");
  expect(allAsc.at(-1)).toHaveTextContent("补充 36");

  fireEvent.click(sortBtn);
  const allDesc = screen.getAllByRole("listitem");
  expect(allDesc[0]).toHaveTextContent("补充 36");
  expect(allDesc.at(-1)).toHaveTextContent("补充 0");
});

it("发起或回复交接不改变负责人，收到新分派后才标记交接", () => {
  const activity = [event("assigned", "a"), event("handover_request", "user"), event("handover_response", "user")];
  const pending = taskActivity({ ...task, activity });
  expect(pending.rows.map(row => row.kind)).toEqual(["assigned", "handover_request", "handover_response"]);
  expect(pending.members.get("a")).toBe("已接手");
  const accepted = taskActivity({ ...task, assignee_member_id: "b", activity: [
    ...activity, event("assigned", "b"), event("succeeded", "a"),
  ] });
  expect(accepted.members.get("a")).toBe("已交接");
  expect(accepted.rows.at(-1)?.previous).toBe("a");
  const members = [{ id: "a", name: "小林", status: "active" }, { id: "b", name: "小陈", status: "left" }] as Member[];
  const context = { members, request: vi.fn(), revision: 1 };
  const current = { ...task, assignee_member_id: "b" };
  render(<>
    <TaskParticipants context={context} task={current} activity={accepted} />
    <TaskTimeline context={context} task={current} activity={accepted} />
  </>);
  const people = within(screen.getByRole("group", { name: "参与成员" }));
  fireEvent.click(people.getByRole("button", { name: "查看参与成员，共 2 人" }));
  const popover = within(screen.getByRole("dialog", { name: "参与成员" }));
  expect(popover.getByText("小林").closest("button")?.querySelector(".status-mark")).toHaveAttribute("data-state", "transferred");
  expect(screen.getByText(/负责人交接/)).toHaveTextContent(/小林.*→.*小陈/);
  expect(screen.getAllByText(/交接请求/)).toHaveLength(2);
});

it("执行中的负责人显示任务环，历史关键节点头像保持静止且常规启动弱化为圆点", () => {
  const members = [{ id: "a", name: "小林", status: "active" }] as Member[];
  const context = { members, request: vi.fn(), revision: 1 };
  const activity = taskActivity({ ...task, activity: [
    event("started", "a"),
    event("question", "a", { body: "需要确认细节" }),
  ] });
  render(<>
    <TaskParticipants context={context} task={task} activity={activity} />
    <TaskTimeline context={context} task={task} activity={activity} />
  </>);
  fireEvent.click(screen.getByRole("button", { name: "查看参与成员，共 1 人" }));
  const owner = within(screen.getByRole("dialog", { name: "参与成员" })).getByRole("button", { name: "负责人 小林 · 执行中" });
  expect(owner.querySelector(".status-mark[data-state=running] circle")).toHaveAttribute("stroke-dasharray");
  const history = screen.getByRole("region", { name: "任务活动" });
  const startedRow = within(history).getByText("开始执行").closest("li")!;
  expect(startedRow).toHaveAttribute("data-weight", "process");
  expect(startedRow.querySelector(".task-event-dot")).toBeTruthy();
  expect(startedRow.querySelector(".avatar-art")).toBeNull();
  const questionRow = within(history).getByText("提出了问题").closest("li")!;
  expect(questionRow).toHaveAttribute("data-weight", "key");
  const portrait = questionRow.querySelector(".avatar-art");
  expect(portrait).toHaveAttribute("data-shape", owner.querySelector(".avatar-art")!.getAttribute("data-shape"));
  expect(portrait).not.toHaveAttribute("data-mood");
  expect(history.querySelector(".status-mark")).toBeNull();
});

it("成功退出不覆盖已交付，其他参与者不可见时保留其流转状态", () => {
  const activity = taskActivity({ ...task, activity: [
    event("delegated", "a", { target: "former" }), event("delivery", "a"), event("succeeded", "a"),
  ] });
  const members = [{ id: "a", name: "小林", status: "active" }] as Member[];
  render(<TaskParticipants task={task} activity={activity} context={{ members, request: vi.fn(), revision: 1 }} />);
  fireEvent.click(screen.getByRole("button", { name: "查看参与成员，共 2 人" }));
  const popover = within(screen.getByRole("dialog", { name: "参与成员" }));
  expect(popover.getByRole("button", { name: "负责人 小林 · 已交付" })).toBeVisible();
  expect(popover.getByText("协作成员 成员不可见 · 待执行")).toBeVisible();
  expect(popover.getAllByRole("button", { name: /^(负责人|协作成员)/ })).toHaveLength(1);
});

it("同分钟初始化事件自动折叠并支持展开收起，交接与跨分钟事件不被误折叠", () => {
  const members = [
    { id: "a", name: "负责人甲", status: "active" },
    { id: "b", name: "开发乙", status: "active" },
    { id: "c", name: "视觉丙", status: "active" },
  ] as Member[];
  const burstTime = "2026-12-22T08:46:10Z";
  const activity = taskActivity({
    ...task,
    activity: [
      event("created", "user", { at: burstTime }),
      event("assigned", "a", { at: "2026-12-22T08:46:12Z" }),
      event("started", "a", { at: "2026-12-22T08:46:15Z" }),
      event("delegated", "a", { target: "b", at: "2026-12-22T08:46:20Z" }),
      event("started", "b", { at: "2026-12-22T08:46:22Z" }),
      event("delegated", "a", { target: "c", at: "2026-12-22T08:46:25Z" }),
      event("started", "c", { at: "2026-12-22T08:46:28Z" }),
      event("delegated", "a", { target: "b", at: "2026-12-22T08:46:35Z" }),
      event("failed", "b", { at: "2026-12-22T08:50:00Z", body: "编译报错" }),
    ],
  });
  const view = render(<TaskTimeline context={{ members, request: vi.fn(), revision: 1 }} task={task} activity={activity} />);
  const rows = screen.getAllByRole("listitem");
  expect(rows).toHaveLength(2);
  expect(rows[0]).toHaveTextContent("编译报错");
  expect(rows[1]).toHaveTextContent("系统已完成初始化并委派 2 位成员");
  const toggle = screen.getByRole("button", { name: "展开 8 条" });
  expect(toggle).toHaveClass("task-event-action");
  expect(toggle).toHaveAttribute("aria-expanded", "false");

  fireEvent.click(toggle);
  expect(toggle).toHaveTextContent("收起 8 条");
  expect(toggle).toHaveAttribute("aria-expanded", "true");
  const expandedRows = screen.getAllByRole("listitem");
  expect(expandedRows).toHaveLength(10);
  expect(expandedRows[2]).toHaveAttribute("data-init-child", "true");
  expect(expandedRows[2]).toHaveTextContent("委派了");
  expect(expandedRows[9]).toHaveTextContent("创建了任务");

  fireEvent.click(screen.getByRole("button", { name: /最新优先/ }));
  const ascRows = screen.getAllByRole("listitem");
  expect(ascRows[1]).toHaveTextContent("创建了任务");
  expect(ascRows[8]).toHaveTextContent("委派了");
  expect(ascRows[9]).toHaveTextContent("编译报错");

  fireEvent.click(toggle);
  expect(screen.getAllByRole("listitem")).toHaveLength(2);
  view.unmount();

  const simpleInit = taskActivity({
    ...task,
    activity: [
      event("created", "user", { at: burstTime }),
      event("assigned", "a", { at: burstTime }),
      event("started", "a", { at: burstTime }),
      event("assigned", "b", { at: burstTime }),
    ],
  });
  render(<TaskTimeline context={{ members, request: vi.fn(), revision: 1 }} task={task} activity={simpleInit} />);
  const simpleRows = screen.getAllByRole("listitem");
  expect(simpleRows).toHaveLength(2);
  expect(simpleRows[0]).toHaveTextContent(/负责人交接.*负责人甲.*开发乙/);
  expect(simpleRows[1]).toHaveTextContent("已完成初始化并启动执行");
  expect(screen.getByRole("button", { name: "展开 3 条" })).toBeVisible();
});

it("筛选切换仅看关键节点时隐藏过程节点、保留委派与关键节点，无关键节点时显示提示", () => {
  const members = [
    { id: "a", name: "小林", status: "active" },
    { id: "b", name: "小陈", status: "active" },
  ] as Member[];
  const t = "2026-12-22T08:46:00Z";
  const activity = taskActivity({
    ...task,
    activity: [
      event("created", "user", { at: t }),
      event("assigned", "a", { at: t }),
      event("started", "a", { at: t }),
      event("delegated", "a", { target: "b", at: t }),
      event("progress", "b", { at: "2026-12-22T08:48:00Z", body: "进行到一半" }),
      event("unknown", "b", { at: "2026-12-22T08:50:00Z" }),
      event("failed", "a", { at: "2026-12-22T08:52:00Z", body: "依赖缺失" }),
    ],
  });
  const view = render(<TaskTimeline context={{ members, request: vi.fn(), revision: 1 }} task={task} activity={activity} />);
  const filterGroup = screen.getByRole("group", { name: "活动筛选" });
  const allBtn = within(filterGroup).getByRole("button", { name: "全部" });
  const keyBtn = within(filterGroup).getByRole("button", { name: "仅看关键节点" });
  expect(allBtn).toHaveAttribute("aria-pressed", "true");
  expect(keyBtn).toHaveAttribute("aria-pressed", "false");
  expect(keyBtn).toHaveTextContent("关键");

  fireEvent.click(keyBtn);
  expect(allBtn).toHaveAttribute("aria-pressed", "false");
  expect(keyBtn).toHaveAttribute("aria-pressed", "true");
  const keyRows = screen.getAllByRole("listitem");
  expect(keyRows).toHaveLength(3);
  expect(keyRows.map(row => row.getAttribute("data-kind"))).toEqual(["failed", "unknown", "delegated"]);
  expect(screen.queryByText("进行到一半")).toBeNull();
  expect(screen.queryByText(/初始化/)).toBeNull();
  view.unmount();

  const processOnly = taskActivity({
    ...task,
    activity: [event("created", "user", { at: t }), event("started", "a", { at: "2026-12-22T08:47:00Z" })],
  });
  render(<TaskTimeline context={{ members, request: vi.fn(), revision: 1 }} task={task} activity={processOnly} />);
  fireEvent.click(screen.getByRole("button", { name: "仅看关键节点" }));
  expect(screen.queryAllByRole("listitem")).toHaveLength(0);
  expect(screen.getByText("暂无关键节点，可切换查看全部活动")).toBeVisible();
});

it("按节点权重区分圆点与头像，按日期分组展示并去噪为仅时分", () => {
  const members = [
    { id: "a", name: "小林", status: "active" },
    { id: "b", name: "小陈", status: "active" },
  ] as Member[];
  const activity = taskActivity({
    ...task,
    activity: [
      event("created", "user", { at: "2025-12-22T08:05:00Z" }),
      event("assigned", "a", { at: "2026-12-21T09:10:00Z" }),
      event("started", "a", { at: "2026-12-21T09:15:00Z" }),
      event("delegated", "a", { target: "b", at: "2026-12-22T10:20:00Z" }),
      event("assigned", "b", { at: "2026-12-22T10:25:00Z" }),
      event("failed", "b", { at: "2026-12-22T10:30:00Z", body: "脚本失败" }),
    ],
  });
  render(<TaskTimeline context={{ members, request: vi.fn(), revision: 1 }} task={task} activity={activity} />);
  const headings = screen.getAllByRole("heading", { level: 5 });
  expect(headings.map(heading => heading.textContent)).toEqual(["12/22", "12/21", "2025/12/22"]);

  const assignedRow = screen.getByText("成为负责人").closest("li")!;
  expect(assignedRow).toHaveAttribute("data-weight", "process");
  expect(assignedRow.querySelector(".task-event-dot")).toBeTruthy();
  expect(assignedRow.querySelector(".avatar-art")).toBeNull();
  fireEvent.click(within(assignedRow).getByRole("button", { name: "查看成员 小林" }));
  expect(screen.getByRole("menu", { name: "小林" })).toBeVisible();
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });

  const handoverRow = screen.getByText(/负责人交接/).closest("li")!;
  expect(handoverRow).toHaveAttribute("data-weight", "key");
  expect(handoverRow.querySelector(".avatar-art")).toBeTruthy();

  const failedRow = screen.getByText("执行失败").closest("li")!;
  expect(failedRow).toHaveAttribute("data-weight", "key");
  expect(failedRow).toHaveAttribute("data-failed", "true");
  expect(failedRow.querySelector(".avatar-art")).toBeTruthy();

  const times = screen.getAllByRole("button", { name: /^发生于 / });
  expect(times).toHaveLength(6);
  for (const button of times) {
    expect(button.querySelector("time")?.textContent).toMatch(/^\d{2}:\d{2}$/);
    expect(button).toHaveAttribute("data-tip-on-click");
    expect(button.getAttribute("data-tip")).toMatch(/\d{4}\/\d{2}\/\d{2}/);
  }
});

it("待核对事件以时间轴内联卡片展示并去重独立提示，无待核对事件时展示独立提示卡片", () => {
  const members = [{ id: "a", name: "游戏开发", status: "active" }] as Member[];
  const work = { revision: 1, readOnly: false, onHistory: vi.fn(), onRun: vi.fn(), onRuns: vi.fn(),
    onQuestion: vi.fn(), onMention: vi.fn(), onTask: vi.fn() };
  const onOpenAttempts = vi.fn();
  const withUnknown = taskActivity({
    ...task,
    activity: [event("unknown", "a", { run: "run-9", at: "2026-12-22T09:00:00Z" })],
  });
  const view = render(
    <MemberWork value={work}>
      <TaskTimeline
        context={{ members, request: vi.fn(), revision: 1 }}
        task={task}
        activity={withUnknown}
        attemptWarning="有执行待核对"
        onOpenAttempts={onOpenAttempts}
        toolsOpen={false}
      />
    </MemberWork>,
  );
  const region = screen.getByRole("region", { name: "任务活动" });
  const cards = region.querySelectorAll(".task-timeline-card");
  expect(cards).toHaveLength(1);
  expect(region.querySelector(".task-timeline-notice")).toBeNull();
  const card = cards[0] as HTMLElement;
  expect(card).toHaveAttribute("data-card-tone", "warning");
  expect(card.closest("li")).toHaveAttribute("data-card", "review");
  expect(card.closest("li")?.querySelector(".avatar-art")).toBeTruthy();
  expect(within(card).getByText("待核对")).toHaveAttribute("data-tone", "warning");
  expect(within(card).getByText("执行结果尚未确认，请核对本轮执行记录。")).toBeVisible();
  const checkRunBtn = within(card).getByRole("button", { name: "核对本次执行" });
  const openAttemptsBtn = within(card).getByRole("button", { name: "查看执行记录" });
  expect(checkRunBtn).toHaveClass("task-event-action");
  expect(openAttemptsBtn).toHaveClass("task-event-action");
  fireEvent.click(checkRunBtn);
  expect(work.onRun).toHaveBeenCalledExactlyOnceWith(members[0], "run-9", "timeline");
  fireEvent.click(openAttemptsBtn);
  expect(onOpenAttempts).toHaveBeenCalledTimes(1);

  const emptyActivity = taskActivity({ ...task, activity: [] });
  view.rerender(
    <MemberWork value={work}>
      <TaskTimeline
        context={{ members, request: vi.fn(), revision: 1 }}
        task={task}
        activity={emptyActivity}
        attemptWarning="有执行待核对"
        onOpenAttempts={onOpenAttempts}
        toolsOpen={false}
      />
    </MemberWork>,
  );
  const notice = screen.getByRole("region", { name: "任务活动" }).querySelector(".task-timeline-notice") as HTMLElement;
  expect(notice).toBeTruthy();
  expect(notice).toHaveAttribute("data-card-tone", "warning");
  expect(within(notice).getByText("有执行待核对")).toBeVisible();
  expect(within(notice).getByText("待核对")).toHaveAttribute("data-tone", "warning");
  fireEvent.click(within(notice).getByRole("button", { name: "有执行待核对 · 查看执行记录" }));
  expect(onOpenAttempts).toHaveBeenCalledTimes(2);

  view.rerender(
    <MemberWork value={work}>
      <TaskTimeline
        context={{ members, request: vi.fn(), revision: 1 }}
        task={task}
        activity={emptyActivity}
        attemptWarning="有执行待核对"
        onOpenAttempts={onOpenAttempts}
        toolsOpen={true}
      />
    </MemberWork>,
  );
  expect(screen.queryByRole("region", { name: "任务活动" })).toBeNull();
});
