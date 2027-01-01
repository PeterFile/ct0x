import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { App } from "../../App";
import { pendingWrites, request } from "../../api/client";
import { stubDialogMethods } from "../../test/dialog";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";
import { summarizeTaskSourceTitle } from "./TaskSources";

stubDialogMethods();
afterEach(() => vi.unstubAllGlobals());

const goal = "核对导出字段顺序";
const submit = () => screen.getByRole("button", { name: "创建并开始" });
const click = (name: string, root = document.body) => fireEvent.click(within(root).getByRole("button", { name }));
const change = (name: string, value: string) => fireEvent.change(screen.getByLabelText(name), { target: { value } });

it.each([{ channel_id: "other" }, { title: "不同的任务" }, { assignee_member_id: "unknown" }, { id: "" }])(
  "创建回执不匹配时保留相同请求，不能清理错误目标 %j", async overrides => {
    localStorage.clear();
    const path = "/api/v1/projects/p/channels/c/subareas";
    const body = { title: goal, assignee_member_id: "one" };
    const task = { ...body, id: "task", project_id: "p", channel_id: "c" };
    const calls = vi.fn().mockResolvedValueOnce(Response.json({ ...task, ...overrides })).mockResolvedValueOnce(Response.json(task));
    vi.stubGlobal("fetch", calls);
    await expect(request(path, { method: "POST", body })).rejects.toMatchObject({ status: 0 });
    expect(pendingWrites()).toHaveLength(1);
    await expect(request(path, pendingWrites()[0])).resolves.toEqual(task);
    expect(pendingWrites()).toHaveLength(0);
    expect(calls.mock.calls[1][1].headers["Idempotency-Key"]).toBe(calls.mock.calls[0][1].headers["Idempotency-Key"]);
  },
);

it.each(["tasks", "subareas"])("核对 %s 的仓库顺序和归属后才清除原写入", async route => {
  localStorage.clear();
  const path = "/api/v1/projects/p/channels/c/" + route;
  const body = { title: goal, repository_ids: ["b", "p"], assignee_member_id: "one" };
  const task = { ...body, id: "task", project_id: "p", channel_id: "c" };
  const calls = vi.fn();
  vi.stubGlobal("fetch", calls);
  for (const changes of [{ repository_ids: ["p", "b"] }, { repository_ids: ["b"] }, { repository_ids: undefined },
    { project_id: "other" }, { assignee_member_id: undefined }]) {
    calls.mockResolvedValueOnce(Response.json({ ...task, ...changes }));
    await expect(request(path, { method: "POST", body })).rejects.toMatchObject({ status: 0 });
    expect(pendingWrites()).toHaveLength(1);
  }
  const [original] = pendingWrites();
  await expect(request(path, { ...original, body: { ...body, repository_ids: ["p", "b"] } })).rejects.toMatchObject({ status: 409 });
  calls.mockResolvedValueOnce(Response.json(task));
  await expect(request(path, original)).resolves.toEqual(task);
  expect(new Set(calls.mock.calls.map(([, options]) => options.headers["Idempotency-Key"]))).toEqual(new Set([original.key]));
  expect(pendingWrites()).toHaveLength(0);
});

const repositories = [
  { project_id: "studio", node_id: "local", id: "studio", primary: true, name: "接口仓", root_path: "/app/api" },
  { project_id: "studio", node_id: "local", id: "web", primary: false, name: "网页仓", root_path: "/app/web" },
];

