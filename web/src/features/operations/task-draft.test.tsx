import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { App } from "../../App";
import { stubDialogMethods } from "../../test/dialog";

stubDialogMethods();
afterEach(() => vi.unstubAllGlobals());

const goal = "核对导出字段顺序";
const acceptance = "空结果必须保留一行表头";
const submit = () => screen.getByRole("button", { name: "创建任务" });
const click = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
const change = (name: string, value: string) => fireEvent.change(screen.getByLabelText(name), { target: { value } });

async function start() {
  localStorage.clear();
  const scope = { project_id: "studio", channel_id: "chat" };
  const member = { ...scope, id: "one", name: "林间", status: "active" };
  const task = { ...scope, id: "upstream", title: "核对旧版订单样本", status: "submitted", revision: 2, current_submission_id: "submission" };
  const message = { ...scope, id: "origin", sequence: 1, sender_id: member.id, source_kind: "member", content: "请核对列顺序",
    created_at: "2026-12-12T01:00:00Z", task_id: task.id };
  const writes: { path: string; body: unknown; key: string | null }[] = [];
  const fixture = { writes, member, tasks: [task], fail: false, version: 2 };
  const page = (items: unknown[]) => Response.json({ items });
  vi.stubGlobal("fetch", async (source: string, init?: RequestInit) => {
    const path = new URL(source, "http://localhost").pathname;
    if (init?.method === "POST") {
      const body = JSON.parse(String(init.body));
      writes.push({ path, body, key: new Headers(init.headers).get("Idempotency-Key") });
      if (fixture.fail) throw new TypeError("connection reset");
      return Response.json({ ...body, ...scope, id: "created", status: "open" });
    }
    if (path === "/api/v1/me/inbox") return Response.json([]);
    if (path === "/api/v1/workspace") return Response.json({ name: "工作台" });
    if (path.endsWith("/projects")) return page([{ id: "studio", name: "北辰", created_at: message.created_at }, { id: "other", name: "小满", created_at: message.created_at }]);
    if (path.endsWith("/channels")) return page([{ id: "chat", name: "产品讨论", project_id: path.split("/").at(-2) },
      { id: "design", name: "设计评审", project_id: path.split("/").at(-2) }]);
    if (path.endsWith("/providers")) return Response.json([]);
    if (path.endsWith("/members")) return page([member]);
    if (path.endsWith("/messages")) return page([message]);
    if (path.endsWith("/tasks")) return page(fixture.tasks);
    if (path.endsWith("/tasks/upstream")) return Response.json(fixture.tasks[0] ?? {}, { status: fixture.tasks.length ? 200 : 404 });
    if (path.endsWith("/tasks/upstream/submissions")) {
      if (!source.includes("before=older")) return Response.json({ items: [], next_cursor: "older" });
      return page([{ id: "submission", task_id: task.id, task_revision: fixture.version, summary: "保留第一列" }]);
    }
    if (path.endsWith("/tasks/created")) return Response.json({ ...scope, title: goal, id: "created", status: "open" });
    return page([]);
  });
  await act(async () => { render(<App />); });
  await screen.findByText(message.content);
  click("回复");
  change("消息", "聊天也保留");
  click("任务");
  click("新建任务");
  change("任务目标", goal);
  change("验收条件", acceptance);
  fireEvent.click(screen.getByText("说明、负责人、验证和依赖"));
  change("负责成员", member.id);
  fireEvent.click(screen.getByText("任务依赖"));
  const form = within(screen.getByRole("region", { name: "新建任务" }));
  await form.findByRole("option", { name: task.title });
  change("上游任务", task.id);
  change("依赖就绪条件", "verified");
  return fixture;
}

it("切换成员、搜索、频道和项目可恢复新建任务及聊天引用，跳回已有任务时不覆盖草稿", async () => {
  const { writes } = await start();
  const pane = screen.getByRole("complementary", { name: "频道详情" });
  const field = screen.getByLabelText<HTMLInputElement>("任务目标");
  field.setSelectionRange(2, 4);
  fireEvent.blur(field);
  click("搜索负责成员");
  const search = screen.getByRole("combobox", { name: "搜索负责成员" });
  fireEvent.change(search, { target: { value: "林" } });
  fireEvent.keyDown(search, { key: "Escape" });
  fireEvent.scroll(pane, { target: { scrollTop: 160 } });
  click("成员");
  pane.scrollTop = 0;
  click("任务");
  expect(screen.getByLabelText("任务目标")).toHaveValue(goal);
  expect(pane.scrollTop).toBe(160);
  const restored = screen.getByLabelText<HTMLInputElement>("任务目标");
  expect([restored.selectionStart, restored.selectionEnd]).toEqual([2, 4]);
  click("搜索历史");
  click("任务");
  expect(screen.getByLabelText("验收条件")).toHaveValue(acceptance);
  click("设计评审");
  click("任务");
  expect(screen.queryByLabelText("任务目标")).toBeNull();
  click("新建任务");
  expect(screen.getByLabelText("任务目标")).toHaveValue("");
  change("任务目标", "另一份草稿");
  click("小满");
  await screen.findByRole("button", { name: "产品讨论" });
  click("产品讨论");
  click("任务");
  expect(screen.queryByLabelText("任务目标")).toBeNull();
  click("北辰");
  fireEvent.click(await screen.findByRole("button", { name: "产品讨论" }));
  await screen.findByText("请核对列顺序");
  expect(screen.getByLabelText("消息")).toHaveValue("聊天也保留");
  expect(screen.getByRole("button", { name: "取消引用" })).toBeVisible();
  click("查看关联任务");
  await screen.findByRole("region", { name: "任务详情" });
  click("成员");
  click("任务");
  expect(screen.getByLabelText("任务目标")).toHaveValue(goal);
  expect(screen.getByLabelText("验收条件")).toHaveValue(acceptance);
  expect(screen.getByLabelText("负责成员")).toHaveValue("one");
  await waitFor(() => expect(screen.getByLabelText("上游任务")).toHaveValue("upstream"));
  expect(screen.getByLabelText("依赖就绪条件")).toHaveValue("verified");
  expect(writes).toHaveLength(0);
  click("丢弃草稿");
  click("继续编辑");
  expect(screen.getByLabelText("任务目标")).toHaveValue(goal);
  click("丢弃草稿");
  click("确认丢弃");
  click("新建任务");
  expect(screen.getByLabelText("任务目标")).toHaveValue("");
  click("设计评审");
  click("任务");
  expect(screen.getByLabelText("任务目标")).toHaveValue("另一份草稿");
});

