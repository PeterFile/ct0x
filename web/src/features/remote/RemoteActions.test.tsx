import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { checkRemoteWrite, pendingWrites, writeLocal } from "../../api/client";
import { restoreClientState } from "../../api/clientState";
import { eventKey, type Changes } from "../../api/events";
import type { Decision, DirectChat, EventType } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";
import { setLocale } from "../../i18n";
import { RemoteActions } from "./RemoteActions";

vi.hoisted(() => document.head.insertAdjacentHTML("beforeend", '<meta name="ct0x-client" content="1">'));
stubDialogMethods();
beforeEach(async () => {
  vi.stubGlobal("fetch", (_path: string, init: RequestInit) =>
    Promise.resolve(init.method === "PUT" ? new Response(null, { status: 204 }) : Response.json({})));
  await restoreClientState();
  await writeLocal("aw:v1:writes", []);
});
afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

const scope = { project_id: "p", channel_id: "c" };
const channel = "/api/v1/projects/p/channels/c";
const tasks = channel + "/tasks";
const decisions = "/api/v1/me/pending-decisions";
const created_at = "2026-12-01T00:00:00Z";
const first: Decision = { ...scope, id: "q", status: "open", version: 2, source_message_id: "m", author_member_id: "worker",
  kind: "decision", relay: "origin_channel", created_at, question: { text: "导出哪些列？" } };
const task = { ...scope, id: "t", title: "统计订单", assignee_member_id: "worker", status: "queued", startable: true, created_at };
const button = (name: string) => screen.getByRole("button", { name });
const tab = (name: string) => fireEvent.click(screen.getByRole("tab", { name }));
const page = (items: unknown[]) => ({ items, next_cursor: "" });

function changes(revision = 0, type: EventType = "reset"): Changes {
  const event = { ...scope, type, id: String(revision), at: created_at };
  return { revision, reset: type === "reset" ? revision : 0,
    events: new Map([eventKey(type), eventKey(type, scope)].map(key => [key, { event, revision }])) };
}

function fixture(get: (path: string, params: URLSearchParams) => unknown, post: (path: string, body: unknown) => Response,
  options: { chatId?: string; readOnly?: boolean } = {}) {
  const writes: [string, unknown][] = [];
  const view = (next: Changes, online: boolean) => <RemoteActions changes={next} online={online}
    scope={options.chatId ? undefined : scope} {...options} />;
  const fetch = vi.fn(async (input: string, init: RequestInit) => {
    if (input === "/_client/state" && init.method === "PUT") return new Response(null, { status: 204 });
    const { pathname, searchParams } = new URL(input, "http://localhost");
    if (init.method === "POST") {
      const body = JSON.parse(String(init.body));
      writes.push([pathname, body]);
      return post(pathname, body);
    }
    const data = await get(pathname, searchParams);
    return Response.json(data ?? page([]));
  });
  vi.stubGlobal("fetch", fetch);
  const { rerender } = render(view(changes(), true));
  expect(fetch).not.toHaveBeenCalled();
  fireEvent.click(button("打开待办与操作"));
  return { writes, update: (next: Changes, online = true) => rerender(view(next, online)) };
}

