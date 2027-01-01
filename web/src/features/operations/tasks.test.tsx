import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import OperationsPanel from ".";
import { setLocale } from "../../i18n";
import type { Decision, Member } from "../../api/types";
import { AppShell } from "../../shell/AppShell";
import { MemberWork } from "../members/MemberWork";
import type { ApiRequest } from "./shared";

it.each([["completed", "已完成"], ["stopped", "已停止"]])("任务%s在更多菜单中保留引用和工作树入口，隐藏停止任务，返回列表时恢复焦点", async (status, label) => {
  const scope = { project_id: "project", channel_id: "channel" };
  const path = "/api/v1/projects/project/channels/channel/tasks";
  const task = { ...scope, id: "report", title: "核对样例", status, revision: 2, startable: false,
    ...(status === "completed" ? { completed_attempt_id: "last", completed_at: "2026-12-13T01:00:00Z" } : { cancel_reason: "已暂停需求" }) };
  const request = vi.fn(async (endpoint: string) => {
    if (endpoint === path) return { items: [task] };
    if (endpoint === path + "/report") return task;
    return { items: [] };
  });
  const discuss = vi.fn();
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} request={request as ApiRequest} onDiscussTask={discuss} />);
  const trigger = await screen.findByRole("button", { name: `核对样例 ${label}` });
  expect(screen.queryByLabelText("任务目标")).toBeNull();
  fireEvent.click(trigger);
  const detail = screen.getByRole("region", { name: "任务详情" });
  expect(detail).toHaveFocus();
  const page = within(detail);
  expect(await page.findByText(label)).toBeVisible();
  expect(page.getByText(status === "completed" ? "完成时间" : "已暂停需求")).toBeVisible();
  expect(page.queryByText(/任务管理|任务变更|任务内协作|执行记录与工作树|工作输入与约束版本|查看开工原话|负责人运行日志/)).toBeNull();
  const more = page.getByRole("button", { name: "更多任务操作" });
  expect(more).toHaveAttribute("data-tip", "更多");
  expect(more.textContent).toBe("");
  fireEvent.click(more);
  const menu = screen.getByRole("menu", { name: "任务操作" });
  expect(within(menu).getAllByRole("menuitem").map(item => item.textContent)).toEqual(["在频道引用任务", "任务变更", "工作树"]);
  expect(within(menu).queryByRole("menuitem", { name: "停止任务" })).toBeNull();
  expect(request.mock.calls.some(([endpoint]) => /\/(attempts|verifica|submissions|reviews)/.test(endpoint))).toBe(false);
  fireEvent.click(within(menu).getByRole("menuitem", { name: "在频道引用任务" }));
  expect(discuss).toHaveBeenCalledWith({ id: task.id, title: task.title });
  fireEvent.click(screen.getByRole("button", { name: "返回任务列表" }));
  expect(trigger).toHaveFocus();
  expect(screen.queryByRole("region", { name: "任务详情" })).toBeNull();
});

it.each([
  ["queued", "待开始"],
  ["running", "进行中"],
  ["waiting_answer", "等待你"],
  ["blocked", "已受阻"],
  ["failed", "执行失败"],
] as const)("进行类任务 %s 显示为%s并在更多菜单提供停止入口", async (status, label) => {
  const scope = { project_id: "project", channel_id: "channel" };
  const task = { ...scope, id: "report", title: "核对样例", status, revision: 2 };
  const request = vi.fn(async (path: string) => {
    if (path.endsWith("/tasks")) return { items: [task] };
    if (path.endsWith("/tasks/report")) return task;
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "核对样例 " + label }));
  const pane = within(screen.getByRole("region", { name: "任务详情" }));
  expect(await pane.findByText(label)).toBeVisible();
  expect(pane.queryByRole("button", { name: "任务管理" })).toBeNull();
  fireEvent.click(pane.getByRole("button", { name: "更多任务操作" }));
  const menu = screen.getByRole("menu", { name: "任务操作" });
  expect(within(menu).getAllByRole("menuitem").map(item => item.textContent)).toEqual(["任务变更", "工作树", "设置消费上限", "停止任务"]);
});

it("从任务更多按需查看本任务的变更，过滤其他任务和频道，返回保留当前任务", async () => {
  const scope = { project_id: "project", channel_id: "channel" };
  const task = { ...scope, id: "report", title: "核对账单", status: "completed", revision: 2 };
  const run = { ...scope, run_id: "r", task_id: task.id, member_id: "小林", created_at: "2026-12-25T10:00:00Z",
    source: "worktree", files: [{ key: "one", path: "账单.txt", type: "add", additions: 4, deletions: 0 }] };
  const history = vi.fn(async () => ({ items: [run, { ...run, channel_id: "other" }, { ...run, task_id: "other" }] }));
  const request = vi.fn(async (path: string) => {
    if (path.endsWith("/tasks/report")) return task;
    if (path.includes("/changes")) return history();
    return { items: [task] };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} focusedTask={task.id} request={request as ApiRequest} />);
  const trigger = await screen.findByRole("button", { name: "更多任务操作" });
  fireEvent.click(trigger);
  expect(history).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("menuitem", { name: "任务变更" }));
  const list = within(screen.getByRole("region", { name: "任务变更记录" }));
  expect(await list.findByText("账单.txt")).toBeVisible();
  expect(list.getAllByRole("article")).toHaveLength(1);
  expect(request.mock.calls.filter(([path]) => path.includes("/changes")).map(([path]) => path))
    .toEqual(["/api/v1/projects/project/changes?channel_id=channel&task_id=report&limit=10"]);
  fireEvent.click(screen.getByRole("button", { name: "返回任务活动" }));
  expect(screen.queryByRole("region", { name: "任务变更记录" })).toBeNull();
  expect(trigger).toHaveFocus();
});

