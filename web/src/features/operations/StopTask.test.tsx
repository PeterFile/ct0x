import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { holdDialogExit, stubDialogMethods } from "../../test/dialog";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

stubDialogMethods();

const scope = { project_id: "项目", channel_id: "c" };
const initial = { ...scope, id: "t/2", title: "核对附录", description: "保留每行", revision: 1, status: "running" };
const path = "/api/v1/projects/" + encodeURIComponent(scope.project_id) + "/channels/c/tasks/t%2F2";

it.each(["  ", " 校对来源 ", " 第一条\n第二条 "])("从更多菜单弹窗确认停止全任务，保留原因并在停止后隐藏入口 %s", async reason => {
  let resolve!: () => void;
  let stopped = false;
  const request = vi.fn(async (url: string, _options?: Parameters<ApiRequest>[1]) => {
    if (url === path + "/cancel") {
      await new Promise<void>(done => { resolve = done; });
      stopped = true;
      return { ...initial, status: "stopped" };
    }
    if (url === path) return { ...initial, status: stopped ? "stopped" : "running" };
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} members={[]} focusedTask={initial.id} revision={1} request={request as ApiRequest} />);
  const trigger = await screen.findByRole("button", { name: "更多任务操作" });
  expect(trigger).toHaveAttribute("data-tip", "更多");
  expect(screen.queryByRole("button", { name: "任务管理" })).toBeNull();

  const openStopDialog = () => {
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: "停止任务" }));
    return screen.getByRole("dialog", { name: "停止任务" });
  };

  let modal = openStopDialog();
  let area = within(modal);
  expect(area.getByRole("button", { name: "取消" })).toHaveFocus();
  expect(modal).toHaveAccessibleDescription("将撤销当前委托、取消分派，并向相关活动轮次请求取消。执行资源以各轮终态回执为准。");
  expect(area.getByText("停止整个“核对附录”任务")).toBeVisible();
  expect(area.getByText("将撤销当前委托、取消分派，并向相关活动轮次请求取消。执行资源以各轮终态回执为准。")).toBeVisible();
  expect(area.queryByText(/执行记录与工作树|未提交的工作输入/)).toBeNull();

  let input = area.getByLabelText("停止原因（选填）");
  fireEvent.change(input, { target: { value: reason } });
  fireEvent.keyDown(input, { key: "Enter" });

  fireEvent.compositionStart(input);
  fireEvent.keyDown(input, { key: "Escape" });
  expect(screen.getByRole("dialog", { name: "停止任务" })).toBeVisible();
  fireEvent.click(area.getByRole("button", { name: "确认停止任务" }));
  expect(request.mock.calls.filter(([, options]) => options?.method === "POST")).toHaveLength(0);
  fireEvent.compositionEnd(input);

  fireEvent.keyDown(input, { key: "Escape" });
  expect(screen.queryByRole("dialog", { name: "停止任务" })).toBeNull();
  expect(trigger).toHaveFocus();

  modal = openStopDialog();
  area = within(modal);
  expect(area.getByLabelText("停止原因（选填）")).toHaveValue(reason);
  fireEvent.click(area.getByRole("button", { name: "取消" }));
  expect(screen.queryByRole("dialog", { name: "停止任务" })).toBeNull();
  expect(trigger).toHaveFocus();

  modal = openStopDialog();
  fireEvent.click(modal);
  expect(screen.queryByRole("dialog", { name: "停止任务" })).toBeNull();
  expect(trigger).toHaveFocus();

  modal = openStopDialog();
  area = within(modal);
  input = area.getByLabelText("停止原因（选填）");
  expect(input).toHaveValue(reason);
  const calls = () => request.mock.calls.filter(([, options]) => options?.method === "POST");
  expect(calls()).toHaveLength(0);

  const submit = area.getByRole("button", { name: "确认停止任务" });
  fireEvent.click(submit);
  expect(submit).toBeDisabled();
  expect(input).toHaveAttribute("readonly");
  expect(area.getByRole("button", { name: "取消" })).toBeDisabled();
  expect(area.getByRole("button", { name: "关闭停止任务" })).toBeDisabled();
  fireEvent.keyDown(modal, { key: "Escape" });
  fireEvent.click(modal);
  expect(screen.getByRole("dialog", { name: "停止任务" })).toBeVisible();
  fireEvent.click(submit);
  expect(calls()).toEqual([[path + "/cancel", { method: "POST", body: reason.trim() ? { reason: reason.trim() } : {} }]]);

  await act(async () => resolve());
  expect(await screen.findByText("任务状态：已停止。执行资源以各轮终态回执为准。")).toBeVisible();
  expect(screen.queryByRole("dialog", { name: "停止任务" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "更多任务操作" }));
  expect(screen.getAllByRole("menuitem").map(item => item.textContent)).toEqual(["任务变更", "工作树"]);
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
  expect(screen.queryByText("停止任务")).toBeNull();
});

