import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites, request } from "../../api/client";
import OperationsPanel from ".";

const scope = { project_id: "p", channel_id: "c" };
const path = "/api/v1/projects/p/channels/c/tasks/t";
const selection = { id: "switch", turn_id: "source", status: "ready", target: { provider_id: "codex", model: "mini", thinking_level: "high" } };
const task = { ...scope, id: "t", title: "复核目录", status: "failed", revision: 1, startable: true,
  active_attempt_id: "failed-run", retry_executor_switch: selection };

afterEach(() => { vi.unstubAllGlobals(); localStorage.clear(); });

async function openDetail(post: () => Promise<Response>, overrides: Partial<typeof task> = {}, readOnly = false) {
  const writes: { path: string; body: unknown }[] = [];
  const detail: Partial<typeof task> = { ...task, ...overrides };
  vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
    if (init?.method === "POST") {
      writes.push({ path: url, body: JSON.parse(String(init.body)) });
      return post();
    }
    return Response.json(url === path ? detail : { items: [] });
  });
  await act(async () => {
    render(<OperationsPanel section="tasks" scope={scope} focusedTask={task.id} revision={1} members={[]} request={request} readOnly={readOnly} />);
  });
  return { detail, writes, pane: within(screen.getByRole("region", { name: "任务详情" })) };
}

it("重试切换仅按原目标和当前失败的执行提交一次，收到回执后刷新任务", async () => {
  let finish!: () => void;
  const { pane, writes, detail } = await openDetail(async () => {
    await new Promise<void>(resolve => { finish = resolve; });
    detail.status = "running";
    detail.startable = false;
    return Response.json({ ...scope, task_id: "t", id: "new", state: "starting" });
  });
  const warning = within(pane.getByRole("region", { name: "切换未启动" }));
  expect(warning.queryByRole("alert")).toBeNull();
  const retry = warning.getByRole("button", { name: "重试切换" });
  expect(retry).toHaveAccessibleDescription(/切换未启动.*未接收.*codex mini 高/);
  expect(writes).toEqual([]);
  fireEvent.click(retry);
  expect(retry).toBeDisabled();
  fireEvent.click(retry);
  expect(writes).toEqual([{ path: path + "/attempts", body: { switch_id: "switch", active_attempt_id: "failed-run" } }]);
  await act(async () => { finish(); });
  expect(pane.getByText("进行中")).toBeVisible();
  expect(pane.queryByRole("button", { name: "重试切换" })).toBeNull();
});

it("重试切换过期后重新核对详情，普通可启动的失败任务没有重试切换入口", async () => {
  const { pane, detail, writes } = await openDetail(async () => {
    delete detail.retry_executor_switch;
    return Response.json({ error: { code: "conflict", message: "当前切换请求已变化。" } }, { status: 409 });
  });
  await act(async () => { fireEvent.click(pane.getByRole("button", { name: "重试切换" })); });
  expect(screen.getByRole("alert")).toHaveTextContent("当前切换请求已变化");
  expect(pane.queryByRole("button", { name: "重试切换" })).toBeNull();
  expect(writes).toHaveLength(1);
});

it("重试切换收到旧执行回执时保留原请求，不重复启动", async () => {
  const { pane, writes } = await openDetail(async () => Response.json({ ...scope, task_id: "t", id: "failed-run", state: "starting" }));
  const retry = pane.getByRole("button", { name: "重试切换" });
  await act(async () => { fireEvent.click(retry); });
  expect(retry).toBeDisabled();
  expect(pane.getByText(/写入待确认/)).toBeVisible();
  expect(pendingWrites()).toMatchObject([{ path: path + "/attempts", body: { switch_id: "switch", active_attempt_id: "failed-run" } }]);
  fireEvent.click(retry);
  expect(writes).toHaveLength(1);
});

it.each([
  { readOnly: true },
  { active_attempt_id: undefined },
  { startable: false },
  { retry_executor_switch: { ...selection, status: "waiting" } },
])("重试切换条件不完整或只读时隐藏入口 %j", async ({ readOnly, ...overrides }) => {
  const { pane, writes } = await openDetail(async () => Response.json({}), overrides, readOnly);
  expect(pane.getByText("执行失败")).toBeVisible();
  expect(pane.queryByRole("button", { name: "重试切换" })).toBeNull();
  expect(writes).toEqual([]);
});
