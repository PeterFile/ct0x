import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { MemberIdentities } from "../../Avatar";
import { useIconTips } from "../../ui/useIconTips";
import type { Member, TaskDetails, TaskEvent } from "../../api/types";
import { MemberWork } from "../members/MemberWork";
import { buildParticipants, TaskParticipants } from "./TaskParticipants";
import { taskActivity } from "./TaskTimeline";

const scope = { project_id: "p", channel_id: "c" };
const baseTask: TaskDetails = {
  ...scope,
  id: "t1",
  title: "核对共享权限",
  status: "running",
  assignee_member_id: "m1",
  created_at: "2026-12-18T01:00:00Z",
  revision: 1,
  impacts: [],
  startable: false,
};

const event = (kind: string, actor?: string, fields?: Partial<TaskEvent>): TaskEvent =>
  ({ at: baseTask.created_at, kind, actor, ...fields });

function makeMembers(count: number): Member[] {
  return Array.from({ length: count }, (_, index) => ({
    ...scope,
    id: `m${index + 1}`,
    name: `成员${index + 1}`,
    status: "active",
    join_kind: "manual",
    created_at: baseTask.created_at,
  }));
}

function makeWork() {
  return {
    revision: 1,
    readOnly: false,
    onHistory: vi.fn(),
    onRun: vi.fn(),
    onRuns: vi.fn(),
    onQuestion: vi.fn(),
    onMention: vi.fn(),
    onTask: vi.fn(),
  };
}

it("参与者头像首次等待后立即切换姓名，打开成员列表后不再显示悬停提示", () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  function Participants() {
    useIconTips();
    const context = { members: makeMembers(2), request: vi.fn(), revision: 1 };
    const activity = taskActivity({ ...baseTask, activity: [event("delegated", "m1", { target: "m2" }), event("started", "m2")] });
    return <TaskParticipants task={baseTask} activity={activity} context={context} />;
  }
  render(<Participants />);
  const trigger = screen.getByRole("button", { name: "查看参与成员，共 2 人" });
  const [owner, member] = trigger.querySelectorAll(".participant-stack-avatar");
  fireEvent.pointerOver(owner);
  vi.advanceTimersByTime(299);
  expect(screen.queryByRole("tooltip")).toBeNull();
  vi.advanceTimersByTime(1);
  expect(screen.getByRole("tooltip")).toHaveTextContent("成员1");
  fireEvent.pointerOut(owner, { relatedTarget: member });
  fireEvent.pointerOver(member);
  expect(screen.getByRole("tooltip")).toHaveTextContent("成员2");
  fireEvent.pointerDown(member);
  fireEvent.click(member);
  fireEvent.pointerOver(owner);
  vi.advanceTimersByTime(500);
  expect(screen.getByRole("dialog", { name: "参与成员" })).toBeInTheDocument();
  expect(screen.queryByRole("tooltip")).toBeNull();
});

it("无参与成员时不渲染任何内容", () => {
  const task: TaskDetails = { ...baseTask, assignee_member_id: undefined, activity: [] };
  const activity = taskActivity(task);
  const { container } = render(
    <TaskParticipants task={task} activity={activity} context={{ members: [], request: vi.fn(), revision: 1 }} />,
  );
  expect(container).toBeEmptyDOMElement();
});

it("将当前负责人排在首位并保留其余协作成员的活动顺序", () => {
  const members = makeMembers(3);
  const context = { members, request: vi.fn(), revision: 1 };
  const activity = {
    members: new Map([
      ["m2", "执行中"],
      ["m3", "已回报"],
      ["m1", "待核对"],
    ]),
    rows: [],
    ownerRun: undefined,
  };
  const entries = buildParticipants(activity, context, baseTask);
  expect(entries.map(entry => [entry.id, entry.role, entry.status, entry.mark])).toEqual([
    ["m1", "负责人", "待核对", "awaiting_review"],
    ["m2", "协作成员", "执行中", "running"],
    ["m3", "协作成员", "已回报", "completed"],
  ]);
});

