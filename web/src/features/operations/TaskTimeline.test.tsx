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
  expect(events.queryByText("登录验证通过")).toBeNull();
  expect(events.queryByRole("button", { name: "查看本次执行" })).toBeNull();
  expect(screen.queryByText("工具参数")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "查看报告" }));
  const report = screen.getByText("登录验证通过").closest("li")!;
  expect(report.querySelector("time")).toHaveTextContent(/2026\/12\/18 .*:00:00/);
  expect(report.querySelectorAll("time")).toHaveLength(1);
  expect(screen.queryByText(/报告正文/)).toBeNull();
  expect(within(report).getByRole("button", { name: "收起" })).toHaveAccessibleDescription(/小陈.*交回了报告/);
  fireEvent.click(screen.getByRole("button", { name: "查看失败详情" }));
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
  expect(screen.getAllByText("未授权")).toHaveLength(1);
  const report = screen.getByRole("button", { name: "查看报告" });
  fireEvent.click(report);
  expect(screen.getAllByText("未授权")).toHaveLength(2);
  expect(screen.queryByText("查看本次执行")).toBeNull();
  const plain = screen.getByRole("button", { name: "展开全文", expanded: false });
  fireEvent.click(screen.getByRole("button", { name: "查看失败详情" }));
  expect(work.onRun).toHaveBeenCalledExactlyOnceWith(members[0], "run", "timeline");
  fireEvent.click(plain);
  expect(screen.getByText(/第一行/).textContent).toBe("第一行\n第二行");
  fireEvent.click(report);
  expect(plain).toHaveAttribute("aria-expanded", "true");
  expect(screen.getAllByRole("button", { name: /^发生于/ })).toHaveLength(3);
});

it("长任务先显示最近三十项，展开早期活动时保留当前状态", () => {
  const context = { members: [], request: vi.fn(), revision: 1 };
  const activity = taskActivity({ ...task, activity: Array.from({ length: 37 }, (_, index) =>
    event("input", "user", { body: "补充 " + index, message: String(index) })) });
  render(<TaskTimeline context={context} task={task} activity={activity} />);
  expect(screen.getAllByRole("listitem")).toHaveLength(30);
  expect(screen.queryByText("补充 0")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "查看更早的活动" }));
  const rows = screen.getAllByRole("listitem");
  expect(rows[0]).toHaveTextContent("补充 0");
  expect(rows.at(-1)).toHaveTextContent("补充 36");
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

it("执行中的负责人显示任务环，同一成员的历史头像保持静止", () => {
  const members = [{ id: "a", name: "小林", status: "active" }] as Member[];
  const context = { members, request: vi.fn(), revision: 1 };
  const activity = taskActivity({ ...task, activity: [event("started", "a")] });
  render(<>
    <TaskParticipants context={context} task={task} activity={activity} />
    <TaskTimeline context={context} task={task} activity={activity} />
  </>);
  fireEvent.click(screen.getByRole("button", { name: "查看参与成员，共 1 人" }));
  const owner = within(screen.getByRole("dialog", { name: "参与成员" })).getByRole("button", { name: "负责人 小林 · 执行中" });
  expect(owner.querySelector(".status-mark[data-state=running] circle")).toHaveAttribute("stroke-dasharray");
  const history = screen.getByRole("region", { name: "任务活动" });
  const portrait = history.querySelector(".avatar-art");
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