async function start() {
  history.replaceState(null, "", "/");
  localStorage.clear();
  const scope = { project_id: "studio", channel_id: "chat" };
  const member = { ...scope, id: "one", name: "林间", status: "active" };
  const task = { ...scope, id: "upstream", title: "核对旧版订单样本", status: "completed", revision: 2, completed_attempt_id: "previous" };
  const message = { ...scope, id: "origin", sequence: 1, sender_id: member.id, source_kind: "member", content: "请核对列顺序",
    created_at: "2026-12-12T01:00:00Z", task_id: task.id };
  const writes: { path: string; body: unknown; key: string | null }[] = [];
  const fixture = { writes, member, tasks: [task], fail: false, repositories, unavailable: false };
  const page = (items: unknown[]) => Response.json({ items });
  vi.stubGlobal("fetch", async (source: string, init?: RequestInit) => {
    const path = new URL(source, "http://localhost").pathname;
    if (init?.method === "POST") {
      const body = JSON.parse(String(init.body));
      writes.push({ path, body, key: new Headers(init.headers).get("Idempotency-Key") });
      if (fixture.fail) throw new TypeError("connection reset");
      return Response.json({ ...body, ...scope, id: "created", status: "queued" });
    }
    if (path === "/api/v1/me/inbox") return Response.json([]);
    if (path === "/api/v1/workspace") return Response.json({ name: "工作台" });
    if (path.endsWith("/projects")) return page([{ id: "studio", name: "北辰", node_id: "local", root_path: "/app/api", created_at: message.created_at }, { id: "other", name: "小满", created_at: message.created_at }]);
    if (path === "/api/v1/projects/studio/repositories") return fixture.unavailable ? Response.json({}, { status: 503 }) : Response.json(fixture.repositories);
    if (path.endsWith("/channels")) return page([{ id: "chat", name: "产品讨论", project_id: path.split("/").at(-2) },
      { id: "design", name: "设计评审", project_id: path.split("/").at(-2) }]);
    if (path.endsWith("/conversations")) return Response.json({ bots: [], items: [
      { id: "chat", name: "产品讨论", project_id: "studio" }, { id: "design", name: "设计评审", project_id: "studio" },
      { id: "chat", name: "产品讨论", project_id: "other" },
    ].map(channel => ({ channel, pinned: false })) });
    if (path.endsWith("/providers")) return Response.json([]);
    if (path.endsWith("/members")) return page([member]);
    if (path.endsWith("/messages")) return page([message]);
    if (path.endsWith("/tasks")) return page(fixture.tasks);
    if (path.endsWith("/task-graph")) return Response.json({ nodes: [
      { ...task, assignee_member_id: "one", depends_on: [], editable: false },
      { ...task, id: "extra", title: "复核退货", status: "running", assignee_member_id: "one", depends_on: [], editable: false },
    ] });
    if (path.endsWith("/tasks/upstream")) return Response.json(fixture.tasks[0] ?? {}, { status: fixture.tasks.length ? 200 : 404 });
    if (path.endsWith("/tasks/created")) return Response.json({ ...scope, title: goal, id: "created", status: "queued" });
    return page([]);
  });
  await act(async () => { render(<App />); });
  await screen.findByText(message.content);
  click("回复");
  change("消息", "聊天也保留");
  click("频道侧栏");
  click("新建任务");
  change("任务目标", goal);
  fireEvent.click(screen.getByText("说明、类型和负责人"));
  change("负责成员", member.id);
  return fixture;
}