it("2-4 名参与成员仅内联展示重叠头像且无文字或溢出角标，点击打开完整浮层", () => {
  const members = makeMembers(3);
  const context = { members, request: vi.fn(), revision: 1 };
  const activity = taskActivity({
    ...baseTask,
    activity: [
      event("delegated", "m1", { target: "m2" }),
      event("started", "m2"),
      event("delegated", "m1", { target: "m3" }),
      event("failed", "m3"),
    ],
  });

  render(<TaskParticipants task={baseTask} activity={activity} context={context} />);

  const group = screen.getByRole("group", { name: "参与成员" });
  const trigger = within(group).getByRole("button", { name: "查看参与成员，共 3 人" });
  expect(trigger).toHaveAttribute("aria-haspopup", "dialog");
  expect(trigger).toHaveAttribute("aria-expanded", "false");
  expect(trigger.querySelectorAll(".participant-stack-avatar")).toHaveLength(3);
  expect(trigger.querySelector(".participant-stack-overflow")).toBeNull();
  expect(group).not.toHaveTextContent(/成员1|成员2|成员3|负责人|协作成员|执行中|执行失败/);
  expect(screen.queryByRole("dialog", { name: "参与成员" })).toBeNull();

  fireEvent.click(trigger);
  expect(trigger).toHaveAttribute("aria-expanded", "true");

  const popover = screen.getByRole("dialog", { name: "参与成员" });
  expect(popover.parentElement).toBe(document.body);
  expect(within(popover).getByText("参与成员")).toBeVisible();
  expect(within(popover).getByText("3")).toBeVisible();

  const ownerRow = within(popover).getByRole("button", { name: "负责人 成员1" });
  expect(ownerRow).toHaveTextContent("成员1");
  expect(ownerRow).toHaveTextContent("负责人");
  expect(ownerRow.querySelector(".participant-popover-status")).toBeNull();

  const runningRow = within(popover).getByRole("button", { name: "协作成员 成员2 执行中" });
  expect(runningRow).toHaveTextContent("执行中");
  expect(runningRow.querySelector(".status-mark")).toHaveAttribute("data-state", "running");

  const failedRow = within(popover).getByRole("button", { name: "协作成员 成员3 执行失败" });
  expect(failedRow).toHaveTextContent("执行失败");
  expect(failedRow.querySelector(".status-mark")).toHaveAttribute("data-state", "failed");
});

it("6 名参与成员仅显示 4 个叠放头像与 +2 溢出角标，浮层展示全部成员及不可见成员", () => {
  const members = makeMembers(5);
  const context = { members, request: vi.fn(), revision: 1 };
  const activity = taskActivity({
    ...baseTask,
    activity: [
      event("started", "m1"),
      event("delegated", "m1", { target: "gone" }),
      event("delegated", "m1", { target: "m2" }),
      event("delivered", "m2"),
      event("delegated", "m1", { target: "m3" }),
      event("blocked", "m3"),
      event("delegated", "m1", { target: "m4" }),
      event("unknown", "m4"),
      event("delegated", "m1", { target: "m5" }),
      event("aborted", "m5"),
    ],
  });

  render(<TaskParticipants task={baseTask} activity={activity} context={context} />);

  const trigger = screen.getByRole("button", { name: "查看参与成员，共 6 人" });
  const avatars = trigger.querySelectorAll(".participant-stack-avatar");
  expect(avatars).toHaveLength(4);
  expect(avatars[0].querySelector(".avatar-art")).toHaveAttribute("width", "32");
  expect(avatars[0].querySelector(".avatar-art")).toHaveAttribute("height", "32");
  expect(avatars[0].querySelector(".avatar-art")).toHaveAttribute("data-mood", "working");
  expect(avatars[1]).toHaveClass("participant-stack-avatar-missing");
  expect(avatars[1].querySelector(".avatar-art")).toBeTruthy();
  expect(avatars[1].querySelector(".avatar-art")).not.toHaveAttribute("data-mood");
  const overflow = trigger.querySelector(".participant-stack-overflow");
  expect(overflow).toHaveTextContent("+2");

  fireEvent.click(trigger);
  const popover = screen.getByRole("dialog", { name: "参与成员" });
  expect(within(popover).getByText("6")).toBeVisible();
  expect(within(popover).getAllByRole("listitem")).toHaveLength(6);
  expect(within(popover).getByRole("button", { name: "负责人 成员1 执行中" })).toBeVisible();
  expect(within(popover).getByText("协作成员 成员不可见 待执行")).toBeVisible();
  expect(within(popover).getByRole("button", { name: "协作成员 成员2 已回报" })).toBeVisible();
  expect(within(popover).getByRole("button", { name: "协作成员 成员3 受阻" })).toBeVisible();
  expect(within(popover).getByRole("button", { name: "协作成员 成员4 待核对" })).toBeVisible();
  expect(within(popover).getByRole("button", { name: "协作成员 成员5 已终止" })).toBeVisible();
});