it("选择成员创建并启动，随后按任务详情启动、暂停、恢复和确认停止", async () => {
  let current: (typeof task & { pause_state?: string }) | undefined;
  const { writes } = fixture(path => {
    if (path === channel + "/members") return page([{ ...scope, id: "worker", name: "小林", status: "active" }]);
    if (path === tasks) return page(current ? [current] : []);
    if (path === tasks + "/t") return current;
  }, path => {
    if (path === tasks) current = task;
    if (path.endsWith("/attempts")) {
      current = { ...task, status: "running", startable: false };
      return Response.json({ ...scope, id: "a", task_id: "t", state: "starting" });
    }
    if (path.endsWith("/pause")) current = { ...current!, pause_state: "paused" };
    if (path.endsWith("/resume")) current = { ...current!, pause_state: undefined };
    if (path.endsWith("/cancel")) current = { ...current!, status: "stopped" };
    return Response.json(current);
  });
  tab("任务");
  await screen.findByRole("option", { name: "小林" });
  fireEvent.change(screen.getByLabelText("任务目标"), { target: { value: task.title } });
  fireEvent.change(screen.getByRole("combobox", { name: "负责成员" }), { target: { value: "worker" } });
  fireEvent.click(button("创建并启动"));
  fireEvent.click(await screen.findByRole("button", { name: "启动任务" }));
  await waitFor(() => expect(button("暂停")).toBeEnabled());
  fireEvent.click(button("暂停"));
  await waitFor(() => expect(button("恢复")).toBeEnabled());
  fireEvent.click(button("恢复"));
  await waitFor(() => expect(button("暂停")).toBeEnabled());
  fireEvent.click(button("停止"));
  expect(writes).toHaveLength(4);
  fireEvent.click(button("确认停止任务"));
  expect(await screen.findByText("已停止")).toBeVisible();
  expect(writes).toEqual([
    [tasks, { title: task.title, kind: "general", assignee_member_id: "worker" }],
    [tasks + "/t/attempts", {}], [tasks + "/t/pause", {}], [tasks + "/t/resume", {}], [tasks + "/t/cancel", {}],
  ]);
  expect(pendingWrites()).toEqual([]);
});

it("另一端先作答时立即显示主机回执，不能再次提交", async () => {
  let answered = false;
  const receipt = { ...first, status: "answered", answer_text: "只导出编号", answer_id: "a" };
  const { writes } = fixture((path, params) => {
    if (path === decisions) return page(params.get("status") === "answered" ? (answered ? [receipt] : []) : answered ? [] : [first]);
  }, () => {
    answered = true;
    return Response.json({ error: { code: "conflict", message: "此问题已经处理" } }, { status: 409 });
  });
  fireEvent.change(await screen.findByRole("textbox", { name: "答复" }), { target: { value: "所有列" } });
  fireEvent.click(button("确认答复"));
  expect(await screen.findByText("答复已保存 只导出编号")).toBeVisible();
  expect(screen.queryByRole("button", { name: "确认答复" })).toBeNull();
  expect(writes).toEqual([["/api/v1/me/decisions/q/answer", { version: 2, text: "所有列" }]]);
});

it("审批响应丢失后保留原键和选择，重连不展示重发操作", async () => {
  const permission = { ...first, question: { text: "是否执行？", action: "native_reply", facts: "pwd", permission: true } };
  const { writes, update } = fixture((path, params) =>
    path === decisions && params.get("status") !== "answered" ? page([permission]) : undefined,
  () => { throw new TypeError("连接中断"); });
  fireEvent.click(await screen.findByRole("button", { name: "仅允许本次" }));
  expect(await screen.findByText(/写入待确认/)).toBeVisible();
  update(changes(1), false);
  update(changes(2));
  await waitFor(() => expect(screen.getByText(/写入待确认/)).toBeVisible());
  expect(screen.queryByRole("button", { name: /仅允许本次|拒绝本次/ })).toBeNull();
  expect(writes).toEqual([["/api/v1/me/decisions/q/answer", { version: 2, permission: "allow_once" }]]);
  expect(pendingWrites()).toMatchObject([{ path: writes[0][0], key: expect.any(String), body: writes[0][1],
    channelOrigin: { ...scope, message_id: "m" } }]);
});