it("交接只显示当前任务当前修订的问题，过期后不允许作答", async () => {
  const scope = { project_id: "project", channel_id: "channel" };
  const task = { ...scope, id: "report", title: "核对样例", status: "waiting_answer", revision: 2 };
  const handover: Decision = {
    ...scope, id: "transfer", task_id: task.id, task_revision: task.revision, kind: "handover", relay: "task_owner",
    author_member_id: "platform", source_message_id: "origin", version: 2, status: "open",
    question: { text: "由谁继续整理？", action: "handover_task" }, created_at: "2026-12-13T01:00:00Z",
  };
  const request = vi.fn(async (path: string) => {
    if (path.endsWith("/tasks")) return { items: [task] };
    if (path.endsWith("/tasks/report")) return { ...task, startable: false, handover_pending: true };
    return { items: [] };
  });
  const renderPanel = (decision: Decision) => <OperationsPanel section="tasks" scope={scope} focusedTask={task.id}
    revision={0} members={[]} request={request as ApiRequest} taskDecisions={[
      decision,
      { ...decision, id: "previous", task_revision: 1, question: { text: "旧修订问题" } },
      { ...decision, id: "peer", task_id: "another", question: { text: "并行任务问题" } },
    ]} />;
  const { rerender } = render(renderPanel(handover));
  const pane = within(await screen.findByRole("region", { name: "任务详情" }));
  expect(await pane.findByText("由谁继续整理？")).toBeVisible();
  expect(pane.queryByText(/旧修订问题|并行任务问题/)).toBeNull();
  expect(pane.getByText("等待指定接手成员")).toBeVisible();
  expect(pane.getByRole("button", { name: "确认答复" })).toBeDisabled();
  expect(pane.queryByRole("button", { name: "任务管理" })).toBeNull();
  rerender(renderPanel({ ...handover, expires_at: "2000-01-01T00:00:00Z" }));
  expect(await pane.findByText("问题已过期，无法作答。")).toBeVisible();
  expect(pane.queryByRole("button", { name: "确认答复" })).toBeNull();
});

it.each([["partial", "部分完成"], ["awaiting_review", "部分完成 待审阅"]])("保留未完成的交付状态 %s", async (status, label) => {
  const scope = { project_id: "project", channel_id: "channel" };
  const task = { ...scope, id: "todo", title: "账号与共享", status, revision: 1 };
  const request = async () => ({ items: [task] });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  expect(await screen.findByRole("button", { name: `账号与共享 ${label}` })).toBeVisible();
  expect(screen.queryByText("已完成")).toBeNull();
});

it("任务卡同时显示创建日期、可检索的编号和真实负责人，未指派时不冒用其他成员头像", async () => {
  const scope = { project_id: "p", channel_id: "c" };
  const member = { ...scope, id: "m1", name: "林青", role: "前端", status: "active", join_kind: "manual", created_at: "2026-12-10T00:00:00Z" } as const;
  const task = { ...scope, id: "01234567-abcd-ef00", title: "核对清单", status: "running", revision: 1, created_at: "2026-12-13T08:30:00Z" };
  const items = [{ ...task, assignee_member_id: member.id }, { ...task, id: "t2", title: "未分配" }];
  const request = async (path: string) => ({ items: path.endsWith("/tasks") ? items : [] });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[member]} request={request as ApiRequest} />);
  const row = await screen.findByRole("button", { name: "核对清单 进行中" });
  expect(row).toHaveAccessibleDescription(/负责人 林青 .*任务编号 01234567-abcd-ef00/);
  expect(row.querySelector("time")).toHaveAttribute("datetime", task.created_at);
  expect(within(row).getByText("#01234567")).toBeVisible();
  expect(row.title).toMatch(/核对清单 进行中 负责人 林青 .*任务编号 01234567-abcd-ef00/);
  expect(row.querySelector("[data-tip]")).toBeNull();
  expect(row.querySelector(".avatar-art")).toBeVisible();
  const other = screen.getByRole("button", { name: "未分配 进行中" });
  expect(other.querySelector(".avatar-art")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "筛选任务" }));
  const search = screen.getByRole("searchbox", { name: "筛选任务" });
  fireEvent.change(search, { target: { value: "#01234567" } });
  expect(row).toBeVisible();
  expect(other).not.toBeInTheDocument();
  fireEvent.change(search, { target: { value: task.id } });
  expect(row).toBeVisible();
});