it("支持 Esc、关闭按钮与外部点按关闭并恢复焦点，点击成员打开资料菜单不提前关闭浮层", async () => {
  const members = makeMembers(2);
  const context = { members, request: vi.fn(), revision: 1 };
  const activity = taskActivity({
    ...baseTask,
    activity: [event("started", "m1"), event("delegated", "m1", { target: "m2" })],
  });

  render(
    <MemberWork value={makeWork()}>
      <div>
        <button type="button">外部控件</button>
        <TaskParticipants task={baseTask} activity={activity} context={context} />
      </div>
    </MemberWork>,
  );

  const trigger = screen.getByRole("button", { name: "查看参与成员，共 2 人" });
  fireEvent.click(trigger);
  const popover = screen.getByRole("dialog", { name: "参与成员" });

  await waitFor(() => expect(popover).toHaveFocus());
  expect(trigger).toHaveAttribute("aria-controls", popover.id);
  fireEvent.click(within(popover).getByRole("button", { name: "协作成员 成员2 待执行" }));
  const memberMenu = screen.getByRole("menu", { name: "成员2" });
  expect(memberMenu).toBeVisible();
  expect(screen.getByRole("dialog", { name: "参与成员" })).toBeVisible();

  fireEvent.pointerDown(memberMenu);
  expect(screen.getByRole("dialog", { name: "参与成员" })).toBeVisible();

  fireEvent.keyDown(memberMenu, { key: "Escape" });
  expect(screen.queryByRole("menu", { name: "成员2" })).toBeNull();
  expect(screen.getByRole("dialog", { name: "参与成员" })).toBeVisible();

  fireEvent.keyDown(popover, { key: "Escape", isComposing: true });
  expect(screen.getByRole("dialog", { name: "参与成员" })).toBeVisible();

  fireEvent.keyDown(popover, { key: "Escape" });
  expect(trigger).toHaveAttribute("aria-expanded", "false");
  await waitFor(() => {
    expect(popover).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
  });

  fireEvent.click(trigger);
  fireEvent.click(screen.getByRole("button", { name: "关闭参与成员列表" }));
  expect(trigger).toHaveAttribute("aria-expanded", "false");
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "参与成员" })).toBeNull());
  await waitFor(() => expect(trigger).toHaveFocus());

  fireEvent.click(trigger);
  await waitFor(() => expect(screen.getByRole("dialog", { name: "参与成员" })).toBeVisible());
  fireEvent.pointerDown(screen.getByRole("button", { name: "外部控件" }));
  expect(trigger).toHaveAttribute("aria-expanded", "false");
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "参与成员" })).toBeNull());
});

it("浮层按触发按钮位置定位并限制在视口内，缩放、外部滚动和切换任务时同步更新", async () => {
  const members = makeMembers(2);
  const context = { members, request: vi.fn(), revision: 1 };
  const activity = taskActivity({
    ...baseTask,
    activity: [event("started", "m1"), event("delegated", "m1", { target: "m2" })],
  });

  const originalWidth = window.innerWidth;
  const originalHeight = window.innerHeight;
  Object.defineProperty(window, "innerWidth", { value: 400, configurable: true });
  Object.defineProperty(window, "innerHeight", { value: 300, configurable: true });

  try {
    const { rerender } = render(<TaskParticipants task={baseTask} activity={activity} context={context} />);
    const trigger = screen.getByRole("button", { name: "查看参与成员，共 2 人" });
    let triggerRect = new DOMRect(300, 40, 80, 30);
    vi.spyOn(trigger, "getBoundingClientRect").mockImplementation(() => triggerRect);

    fireEvent.click(trigger);
    const popover = screen.getByRole("dialog", { name: "参与成员" });
    vi.spyOn(popover, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, 240, 120));

    fireEvent(window, new Event("resize"));
    expect(popover.style.left).toBe("152px");
    expect(popover.style.top).toBe("76px");

    triggerRect = new DOMRect(40, 220, 80, 30);
    fireEvent.scroll(document);
    expect(popover.style.left).toBe("40px");
    expect(popover.style.top).toBe("94px");

    triggerRect = new DOMRect(50, 130, 80, 30);
    vi.mocked(popover.getBoundingClientRect).mockReturnValue(new DOMRect(0, 0, 240, 284));
    fireEvent(window, new Event("resize"));
    expect(popover.style.top).toBe("8px");

    rerender(<TaskParticipants task={{ ...baseTask, id: "t2" }} activity={activity} context={context} />);
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "参与成员" })).toBeNull());
  } finally {
    Object.defineProperty(window, "innerWidth", { value: originalWidth, configurable: true });
    Object.defineProperty(window, "innerHeight", { value: originalHeight, configurable: true });
  }
});