it("切换成员、搜索、频道和项目可恢复新建任务及聊天引用，跳回已有任务时不覆盖草稿", async () => {
  const { writes } = await start();
  const pane = screen.getByRole("complementary", { name: "频道详情" });
  const projects = screen.getByRole("complementary", { name: "项目列表" });
  const header = document.querySelector<HTMLElement>(".im-header-slot")!;
  const chat = screen.getByRole("region", { name: "频道聊天" });
  const taskPanel = () => pane.querySelector<HTMLElement>(".task-panel > .ops")!;
  const field = screen.getByLabelText<HTMLInputElement>("任务目标");
  field.setSelectionRange(2, 4);
  fireEvent.blur(field);
  click("搜索负责成员", pane);
  const search = within(pane).getByRole("combobox", { name: "搜索负责成员" });
  fireEvent.change(search, { target: { value: "林" } });
  fireEvent.keyDown(search, { key: "Escape" });
  const before = taskPanel();
  fireEvent.scroll(before, { target: { scrollTop: 160 } });
  click("成员", pane);
  before.scrollTop = 0;
  click("详情", pane);
  expect(screen.getByLabelText("任务目标")).toHaveValue(goal);
  expect(taskPanel()).not.toBe(before);
  expect(taskPanel().scrollTop).toBe(160);
  expect(pane.scrollTop).toBe(0);
  const restored = screen.getByLabelText<HTMLInputElement>("任务目标");
  expect([restored.selectionStart, restored.selectionEnd]).toEqual([2, 4]);
  fireEvent.keyDown(chat, { key: "f", ctrlKey: true });
  click("最近消息", pane);
  click("频道侧栏", header);
  expect(screen.getByLabelText("任务目标")).toHaveValue(goal);
  expect(taskPanel().scrollTop).toBe(160);
  click("设计评审", projects);
  click("频道侧栏", header);
  expect(screen.queryByLabelText("任务目标")).toBeNull();
  click("新建任务", pane);
  expect(screen.getByLabelText("任务目标")).toHaveValue("");
  expect(taskPanel().scrollTop).toBe(0);
  change("任务目标", "另一份草稿");
  click("项目", projects);
  click("小满", projects);
  click("产品讨论", within(projects).getByRole("region", { name: "小满" }));
  await within(header).findByRole("heading", { name: "产品讨论" });
  click("频道侧栏", header);
  expect(screen.queryByLabelText("任务目标")).toBeNull();
  click("产品讨论", within(projects).getByRole("region", { name: "北辰" }));
  await screen.findByText("请核对列顺序");
  expect(screen.getByLabelText("消息")).toHaveValue("聊天也保留");
  expect(within(chat).getByRole("button", { name: "取消引用" })).toBeVisible();
  click("查看关联任务", chat);
  await within(pane).findByRole("region", { name: "任务详情" });
  click("成员", pane);
  click("详情", pane);
  expect(screen.getByLabelText("任务目标")).toHaveValue(goal);
  expect(screen.getByLabelText("负责成员")).toHaveValue("one");
  expect(taskPanel().scrollTop).toBe(160);
  expect(writes).toHaveLength(0);
  click("丢弃草稿", pane);
  click("继续编辑", pane);
  expect(screen.getByLabelText("任务目标")).toHaveValue(goal);
  click("丢弃草稿", pane);
  click("确认丢弃", pane);
  click("新建任务", pane);
  expect(screen.getByLabelText("任务目标")).toHaveValue("");
  click("设计评审", projects);
  click("频道侧栏", header);
  expect(screen.getByLabelText("任务目标")).toHaveValue("另一份草稿");
});

it("恢复时成员已失效，保留文本并要求修正，不提交失效数据", async () => {
  const { writes, tasks, member } = await start();
  member.status = "left";
  tasks.length = 0;
  click("设计评审");
  click("项目");
  click("产品讨论", screen.getByRole("region", { name: "北辰" }));
  await screen.findByText("请核对列顺序");
  click("频道侧栏");
  expect(await screen.findByText(/负责成员已不可用/)).toBeVisible();
  expect(submit()).toBeDisabled();
  fireEvent.submit(submit().closest("form")!);
  expect(writes).toHaveLength(0);
  change("负责成员", "");
  expect(submit()).toBeEnabled();
  fireEvent.click(submit());
  await screen.findByText("子区已创建 " + goal);
  expect(writes).toHaveLength(1);
  expect(writes[0].path).toBe("/api/v1/projects/studio/channels/chat/subareas");
  expect(writes[0].body).toStrictEqual({ title: goal, kind: "general" });
  click("成员");
  click("详情");
  expect(screen.queryByLabelText("任务目标")).toBeNull();
});

