import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import OperationsPanel from ".";
import { pendingWrites, request } from "../../api/client";
import type { TaskGraphNode } from "../../api/types";
import { holdDialogExit, stubDialogMethods } from "../../test/dialog";
import { type ApiRequest } from "./shared";

stubDialogMethods();
afterEach(() => {
  localStorage.clear();
  vi.unstubAllGlobals();
});

const scope = { project_id: "p", channel_id: "c" };
const channel = "/api/v1/projects/p/channels/c";
const tasks = channel + "/tasks";
const root: TaskGraphNode = { id: "a", title: "核对数量", status: "running", editable: false, assignee_member_id: "one", depends_on: [] };
const second: TaskGraphNode = { ...root, id: "b", title: "整理退货" };
const report: TaskGraphNode = { ...root, id: "c", title: "生成周报", editable: true, status: "waiting_dependencies", depends_on: ["a"] };
const review: TaskGraphNode = { ...report, id: "d", title: "复核周报", depends_on: ["c"] };

function setup(nodes: TaskGraphNode[], id = report.id, readOnly = false) {
  const fixture = { nodes, status: 200 };
  const writes: { path: string; method: string; body: unknown }[] = [];
  const request = vi.fn(async (path: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method === "PUT" || options?.method === "POST") {
      writes.push({ path, method: options.method, body: options.body });
      const target = fixture.nodes.find(node => path.startsWith(tasks + "/" + node.id + "/"))!;
      const changed = { ...target, ...scope, ...options.body as object };
      fixture.nodes = fixture.nodes.map(node => node === target ? changed : node);
      return changed;
    }
    if (path === channel + "/task-graph") {
      if (fixture.status !== 200) throw { status: fixture.status, problem: { message: "图暂不可用" } };
      return { nodes: fixture.nodes };
    }
    if (path === tasks) return { items: fixture.nodes };
    if (path === tasks + "/" + id) return { ...scope, ...fixture.nodes.find(node => node.id === id) };
    return { items: [] };
  });
  const panel = (revision: number) => <OperationsPanel section="tasks" focusedTask={id} scope={scope} revision={revision}
    request={request as ApiRequest} readOnly={readOnly} members={[]} />;
  const { rerender } = render(panel(1));
  return { fixture, writes, refresh: (revision: number) => rerender(panel(revision)) };
}

async function openGraph() {
  const trigger = await screen.findByRole("button", { name: "任务依赖图" });
  fireEvent.click(trigger);
  const dialog = screen.getByRole("dialog", { name: "任务依赖图" });
  const view = within(dialog);
  await view.findByRole("combobox", { name: "查看任务" });
  return { view, trigger, dialog };
}

it("在选择框内取消不关闭依赖图，切换任务后再按 Escape 返回入口", async () => {
  const { writes } = setup([root, second, report]);
  const { view, trigger, dialog } = await openGraph();
  const select = view.getByRole("combobox", { name: "查看任务" });
  const option = within(select).getByRole("option", { name: "整理退货" });
  fireEvent.keyDown(option, { key: "Escape" });
  expect(dialog).toBeVisible();
  expect(select).toHaveValue(report.id);
  fireEvent.change(select, { target: { value: second.id } });
  expect(view.getByRole("heading", { name: "整理退货" })).toBeVisible();
  fireEvent.keyDown(select, { key: "Escape" });
  expect(trigger).toHaveFocus();
  expect(writes).toEqual([]);
});

it("依赖草稿先询问放弃，Escape 返回编辑，确认放弃后立即重开不会带回草稿", async () => {
  const { writes } = setup([root, second, report]);
  const { view, trigger, dialog } = await openGraph();
  const check = view.getByRole("checkbox", { name: second.title });
  fireEvent.click(check);
  fireEvent.keyDown(check, { key: "Escape", keyCode: 229 });
  expect(view.getByRole("button", { name: "保存依赖" })).toBeEnabled();
  fireEvent.keyDown(check, { key: "Escape" });
  expect(view.getByText("放弃未保存的依赖修改？")).toBeVisible();
  fireEvent.keyDown(dialog, { key: "Escape" });
  expect(check).toBeChecked();
  expect(check).toBeEnabled();
  fireEvent(dialog, new Event("cancel", { cancelable: true }));
  const finish = holdDialogExit(dialog);
  fireEvent.click(view.getByRole("button", { name: "放弃修改" }));
  expect(dialog).toBeInTheDocument();
  expect(trigger).toHaveFocus();
  const next = await openGraph();
  await act(async () => finish());
  expect(next.dialog).toBeVisible();
  expect(next.view.getByRole("checkbox", { name: second.title })).not.toBeChecked();
  expect(next.view.getByRole("button", { name: "保存依赖" })).toBeDisabled();
  expect(writes).toEqual([]);
});