it.each([
  [{ status: "queued" as const }, "waiting"],
  [{ status: "running" as const }, "working"],
  [{ status: "waiting_answer" as const }, "question"],
  [{ status: "blocked" as const }, "blocked"],
  [{ status: "failed" as const }, "blocked"],
  [{ status: "completed" as const }, "completed"],
  [{ status: "partial" as const }, "waiting"],
  [{ status: "awaiting_review" as const }, "waiting"],
  [{ status: "stopped" as const }, "unknown"],
  [{ status: "running" as const, pause_state: "requested" as const }, "waiting"],
  [{ status: "running" as const, pause_state: "paused" as const }, "unknown"],
])("头像组按任务状态 %o 渲染 32px 头像与神情 %s", (patch, expectedMood) => {
  const members = makeMembers(2);
  const task: TaskDetails = { ...baseTask, ...patch };
  const activity = taskActivity({
    ...task,
    activity: [event("delegated", "m1", { target: "m2" })],
  });
  render(<TaskParticipants task={task} activity={activity} context={{ members, request: vi.fn(), revision: 1 }} />);

  const arts = screen.getByRole("button", { name: "查看参与成员，共 2 人" }).querySelectorAll(".participant-stack-avatar .avatar-art");
  expect(arts).toHaveLength(2);
  for (const art of arts) {
    expect(art).toHaveAttribute("width", "32");
    expect(art).toHaveAttribute("height", "32");
    expect(art).toHaveAttribute("data-mood", expectedMood);
  }
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it("任务详情成员组头像仅在进入任务时播放一次对应动作，结束后保持静止且点击浮层或同任务重绘不重复触发", async () => {
  const pending = new Map<number, FrameRequestCallback>();
  let tick = 0;
  let id = 0;
  const now = () => tick * 1000 / 60;
  vi.spyOn(performance, "now").mockImplementation(now);
  vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) => {
    pending.set(++id, callback);
    return id;
  });
  vi.stubGlobal("cancelAnimationFrame", (handle: number) => pending.delete(handle));
  const advance = (frames: number) => {
    for (let n = 0; n < frames; n++) {
      tick++;
      const callbacks = Array.from(pending.values());
      pending.clear();
      callbacks.forEach(callback => callback(now()));
    }
  };

  const members = makeMembers(2);
  const blockedTask: TaskDetails = { ...baseTask, status: "blocked" };
  const activity = taskActivity({
    ...blockedTask,
    activity: [event("delegated", "m1", { target: "m2" })],
  });
  const context = { members, request: vi.fn(), revision: 1 };
  const { rerender } = render(
    <MemberIdentities members={members}>
      <TaskParticipants task={blockedTask} activity={activity} context={context} />
    </MemberIdentities>,
  );

  const trigger = screen.getByRole("button", { name: "查看参与成员，共 2 人" });
  await waitFor(() => expect(trigger.querySelectorAll(".participant-stack-avatar .avatar-art > svg")).toHaveLength(2));
  expect(pending.size).toBe(2);

  act(() => { advance(160); });
  await waitFor(() => expect(trigger.querySelectorAll(".participant-stack-avatar .avatar-art > svg")).toHaveLength(0));
  expect(pending.size).toBe(0);
  for (const art of trigger.querySelectorAll(".participant-stack-avatar .avatar-art")) {
    expect(art).not.toHaveAttribute("data-mood");
  }

  fireEvent.pointerEnter(trigger, { pointerType: "mouse" });
  fireEvent.click(trigger);
  fireEvent.click(screen.getByRole("button", { name: "关闭参与成员列表" }));
  rerender(
    <MemberIdentities members={members}>
      <TaskParticipants task={{ ...blockedTask }} activity={activity} context={context} />
    </MemberIdentities>,
  );
  expect(trigger.querySelectorAll(".participant-stack-avatar .avatar-art > svg")).toHaveLength(0);
  expect(pending.size).toBe(0);

  const nextTask: TaskDetails = { ...blockedTask, id: "t2", status: "completed" };
  rerender(
    <MemberIdentities members={members}>
      <TaskParticipants task={nextTask} activity={activity} context={context} />
    </MemberIdentities>,
  );
  await waitFor(() => expect(trigger.querySelectorAll(".participant-stack-avatar .avatar-art > svg")).toHaveLength(2));
  act(() => { advance(160); });
  await waitFor(() => expect(trigger.querySelectorAll(".participant-stack-avatar .avatar-art > svg")).toHaveLength(0));
  expect(pending.size).toBe(0);
});