it("恢复时上游和成员已失效，保留文本并要求修正，不提交失效数据", async () => {
  const { writes, tasks, member } = await start();
  member.status = "left";
  tasks.length = 0;
  click("设计评审");
  click("产品讨论");
  await screen.findByText("请核对列顺序");
  click("任务");
  expect(await screen.findByText(/负责成员已不可用/)).toBeVisible();
  expect(await screen.findByText(/上游任务已不可用/)).toBeVisible();
  expect(submit()).toBeDisabled();
  fireEvent.submit(submit().closest("form")!);
  expect(writes).toHaveLength(0);
  change("负责成员", "");
  change("上游任务", "");
  expect(submit()).toBeEnabled();
  fireEvent.click(submit());
  await screen.findByText("任务已登记。");
  expect(writes).toHaveLength(1);
  expect(writes[0].body).toStrictEqual({ title: goal, acceptance, kind: "general", verification_required: false });
  click("成员");
  click("任务");
  expect(screen.queryByLabelText("任务目标")).toBeNull();
});

it("恢复分页钉选和可选项，版本失效时不可沿用旧选择提交", async () => {
  const fixture = await start();
  change("任务类型", "coding");
  change("说明与约束", "只检查导出模块");
  fireEvent.click(screen.getByLabelText("要求独立验证"));
  expect(screen.queryByLabelText("请求工作区写入")).toBeNull();
  fireEvent.click(screen.getByLabelText("钉选上游提交版本"));
  fireEvent.click(await screen.findByRole("button", { name: "下一页" }));
  const option = await screen.findByRole<HTMLOptionElement>("option", { name: /保留第一列/ });
  change("上游提交版本", option.value);
  click("成员");
  click("任务");
  expect(await screen.findByLabelText("上游提交版本")).toHaveValue(option.value);
  expect(screen.getByLabelText("说明与约束")).toHaveValue("只检查导出模块");
  expect(screen.getByLabelText("任务类型")).toHaveValue("coding");
  expect(screen.getByLabelText("要求独立验证")).toBeChecked();
  expect(screen.queryByLabelText("请求工作区写入")).toBeNull();
  expect(submit()).toBeEnabled();
  click("成员");
  fixture.version = 3;
  click("任务");
  expect(await screen.findByText(/找不到原提交版本/)).toBeVisible();
  expect(submit()).toBeDisabled();
  fireEvent.submit(submit().closest("form")!);
  expect(fixture.writes).toHaveLength(0);
});

it.each([false, true])("请求中断时保留草稿，重试原请求只清理未改动的任务。已修改 %s", async edited => {
  const fixture = await start();
  fixture.fail = true;
  fireEvent.click(submit());
  await screen.findByText(/写入结果未知/);
  click("成员");
  click("任务");
  expect(screen.getByLabelText("任务目标")).toHaveValue(goal);
  if (edited) change("任务目标", "修改后的目标");
  fixture.fail = false;
  click("写入待确认");
  click("重试原请求");
  await screen.findByText("已收到任务请求的回执。");
  expect(fixture.writes).toHaveLength(2);
  expect(fixture.writes[0].key).toBeTruthy();
  expect(fixture.writes[0]).toEqual(fixture.writes[1]);
  expect(fixture.writes[0].body).toMatchObject({ title: goal, acceptance, assignee_member_id: "one",
    dependencies: [{ dependency_task_id: "upstream", ready_when: "verified" }] });
  click("聊天");
  click("任务");
  if (edited) expect(screen.getByLabelText("任务目标")).toHaveValue("修改后的目标");
  else expect(screen.queryByLabelText("任务目标")).toBeNull();
  expect(screen.getByLabelText("消息")).toHaveValue("聊天也保留");
});

it.each(["submitted", "verified"])("恢复时保留历史钉选，但 %s 条件不能使用同版已被取代的提交", async condition => {
  const fixture = await start();
  change("依赖就绪条件", condition);
  fireEvent.click(screen.getByLabelText("钉选上游提交版本"));
  fireEvent.click(await screen.findByRole("button", { name: "下一页" }));
  const option = await screen.findByRole<HTMLOptionElement>("option", { name: /保留第一列/ });
  change("上游提交版本", option.value);
  expect(submit()).toBeEnabled();
  click("成员");
  fixture.tasks[0].current_submission_id = "replacement";
  click("任务");
  expect(await screen.findByLabelText("上游提交版本")).toHaveValue(option.value);
  expect(submit()).toBeDisabled();
  expect(screen.getByRole("alert")).toHaveTextContent("上游任务的当前提交已变化");
  fireEvent.submit(submit().closest("form")!);
  expect(fixture.writes).toHaveLength(0);
  fireEvent.click(screen.getByLabelText("钉选上游提交版本"));
  expect(submit()).toBeEnabled();
});