it("首轮任务上限保留完整金额，拒绝无效值，断线不丢失原限额", async () => {
  const fixture = await start();
  const field = "任务消费上限（美元，可选）";
  for (const value of ["0", "-1", "0.0000001", "1000001", "1e3", "1.2.3"]) {
    change(field, value);
    expect(screen.getByLabelText(field)).toBeInvalid();
    expect(submit()).toBeDisabled();
  }
  change(field, "0.125001");
  click("成员");
  click("详情");
  expect(screen.getByLabelText(field)).toHaveValue("0.125001");
  fixture.fail = true;
  click("创建并开始");
  await screen.findByText(/写入结果未知/);
  fixture.fail = false;
  click("重试创建并开始");
  await screen.findByText(/子区已创建/);
  expect(fixture.writes).toHaveLength(2);
  expect(fixture.writes[0]).toMatchObject({ body: { title: goal, initial_budget_usd: 0.125001 } });
  expect(fixture.writes[1]).toEqual(fixture.writes[0]);
  expect(pendingWrites()).toHaveLength(0);
});

it("旧主机拒收任务上限时不降级重发，回滚前结果未知的原请求仍可核对", async () => {
  localStorage.clear();
  const path = "/api/v1/projects/p/channels/c/subareas";
  const body = { title: goal, initial_budget_usd: 0.2 };
  const old = () => Response.json({ error: { code: "invalid", message: "请求体必须是有效的单个 JSON 对象，且不得含有未知或重复字段" } }, { status: 400 });
  const task = { ...body, id: "task", project_id: "p", channel_id: "c" };
  const calls = vi.fn().mockResolvedValueOnce(old()).mockRejectedValueOnce(new TypeError("connection reset"))
    .mockResolvedValueOnce(old()).mockResolvedValueOnce(Response.json(task));
  vi.stubGlobal("fetch", calls);
  await expect(request(path, { method: "POST", body })).rejects.toThrow(/主机/);
  expect(calls).toHaveBeenCalledTimes(1);
  expect(pendingWrites()).toHaveLength(0);
  await expect(request(path, { method: "POST", body })).rejects.toMatchObject({ status: 0 });
  const [original] = pendingWrites();
  await expect(request(path, original)).rejects.toMatchObject({ status: 400 });
  expect(pendingWrites()).toEqual([original]);
  await expect(request(path, original)).resolves.toEqual(task);
  expect(pendingWrites()).toHaveLength(0);
  for (const [, options] of calls.mock.calls) expect(JSON.parse(options.body)).toEqual(body);
});

it.each([201, 409])("任务重试期间同一标识的暂存金额变化，收到 %i 后保留变化的记录", async status => {
  localStorage.clear();
  const path = "/api/v1/projects/p/channels/c/subareas";
  const body = { title: goal, initial_budget_usd: 0.2 };
  const calls = vi.fn().mockRejectedValueOnce(new TypeError("connection reset"));
  vi.stubGlobal("fetch", calls);
  await expect(request(path, { method: "POST", body })).rejects.toMatchObject({ status: 0 });
  const [original] = pendingWrites();
  const changed = { ...original, body: { ...body, initial_budget_usd: 0.4 } };
  await expect(request(path, changed)).rejects.toMatchObject({ status: 409 });
  expect(calls).toHaveBeenCalledTimes(1);
  calls.mockImplementationOnce(async () => {
    localStorage.setItem("aw:v1:writes", JSON.stringify([changed]));
    return Response.json({ ...body, id: "task", project_id: "p", channel_id: "c" }, { status });
  });
  await expect(request(path, original)).rejects.toMatchObject({ status: status === 201 ? 0 : 409 });
  expect(pendingWrites()).toEqual([changed]);
});