it("按处理优先级分组，保留关键字搜索并移除状态选单", async () => {
  const scope = { project_id: "project", channel_id: "channel" };
  const members: Member[] = [
    { ...scope, id: "m1", name: "林青", role: "前端", status: "active", join_kind: "manual", created_at: "2026-12-10T00:00:00Z" },
    { ...scope, id: "m2", name: "陈墨", role: "后端", status: "active", join_kind: "manual", created_at: "2026-12-10T00:00:00Z" },
  ];
  const items = [
    { ...scope, id: "t1", title: "修复导出排序", description: "兼容旧版 CSV 模板", status: "running", revision: 2, assignee_member_id: "m1", created_at: "2026-12-13T08:30:00Z" },
    { ...scope, id: "t4", title: "核对权限边界", status: "partial", revision: 1, created_at: "2026-12-13T07:00:00Z" },
    { ...scope, id: "t5", title: "验收导出报表", status: "awaiting_review", revision: 1, created_at: "2026-12-13T06:00:00Z" },
    { ...scope, id: "t2", title: "补齐统计脚本", description: "生成周报摘要", status: "completed", revision: 1, assignee_member_id: "m2", created_at: "2026-12-12T09:00:00Z" },
    { ...scope, id: "t3", title: "废弃旧接口", status: "stopped", revision: 3, created_at: "2026-12-11T10:00:00Z" },
  ];
  const request = vi.fn(async (path: string) => {
    if (path.endsWith("/tasks")) return { items };
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={members} request={request as ApiRequest} />);
  const list = within(await screen.findByRole("region", { name: "任务列表" }));
  expect(await list.findByRole("button", { name: "修复导出排序 进行中" })).toBeVisible();
  expect(list.queryByText("v2")).toBeNull();
  const row = list.getByRole("button", { name: "修复导出排序 进行中" });
  expect(row).not.toHaveAttribute("data-tip");
  expect(row).toHaveAccessibleDescription(/^修复导出排序 进行中 负责人 林青 创建于 /);
  expect(row.querySelector("time")).toHaveAttribute("datetime", items[0].created_at);
  const group = list.getByText("待你处理").closest("details");
  expect(group).toHaveAttribute("open");
  fireEvent.click(list.getByText("待你处理"));
  expect(group).not.toHaveAttribute("open");
  fireEvent.click(list.getByText("待你处理"));

  expect(list.queryByRole("combobox")).toBeNull();
  expect(group).toHaveTextContent("核对权限边界");
  expect(group).toHaveTextContent("验收导出报表");
  expect(list.getByText("已结束").closest("details")).toHaveTextContent("废弃旧接口");
  expect(list.queryByText("待开始")).toBeNull();

  expect(list.queryByRole("searchbox")).toBeNull();
  fireEvent.click(list.getByRole("button", { name: "筛选任务" }));
  const search = list.getByRole("searchbox", { name: "筛选任务" });
  expect(search).toHaveFocus();
  const reads = request.mock.calls.length;
  expect(list.queryByRole("button", { name: "清空筛选" })).toBeNull();
  const running = list.getByText("进行中", { selector: "summary" });
  expect(running.querySelectorAll("svg")).toHaveLength(1);
  expect(running.querySelector("svg")).toHaveAttribute("aria-hidden", "true");
  fireEvent.click(running);
  expect(row).not.toBeVisible();
  fireEvent.change(search, { target: { value: "林青" } });
  expect(list.getByText("修复导出排序")).toBeVisible();
  expect(list.queryByText("待你处理")).toBeNull();
  fireEvent.click(list.getByRole("button", { name: "清空筛选" }));
  expect(search).toHaveFocus();
  expect(search).toHaveValue("");
  expect(list.getByText("待你处理")).toBeVisible();
  expect(list.getByText("修复导出排序")).not.toBeVisible();
  fireEvent.click(list.getByText("进行中", { selector: "summary" }));
  expect(list.getByText("修复导出排序")).toBeVisible();
  fireEvent.change(search, { target: { value: "无匹配" } });
  expect(list.getByText("本页任务与待办无匹配")).toBeVisible();
  expect(list.getByRole("status")).toHaveTextContent(/^本页任务与待办无匹配$/);
  expect(search).toHaveValue("无匹配");
  fireEvent.click(list.getByRole("button", { name: "查看全部" }));
  expect(search).toHaveFocus();
  expect(search).toHaveValue("");
  expect(list.queryByRole("button", { name: "清空筛选" })).toBeNull();
  expect(list.queryByText("本页任务与待办无匹配")).toBeNull();
  expect(request).toHaveBeenCalledTimes(reads);
  expect(list.getByRole("button", { name: "修复导出排序 进行中" })).toBeVisible();

  fireEvent.change(search, { target: { value: "旧版 CSV" } });
  expect(list.getByRole("button", { name: "修复导出排序 进行中" })).toBeVisible();
  expect(list.queryByRole("button", { name: "补齐统计脚本 已完成" })).toBeNull();
});

it("任务详情直接展示目标，更多菜单提供工作树，任务完成后保留审阅入口", async () => {
  const scope = { project_id: "project", channel_id: "channel" };
  let task = {
    ...scope, id: "t1", title: "修复导出排序", description: "按旧版模板顺序导出所有字段\n目标摘要：修复导出排序", requirement: "按旧版模板顺序",
    status: "queued", revision: 3, startable: true,
    mandate: { id: "m1", status: "active", origin_message_id: "msg-origin" },
  };
  const request = vi.fn(async (path: string) => {
    if (path.endsWith("/tasks")) return { items: [task] };
    if (path.endsWith("/tasks/t1")) return task;
    return { items: [] };
  });
  const discuss = vi.fn();
  const { rerender } = render(<OperationsPanel section="tasks" scope={scope} focusedTask="t1" revision={0} members={[]}
    request={request as ApiRequest} onDiscussTask={discuss} />);
  const detail = await screen.findByRole("region", { name: "任务详情" });
  const pane = within(detail);
  const more = await pane.findByRole("button", { name: "更多任务操作" });
  expect(more).toHaveClass("icon-button", "task-more-trigger");
  expect(more).toHaveAttribute("data-tip", "更多");
  expect(more).toHaveAttribute("aria-expanded", "false");
  expect(more.textContent).toBe("");
  expect(pane.getByText("按旧版模板顺序导出所有字段")).toBeVisible();
  expect(pane.queryByText(/任务管理|任务变更|任务内协作|执行记录与工作树|工作输入与约束版本|查看开工原话|负责人运行日志/)).toBeNull();
  expect(pane.queryByText("最新活动")).toBeNull();
  expect(pane.queryByText(/目标摘要：/)).toBeNull();
  expect(pane.queryByText("按旧版模板顺序")).toBeNull();
  expect(pane.queryByText("任务版本")).toBeNull();

  fireEvent.click(more);
  const menu = screen.getByRole("menu", { name: "任务操作" });
  expect(within(menu).getAllByRole("menuitem").map(item => item.textContent)).toEqual(["在频道引用任务", "任务变更", "工作树", "设置消费上限", "停止任务"]);
  expect(within(menu).getAllByRole("separator")).toHaveLength(1);
  fireEvent.click(within(menu).getByRole("menuitem", { name: "在频道引用任务" }));
  expect(discuss).toHaveBeenCalledExactlyOnceWith({ id: "t1", title: "修复导出排序" });

  task = { ...task, status: "completed" };
  rerender(<OperationsPanel section="tasks" scope={scope} focusedTask="t1" revision={1} members={[]}
    request={request as ApiRequest} />);
  expect(await pane.findByText("已完成")).toBeVisible();
  fireEvent.click(pane.getByRole("button", { name: "更多任务操作" }));
  expect(screen.getAllByRole("menuitem").map(item => item.textContent)).toEqual(["任务变更", "工作树"]);
});

it("任务列表支持右键与键盘上下文菜单，可引用、定位原话、查看详情并在按 Esc 时恢复焦点", async () => {
  const scope = { project_id: "project", channel_id: "channel" };
  const withOrigin = {
    ...scope, id: "t1", title: "修复导出排序", status: "running", revision: 2,
    origin_message_id: "msg-1", startable: false,
  };
  const withoutOrigin = {
    ...scope, id: "t2", title: "补齐统计脚本", status: "queued", revision: 1, startable: false,
  };
  const request = vi.fn(async (path: string) => {
    if (path.endsWith("/tasks")) return { items: [withOrigin, withoutOrigin] };
    if (path.endsWith("/tasks/t1")) return withOrigin;
    if (path.endsWith("/tasks/t2")) return withoutOrigin;
    return { items: [] };
  });
  const discuss = vi.fn();
  const jump = vi.fn();
  const { rerender } = render(
    <OperationsPanel section="tasks" scope={scope} revision={0} members={[]}
      request={request as ApiRequest} onDiscussTask={discuss} onMessageJump={jump} />,
  );

  const rowWithOrigin = await screen.findByRole("button", { name: "修复导出排序 进行中" });
  const rowWithoutOrigin = screen.getByRole("button", { name: "补齐统计脚本 待开始" });
  rowWithoutOrigin.getBoundingClientRect = () => new DOMRect(40, 100, 240, 56);

  fireEvent.contextMenu(rowWithOrigin, { clientX: 120, clientY: 160 });
  expect(rowWithOrigin).toHaveAttribute("data-menu-open", "true");
  const menu = screen.getByRole("menu", { name: "任务 修复导出排序 操作" });
  expect(within(menu).getAllByRole("separator")).toHaveLength(1);
  expect(within(menu).getByRole("menuitem", { name: "定位任务原话" })).toBeEnabled();

  fireEvent.click(within(menu).getByRole("menuitem", { name: "在频道引用任务" }));
  expect(discuss).toHaveBeenCalledExactlyOnceWith({ id: "t1", title: "修复导出排序" });
  expect(screen.queryByRole("menu")).toBeNull();
  expect(rowWithOrigin).not.toHaveAttribute("data-menu-open");

  fireEvent.contextMenu(rowWithOrigin, { clientX: 120, clientY: 160 });
  fireEvent.click(screen.getByRole("menuitem", { name: "定位任务原话" }));
  expect(jump).toHaveBeenCalledExactlyOnceWith({ ...scope, message_id: "msg-1" });
  expect(screen.queryByRole("menu")).toBeNull();

  rowWithoutOrigin.focus();
  fireEvent.keyDown(rowWithoutOrigin, { key: "F10", shiftKey: true });
  expect(rowWithoutOrigin).toHaveAttribute("data-menu-open", "true");
  const keyboardMenu = screen.getByRole("menu", { name: "任务 补齐统计脚本 操作" });
  const disabledOrigin = within(keyboardMenu).getByRole("menuitem", { name: /定位任务原话/ });
  expect(disabledOrigin).toBeDisabled();
  expect(disabledOrigin).toHaveTextContent("无原话");

  fireEvent.keyDown(keyboardMenu, { key: "Escape" });
  expect(screen.queryByRole("menu")).toBeNull();
  expect(rowWithoutOrigin).not.toHaveAttribute("data-menu-open");
  expect(rowWithoutOrigin).toHaveFocus();

  const trigger = screen.getByRole("button", { name: "任务操作 补齐统计脚本" });
  fireEvent.click(trigger);
  expect(trigger).toHaveAttribute("aria-expanded", "true");
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
  expect(trigger).toHaveFocus();

  fireEvent.keyDown(rowWithoutOrigin, { key: "ContextMenu" });
  expect(screen.getByRole("menu", { name: "任务 补齐统计脚本 操作" })).toBeVisible();
  fireEvent.click(screen.getByRole("menuitem", { name: "查看任务详情" }));
  const detail = screen.getByRole("region", { name: "任务详情" });
  expect(await within(detail).findByText("补齐统计脚本")).toBeVisible();
  expect(screen.queryByRole("menu")).toBeNull();

  fireEvent.click(screen.getByRole("button", { name: "返回任务列表" }));
  fireEvent.contextMenu(rowWithOrigin, { clientX: 80, clientY: 90 });
  expect(screen.getByRole("menu", { name: "任务 修复导出排序 操作" })).toBeVisible();
  rerender(
    <OperationsPanel section="tasks" scope={{ project_id: "project", channel_id: "other" }} revision={0} members={[]}
      request={request as ApiRequest} onDiscussTask={discuss} onMessageJump={jump} />,
  );
  expect(screen.queryByRole("menu")).toBeNull();
});

it("待办与任务共用分组和筛选，关联任务去重且保留详情入口", async () => {
  const scope = { project_id: "p", channel_id: "c" };
  const task = { ...scope, id: "task", title: "导出", status: "running" };
  const request = vi.fn(async (path: string) => {
    if (path.includes("/todos")) return { items: [
      { id: "1", title: "记下想法", done: false },
      { id: "2", title: "归档", done: true },
      { id: "3", title: "管理员验收导出", task_id: "task", status: "running" },
      { id: "4", title: "核对", task_id: "other", status: "blocked" },
    ] };
    return path.endsWith("/tasks") ? { items: [task] } : { ...task, id: "other", title: "核对" };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  const list = within(screen.getByRole("region", { name: "任务列表" }));
  expect((await list.findByText("记下想法")).closest("details")).toHaveTextContent("待开始");
  expect(list.getByText("归档").closest("details")).toHaveTextContent("已结束");
  expect(list.getByText("导出").closest("details")).toHaveTextContent("进行中");
  expect(list.getByText("核对").closest("details")).toHaveTextContent("待你处理");
  expect(list.getByText("核对").closest("button")).toHaveTextContent("关联任务");
  expect(list.getByText("记下想法").closest(".todo-row")).toHaveTextContent("待办");
  expect(list.queryByRole("button", { name: "任务操作 核对" })).toBeNull();
  expect(list.queryByText("频道待办")).toBeNull();
  expect(list.queryByText("管理员验收导出")).toBeNull();
  fireEvent.click(list.getByRole("button", { name: "筛选任务" }));
  fireEvent.change(list.getByRole("searchbox"), { target: { value: "管理员验收" } });
  expect(list.getByText("导出")).toBeVisible();
  expect(list.queryByText("归档")).toBeNull();
  fireEvent.change(list.getByRole("searchbox"), { target: { value: "核对" } });
  expect(list.queryByText("记下想法")).toBeNull();
  fireEvent.click(list.getByRole("button", { name: "核对 已受阻" }));
  expect(await screen.findByRole("region", { name: "任务详情" })).toBeVisible();
});

it("两类来源都已成功读取时才显示空列表，归档后隐藏创建入口", async () => {
  const scope = { project_id: "p", channel_id: "c" };
  const request = vi.fn(async (path: string) => {
    if (path.includes("/todos")) throw { problem: { message: "暂时不可用" } };
    return { items: [] };
  });
  const view = render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  expect(await screen.findByRole("alert")).toHaveTextContent("待办读取失败");
  expect(screen.queryByText("本频道暂无任务或待办")).toBeNull();
  request.mockResolvedValue({ items: [] });
  view.rerender(<OperationsPanel section="tasks" scope={scope} revision={1} members={[]} request={request as ApiRequest} readOnly />);
  expect(await screen.findByText("本频道暂无任务或待办")).toBeVisible();
  expect(screen.queryByRole("button", { name: "新建任务" })).toBeNull();
});

it("暂停请求与失败进入待处理，长列表可展开全部结束记录", async () => {
  const items = [
    { id: "a", title: "暂停中的工作", status: "running", pause_state: "requested" },
    { id: "b", title: "异常工作", status: "failed" },
    ...Array.from({ length: 5 }, (_, n) => ({ id: String(n), title: "完结" + n, status: "completed" })),
  ];
  const request = async (path: string) => ({ items: path.endsWith("/tasks") ? items : [] });
  render(<OperationsPanel section="tasks" scope={{ project_id: "p", channel_id: "c" }} revision={0} members={[]} request={request as ApiRequest} />);
  const needs = await screen.findByRole("region", { name: "待你处理" });
  expect(needs).toHaveTextContent("暂停中的工作");
  expect(needs).toHaveTextContent("异常工作");
  expect(screen.queryByText("进行中")).toBeNull();
  expect(screen.queryByText("完结4")).toBeNull();
  fireEvent.click(screen.getByText("已结束"));
  fireEvent.click(screen.getByRole("button", { name: "筛选任务" }));
  const search = screen.getByRole("searchbox", { name: "筛选任务" });
  fireEvent.change(search, { target: { value: "完结" } });
  expect(screen.getByText("完结4")).toBeVisible();
  fireEvent.change(search, { target: { value: "" } });
  expect(screen.getByText("已结束").closest("details")).not.toHaveAttribute("open");
  fireEvent.click(screen.getByText("已结束"));
  expect(screen.queryByText("完结4")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "再显示 2 项" }));
  expect(screen.getByText("完结4")).toBeVisible();
});

it("概览移除负责人行并始终展示参与成员头像组，约束和日期仍可单独查看", async () => {
  const scope = { project_id: "p", channel_id: "c" };
  const task = {
    ...scope, id: "t", title: "核验清单", requirement: "不要删除旧版本",
    status: "running", assignee_member_id: "a", created_at: "2026-12-21T02:00:00Z", revision: 1,
  };
  const members = [{ ...scope, id: "a", name: "小林", status: "active" }] as Member[];
  let activity: unknown[] = [];
  const request = vi.fn(async (path: string) => path.endsWith("/tasks/t") ? { ...task, activity } : { items: [] });
  const props = { scope, focusedTask: "t", members, request: request as ApiRequest };
  const { rerender } = render(<OperationsPanel section="tasks" revision={0} {...props} />);
  const participants = await screen.findByRole("button", { name: "查看参与成员，共 1 人" });
  expect(screen.queryByRole("button", { name: "负责人 小林" })).toBeNull();
  expect(participants.querySelector(".avatar-art")).toHaveAttribute("data-mood", "working");
  expect(screen.getByRole("button", { name: /^创建于/ })).toHaveAttribute("data-tip-on-click");
  expect(screen.getByText("约束")).toBeVisible();
  expect(screen.getByText(task.requirement)).toBeVisible();
  fireEvent.click(participants);
  const owner = within(screen.getByRole("dialog", { name: "参与成员" })).getByRole("button", { name: "负责人 小林" });
  fireEvent.keyDown(owner, { key: "ArrowDown" });
  expect(screen.getByRole("menu", { name: "小林" })).toBeVisible();
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
  expect(owner).toHaveFocus();
  fireEvent.click(screen.getByRole("button", { name: "关闭参与成员列表" }));
  activity = [{ kind: "unknown", actor: "a", at: task.created_at }];
  rerender(<OperationsPanel section="tasks" revision={1} {...props} />);
  const updatedParticipants = await screen.findByRole("button", { name: "查看参与成员，共 1 人" });
  expect(screen.getByRole("group", { name: "参与成员" })).toBeVisible();
  fireEvent.click(updatedParticipants);
  const panel = screen.getByRole("dialog", { name: "参与成员" });
  const updatedOwner = within(panel).getByRole("button", { name: "负责人 小林 待核对" });
  expect(updatedParticipants).toHaveAttribute("aria-expanded", "true");
  expect(updatedParticipants).toHaveAttribute("aria-controls", panel.id);
  await waitFor(() => {
    expect(panel).toHaveFocus();
    expect(updatedOwner).toBeVisible();
  });
});

it("读取到其他频道的任务时禁止编辑，重新读取匹配任务后恢复", async () => {
  const scope = { project_id: "p", channel_id: "c" };
  const task = { ...scope, id: "t", title: "核验清单", status: "completed", completed_at: "0001-01-01T00:00:00Z" };
  let reads = 0;
  const request = vi.fn(async (path: string) => path.endsWith("/tasks/t") ?
    { ...task, channel_id: ++reads === 1 ? "other" : "c" } : { items: [] });
  render(<OperationsPanel section="tasks" focusedTask="t" revision={0} scope={scope} members={[]} request={request as ApiRequest} />);
  const retry = await screen.findByRole("button", { name: "重新读取任务详情" });
  expect(screen.queryByRole("button", { name: "更多任务操作" })).toBeNull();
  fireEvent.click(retry);
  expect(await screen.findByRole("heading", { name: task.title })).toBeVisible();
  expect(screen.getByText("未检测")).toBeVisible();
  expect(screen.queryByRole("group", { name: "参与成员" })).toBeNull();
  expect(reads).toBe(2);
});

it("待核对任务按正序展示时间轴卡片并直达核对或记录，向上回看后点击最新活动滚回底部", async () => {
  const scope = { project_id: "p", channel_id: "c" };
  const members: Member[] = [
    { ...scope, id: "m1", name: "游戏开发", role: "工程", status: "active", join_kind: "manual", created_at: "2026-12-20T00:00:00Z" },
  ];
  const task = {
    ...scope,
    id: "t-blocked",
    title: "核心渲染循环验证",
    description: "验证帧率稳定在 60fps",
    status: "blocked",
    assignee_member_id: "m1",
    created_at: "2026-12-22T08:00:00Z",
    revision: 1,
    activity: [
      { kind: "unknown", actor: "m1", run: "r1", at: "2026-12-22T09:00:00Z" },
      { kind: "failed", actor: "m1", run: "r2", at: "2026-12-22T09:10:00Z", body: "渲染断言失败" },
    ],
  };
  const work = { revision: 1, readOnly: false, onHistory: vi.fn(), onRun: vi.fn(), onUsage: vi.fn(),
    onQuestion: vi.fn(), onMention: vi.fn(), onTask: vi.fn() };
  const request = vi.fn(async (path: string) => {
    if (path.endsWith("/tasks/t-blocked")) return task;
    return { items: [] };
  });
  const scrollHeightSpy = vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockReturnValue(900);
  const clientHeightSpy = vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(300);
  try {
    const { container } = render(
      <MemberWork value={work}>
        <OperationsPanel section="tasks" focusedTask="t-blocked" revision={0} scope={scope} members={members} request={request as ApiRequest} />
      </MemberWork>,
    );
    const timeline = await screen.findByRole("region", { name: "任务活动" });
    expect(container.querySelector(".task-attempt-warning")).toBeNull();
    expect(timeline.querySelector(".task-timeline-notice")).toBeNull();
    expect(request.mock.calls.some(([path]) => path.endsWith("/attempts"))).toBe(false);
    const rows = within(timeline).getAllByRole("listitem");
    expect(rows[0]).toHaveAttribute("data-kind", "unknown");
    expect(rows[1]).toHaveAttribute("data-kind", "failed");
    expect(rows[0].querySelector(".task-timeline-card")).toBeTruthy();
    expect(rows[1].querySelector(".task-timeline-card")).toHaveAttribute("data-card-tone", "danger");

    const taskBody = container.querySelector(".task-body") as HTMLDivElement;
    expect(taskBody.scrollTop).toBe(900);
    expect(screen.queryByRole("button", { name: "最新活动" })).toBeNull();

    taskBody.scrollTop = 100;
    fireEvent.scroll(taskBody);
    const latestBtn = screen.getByRole("button", { name: "最新活动" });
    fireEvent.click(latestBtn);
    expect(taskBody.scrollTop).toBe(900);
    expect(screen.queryByRole("button", { name: "最新活动" })).toBeNull();

    fireEvent.click(within(rows[0]).getByRole("button", { name: "核对" }));
    expect(work.onRun).toHaveBeenCalledWith(members[0], "r1", "reconcile", task.id);
    fireEvent.click(within(rows[0]).getByRole("button", { name: "查看记录" }));
    expect(work.onRun).toHaveBeenCalledWith(members[0], "r1", "timeline", task.id);
    fireEvent.click(within(rows[1]).getByRole("button", { name: "查看失败详情" }));
    expect(work.onRun).toHaveBeenCalledWith(members[0], "r2", "timeline", task.id);
  } finally {
    scrollHeightSpy.mockRestore();
    clientHeightSpy.mockRestore();
  }
});

it("详情容器在异步底栏挂载收缩后保持锚定底部，用户主动上滚后不被容器尺寸变化抢回底部", async () => {
  const scope = { project_id: "p", channel_id: "c" };
  const members: Member[] = [
    { ...scope, id: "m1", name: "游戏开发", role: "工程", status: "active", join_kind: "manual", created_at: "2026-12-20T00:00:00Z" },
  ];
  const task = {
    ...scope,
    id: "t-shrink",
    title: "冲浪小游戏验收",
    status: "blocked",
    assignee_member_id: "m1",
    created_at: "2026-12-22T08:00:00Z",
    revision: 1,
    activity: [
      { kind: "unknown", actor: "m1", run: "r1", at: "2026-12-22T09:00:00Z" },
      { kind: "failed", actor: "m1", run: "r2", at: "2026-12-22T09:10:00Z", body: "渲染断言失败" },
    ],
  };
  const request = vi.fn(async (path: string) => {
    if (path.endsWith("/tasks/t-shrink")) return task;
    return { items: [] };
  });
  const onTaskVisible = vi.fn();
  const observed: Array<{ callback: ResizeObserverCallback; targets: Set<Element> }> = [];
  class MockResizeObserver {
    callback: ResizeObserverCallback;
    targets = new Set<Element>();
    constructor(callback: ResizeObserverCallback) {
      this.callback = callback;
      observed.push(this);
    }
    observe(target: Element) {
      this.targets.add(target);
    }
    unobserve(target: Element) {
      this.targets.delete(target);
    }
    disconnect() {
      this.targets.clear();
    }
  }

  let currentClientHeight = 698;
  const scrollHeightSpy = vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockReturnValue(936);
  const clientHeightSpy = vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockImplementation(() => currentClientHeight);
  vi.stubGlobal("ResizeObserver", MockResizeObserver);

  try {
    const { container } = render(
      <OperationsPanel section="tasks" focusedTask="t-shrink" revision={0} scope={scope} members={members}
        request={request as ApiRequest} onTaskVisible={onTaskVisible} />,
    );
    await screen.findByRole("region", { name: "任务活动" });
    expect(onTaskVisible).toHaveBeenCalledWith("t-shrink");

    const taskBody = container.querySelector(".task-body") as HTMLDivElement;
    expect(taskBody.scrollTop).toBe(936);
    expect(screen.queryByRole("button", { name: "最新活动" })).toBeNull();

    taskBody.scrollTop = 238;
    currentClientHeight = 627;
    fireEvent.scroll(taskBody);
    expect(taskBody.scrollTop).toBe(936);
    expect(screen.queryByRole("button", { name: "最新活动" })).toBeNull();

    taskBody.scrollTop = 309;
    currentClientHeight = 580;
    const bodyObservers = observed.filter(entry => entry.targets.has(taskBody));
    expect(bodyObservers.length).toBeGreaterThan(0);
    act(() => {
      for (const observer of bodyObservers) {
        observer.callback([] as ResizeObserverEntry[], observer as unknown as ResizeObserver);
      }
    });
    expect(taskBody.scrollTop).toBe(936);
    expect(screen.queryByRole("button", { name: "最新活动" })).toBeNull();

    taskBody.scrollTop = 100;
    fireEvent.scroll(taskBody);
    const latestBtn = screen.getByRole("button", { name: "最新活动" });
    expect(latestBtn).toBeVisible();

    act(() => {
      for (const observer of bodyObservers) {
        observer.callback([] as ResizeObserverEntry[], observer as unknown as ResizeObserver);
      }
    });
    expect(taskBody.scrollTop).toBe(100);
    expect(screen.getByRole("button", { name: "最新活动" })).toBeVisible();

    fireEvent.click(latestBtn);
    expect(taskBody.scrollTop).toBe(936);
    expect(screen.queryByRole("button", { name: "最新活动" })).toBeNull();
  } finally {
    vi.unstubAllGlobals();
    scrollHeightSpy.mockRestore();
    clientHeightSpy.mockRestore();
  }
});

it.each([false, true])("问题从其他入口处理后保留原阅读方式，事先上滚 %s", async reading => {
  const scope = { project_id: "project", channel_id: "channel" };
  const task = {
    ...scope, id: "export", title: "整理导出列", status: "running", revision: 2,
    activity: [{ kind: "failed", actor: "m1", run: "r1", at: "2026-12-22T09:10:00Z", body: "首次执行失败" }],
  };
  const question: Decision = {
    ...scope, id: "order", task_id: task.id, task_revision: task.revision, kind: "clarification", relay: "task_owner",
    author_member_id: "m1", source_message_id: "origin", version: 1, status: "open",
    question: { text: "要保留哪一列？" }, created_at: "2026-12-22T09:12:00Z",
  };
  const request = vi.fn(async (path: string) => path.endsWith("/tasks/export") ? task : { items: [] });
  const panel = (questions: Decision[]) => <OperationsPanel section="tasks" focusedTask={task.id} scope={scope}
    revision={0} members={[]} request={request as ApiRequest} taskDecisions={questions} />;
  const height = vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockReturnValue(940);
  const client = vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(420);
  try {
    const { rerender } = render(panel([]));
    const timeline = await screen.findByRole("region", { name: "任务活动" });
    const body = timeline.closest(".task-body") as HTMLDivElement;
    expect(body.scrollTop).toBe(940);
    if (reading) {
      body.scrollTop = 115;
      fireEvent.scroll(body);
      expect(screen.getByRole("button", { name: "最新活动" })).toBeVisible();
    }
    rerender(panel([question]));
    expect(await screen.findByText("要保留哪一列？")).toBeVisible();
    expect(body.scrollTop).toBe(reading ? 115 : 0);
    fireEvent.scroll(body);
    expect(screen.queryByRole("button", { name: "最新活动" })).toBeNull();
    if (!reading) {
      const answer = screen.getByRole("textbox", { name: "答复" });
      answer.focus();
      fireEvent.change(answer, { target: { value: "保留订单号" } });
      body.scrollTop = 35;
      fireEvent.scroll(body);
      rerender(panel([{ ...question, id: "date", question: { text: "是否补上日期列？" } }, question]));
      expect(answer).toHaveFocus();
      expect(answer).toHaveValue("保留订单号");
      expect(body.scrollTop).toBe(35);
    }
    height.mockReturnValue(1230);
    rerender(panel([]));
    expect(screen.queryByText("要保留哪一列？")).toBeNull();
    if (reading) {
      expect(body.scrollTop).toBe(115);
      fireEvent.click(screen.getByRole("button", { name: "最新活动" }));
    }
    expect(body.scrollTop).toBe(1230);
    expect(screen.queryByRole("button", { name: "最新活动" })).toBeNull();
  } finally {
    height.mockRestore();
    client.mockRestore();
  }
});

it("任务筛选框按 Escape 仅清空筛选且不关闭右侧栏，输入法组合期间忽略 Escape", async () => {
  const scope = { project_id: "p", channel_id: "c" };
  const task = { ...scope, id: "t1", title: "修复导出排序", status: "running", revision: 1 };
  const request = vi.fn(async (path: string) => ({ items: path.endsWith("/tasks") ? [task] : [] }));
  const onChat = vi.fn();
  render(
    <AppShell projectsVisible
      projects={<div>项目</div>}
      chat={<div>聊天</div>}
      context={<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} request={request as ApiRequest} />}
      page={null}
      pane="chat"
      contextId="tasks"
      contextLabel="任务"
      status="live"
      layout="full"
      navigation={[]}
      onNavigate={vi.fn()}
      onChat={onChat}
    />,
  );
  fireEvent.click(await screen.findByRole("button", { name: "筛选任务" }));
  const search = await screen.findByRole("searchbox", { name: "筛选任务" });
  expect(await screen.findByRole("button", { name: "修复导出排序 进行中" })).toBeVisible();

  fireEvent.change(search, { target: { value: "不存在" } });
  expect(screen.getByRole("button", { name: "查看全部" })).toBeVisible();

  fireEvent.compositionStart(search);
  fireEvent.keyDown(search, { key: "Escape", isComposing: true });
  fireEvent.keyDown(search, { key: "Escape", keyCode: 229 });
  expect(search).toHaveValue("不存在");
  expect(onChat).not.toHaveBeenCalled();
  fireEvent.compositionEnd(search);

  fireEvent.keyDown(search, { key: "Escape" });
  expect(search).toHaveValue("");
  expect(screen.getByRole("button", { name: "修复导出排序 进行中" })).toBeVisible();
  expect(onChat).not.toHaveBeenCalled();

  fireEvent.keyDown(search, { key: "Escape" });
  expect(screen.queryByRole("searchbox", { name: "筛选任务" })).toBeNull();
  expect(screen.getByRole("button", { name: "筛选任务" })).toHaveFocus();
  expect(onChat).not.toHaveBeenCalled();
});