it("只允许当前私聊作答，携带原始消息与聊天标识", async () => {
  const chat = { id: "direct", title: "校对", bot_id: "bot", project_id: "p" } as DirectChat;
  const question = { ...first, channel_id: undefined, author_member_id: "", author_turn_id: "turn", relay: "direct_chat",
    direct_chat_id: chat.id, bot_id: chat.bot_id, question: { action: "native_reply", text: "校对范围" } };
  const { writes } = fixture(path => {
    if (path === "/api/v1/direct-chats") return page([chat]);
    if (path.endsWith("/decisions")) return page([question, { ...question, id: "other", direct_chat_id: "other", question: { ...question.question, text: "其他聊天" } }]);
  }, () => { throw new TypeError("连接中断"); }, { chatId: chat.id });
  const field = await screen.findByRole("textbox");
  expect(screen.queryByText("其他聊天")).toBeNull();
  fireEvent.change(field, { target: { value: "所有章节" } });
  fireEvent.click(button("确认答复"));
  await waitFor(() => expect(writes).toEqual([["/api/v1/me/decisions/q/answer", { version: 2, text: "所有章节",
    direct_source: { direct_chat_id: "direct", message_id: "m" } }]]));
  expect(pendingWrites()[0].answerOrigin).toEqual({ bot_id: "bot", project_id: "p", author_turn_id: "turn" });
});

it("收件箱使用显示时的子区边界，收到新的已读事件后重新查询", async () => {
  let count = 2;
  const origin = { ...scope, subarea_id: "s", through_message_id: "last" };
  const { writes, update } = fixture(path => path === "/api/v1/me/inbox" ? count ? [{ ...origin, project_name: "导出",
    channel_name: "订单", subarea_name: "核对", unread: count, mentions: 0 }] : [] : undefined,
  () => { count = 1; return Response.json(1); });
  tab("收件箱");
  fireEvent.click(await screen.findByRole("button", { name: "标为已读" }));
  expect(await screen.findByText(/1 条未读/)).toBeVisible();
  expect(writes).toEqual([["/api/v1/me/inbox/read", { channels: [origin] }]]);
  count = 0;
  update(changes(1, "inbox"));
  expect(await screen.findByText("暂无未读消息")).toBeVisible();
});

it("工作区只列出当前项目变更和统计，不尝试读取文件内容", async () => {
  const paths: string[] = [];
  fixture(path => {
    paths.push(path);
    if (path.endsWith("/workspace-changes")) return { project_id: "p", sequence: 4, files: [
      { key: "key", path: "src/hello.ts", action: "edited", additions: 2, deletions: 1 },
    ] };
  }, () => { throw new Error(); });
  tab("工作区变更");
  expect(await screen.findByText("src/hello.ts")).toBeVisible();
  expect(screen.getByText("+2")).toBeVisible();
  expect(paths.filter(path => path.includes("workspace-changes"))).toEqual(["/api/v1/projects/p/workspace-changes"]);
});

it("任务详情读取期间另一端停止，迟到的旧状态不能重新开放操作", async () => {
  let finish!: (value: typeof task) => void;
  const stale = new Promise<typeof task>(resolve => { finish = resolve; });
  let load = 0;
  const { writes, update } = fixture(path => {
    if (path === tasks) return page([task]);
    if (path === tasks + "/t") return ++load === 1 ? stale : { ...task, status: "stopped", startable: false };
  }, () => { throw new Error(); });
  tab("任务");
  fireEvent.click(await screen.findByText(task.title));
  await waitFor(() => expect(load).toBe(1));
  update(changes(1, "task"));
  finish(task);
  expect(await screen.findByText("已停止")).toBeVisible();
  expect(screen.queryByRole("button", { name: /暂停|启动任务|停止/ })).toBeNull();
  expect(writes).toEqual([]);
});