it("筛选前置任务时回车不提交，组字期间保留筛选，首次取消仅清空搜索", async () => {
  const others = Array.from({ length: 8 }, (_, i) => ({ ...root, id: "other-" + i, title: "其他任务 " + i }));
  const { writes } = setup([root, report, ...others]);
  const { view, dialog } = await openGraph();
  const filter = view.getByRole("searchbox", { name: "筛选前置任务" });
  filter.focus();
  fireEvent.change(filter, { target: { value: "其他" } });
  expect(view.queryByRole("checkbox", { name: root.title })).toBeNull();
  expect(fireEvent.keyDown(filter, { key: "Enter" })).toBe(false);
  fireEvent.keyDown(filter, { key: "Escape", isComposing: true });
  expect(filter).toHaveValue("其他");
  fireEvent.keyDown(filter, { key: "Escape" });
  expect(filter).toHaveFocus();
  expect(filter).toHaveValue("");
  expect(view.getByRole("checkbox", { name: root.title })).toBeChecked();
  expect(dialog).toBeVisible();
  expect(writes).toEqual([]);
});

it("按前置状态分组并在图内保存汇合关系，禁用多级下游并保留实际前置方向", async () => {
  const publish = { ...report, id: "e", title: "发布周报", depends_on: ["d"] };
  const { writes } = setup([root, second, report, review, publish]);
  const waiting = within(await screen.findByRole("region", { name: "待开始" }));
  expect(waiting.getByRole("button", { name: "生成周报 等待前置" })).toBeVisible();
  expect(await screen.findByText("正在等待「核对数量」完成。")).toBeVisible();
  const { view, trigger, dialog } = await openGraph();
  expect(view.getByRole("checkbox", { name: "核对数量" })).toBeChecked();
  expect(view.getByRole("checkbox", { name: "发布周报" })).toBeDisabled();
  expect(view.getByRole("checkbox", { name: "复核周报" })).toHaveAccessibleDescription("会形成环");
  expect(view.queryByRole("checkbox", { name: "生成周报" })).toBeNull();
  fireEvent.click(view.getByRole("checkbox", { name: "整理退货" }));
  const save = view.getByRole("button", { name: "保存依赖" });
  fireEvent.click(save);
  fireEvent.click(save);
  expect(await view.findByText("依赖已保存")).toBeVisible();
  expect(writes).toEqual([{ method: "PUT", path: tasks + "/c/dependencies", body: { expected: ["a"], depends_on: ["a", "b"] } }]);
  expect(await view.findByRole("button", { name: "选择任务 整理退货" })).toBeVisible();
  expect(view.getByRole("button", { name: "选择任务 生成周报" })).toHaveAccessibleDescription(/前置任务为核对数量、整理退货/);
  fireEvent.click(view.getByRole("button", { name: "选择任务 核对数量" }));
  expect(view.queryByRole("button", { name: "保存依赖" })).toBeNull();
  fireEvent.keyDown(dialog, { key: "Escape" });
  expect(trigger).toHaveFocus();
});

it.each([
  ["failed", "重试任务", { active_attempt_id: "attempt" }],
  ["stopped", "恢复任务", { cancelled_at: "2026-12-26T09:10:00Z" }],
] as const)("从多层前置失败追溯到 %s 任务，只恢复当前版本", async (status, action, snapshot) => {
  const { writes } = setup([{ ...root, status, ...snapshot }, { ...report, status: "dependency_failed" },
    { ...review, status: "dependency_failed" }], review.id);
  const attention = within(await screen.findByRole("region", { name: "待你处理" }));
  expect(attention.getByRole("button", { name: "复核周报 前置失败" })).toBeVisible();
  expect(await screen.findByText(status === "failed" ? /「核对数量」执行失败/ : /「核对数量」已停止/)).toBeVisible();
  const { view } = await openGraph();
  fireEvent.click(view.getByRole("button", { name: "选择任务 核对数量" }));
  fireEvent.click(view.getByRole("button", { name: action }));
  expect(await view.findByText("已提交恢复请求")).toBeVisible();
  expect(writes).toEqual([{ path: tasks + "/a/restore", method: "POST", body: snapshot }]);
});