it("首次加载任务与待办只展示单一读取状态，数据就绪后消失", async () => {
  const scope = { project_id: "p", channel_id: "c" };
  let resolveTasks!: (value: { items: unknown[] }) => void;
  let resolveTodos!: (value: { items: unknown[] }) => void;
  const request = vi.fn((path: string) => new Promise(resolve => {
    if (path.endsWith("/tasks")) resolveTasks = resolve;
    else resolveTodos = resolve;
  }));
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  const statuses = screen.getAllByRole("status");
  expect(statuses).toHaveLength(1);
  expect(statuses[0]).toHaveTextContent("正在读取任务与待办…");
  expect(screen.queryByText("正在读取待办…")).toBeNull();
  expect(screen.queryByText("正在读取任务…")).toBeNull();

  await act(async () => {
    resolveTasks({ items: [] });
  });
  expect(screen.getAllByRole("status")).toHaveLength(1);

  await act(async () => {
    resolveTodos({ items: [] });
  });
  expect(await screen.findByText("本频道暂无任务或待办")).toBeVisible();
  expect(screen.queryByRole("status")).toBeNull();
});

it("委派读取失败后只重读当前任务的进度，不重新分派", async () => {
  const scope = { project_id: "project", channel_id: "channel" };
  const task = { ...scope, id: "report", title: "核对周报", status: "running", revision: 1,
    activity: [{ kind: "delegated", at: "2026-12-15T01:01:00Z", actor: "dev", target: "test" }] };
  let reads = 0;
  const request = vi.fn(async (path: string, _options?: Parameters<ApiRequest>[1]) => {
    if (path.endsWith("/tasks/report")) return task;
    if (path.includes("/tasks/report/delegations")) {
      if (++reads === 1) throw new Error("加载失败");
      return { items: [{ ...scope, id: "qa", task_id: task.id, task_revision: 1, delegate_member_id: "test", state: "reported" }] };
    }
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} focusedTask={task.id} members={[]} request={request as ApiRequest} />);
  const error = await screen.findByRole("alert");
  expect(error).toHaveTextContent("委派进度读取失败");
  fireEvent.click(within(error).getByRole("button", { name: "重新读取委派" }));
  expect(await screen.findByLabelText("委派进度")).toHaveTextContent("已回报");
  expect(screen.queryByRole("alert")).toBeNull();
  expect(reads).toBe(2);
  expect(request.mock.calls.every(([, options]) => !options?.method || options.method === "GET")).toBe(true);
});