it("断开后禁止操作，重新订阅后沿用主机状态，未确认的暂停不能再次提交", async () => {
  const { writes, update } = fixture(path => {
    if (path === tasks) return page([task]);
    if (path === tasks + "/t") return task;
  }, () => { throw new TypeError("离线"); });
  tab("任务");
  fireEvent.click(await screen.findByText(task.title));
  await waitFor(() => expect(button("暂停")).toBeEnabled());
  update(changes(1), false);
  expect(button("暂停")).toBeDisabled();
  fireEvent.click(button("暂停"));
  expect(writes).toEqual([]);
  update(changes(2));
  await waitFor(() => expect(button("暂停")).toBeEnabled());
  fireEvent.click(button("暂停"));
  expect(await screen.findByText("此任务的写入待确认。")).toBeVisible();
  update(changes(3));
  expect(button("暂停")).toBeDisabled();
  expect(button("停止")).toBeDisabled();
  expect(writes).toEqual([[tasks + "/t/pause", {}]]);
});

it("退役私聊的遗留问题不允许继续答复", async () => {
  const { writes } = fixture(path => {
    if (path === "/api/v1/direct-chats") return page([{ id: "direct", project_id: "p", bot_id: "bot", read_only: true }]);
    if (path.endsWith("/decisions")) return page([{ ...first, relay: "direct_chat", direct_chat_id: "direct", channel_id: undefined,
      author_turn_id: "turn", author_member_id: "", bot_id: "bot", question: { text: "旧私聊问题", action: "native_reply" } }]);
  }, () => { throw new Error(); }, { chatId: "direct", readOnly: true });
  expect(await screen.findByText("暂无待办")).toBeVisible();
  expect(screen.queryByText("旧私聊问题")).toBeNull();
  expect(screen.queryByRole("button", { name: "确认答复" })).toBeNull();
  expect(writes).toEqual([]);
});

it("待核的频道读位仅锁定原子区和消息边界，其他子区、私聊和新读位可继续", async () => {
  const path = "/api/v1/me/inbox/read";
  const first = { ...scope, subarea_id: "s1", through_message_id: "m1" };
  const second = { ...scope, subarea_id: "s2", through_message_id: "m2" };
  let latest = first;
  const { writes, update } = fixture(url => {
    if (url === "/api/v1/me/inbox") return [latest, second].map(row => ({ ...row, unread: 1, channel_name: row.subarea_id }));
    if (url === "/api/v1/direct-chats") return page([{ id: "d", title: "私聊", unread: 1, last_message_id: "dm" }]);
  }, url => {
    if (url.endsWith("/receipt")) return new Response(null, { status: 404 });
    if (writes.length === 1) return new Response(null, { status: 502 });
    return Response.json(1);
  });
  tab("收件箱");
  const read = () => screen.getAllByRole("button", { name: "标为已读" });
  await waitFor(() => expect(read()).toHaveLength(3));
  fireEvent.click(read()[0]);
  await screen.findByText(/已读位置写入待确认/);
  const prior = pendingWrites()[0];
  await expect(checkRemoteWrite(prior, new AbortController().signal)).rejects.toMatchObject({ status: 404 });
  expect(read()[0]).toBeDisabled();
  expect(read()[1]).toBeEnabled();
  expect(read()[2]).toBeEnabled();
  fireEvent.click(read()[1]);
  await waitFor(() => expect(writes).toHaveLength(3));
  latest = { ...first, through_message_id: "m3" };
  update(changes(1, "inbox"));
  await waitFor(() => expect(read()[0]).toBeEnabled());
  fireEvent.click(read()[0]);
  await waitFor(() => expect(writes).toHaveLength(4));
  expect(writes).toEqual([[path, { channels: [first] }], [path + "/receipt", { channels: [first] }],
    [path, { channels: [second] }], [path, { channels: [latest] }]]);
  expect(pendingWrites()).toEqual([prior]);
});