it.each([
  ["failed", "重试", { active_attempt_id: "attempt" }],
  ["stopped", "恢复", { cancelled_at: "2026-12-26T09:10:00Z" }],
] as const)("在 %s 任务详情指明恢复入口", async (status, action, snapshot) => {
  setup([{ ...root, status, ...snapshot }], root.id);
  expect(await screen.findByText(`可在依赖图中${action}本任务。`)).toBeVisible();
  const { view } = await openGraph();
  expect(view.getByRole("button", { name: action + "任务" })).toBeEnabled();
});

it("图刷新失败保留选择，收到并发编辑后禁止以过期前置覆盖他人修改", async () => {
  const { fixture, writes, refresh } = setup([root, second, report]);
  const { view, dialog } = await openGraph();
  fireEvent.click(view.getByRole("checkbox", { name: "整理退货" }));
  fixture.status = 503;
  refresh(2);
  expect(await view.findByText("图暂不可用")).toBeVisible();
  expect(view.getByRole("checkbox", { name: "整理退货" })).toBeChecked();
  expect(view.getByRole("button", { name: "保存依赖" })).toBeDisabled();
  fixture.status = 200;
  fixture.nodes = [root, second, { ...report, depends_on: ["b"] }];
  fireEvent.click(view.getByRole("button", { name: "重新读取任务依赖图" }));
  expect(await view.findByText(/任务或依赖已变更/)).toBeVisible();
  expect(view.getByRole("button", { name: "保存依赖" })).toBeDisabled();
  fireEvent.keyDown(dialog, { key: "Escape" });
  fireEvent.click(view.getByRole("button", { name: "继续编辑" }));
  fireEvent.click(view.getByRole("button", { name: "取消编辑" }));
  expect(view.getByRole("checkbox", { name: "核对数量" })).not.toBeChecked();
  fixture.status = 403;
  refresh(3);
  expect(await view.findByText("图暂不可用")).toBeVisible();
  expect(view.queryByRole("checkbox", { name: "整理退货" })).toBeNull();
  expect(writes).toEqual([]);
});

it("上游重开后已完成下游显示提示，归档频道不允许在图中恢复或编辑前置", async () => {
  const warnings = [{ task_id: root.id, title: root.title, attempt_id: "old" }];
  setup([{ ...root, status: "failed", active_attempt_id: "next" }, { ...report, status: "completed", editable: false, warnings }], report.id, true);
  expect(await screen.findByText(/「核对数量」已重开/)).toBeVisible();
  const { view } = await openGraph();
  expect(view.getByText(/不会自动重跑/)).toBeVisible();
  fireEvent.click(view.getByRole("button", { name: "选择任务 核对数量" }));
  expect(view.queryByRole("button", { name: "重试任务" })).toBeNull();
  expect(view.queryByRole("button", { name: "保存依赖" })).toBeNull();
});

it("创建或修改回执的前置集合不符、恢复任务不符时保留原请求，允许按原键重试", async () => {
  localStorage.clear();
  const valid = { ...scope, ...report, depends_on: ["b", "a"] };
  const fetch = vi.fn();
  vi.stubGlobal("fetch", fetch);
  for (const [path, method, body, mismatch] of [
    [channel + "/subareas", "POST", { title: report.title, depends_on: ["a", "b"] }, { ...valid, depends_on: ["a"] }],
    [tasks + "/c/dependencies", "PUT", { expected: ["a"], depends_on: ["a", "b"] }, { ...valid, depends_on: ["a", "a"] }],
    [tasks + "/c/restore", "POST", { active_attempt_id: "previous" }, { ...valid, id: "other" }],
  ] as const) {
    fetch.mockResolvedValueOnce(Response.json(mismatch)).mockResolvedValueOnce(Response.json(valid));
    await expect(request(path, { method, body })).rejects.toMatchObject({ status: 0 });
    const [pending] = pendingWrites();
    expect(pending.body).toEqual(body);
    await expect(request(path, pending)).resolves.toEqual(valid);
    expect(fetch.mock.calls.at(-1)?.[1].headers["Idempotency-Key"]).toBe(pending.key);
    expect(pendingWrites()).toHaveLength(0);
  }
});