it.each([undefined, 0.01])("创建回执的任务上限为 %s 时保留待核对记录", async amount => {
  localStorage.clear();
  const path = "/api/v1/projects/p/channels/c/subareas";
  const body = { title: goal, initial_budget_usd: 0.2 };
  const task = { title: goal, id: "task", project_id: "p", channel_id: "c", initial_budget_usd: amount };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(Response.json(task)));
  await expect(request(path, { method: "POST", body })).rejects.toMatchObject({ status: 0 });
  expect(pendingWrites()).toMatchObject([{ path, body }]);
});

it("跨面板保留多项前置任务，断线后按原选择和原键重试创建", async () => {
  const fixture = await start();
  fireEvent.click(screen.getByText("前置任务"));
  fireEvent.click(await screen.findByRole("checkbox", { name: "核对旧版订单样本" }));
  fireEvent.click(screen.getByRole("checkbox", { name: "复核退货" }));
  click("成员");
  click("详情");
  expect(await screen.findByRole("checkbox", { name: "复核退货" })).toBeChecked();
  expect(screen.getByRole("checkbox", { name: "核对旧版订单样本" })).toBeChecked();
  fixture.fail = true;
  click("创建并等待前置");
  await screen.findByText(/写入结果未知/);
  fixture.fail = false;
  click("重试创建并等待前置");
  await screen.findByText(/子区已创建/);
  expect(fixture.writes).toHaveLength(2);
  expect(fixture.writes[0]).toMatchObject({ path: "/api/v1/projects/studio/channels/chat/subareas",
    body: { title: goal, depends_on: ["upstream", "extra"] } });
  expect(fixture.writes[0].key).toBeTruthy();
  expect(fixture.writes[0]).toEqual(fixture.writes[1]);
  expect(pendingWrites()).toHaveLength(0);
});

it("任务按勾选顺序保留仓库和前置条件，重发不替换后改的选仓", async () => {
  const fixture = await start();
  change("任务消费上限（美元，可选）", "5.15");
  fireEvent.click(await screen.findByText("工作仓库"));
  fireEvent.click(screen.getByRole("checkbox", { name: "网页仓" }));
  fireEvent.click(screen.getByRole("checkbox", { name: "接口仓" }));
  expect(screen.getByText(/需要支持系统沙箱的执行器/)).toBeVisible();
  expect(screen.queryByText(/文件和命令权限由 CLI 管理/)).toBeNull();
  change("任务类型", "coding");
  fireEvent.click(screen.getByText("前置任务"));
  fireEvent.click(await screen.findByRole("checkbox", { name: "核对旧版订单样本" }));
  click("成员");
  click("详情");
  expect(await screen.findByRole("checkbox", { name: "网页仓" })).toBeChecked();
  expect(screen.getByRole("checkbox", { name: "接口仓" })).toBeChecked();
  fixture.fail = true;
  click("创建并等待前置");
  await screen.findByText(/写入结果未知/);
  fireEvent.click(screen.getByRole("checkbox", { name: "接口仓" }));
  fixture.fail = false;
  click("收件箱");
  await screen.findByRole("dialog", { name: "收件箱" });
  expect(await screen.findByText("按原顺序使用 2 个仓库", { exact: false })).toBeVisible();
  expect(screen.getByText("任务消费上限 5.15 美元", { exact: false })).toBeVisible();
  click("重试原请求");
  await screen.findByText("已收到子区请求的回执。");
  expect(fixture.writes[0]).toMatchObject({ body: { kind: "coding", assignee_member_id: "one",
    depends_on: ["upstream"], repository_ids: ["web", "studio"] } });
  expect(fixture.writes[1]).toEqual(fixture.writes[0]);
  click("关闭收件箱");
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "收件箱" })).toBeNull());
  expect(screen.getByRole("region", { name: "新建任务" })).toBeVisible();
  click("关闭详情");
  click("频道侧栏");
  expect(await screen.findByRole("checkbox", { name: "网页仓" })).toBeChecked();
  expect(screen.getByRole("checkbox", { name: "接口仓" })).not.toBeChecked();
});