it("停止确认从输入框拖到遮罩不会关闭，退场中重开保留原因，原生关闭仍回焦", async () => {
  const request = vi.fn(async (url: string, _options?: Parameters<ApiRequest>[1]) => url === path ? initial : { items: [] });
  render(<OperationsPanel section="tasks" scope={scope} members={[]} focusedTask={initial.id} revision={1} request={request as ApiRequest} />);
  const trigger = await screen.findByRole("button", { name: "更多任务操作" });
  const open = () => {
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: "停止任务" }));
    return screen.getByRole("dialog", { name: "停止任务" });
  };
  const first = open();
  const input = within(first).getByLabelText("停止原因（选填）");
  fireEvent.change(input, { target: { value: "等反馈" } });
  fireEvent.pointerDown(input);
  fireEvent.click(first, { detail: 1 });
  expect(first).toBeVisible();
  const finish = holdDialogExit(first);
  fireEvent(first, new Event("cancel", { cancelable: true }));
  expect(first).toBeInTheDocument();
  expect(trigger).toHaveFocus();
  const next = open();
  await act(async () => finish());
  expect(within(next).getByLabelText("停止原因（选填）")).toHaveValue("等反馈");
  expect(within(next).getByRole("button", { name: "取消" })).toHaveFocus();
  await act(async () => (next as HTMLDialogElement).close());
  expect(trigger).toHaveFocus();
  expect(next).not.toBeInTheDocument();
  expect(request.mock.calls.filter(([, options]) => options?.method === "POST")).toHaveLength(0);
});

it("归档任务保留目标展示，不展示停止任务入口", async () => {
  const discuss = vi.fn();
  const request = vi.fn(async (url: string) => url === path ? initial : { items: [] });
  const { rerender } = render(
    <OperationsPanel section="tasks" scope={scope} members={[]} focusedTask={initial.id} revision={1}
      request={request as ApiRequest} readOnly />,
  );
  expect(await screen.findByText("保留每行")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "更多任务操作" }));
  expect(screen.getAllByRole("menuitem").map(item => item.textContent)).toEqual(["任务变更", "工作树"]);
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
  expect(screen.queryByText("停止任务")).toBeNull();

  rerender(
    <OperationsPanel section="tasks" scope={scope} members={[]} focusedTask={initial.id} revision={1}
      request={request as ApiRequest} readOnly onDiscussTask={discuss} />,
  );
  fireEvent.click(await screen.findByRole("button", { name: "更多任务操作" }));
  const menu = screen.getByRole("menu", { name: "任务操作" });
  expect(within(menu).getAllByRole("menuitem").map(item => item.textContent)).toEqual(["在频道引用任务", "任务变更", "工作树"]);
  expect(within(menu).queryByRole("menuitem", { name: "停止任务" })).toBeNull();
});

it("停止失败时在弹窗内展示唯一错误提示并保留原因，关闭后清除错误，重试成功后在顶栏展示回执", async () => {
  let attempts = 0;
  let stopped = false;
  const request = vi.fn(async (url: string) => {
    if (url === path + "/cancel") {
      attempts++;
      if (attempts <= 2) throw { status: 409, problem: { message: "任务状态已变化" } };
      stopped = true;
      return { ...initial, status: "stopped" };
    }
    if (url === path) return { ...initial, status: stopped ? "stopped" : "running" };
    return { items: [] };
  });
  const { container } = render(
    <OperationsPanel section="tasks" scope={scope} members={[]} focusedTask={initial.id} revision={1} request={request as ApiRequest} />,
  );
  const trigger = await screen.findByRole("button", { name: "更多任务操作" });
  const openStopDialog = () => {
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: "停止任务" }));
    return screen.getByRole("dialog", { name: "停止任务" });
  };

  let modal = openStopDialog();
  let area = within(modal);
  fireEvent.change(area.getByLabelText("停止原因（选填）"), { target: { value: "需求变更" } });
  fireEvent.click(area.getByRole("button", { name: "确认停止任务" }));

  expect(await area.findByRole("alert")).toHaveTextContent("任务状态已变化");
  expect(screen.getAllByRole("alert")).toHaveLength(1);
  expect(modal).toBeVisible();
  expect(container.querySelector(".ops-header [role=alert]")).toBeNull();
  expect(area.getByLabelText("停止原因（选填）")).toHaveValue("需求变更");

  fireEvent.click(area.getByRole("button", { name: "取消" }));
  expect(screen.queryByRole("dialog", { name: "停止任务" })).toBeNull();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(container.querySelector(".ops-header [role=alert]")).toBeNull();

  modal = openStopDialog();
  area = within(modal);
  expect(area.getByLabelText("停止原因（选填）")).toHaveValue("需求变更");
  fireEvent.click(area.getByRole("button", { name: "确认停止任务" }));
  expect(await area.findByRole("alert")).toHaveTextContent("任务状态已变化");
  expect(screen.getAllByRole("alert")).toHaveLength(1);

  fireEvent.click(area.getByRole("button", { name: "确认停止任务" }));
  const receipt = await screen.findByText("任务状态：已停止。执行资源以各轮终态回执为准。");
  expect(receipt).toBeVisible();
  expect(container.querySelector(".ops-header")?.contains(receipt)).toBe(true);
  expect(screen.queryByRole("dialog", { name: "停止任务" })).toBeNull();
  expect(screen.queryByRole("alert")).toBeNull();
});
