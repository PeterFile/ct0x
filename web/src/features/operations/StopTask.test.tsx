import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

const scope = { project_id: "项目", channel_id: "c" };
const initial = { ...scope, id: "t/2", title: "核对附录", description: "保留每行", revision: 1, status: "running" };
const path = "/api/v1/projects/" + encodeURIComponent(scope.project_id) + "/channels/c/tasks/t%2F2";

it.each(["  ", " 校对来源 "])("停止全任务要明确确认，保留原因并按回执刷新 %s", async reason => {
  let resolve!: () => void;
  let stopped = false;
  const request = vi.fn(async (url: string, _options?: Parameters<ApiRequest>[1]) => {
    if (url === path + "/cancel") {
      await new Promise<void>(done => { resolve = done; });
      stopped = true;
      return { ...initial, status: "stopped" };
    }
    if (url === path) return { ...initial, status: stopped ? "stopped" : "running" };
    if (url === path + "/attempts") return { items: [{ id: "a", state: stopped ? "cancel_requested" : "running" }] };
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} members={[]} focusedTask={initial.id} revision={1} request={request as ApiRequest} />);
  const manage = await screen.findByRole("button", { name: "任务管理" });
  fireEvent.click(manage);
  const stop = screen.getByText("停止任务");
  const operations = screen.getByRole("region", { name: "任务管理" });
  expect(screen.getByText("保留每行").compareDocumentPosition(operations) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  fireEvent.click(stop);
  const area = within(stop.closest("details")!);
  expect(area.getByText("停止整个“核对附录”任务")).toBeVisible();
  expect(area.getByText(/撤销当前委托、取消分派/)).toBeVisible();
  const input = area.getByLabelText("停止原因 · 选填");
  fireEvent.change(input, { target: { value: reason } });
  fireEvent.keyDown(input, { key: "Enter" });
  fireEvent.keyDown(input, { key: "Escape" });
  expect(stop).toHaveFocus();
  expect(stop.closest("details")).not.toHaveAttribute("open");
  fireEvent.click(stop);
  fireEvent.click(area.getByRole("button", { name: "收起" }));
  fireEvent.click(stop);
  expect(input).toHaveValue(reason);
  const calls = () => request.mock.calls.filter(([, options]) => options?.method === "POST");
  expect(calls()).toHaveLength(0);
  const submit = area.getByRole("button", { name: "确认停止任务" });
  fireEvent.click(submit);
  expect(submit).toBeDisabled();
  fireEvent.click(submit);
  expect(calls()).toEqual([[path + "/cancel", { method: "POST", body: reason.trim() ? { reason: reason.trim() } : {} }]]);
  await act(async () => resolve());
  expect(await screen.findByText(/任务状态：已停止。执行资源以各轮终态回执为准/)).toBeVisible();
  expect(await screen.findByText("有执行取消中")).toBeVisible();
  expect(screen.queryByText("停止任务")).toBeNull();
});

it("归档保留目标和异常提示，不展示停止全任务入口", async () => {
  const request = vi.fn(async (url: string) => url === path ? initial :
    url === path + "/attempts" ? { items: [{ id: "a", state: "unknown" }] } : { items: [] });
  const { container } = render(<OperationsPanel section="tasks" scope={scope} members={[]} focusedTask={initial.id} revision={1}
    request={request as ApiRequest} readOnly />);
  const trigger = await screen.findByRole("button", { name: "有执行待核对 · 查看执行记录" });
  expect(container.querySelector(".task-attempt-warning")).toBeNull();
  expect(trigger.closest(".task-timeline-card")).toBeTruthy();
  fireEvent.click(trigger);
  expect(screen.getByText("有执行待核对").closest("details")).toHaveAttribute("open");
  expect(screen.queryByText("停止任务")).toBeNull();
  expect(screen.getByText("保留每行")).toBeVisible();
});