it("仓库读取失败或被同名仓替换时保留原选择，只有主动移除后才使用默认目录", async () => {
  const fixture = await start();
  fireEvent.click(await screen.findByText("工作仓库"));
  fireEvent.click(screen.getByRole("checkbox", { name: "网页仓" }));
  click("成员");
  fixture.unavailable = true;
  click("详情");
  await screen.findByText(/仓库读取失败/);
  expect(submit()).toBeDisabled();
  fixture.unavailable = false;
  fixture.repositories = [repositories[0], { ...repositories[1], id: "new" }];
  click("重新读取仓库");
  expect(await screen.findByRole("checkbox", { name: "网页仓" })).not.toBeChecked();
  expect(submit()).toBeDisabled();
  fireEvent.submit(submit().closest("form")!);
  expect(fixture.writes).toHaveLength(0);
  click("移除不可用的仓库 web");
  click("创建并开始");
  await screen.findByText("子区已创建 " + goal);
  expect(fixture.writes[0].body).not.toHaveProperty("repository_ids");
});

it.each([{ node_id: "remote" }, { project_id: "other" }])("不沿用其他节点或项目返回的同标识仓库 %j", async other => {
  const fixture = await start();
  fireEvent.click(await screen.findByText("工作仓库"));
  fireEvent.click(screen.getByRole("checkbox", { name: "网页仓" }));
  click("成员");
  fixture.repositories = [repositories[0], { ...repositories[1], ...other, root_path: "/other" }];
  click("详情");
  await screen.findByText(/仓库列表与当前项目或节点不符/);
  expect(submit()).toBeDisabled();
  expect(screen.queryByText("/other")).toBeNull();
  fixture.repositories = repositories;
  click("重新读取仓库");
  expect(await screen.findByRole("checkbox", { name: "网页仓" })).toBeChecked();
  expect(submit()).toBeEnabled();
  expect(fixture.writes).toHaveLength(0);
});

it("收起任务说明保留选区和草稿，输入法组字和开关都不触发创建", async () => {
  const { writes } = await start();
  const toggle = screen.getByText("说明、类型和负责人");
  const description = screen.getByLabelText<HTMLTextAreaElement>("说明与约束");
  change("说明与约束", "只检查导出模块");
  description.focus();
  description.setSelectionRange(3, 5);
  fireEvent.compositionStart(description);
  fireEvent.submit(description.form!);
  fireEvent.compositionEnd(description);
  fireEvent.click(toggle);
  expect(description).not.toBeVisible();
  expect(screen.getByText("已填说明")).toBeVisible();
  fireEvent.click(toggle);
  const restored = screen.getByLabelText<HTMLTextAreaElement>("说明与约束");
  expect(restored).toBeVisible();
  expect(restored).toHaveValue("只检查导出模块");
  expect([restored.selectionStart, restored.selectionEnd]).toEqual([3, 5]);
  expect(writes).toHaveLength(0);
});

it("恢复可选项时无需选择上游任务", async () => {
  const fixture = await start();
  change("任务类型", "coding");
  change("说明与约束", "只检查导出模块");
  expect(screen.queryByLabelText("要求独立验证")).toBeNull();
  expect(screen.queryByLabelText("请求工作区写入")).toBeNull();
  click("成员");
  click("详情");
  expect(screen.getByLabelText("说明与约束")).toHaveValue("只检查导出模块");
  expect(screen.getByLabelText("任务类型")).toHaveValue("coding");
  expect(screen.queryByText("任务依赖")).toBeNull();
  expect(screen.queryByLabelText("上游任务")).toBeNull();
  expect(screen.queryByLabelText("要求独立验证")).toBeNull();
  expect(screen.queryByLabelText("请求工作区写入")).toBeNull();
  expect(submit()).toBeEnabled();
  expect(fixture.writes).toHaveLength(0);
});