it("私聊的一次读位无法核对时，不影响其他聊天和后续新消息", async () => {
  let last = "dm1";
  const { writes, update } = fixture(path => {
    if (path === "/api/v1/me/inbox") return [];
    if (path === "/api/v1/direct-chats") return page([{ id: "one", title: "校对", unread: 1, last_message_id: last },
      { id: "two", title: "开发", unread: 1, last_message_id: "dm2" }]);
  }, () => new Response(null, { status: 502 }));
  tab("收件箱");
  const read = () => screen.getAllByRole("button", { name: "标为已读" });
  await waitFor(() => expect(read()).toHaveLength(2));
  fireEvent.click(read()[0]);
  await screen.findByText(/已读位置写入待确认/);
  expect(read()[0]).toBeDisabled();
  expect(read()[1]).toBeEnabled();
  last = "dm3";
  update(changes(1));
  await waitFor(() => expect(read()[0]).toBeEnabled());
  expect(writes).toEqual([["/api/v1/direct-chats/one/read", { through_message_id: "dm1" }]]);
  expect(pendingWrites()).toMatchObject([{ path: writes[0][0], body: writes[0][1] }]);
});

it("创建任务丢响应且只读核对未找到时，保留原键并允许其他目标或负责人", async () => {
  const { writes } = fixture(path => {
    if (path === channel + "/members") return page(["worker", "other"].map(id => ({ ...scope, id, name: id, status: "active" })));
  }, (url, body) => {
    if (url.endsWith("/receipt")) return new Response(null, { status: 404 });
    if (writes.length === 1) return new Response(null, { status: 502 });
    return Response.json({ ...task, ...(body as object) });
  });
  tab("任务");
  const title = await screen.findByLabelText("任务目标");
  const owner = await screen.findByRole("combobox", { name: "负责成员" });
  const start = button("创建并启动");
  fireEvent.change(title, { target: { value: "向导出文件添加日期" } });
  fireEvent.change(owner, { target: { value: "worker" } });
  fireEvent.click(start);
  await screen.findByText("创建任务的写入待确认。");
  const prior = pendingWrites()[0];
  await expect(checkRemoteWrite(prior, new AbortController().signal)).rejects.toMatchObject({ status: 404 });
  expect(start).toBeDisabled();
  fireEvent.change(owner, { target: { value: "other" } });
  expect(start).toBeEnabled();
  fireEvent.change(owner, { target: { value: "worker" } });
  fireEvent.change(title, { target: { value: " 向导出文件添加日期 " } });
  expect(start).toBeDisabled();
  fireEvent.change(title, { target: { value: "修复换行" } });
  expect(start).toBeEnabled();
  fireEvent.click(start);
  await waitFor(() => expect(title).toHaveValue(""));
  expect(writes).toEqual([[tasks, prior.body], [tasks + "/receipt", prior.body],
    [tasks, { title: "修复换行", kind: "general", assignee_member_id: "worker" }]]);
  expect(pendingWrites()).toEqual([prior]);
});

it("频道终端仅旁观，主机另行允许后仍需用户主动启动", async () => {
  let canControl = false;
  const base = channel + "/terminal-runs";
  const { writes, update } = fixture(path => {
    if (path === base) return [];
    if (path === base + "/options") return { can_control: canControl,
      providers: canControl ? [{ id: "shell", display_name: "测试终端" }] : [] };
    if (path === "/api/v1/providers") throw new Error("不得预取主机服务商");
  }, () => new Response(null, { status: 403 }));
  tab("终端");
  await act(() => vi.dynamicImportSettled());
  expect(await screen.findByText(/当前仅可旁观/)).toBeVisible();
  expect(screen.queryByRole("button", { name: "接管并启动" })).toBeNull();
  canControl = true;
  update(changes(1, "terminal"));
  expect(await screen.findByRole("button", { name: "接管并启动" })).toBeEnabled();
  expect(writes).toHaveLength(0);
  update(changes(2), false);
  await waitFor(() => expect(button("接管并启动")).toBeDisabled());
  expect(writes).toHaveLength(0);
  try {
    await setLocale("en-US", false);
    update(changes(2), false);
    expect(button("Take control and start")).toBeDisabled();
    expect(writes).toHaveLength(0);
  } finally {
    await setLocale("zh-CN", false);
  }
});