it("任务详情展示待依赖的成员、前序和需要核对的原因", async () => {
  const scope = { project_id: "project", channel_id: "channel" };
  const task = { ...scope, id: "game", title: "开发游戏", status: "running", revision: 1, assignee_member_id: "dev",
    assignment: { id: "current" },
    activity: [{ kind: "delegated", at: "2026-12-15T01:01:00Z", actor: "dev", target: "test" }] };
  const members: Member[] = ["开发", "验收", "设计"].map((name, i) => ({ ...scope, id: ["dev", "test", "art"][i], name,
    status: "active", join_kind: "manual", lifecycle: "permanent", created_at: "2026-12-15T01:00:00Z" }));
  const request = vi.fn(async (endpoint: string) => {
    if (endpoint.endsWith("/tasks")) return { items: [task] };
    if (endpoint.endsWith("/tasks/game")) return task;
    if (endpoint.includes("/tasks/game/delegations")) return { items: [
      { ...scope, id: "old", task_id: "game", task_revision: 1, assignment_id: "old", delegate_member_id: "test", state: "failed" },
      { ...scope, id: "qa", task_id: "game", task_revision: 1, assignment_id: "current", delegate_member_id: "test", state: "waiting_dependencies", depends_on: ["owner", "visual"] },
      { ...scope, id: "copy", task_id: "game", task_revision: 1, assignment_id: "current", delegate_member_id: "copy", state: "reported" },
      { ...scope, id: "visual", task_id: "game", task_revision: 1, assignment_id: "current", delegate_member_id: "art", state: "awaiting_reconciliation", attention_reason: "外部操作未核对" },
    ] };
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} focusedTask="game" members={members} request={request as ApiRequest} />);
  const rows = await screen.findByLabelText("委派进度");
  const progress = screen.getByRole("progressbar", { name: "委派回报" });
  expect(progress).toHaveAttribute("aria-valuenow", "1");
  expect(progress).toHaveAttribute("aria-valuemax", "3");
  expect(progress).toHaveAttribute("aria-valuetext", "已回报 1 / 3");
  expect(rows).toHaveTextContent("验收 等待依赖");
  expect(rows).toHaveTextContent("等待开发、设计交回");
  expect(rows).toHaveTextContent("设计 待核对");
  expect(rows).toHaveTextContent("外部操作未核对");
  expect(rows).not.toHaveTextContent("执行失败");
});

it("英文待办紧凑日期只显示月日，保留待办标题原文", async () => {
  const scope = { project_id: "p", channel_id: "c" };
  const created_at = new Date(2001, 0, 5, 12).toISOString();
  const request = async (path: string) => ({ items: path.includes("/todos") ? [{ id: "1", title: "记下想法", done: false, created_at }] : [] });
  await setLocale("en-US");
  const view = render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  try {
    const row = (await screen.findByText("记下想法")).closest(".todo-row");
    expect(row?.querySelector("time")?.textContent).toBe("01/05");
  } finally {
    view.unmount();
    await setLocale("zh-CN");
  }
});