it.each([false, true])("请求中断时保留草稿，重试原请求只清理未改动的任务。已修改 %s", async edited => {
  const fixture = await start();
  fixture.fail = true;
  fireEvent.click(submit());
  await screen.findByText(/写入结果未知/);
  click("成员");
  click("详情");
  expect(screen.getByLabelText("任务目标")).toHaveValue(goal);
  if (edited) change("任务目标", "修改后的目标");
  fixture.fail = false;
  click("收件箱");
  await screen.findByRole("dialog", { name: "收件箱" });
  click("重试原请求");
  await screen.findByText("已收到子区请求的回执。");
  expect(fixture.writes).toHaveLength(2);
  expect(fixture.writes[0].key).toBeTruthy();
  expect(fixture.writes[0]).toEqual(fixture.writes[1]);
  expect(fixture.writes[0].body).toMatchObject({ title: goal, assignee_member_id: "one" });
  expect(fixture.writes[0].body).not.toHaveProperty("dependencies");
  expect(fixture.writes[0].body).not.toHaveProperty("requirement");
  expect(fixture.writes[0].body).not.toHaveProperty("acceptance");
  expect(fixture.writes[0].body).not.toHaveProperty("verification_required");
  click("关闭收件箱");
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "收件箱" })).toBeNull());
  expect(screen.getByLabelText("任务目标")).toHaveValue(edited ? "修改后的目标" : "");
  click("关闭详情");
  click("频道侧栏");
  if (edited) expect(screen.getByLabelText("任务目标")).toHaveValue("修改后的目标");
  else expect(screen.queryByLabelText("任务目标")).toBeNull();
  expect(screen.getByLabelText("消息")).toHaveValue("聊天也保留");
});

it("summarizeTaskSourceTitle 提炼不超过 24 字的首个自然短句并正确处理 URL、时间、千分位、顿号与标签前缀", () => {
  expect(summarizeTaskSourceTitle("检查导出样例。")).toBe("检查导出样例");
  expect(summarizeTaskSourceTitle("请帮我修复旧版 CSV 导出列顺序问题。同时补全回归测试")).toBe("请帮我修复旧版 CSV 导出列顺序问题");
  expect(summarizeTaskSourceTitle("核对旧版导出逻辑，确认列顺序与字段名一致，并且补全所有边界单元测试")).toBe("核对旧版导出逻辑");
  expect(summarizeTaskSourceTitle("好的，请帮我排查导出接口超时问题，并补全回归测试和文档说明")).toBe("请帮我排查导出接口超时问题");
  expect(summarizeTaskSourceTitle("\n\n# 修复 server.go v2.8 导出顺序！！！\n第二行详细说明")).toBe("修复 server.go v2.8 导出顺序");
  expect(summarizeTaskSourceTitle("Investigate export column ordering regression in production")).toBe("Investigate export");
  expect(summarizeTaskSourceTitle("核对旧版订单导出字段顺序并验证新旧版本兼容性和边界样例回归测试").length).toBeLessThanOrEqual(24);
  expect(summarizeTaskSourceTitle("https://example.com/api/v1/export/report 返回 500，需要尽快排查并修复")).toBe("https://example.com/api");
  expect(summarizeTaskSourceTitle("修复 10:30 导出任务超时，请核对监控日志和重试逻辑")).toBe("修复 10:30 导出任务超时");
  expect(summarizeTaskSourceTitle("修复超过 1,000 行导出卡顿的问题，顺便检查内存占用情况")).toBe("修复超过 1,000 行导出卡顿的问题");
  expect(summarizeTaskSourceTitle("修复、优化、重构导出模块，顺便补齐回归测试和文档说明")).toBe("修复、优化、重构导出模块");
  expect(summarizeTaskSourceTitle("修复、优化、重构导出模块的性能瓶颈与边界异常情况并补充单测")).toBe("修复、优化、重构导出模块的性能瓶颈与边界异常情况");
  expect(summarizeTaskSourceTitle("TODO: fix export ordering regression and add unit tests")).toBe("fix export ordering");
  expect(summarizeTaskSourceTitle("目标：核对旧版导出列顺序并补充边界单元测试")).toBe("核对旧版导出列顺序并补充边界单元测试");
  expect(summarizeTaskSourceTitle("feat(ui): upgrade task sidebar panel to Discord dark style")).toBe("upgrade task sidebar");
  expect(summarizeTaskSourceTitle("   \n  ")).toBe("");
});

