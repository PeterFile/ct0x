import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

it.each([["completed", "已完成"], ["cancelled", "已停止"]])("任务%s只保留执行记录、工作树和继续讨论的入口，返回列表时恢复焦点", async (status, label) => {
  const scope = { project_id: "project", channel_id: "channel" };
  const path = "/api/v1/projects/project/channels/channel/tasks";
  const task = { ...scope, id: "report", title: "核对样例", status, revision: 2,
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
  expect(page.queryByText(/修复来源|依赖与版本钉选|提交与验收|人工验收|提交任务结果|取消任务并撤销授权/)).toBeNull();
  fireEvent.click(page.getByText("任务内协作"));
  expect(await page.findByText("没有委派记录。")).toBeVisible();
  expect(page.queryByText(/独立验证/)).toBeNull();
  fireEvent.click(page.getByText("执行记录与工作树"));
  expect(await page.findByRole("button", { name: "查看变更" })).toBeEnabled();
  expect(page.queryByRole("button", { name: "启动任务执行" })).toBeNull();
  fireEvent.click(page.getByText("工作输入与约束版本"));
  expect(page.queryByLabelText("补充输入")).toBeNull();
  expect(request.mock.calls.some(([endpoint]) => /\/(verifica|submissions|reviews)/.test(endpoint))).toBe(false);
  fireEvent.click(page.getByRole("button", { name: "在频道引用任务" }));
  expect(discuss).toHaveBeenCalledWith({ id: task.id, title: task.title });
  fireEvent.click(screen.getByRole("button", { name: "返回任务列表" }));
  expect(trigger).toHaveFocus();
  expect(screen.queryByRole("region", { name: "任务详情" })).toBeNull();
});
