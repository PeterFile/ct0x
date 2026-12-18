import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import OperationsPanel from ".";
import type { Decision } from "../../api/types";
import type { ApiRequest } from "./shared";

it.each([["completed", "已完成"], ["stopped", "已停止"]])("任务%s只保留执行记录、工作树和继续讨论的入口，返回列表时恢复焦点", async (status, label) => {
  const scope = { project_id: "project", channel_id: "channel" };
  const path = "/api/v1/projects/project/channels/channel/tasks";
  const task = { ...scope, id: "report", title: "核对样例", status, revision: 2, startable: false,
    ...(status === "completed" ? { completed_attempt_id: "last", completed_at: "2026-12-13T01:00:00Z" } : { cancel_reason: "已暂停需求" }) };
  const request = vi.fn(async (endpoint: string) => {
    if (endpoint === path) return { items: [task] };
    if (endpoint === path + "/report") return task;
    if (endpoint === path + "/report/attempts") return { items: [{
      ...scope, id: "last", task_id: task.id, state: status === "completed" ? "succeeded" : "aborted", worktree: { state: "active" },
    }] };
    return { items: [] };
  });
  const discuss = vi.fn();
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} request={request as ApiRequest} onDiscussTask={discuss} />);
  const trigger = await screen.findByRole("button", { name: `核对样例 · ${label}` });
  expect(screen.queryByLabelText("任务目标")).toBeNull();
  fireEvent.click(trigger);
  const detail = screen.getByRole("region", { name: "任务详情" });
  expect(detail).toHaveFocus();
  const page = within(detail);
  expect(await page.findByText(label)).toBeVisible();
  expect(page.getByText(status === "completed" ? "完成时间" : "已暂停需求")).toBeVisible();
  expect(page.queryByText(/修复来源|依赖与版本钉选|提交与验收|人工验收|提交任务结果|停止任务/)).toBeNull();
  fireEvent.click(page.getByText("任务内协作"));
  expect(await page.findByText("没有委派记录。")).toBeVisible();
  expect(page.queryByText(/独立验证|等待负责人开始执行/)).toBeNull();
  fireEvent.click(page.getByText("执行记录与工作树"));
  expect(await page.findByRole("button", { name: "查看变更" })).toBeEnabled();
  expect(page.queryByRole("button", { name: /启动任务执行|重试执行/ })).toBeNull();
  fireEvent.click(page.getByText("工作输入与约束版本"));
  expect(page.queryByLabelText("补充输入")).toBeNull();
  expect(request.mock.calls.some(([endpoint]) => /\/(verifica|submissions|reviews)/.test(endpoint))).toBe(false);
  fireEvent.click(page.getByRole("button", { name: "在频道引用任务" }));
  expect(discuss).toHaveBeenCalledWith({ id: task.id, title: task.title });
  fireEvent.click(screen.getByRole("button", { name: "返回任务列表" }));
  expect(trigger).toHaveFocus();
  expect(screen.queryByRole("region", { name: "任务详情" })).toBeNull();
});

it.each([
  ["queued", "等待执行", true, "启动任务执行"],
  ["queued", "等待执行", false, ""],
  ["running", "执行中", false, ""],
  ["waiting_answer", "等待回答", false, ""],
  ["blocked", "受阻", false, ""],
  ["failed", "失败", false, ""],
  ["failed", "失败", true, "重试执行"],
] as const)("任务 %s 显示为%s，允许启动 %s", async (status, label, startable, command) => {
  const scope = { project_id: "project", channel_id: "channel" };
  const task = { ...scope, id: "report", title: "核对样例", status, revision: 2 };
  const request = vi.fn(async (path: string) => {
    if (path.endsWith("/tasks")) return { items: [task] };
    if (path.endsWith("/tasks/report")) return { ...task, startable };
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: "核对样例 · " + label }));
  const pane = within(screen.getByRole("region", { name: "任务详情" }));
  expect(await pane.findByText(label)).toBeVisible();
  expect(pane.getByText("停止任务")).toBeVisible();
  fireEvent.click(pane.getByText("执行记录与工作树"));
  await pane.findByText("没有执行记录。");
  const action = pane.queryByRole("button", { name: /启动任务执行|重试执行/ });
  if (command) expect(action).toHaveTextContent(command);
  else expect(action).toBeNull();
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
  expect(pane.getByRole("button", { name: "提交答复" })).toBeDisabled();
  fireEvent.click(pane.getByText("工作输入与约束版本"));
  expect(pane.queryByLabelText("补充输入")).toBeNull();
  fireEvent.click(pane.getByText("任务内协作"));
  expect(await pane.findByText("没有委派记录。")).toBeVisible();
  expect(pane.queryByText("等待负责人开始执行。")).toBeNull();
  rerender(renderPanel({ ...handover, expires_at: "2000-01-01T00:00:00Z" }));
  expect(await pane.findByText("问题已过期，无法作答。")).toBeVisible();
  expect(pane.queryByRole("button", { name: "提交答复" })).toBeNull();
});

it.each([["partial", "部分完成"], ["awaiting_review", "待验收"]])("保留未完成的交付状态 %s", async (status, label) => {
  const scope = { project_id: "project", channel_id: "channel" };
  const task = { ...scope, id: "todo", title: "账号与共享", status, revision: 1 };
  const request = async () => ({ items: [task] });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  expect(await screen.findByRole("button", { name: `账号与共享 · ${label}` })).toBeVisible();
  expect(screen.queryByText("已完成")).toBeNull();
});