it("前置任务和原话空页不额外播报，仍可翻页选原话，保留手写目标", async () => {
  const scope = { project_id: "studio", channel_id: "chat" };
  const request = vi.fn(async (path: string) => {
    if (path.endsWith("/task-graph")) return { nodes: [] };
    if (path.includes("/history?")) {
      if (!path.includes("before=older")) return { items: [], next_cursor: "older" };
      return { items: [{ ...scope, id: "m1", sequence: 5, sender_id: "user", source_kind: "local_user_chat", content: "核对原文" }] };
    }
    return { items: [] };
  });
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  click("新建任务");
  change("任务目标", goal);
  fireEvent.click(screen.getByText("前置任务"));
  fireEvent.click(screen.getByText("从频道原话填写"));
  for (const text of ["本频道暂无其他任务", "本页没有你发过的文字消息。"]) {
    const empty = await screen.findByText(text);
    expect(empty).toBeVisible();
    expect(empty.closest("[role=status], [role=alert]")).toBeNull();
  }
  click("下一页消息");
  expect(await screen.findByRole("option", { name: /核对原文/ })).toBeVisible();
  expect(screen.queryByText("本页没有你发过的文字消息。")).toBeNull();
  expect(screen.getByLabelText("任务目标")).toHaveValue(goal);
});

it("从频道原话填写时将简短摘要填入目标、完整原话写入空说明，且不覆盖已有说明", async () => {
  const scope = { project_id: "studio", channel_id: "chat" };
  const first = {
    ...scope, id: "m1", sequence: 8, sender_id: "user", source_kind: "local_user_chat",
    content: "请帮我修复旧版导出字段顺序问题。需要兼容 2024 模板并补齐单元测试",
  };
  const second = {
    ...scope, id: "m2", sequence: 9, sender_id: "user", source_kind: "local_user_chat",
    content: "核查导出接口超时原因，并补充压测记录和监控指标说明",
  };
  const request = vi.fn(async (path: string) => ({
    items: path.includes("/history?") ? [first, second] : [],
  }));
  render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[]} request={request as ApiRequest} />);
  click("新建任务");
  expect(request.mock.calls.some(([path]) => path.includes("/history?"))).toBe(false);
  fireEvent.click(screen.getByText("从频道原话填写"));
  const select = await screen.findByLabelText("本频道中你发过的消息");
  expect(request.mock.calls.filter(([path]) => path.includes("/history?"))).toHaveLength(1);
  fireEvent.change(select, { target: { value: "m1" } });
  click("填入任务目标");
  expect(screen.queryByLabelText("本频道中你发过的消息")).toBeNull();
  expect(screen.getByLabelText("任务目标")).toHaveFocus();
  expect(screen.getByLabelText("任务目标")).toHaveValue("请帮我修复旧版导出字段顺序问题");
  fireEvent.click(screen.getByText("说明、类型和负责人"));
  expect(screen.getByLabelText("说明与约束")).toHaveValue(first.content);

  change("说明与约束", "保留手动编辑的约束");
  fireEvent.click(screen.getByText("从频道原话填写"));
  fireEvent.change(await screen.findByLabelText("本频道中你发过的消息"), { target: { value: "m2" } });
  click("填入任务目标");
  expect(screen.getByLabelText("任务目标")).toHaveValue("核查导出接口超时原因");
  expect(screen.getByLabelText("说明与约束")).toHaveValue("保留手动编辑的约束");
});
