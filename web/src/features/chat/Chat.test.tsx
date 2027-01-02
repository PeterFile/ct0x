import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Decision, Member, Message, Task } from "../../api/types";
import { applyLiveActivity } from "../../api/liveActivity";
import { stubDialogMethods } from "../../test/dialog";
import { traceResponse } from "../../test/trace";
import { restorePreferences, setPreferences } from "../../preferences";
import { setLocale } from "../../i18n";
import * as buttons from "../../ui/Button";
import { Chat } from "./Chat";
import { BotLinks } from "./BotLink";
import { MemberIdentities } from "../../Avatar";
import { MemberWork } from "../members/MemberWork";

stubDialogMethods();

const scope = { project_id: "p1", channel_id: "c1", created_at: "2026-12-02T10:00:00" };
const member: Member = { ...scope, id: "a", name: "林青", lifecycle: "permanent", status: "active", join_kind: "manual" };
const message: Message = { ...scope, id: "m1", sender_id: "a", source_kind: "member", sequence: 1, content: "请确认版本" };

function chat(members: Member[], policyRevision = 0) {
  return <Chat channelName="导出" path="/api/v1/projects/p1/channels/c1" messageRevision={0} visible
    members={members} uploads={[]} onUpload={vi.fn()} onRemoveUpload={vi.fn()}
    onRetryUpload={vi.fn()} onDecision={vi.fn()} onOpenTask={vi.fn()} onSent={vi.fn()} policyRevision={policyRevision} />;
}

function openChat() {
  return render(chat([member, { ...member, id: "b", name: "李彤" }]));
}

function readyToSend() {
  return waitFor(() => expect(screen.getByRole("button", { name: "发送" })).toBeEnabled());
}

function page(...items: Message[]) {
  return Response.json({ items, next_cursor: "" });
}

it("联系人权限变化后重新核对空闲私聊的待审交接，不再提供失效的确认入口", async () => {
  const direct = { id: "chat-a", bot_id: "lead", bot_name: "总管", bot_avatar: { shape: "star", tint: "blue" }, title: "确认交接",
    unread: 0, created_at: scope.created_at, updated_at: scope.created_at };
  const path = "/api/v1/direct-chats/" + direct.id;
  const item = { id: "request", recipient_id: "peer", recipient_name: "小圆", content: "本次核对的文字" };
  let changed = false;
  const fetcher = vi.fn(async (url: string, _init?: RequestInit) => url === path + "/activity"
    ? Response.json({ handoffs: [changed ? { id: item.id, blocked: true, recipient_changed: true } : item] }) : page());
  vi.stubGlobal("fetch", fetcher);
  const props = chat([]).props;
  const list = { projectRevision: 0, providerRevision: 0, refreshProjects: vi.fn(), refresh: vi.fn(), open: vi.fn(), manageBots: vi.fn() };
  const view = (botRevision: number) => <Chat {...props} direct={direct} path={path} activityFresh onDirectChange={list.refresh}
    branchList={{ ...list, botRevision }} />;
  const mounted = render(view(1));
  expect(await screen.findByRole("button", { name: "仅这一次" })).toBeEnabled();
  expect(screen.getByText(item.content)).toBeVisible();
  changed = true;
  mounted.rerender(view(2));
  await waitFor(() => expect(screen.queryByRole("button", { name: "仅这一次" })).toBeNull());
  expect(screen.queryByText(item.content)).toBeNull();
  expect(screen.getByRole("button", { name: "取消交接" })).toBeEnabled();
  expect(fetcher.mock.calls.every(([, init]) => !init?.method || init.method === "GET")).toBe(true);
});

it("中英文切换更新消息日期和可访问名称，保留用户原文与草稿", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => page({ ...message, content: "发送" })));
  const props = chat([member]).props;
  const view = render(<Chat {...props} />);
  await screen.findByRole("separator", { name: "2026年12月2日 10:00" });
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "草稿 {0}" } });
  try {
    await act(async () => { await setLocale("en-US"); });
    view.rerender(<Chat {...props} />);
    expect(screen.getByRole("separator", { name: "December 2, 2026 10:00" })).toBeVisible();
    expect(screen.getByRole("textbox", { name: "Message" })).toBe(input);
    expect(input).toHaveValue("草稿 {0}");
    expect(screen.getByRole("button", { name: "Send" })).toBeVisible();
    expect(screen.getByRole("article")).toHaveTextContent("发送");
  } finally {
    await act(async () => { await setLocale("zh-CN"); });
  }
});

it.each([["partial", "部分完成"], ["blocked", "受阻"]] as const)("%s 简报与其他任务消息分开，回到原简报只恢复一次入口焦点", async (status, text) => {
  const task: Task = { ...scope, id: "t", title: "核实标题", status, revision: 3, assignee_member_id: "a" };
  const item = { ...message, task_id: "t", content: text + "，请在子区查看交付情况。" };
  const later = { ...item, id: "m2", content: "再核对一份。", sequence: 2 };
  vi.stubGlobal("fetch", vi.fn(async () => page(later, item)));
  const open = vi.fn();
  const area = vi.fn();
  const props = { ...chat([member]).props, tasksById: new Map([[task.id, task]]), onOpenTask: open, onOpenSubarea: area };
  const view = render(<Chat {...props} />);
  const action = await screen.findByRole("button", { name: "查看子区" });
  expect(action.parentElement).toHaveTextContent(text);
  expect(screen.queryByText("查看阻碍报告")).toBeNull();
  expect(screen.queryByText("查看阶段报告")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "查看任务" }));
  expect(open).toHaveBeenCalledWith("t");
  expect(screen.getAllByRole("button", { name: "查看关联任务" })).toHaveLength(1);
  fireEvent.click(action);
  expect(area).toHaveBeenCalledWith("t", undefined, "m1");
  const jump = { id: "m1", ticket: 10, focusNotice: true };
  view.rerender(<Chat {...props} jump={jump} />);
  await waitFor(() => expect(action).toHaveFocus());
  const field = screen.getByRole("textbox", { name: "消息" });
  field.focus();
  view.rerender(<Chat {...props} jump={{ ...jump }} />);
  expect(field).toHaveFocus();
});

it("最新的部分完成简报保留一次任务标题和状态，暂停后仍区分两者，来源不符保留原话", async () => {
  const task: Task = { ...scope, id: "t", title: "校对表头", status: "partial", revision: 3, assignee_member_id: "a" };
  const item = { ...message, task_id: task.id, content: "部分完成，请在子区查看交付情况。" };
  vi.stubGlobal("fetch", vi.fn(async () => page(item)));
  const onOpenTask = vi.fn();
  const onOpenSubarea = vi.fn();
  const view = (current: Task) => <Chat {...chat([member]).props} tasksById={new Map([[task.id, current]])} onOpenTask={onOpenTask} onOpenSubarea={onOpenSubarea} />;
  const { rerender } = render(view(task));
  const linked = await screen.findByRole("button", { name: "查看关联任务" });
  expect(linked).toHaveAccessibleDescription("校对表头 部分完成 林青");
  expect(screen.getAllByText("部分完成")).toHaveLength(1);
  expect(screen.queryByRole("button", { name: "查看任务" })).toBeNull();
  fireEvent.click(linked);
  expect(onOpenTask).toHaveBeenCalledExactlyOnceWith(task.id);
  expect(onOpenSubarea).not.toHaveBeenCalled();
  rerender(view({ ...task, pause_state: "paused" }));
  expect(screen.getByText("部分完成")).toBeVisible();
  expect(screen.getByRole("button", { name: "查看关联任务" })).toHaveTextContent("已暂停");
  rerender(view({ ...task, assignee_member_id: "other" }));
  expect(screen.getByText(item.content)).toBeVisible();
  expect(screen.queryByRole("button", { name: "查看子区" })).toBeNull();
});

afterEach(() => {
  localStorage.clear();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("消息首屏读取失败可以单独重试，刷新失败保留消息和未发草稿", async () => {
  const denied = () => Response.json({ error: { code: "denied", message: "没有读取权限" } }, { status: 403 });
  const fetch = vi.fn().mockResolvedValueOnce(denied()).mockResolvedValueOnce(page(message))
    .mockResolvedValueOnce(denied()).mockResolvedValueOnce(page());
  vi.stubGlobal("fetch", fetch);
  const view = render(chat([member]));
  expect(screen.getByText("正在读取历史消息…")).toBeVisible();
  const alert = await screen.findByRole("alert");
  expect(alert).toHaveTextContent("消息读取失败");
  expect(screen.queryByText(/暂无(历史)?消息/)).toBeNull();
  fireEvent.click(within(alert).getByText("错误详情"));
  expect(alert).toHaveTextContent("没有读取权限");
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "稍后再发" } });
  fireEvent.click(within(alert).getByText("重新读取"));
  await screen.findByText(message.content);
  expect(screen.queryByText("消息读取失败")).toBeNull();
  view.rerender(<Chat {...chat([member]).props} messageRevision={1} />);
  expect(await screen.findByRole("alert")).toHaveTextContent("消息更新失败，显示上次结果");
  expect(screen.getByText(message.content)).toBeVisible();
  fireEvent.click(screen.getByText("重新读取"));
  await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  expect(input).toHaveValue("稍后再发");
  expect(fetch).toHaveBeenCalledTimes(4);
  for (const [url, options] of fetch.mock.calls) {
    expect(url).toContain("/channels/c1/messages");
    expect(options.method ?? "GET").toBe("GET");
  }
});

it("文件变更批量读取失败后保留原文，重试期间禁用按钮且只重读变更", async () => {
  let resolve!: (response: Response) => void;
  const fetch = vi.fn().mockResolvedValueOnce(page(message)).mockRejectedValueOnce(new TypeError("离线"))
    .mockImplementationOnce(() => new Promise<Response>(done => { resolve = done; }));
  vi.stubGlobal("fetch", fetch);
  render(<Chat {...chat([member]).props} changes={{ ...scope, scopeRevision: 1 }} />);
  const retry = await screen.findByRole("button", { name: "重试读取变更" });
  expect(screen.getByText(message.content)).toBeVisible();
  fireEvent.click(retry);
  expect(retry).toBeDisabled();
  expect(retry).toHaveTextContent("正在读取变更…");
  fireEvent.click(retry);
  await act(async () => resolve(page()));
  expect(screen.queryByRole("alert")).toBeNull();
  expect(fetch).toHaveBeenCalledTimes(3);
  expect(fetch.mock.calls[1][0]).toContain("/changes?");
  expect(fetch.mock.calls[2][0]).toBe(fetch.mock.calls[1][0]);
  expect(fetch.mock.calls[2][1].method ?? "GET").toBe("GET");
});

it("分页失败跟随缺口，重试沿用原游标且不替换已加载记录", async () => {
  const older = { ...message, id: "m0", sequence: 1, content: "之前的约束" };
  const fetch = vi.fn().mockResolvedValueOnce(Response.json({ items: [{ ...message, sequence: 2 }], next_cursor: "older" }))
    .mockRejectedValueOnce(new TypeError("断线")).mockResolvedValueOnce(page(older));
  vi.stubGlobal("fetch", fetch);
  openChat();
  const more = await screen.findByRole("button", { name: "加载更早的消息" });
  fireEvent.click(more);
  const alert = await screen.findByRole("alert");
  expect(alert.nextElementSibling).toBe(more);
  expect(screen.getByText(message.content)).toBeVisible();
  fireEvent.click(more);
  expect(await screen.findByText(older.content)).toBeVisible();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(fetch.mock.calls[1][0]).toContain("before=older");
  expect(fetch.mock.calls[2][0]).toBe(fetch.mock.calls[1][0]);
});

it("主频道中同一成员的连续消息不受其他子区占用频道序号影响", async () => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(page(message,
    { ...message, id: "m3", sequence: 3, content: "补充要求" },
  )));
  openChat();
  const rows = await screen.findAllByRole("article");
  expect(rows[1]).toHaveAttribute("data-grouped", "true");
});

it("原话送入子区时只合并逐字相同的引用摘录，仍可回到主频道来源", async () => {
  const source: Message = { ...message, source_kind: "local_user_chat", sender_id: "user", content: "按原始访谈整理" };
  const copy = { ...source, id: "m2", sequence: 2, task_id: "area", subarea_id: "area",
    reply_to_message_id: source.id, quoted_source_kind: source.source_kind, quote_excerpt: source.content };
  const extra = { ...copy, id: "m3", sequence: 3, content: "按原始访谈整理并核对时间" };
  const similar = { ...copy, id: "m4", sequence: 4, quote_excerpt: "**按原始访谈整理**" };
  const ordinary = { ...copy, id: "m5", sequence: 5, task_id: undefined };
  const requests: string[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    if (url.includes("/history?")) {
      requests.push(url);
      return page(source);
    }
    return page(ordinary, similar, extra, copy);
  }));
  const onLocate = vi.fn();
  render(<Chat {...chat([member]).props} subareaId="area" onLocate={onLocate} />);
  const jump = await screen.findByRole("button", { name: "查看来源消息" });
  expect(jump).toHaveTextContent("你");
  expect(jump.closest("article")?.textContent?.split(source.content)).toHaveLength(2);
  expect(screen.getAllByRole("button", { name: source.content })).toHaveLength(3);
  expect(screen.getByText(extra.content)).toBeVisible();
  expect(requests).toHaveLength(0);
  fireEvent.click(jump);
  await waitFor(() => expect(onLocate).toHaveBeenCalledExactlyOnceWith(source));
  expect(requests).toEqual(["/api/v1/projects/p1/channels/c1/history?limit=50&message_id=m1"]);
});

it("同一成员连续发言时合并头像，跨日和引用消息重新展示身份，每条消息可以独立复制", async () => {
  const nextDay = "2026-12-03T10:00:00";
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(page(message,
    { ...message, id: "m2", sequence: 2, content: "补充一行\n原样保留" },
    { ...message, id: "m3", sequence: 3, content: "次日核对", created_at: nextDay },
    { ...message, id: "m4", sequence: 4, content: "已确认", created_at: nextDay, reply_to_message_id: "m1", quote_excerpt: message.content },
  )));
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  openChat();
  const rows = await screen.findAllByRole("article");
  expect(screen.getAllByRole("separator")).toHaveLength(2);
  expect(screen.getAllByRole("button", { name: "成员头像 林青" })).toHaveLength(3);
  expect(screen.queryByRole("button", { name: /^发送于/ })).toBeNull();
  expect(rows[1]).toHaveAccessibleDescription("发送于 2026/12/2 10:00:00");
  expect(within(rows[3]).getByRole("button", { name: message.content })).toHaveAccessibleDescription("跳转到林青的原消息");
  expect(within(rows[1]).getByRole("button", { name: "回复" })).toBeEnabled();
  fireEvent.click(within(rows[1]).getByRole("button", { name: "复制消息" }));
  await within(rows[1]).findByText("消息已复制");
  expect(writeText).toHaveBeenCalledWith("补充一行\n原样保留");
  expect(within(rows[3]).getByRole("button", { name: message.content })).toHaveTextContent("@林青");
});

it("把草稿还原成提及前的文字后，再点同名成员只插入一次", async () => {
  const members = [
    { ...member, id: "writer", name: "双人校对", role: "文字" },
    { ...member, id: "reviewer", name: "双人校对", role: "表格" },
  ];
  const item: Message = { ...message, source_kind: "local_user_chat", content: "请分别核对", recipient_member_ids: ["writer", "reviewer"] };
  vi.stubGlobal("fetch", vi.fn(async () => page(item)));
  render(<Chat {...chat(members).props} botLinks={{ bots: [], onOpen: vi.fn() }} />);
  const input = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "消息" });
  for (const role of ["文字", "表格"]) {
    const link = await screen.findByRole("button", { name: "提及 双人校对 " + role });
    fireEvent.change(input, { target: { value: "请 " } });
    expect(input).toHaveValue("请 ");
    fireEvent.click(link);
    expect(input).toHaveValue("请 @双人校对 ");
    expect(input.selectionStart).toBe(input.value.length);
    expect(input).toHaveFocus();
  }
});

it("点击正文 Bot 在频道草稿光标处提及当前成员，不重复收件人或直接发送", async () => {
  const bot = { id: "writer", name: "林青", avatar: { shape: "star", tint: "blue" } };
  const members = [{ ...member, bot_id: bot.id }, { ...member, id: "former", bot_id: bot.id, status: "left" as const }];
  const onOpen = vi.fn();
  const fetch = vi.fn().mockResolvedValueOnce(page({ ...message, content: "请林青核对。" }))
    .mockResolvedValueOnce(Response.json({})).mockResolvedValueOnce(Response.json({
      message: { ...message, id: "m2", sequence: 2, source_kind: "local_user_chat", content: "请 @林青 确认", recipient_member_ids: ["a"] },
      deliveries: [],
    }));
  vi.stubGlobal("fetch", fetch);
  render(<Chat {...chat(members).props} botLinks={{ bots: [bot], onOpen }} />);
  const link = await screen.findByRole("button", { name: "提及 林青" });
  const input = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "请  确认" } });
  input.setSelectionRange(2, 2);
  fireEvent.click(link);
  fireEvent.click(link);
  expect(input).toHaveFocus();
  expect(input).toHaveValue("请 @林青 确认");
  expect(onOpen).not.toHaveBeenCalled();
  await readyToSend();
  expect(fetch).toHaveBeenCalledTimes(2);
  fireEvent.keyDown(input, { key: "Enter" });
  await waitFor(() => expect(fetch).toHaveBeenCalledTimes(3));
  expect(JSON.parse(fetch.mock.calls[2][1].body)).toMatchObject({ content: "请 @林青 确认", recipient_member_ids: ["a"] });
});

it("点击正文 Bot 在私聊中打开已有主会话，缺失时只请求一次并校验目标", async () => {
  const avatar = { shape: "star", tint: "blue" };
  const bots = [{ id: "cloud", name: "小云", primary_chat_id: "cloud-chat", avatar },
    { id: "star", name: "小圆", avatar }, { id: "peer", name: "小林", avatar }];
  const direct = { id: "source", bot_id: "owner", bot_name: "助手", bot_avatar: avatar,
    title: "核对", unread: 0, created_at: scope.created_at, updated_at: scope.created_at };
  const item = { ...message, project_id: "", channel_id: "", direct_chat_id: direct.id, content: "请小云、小圆和小林核对。" };
  const create = vi.fn().mockResolvedValueOnce(Response.json({ id: "star-chat", bot_id: "star" }))
    .mockResolvedValueOnce(Response.json({ id: "wrong", bot_id: "cloud" }));
  vi.stubGlobal("fetch", vi.fn(async (path: string, init: RequestInit) =>
    path.endsWith("/primary-chat") ? create(path, init.method) : page(item)));
  const onOpen = vi.fn();
  const open = vi.fn();
  const list = { open, refresh: vi.fn(), refreshProjects: vi.fn(), manageBots: vi.fn(), botRevision: 0, projectRevision: 0, providerRevision: 0 };
  render(<Chat {...chat([]).props} path="/api/v1/direct-chats/source" direct={direct} branchList={list} botLinks={{ bots, onOpen }} />);
  fireEvent.click(await screen.findByRole("button", { name: "与小云私聊" }));
  expect(open).toHaveBeenCalledExactlyOnceWith("cloud-chat");
  expect(create).not.toHaveBeenCalled();
  const next = screen.getByRole("button", { name: "与小圆私聊" });
  fireEvent.click(next);
  fireEvent.click(next);
  await waitFor(() => expect(open).toHaveBeenLastCalledWith("star-chat"));
  expect(create).toHaveBeenCalledExactlyOnceWith("/api/v1/bots/star/primary-chat", "POST");
  fireEvent.click(screen.getByRole("button", { name: "与小林私聊" }));
  expect(await screen.findByText(/主会话回执与原请求不符/)).toBeVisible();
  expect(open).toHaveBeenCalledTimes(2);
  expect(onOpen).not.toHaveBeenCalled();
});

it("方向键切换提及对象，输入法确认和选择成员不触发发送，并按选定快捷键提交", async () => {
  const send = vi.fn().mockResolvedValueOnce(page(message)).mockResolvedValueOnce(Response.json({})).mockResolvedValueOnce(Response.json({
    message: { ...message, id: "m2", sequence: 2, sender_id: "me", source_kind: "local_user_chat", content: "继续核查 @李彤", recipient_member_ids: ["b"] },
    deliveries: [],
  }));
  vi.stubGlobal("fetch", send);
  openChat();
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  expect(input).toHaveAttribute("placeholder", "描述任务，或 @ 提及 Bot");
  expect(input).toHaveAccessibleDescription("发到 #导出");
  fireEvent.change(input, { target: { value: "继续核查 @" } });
  fireEvent.keyDown(input, { key: "ArrowDown" });
  fireEvent.keyDown(input, { key: "Enter" });
  expect(screen.queryByRole("group", { name: "指定成员" })).toBeNull();
  expect(input).toHaveValue("继续核查 @李彤 ");
  fireEvent.compositionStart(input);
  fireEvent.keyDown(input, { key: "Enter" });
  fireEvent.compositionEnd(input);
  expect(screen.queryByRole("combobox", { name: "发送快捷键" })).toBeNull();
  expect(screen.queryByRole("button", { name: "提及成员" })).toBeNull();
  const composerButtons = Array.from(input.closest(".composer-line")!.querySelectorAll("button"));
  expect(composerButtons.map(button => button.getAttribute("aria-label"))).toEqual(["添加附件或引用文件、任务", "发送"]);
  expect(composerButtons.map(button => button.type)).toEqual(["button", "submit"]);
  fireEvent.keyDown(input, { key: "Enter", shiftKey: true });
  expect(send).toHaveBeenCalledTimes(2);
  expect(send.mock.calls[1][0]).toBe("/api/v1/projects/p1/channels/c1/policy");
  expect(send.mock.calls[1][1].referrerPolicy).toBeUndefined();
  await readyToSend();
  fireEvent.keyDown(input, { key: "Enter", ctrlKey: true });
  await within(screen.getByRole("region", { name: "消息时间线" })).findByText("@李彤");
  expect(send).toHaveBeenCalledTimes(3);
  expect(send.mock.calls[2][1]).toMatchObject({ mode: "same-origin", redirect: "error", referrerPolicy: "strict-origin" });
  expect(send.mock.calls[2][1].referrer).toBeUndefined();
  expect(JSON.parse(send.mock.calls[2][1].body)).toEqual({ content: "继续核查 @李彤", recipient_member_ids: ["b"] });
});

const whale = { ...member, id: "whale", name: "蓝鲸" };
const sentence = "请 @蓝鲸 核对表头";

function captureMessage(policy = {}) {
  const writes: { body: unknown; key: string | null }[] = [];
  vi.stubGlobal("fetch", vi.fn(async (path: string, init: RequestInit) => {
    if (path.endsWith("/policy")) return Response.json(policy);
    if (path.includes("/tasks") || path.includes("/skills")) return Response.json({ items: [] });
    if (init.method !== "POST") return page({ ...message, sender_id: whale.id });
    const body = JSON.parse(String(init.body));
    writes.push({ body, key: new Headers(init.headers).get("Idempotency-Key") });
    return Response.json({ message: { ...message, ...body, id: "m2", sequence: 2, source_kind: "local_user_chat" }, deliveries: [] });
  }));
  return writes;
}

it("提及后直接输入正文，不重新打开候选，返回草稿仍可连续提及", async () => {
  const writes = captureMessage();
  const view = render(chat([whale, member]));
  await screen.findByText(message.content);
  const field = () => screen.getByRole<HTMLTextAreaElement>("textbox", { name: "消息" });
  fireEvent.change(field(), { target: { value: "@蓝" } });
  fireEvent.keyDown(field(), { key: "Enter" });
  expect(field()).toHaveValue("@蓝鲸 ");
  expect(field().selectionStart).toBe(4);
  fireEvent.change(field(), { target: { value: field().value + "da" } });
  expect(screen.queryByRole("group", { name: "选择要提及的成员" })).toBeNull();
  view.unmount();
  render(chat([whale, member]));
  await screen.findByText(message.content);
  expect(field()).toHaveValue("@蓝鲸 da");
  expect(screen.queryByRole("group", { name: "指定成员" })).toBeNull();
  fireEvent.change(field(), { target: { value: "@蓝鲸 da @" } });
  fireEvent.click(screen.getByRole("button", { name: "林青" }));
  expect(field()).toHaveValue("@蓝鲸 da @林青 ");
  await readyToSend();
  fireEvent.keyDown(field(), { key: "Enter" });
  await waitFor(() => expect(writes.map(write => write.body)).toEqual([
    { content: "@蓝鲸 da @林青", recipient_member_ids: [whale.id, member.id] },
  ]));
});

it("输入法组词结束再显示候选，补全句中姓名，重复指定不会改变正文或收件人数", async () => {
  const writes = captureMessage();
  render(chat([whale, member]));
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  for (const value of ["请", "请 ", "请 @"]) fireEvent.change(input, { target: { value } });
  fireEvent.compositionStart(input);
  fireEvent.change(input, { target: { value: "请 @蓝" } });
  fireEvent.keyDown(input, { key: "Enter", isComposing: true });
  expect(writes).toEqual([]);
  expect(screen.queryByRole("button", { name: "蓝鲸" })).toBeNull();
  fireEvent.compositionEnd(input);
  fireEvent.click(screen.getByRole("button", { name: "蓝鲸" }));
  expect(input).toHaveValue("请 @蓝鲸 ");
  fireEvent.change(input, { target: { value: `${sentence} @` } });
  expect(screen.queryByRole("button", { name: "蓝鲸" })).toBeNull();
  expect(screen.getByRole("button", { name: "林青" })).toBeVisible();
  fireEvent.change(input, { target: { value: sentence } });
  fireEvent.click(screen.getByRole("button", { name: "成员头像 蓝鲸" }));
  fireEvent.click(screen.getByRole("menuitem", { name: "设为「导出」的收件人" }));
  expect(screen.queryByRole("group", { name: "指定成员" })).toBeNull();
  expect(input).toHaveValue(sentence);
  await readyToSend();
  fireEvent.keyDown(input, { key: "Enter" });
  await within(screen.getByRole("region", { name: "消息时间线" })).findByText("@蓝鲸");
  expect(screen.getByRole("region", { name: "消息时间线" })).toHaveTextContent(sentence);
  expect(writes.map(write => write.body)).toEqual([{ content: sentence, recipient_member_ids: ["whale"] }]);
});

it("姓名和头像分别打开成员资料，头像菜单仍可指定收件人", async () => {
  captureMessage();
  render(chat([whale, member]));
  await screen.findByText(message.content);
  const row = screen.getByRole("article");
  const name = within(row).getByText("蓝鲸");
  expect(name.tagName).toBe("STRONG");
  expect(name.closest("button")).toHaveAccessibleName("查看成员 蓝鲸");
  expect(name).not.toHaveAttribute("title");
  expect(name).not.toHaveAttribute("data-tip");
  fireEvent.click(name);
  const profile = screen.getByRole("menu", { name: "蓝鲸" });
  fireEvent.keyDown(profile, { key: "Escape" });
  expect(name.closest("button")).toHaveFocus();
  fireEvent.click(within(row).getByRole("button", { name: "成员头像 蓝鲸" }));
  expect(screen.getByRole("menu", { name: "蓝鲸" })).toBeVisible();
  fireEvent.click(screen.getByRole("menuitem", { name: "设为「导出」的收件人" }));
  expect(screen.getByRole("textbox", { name: "消息" })).toHaveValue("@蓝鲸 ");
  expect(screen.queryByRole("group", { name: "指定成员" })).toBeNull();
});

it("粘贴含姓名的整句只产生文字，手动指定再取消后不再向请求写入收件人", async () => {
  const writes = captureMessage();
  render(chat([whale]));
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.paste(input, { clipboardData: { files: [], getData: () => sentence } });
  fireEvent.change(input, { target: { value: sentence } });
  expect(screen.getByText(/未指定收件人/)).toBeVisible();
  expect(screen.queryByRole("button", { name: /移除收件人/ })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "选择收件人" }));
  fireEvent.click(screen.getByRole("button", { name: "蓝鲸" }));
  expect(input).toHaveValue(sentence);
  expect(screen.queryByRole("group", { name: "指定成员" })).toBeNull();
  expect(input).toHaveFocus();
  fireEvent.change(input, { target: { value: "请 @蓝鲸核对表头", selectionStart: 5, selectionEnd: 5 } });
  fireEvent.keyDown(input, { key: "Backspace" });
  expect(input).toHaveValue("请 核对表头");
  fireEvent.change(input, { target: { value: sentence } });
  await readyToSend();
  fireEvent.keyDown(input, { key: "Enter" });
  await screen.findByText(sentence);
  expect(writes.map(write => write.body)).toEqual([{ content: sentence }]);
});

it("同名不会按默认顺序指定成员，选择的身份在名单重排后保持不变", async () => {
  const writes = captureMessage();
  const reviewer = { ...whale, id: "reviewer", role: "复核" };
  const author = { ...whale, role: "开发" };
  const view = render(chat([author, reviewer]));
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "请 @蓝鲸" } });
  const picker = screen.getByRole("group", { name: "选择要提及的成员" });
  expect(within(picker).getByText("本频道 Bot")).toBeVisible();
  expect(within(picker).getByText("↑↓ 选择，回车确认")).toBeVisible();
  fireEvent.keyDown(input, { key: "Enter" });
  expect(screen.queryByRole("button", { name: /移除收件人/ })).toBeNull();
  expect(writes).toEqual([]);
  fireEvent.keyDown(input, { key: "ArrowUp" });
  expect(within(picker).queryByText("↑↓ 选择，回车确认")).toBeNull();
  view.rerender(chat([reviewer, author]));
  fireEvent.keyDown(input, { key: "Enter" });
  expect(input).toHaveValue("请 @蓝鲸 ");
  expect(screen.queryByRole("group", { name: "指定成员" })).toBeNull();
  fireEvent.change(input, { target: { value: sentence } });
  await readyToSend();
  fireEvent.click(screen.getByRole("button", { name: "发送" }));
  await screen.findByText(sentence);
  expect(writes.map(write => write.body)).toEqual([{ content: sentence, recipient_member_ids: ["reviewer"] }]);
});

it("姓名和角色完全相同时以成员 ID 区分，补全保留光标后面的文字", async () => {
  const writes = captureMessage();
  render(chat([whale, { ...whale, id: "other" }]));
  await screen.findByText(message.content);
  const input = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "请 @蓝 核对表头", selectionStart: 4, selectionEnd: 4 } });
  fireEvent.click(screen.getByRole("button", { name: "蓝鲸 other" }));
  expect(input).toHaveValue(sentence);
  expect(input.selectionStart).toBe(6);
  expect(screen.queryByRole("group", { name: "指定成员" })).toBeNull();
  await readyToSend();
  fireEvent.keyDown(input, { key: "Enter" });
  await screen.findByText(sentence);
  expect(writes.map(write => write.body)).toEqual([{ content: sentence, recipient_member_ids: ["other"] }]);
});

it("从头像提及成员会补全正在输入的 @，修改正文不会改投其他人", async () => {
  const writes = captureMessage();
  render(chat([whale, member]));
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "请 @蓝" } });
  fireEvent.blur(input);
  fireEvent.click(screen.getByRole("button", { name: "成员头像 蓝鲸" }));
  fireEvent.click(screen.getByRole("menuitem", { name: "设为「导出」的收件人" }));
  expect(input).toHaveValue("请 @蓝鲸 ");
  fireEvent.change(input, { target: { value: "请 @林青 核对表头" } });
  await readyToSend();
  fireEvent.keyDown(input, { key: "Enter" });
  await screen.findByText("请 @林青 核对表头");
  expect(writes.map(write => write.body)).toEqual([{ content: "请 @林青 核对表头", recipient_member_ids: ["whale"] }]);
});

it("按下回车不会把无候选提及、退出或仅限任务的收件人改为频道自动安排", async () => {
  const writes = captureMessage();
  const view = render(chat([whale, member]));
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "请 @不存在" } });
  fireEvent.keyDown(input, { key: "Enter" });
  expect(writes).toEqual([]);
  fireEvent.change(input, { target: { value: sentence } });
  fireEvent.click(screen.getByRole("button", { name: "选择收件人" }));
  fireEvent.click(screen.getByRole("button", { name: "蓝鲸" }));
  for (const current of [[{ ...whale, status: "left" as const }], [{ ...whale, task_id: "t1" }], []]) {
    view.rerender(chat([...current, member]));
    expect(screen.getByRole("alert")).toHaveTextContent(/收件人/);
    expect(screen.getByRole("button", { name: "发送" })).toBeDisabled();
    fireEvent.keyDown(input, { key: "Enter" });
    fireEvent.submit(input.closest("form")!);
    expect(writes).toEqual([]);
  }
  view.rerender(chat([whale, member]));
  await readyToSend();
  fireEvent.keyDown(input, { key: "Enter" });
  await within(screen.getByRole("region", { name: "消息时间线" })).findByText("@蓝鲸");
  expect(screen.getByRole("region", { name: "消息时间线" })).toHaveTextContent(sentence);
  expect(writes.map(write => write.body)).toEqual([{ content: sentence, recipient_member_ids: ["whale"] }]);
});

it("首次指定才读取频道策略，名单收紧时复核所有已选身份，包括管理员", async () => {
  const policy = { allowed_worker_ids: ["whale", "a"], coordinator_member_id: "a" };
  const writes = captureMessage(policy);
  const view = render(chat([whale, member]));
  await screen.findByText(message.content);
  const reads = () => vi.mocked(fetch).mock.calls.filter(([url]) => String(url).endsWith("/policy"));
  expect(reads()).toHaveLength(0);
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: sentence } });
  fireEvent.click(screen.getByRole("button", { name: "选择收件人" }));
  fireEvent.click(screen.getByRole("button", { name: "蓝鲸" }));
  fireEvent.change(input, { target: { value: `${sentence} @` } });
  fireEvent.click(screen.getByRole("button", { name: "林青" }));
  fireEvent.change(input, { target: { value: sentence } });
  expect(reads()).toHaveLength(1);
  fireEvent.keyDown(input, { key: "Enter" });
  expect(writes).toEqual([]);
  await readyToSend();
  policy.allowed_worker_ids = ["other"];
  view.rerender(chat([whale, member], 1));
  expect(await screen.findByRole("alert")).toHaveTextContent("蓝鲸");
  expect(reads()).toHaveLength(2);
  fireEvent.keyDown(input, { key: "Enter" });
  expect(writes).toEqual([]);
  fireEvent.click(screen.getByRole("button", { name: "移除收件人 蓝鲸" }));
  expect(screen.getByRole("alert")).toHaveTextContent("林青");
  expect(screen.getByRole("button", { name: "发送" })).toBeDisabled();
  policy.allowed_worker_ids = ["a"];
  view.rerender(chat([whale, member], 2));
  await readyToSend();
  fireEvent.keyDown(input, { key: "Enter" });
  await screen.findByText(sentence);
  expect(writes.map(write => write.body)).toEqual([{ content: sentence, recipient_member_ids: ["a"] }]);
});

it("重试始终沿用待确认消息原先的 ID、正文和幂等键，不覆盖后来编辑的草稿", async () => {
  const writes = captureMessage();
  const body = { content: sentence, recipient_member_ids: ["whale"] };
  localStorage.setItem("aw:v1:writes", JSON.stringify([{ method: "POST", path: "/api/v1/projects/p1/channels/c1/messages", key: "original", body }]));
  render(chat([{ ...whale, status: "left" }, member]));
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  expect(screen.getByText("原收件人 蓝鲸")).toBeVisible();
  fireEvent.change(input, { target: { value: "稍后再处理" } });
  fireEvent.click(screen.getByRole("button", { name: "重试原消息" }));
  await waitFor(() => expect(screen.queryByRole("button", { name: "重试原消息" })).toBeNull());
  expect(writes).toEqual([{ body, key: "original" }]);
  expect(input).toHaveValue("稍后再处理");
});

it("错配消息回执不能清稿或加入历史，原样重试时不混入新稿", async () => {
  const writes: { body: unknown; key: string | null }[] = [];
  vi.stubGlobal("fetch", vi.fn(async (_path: string, options: RequestInit) => {
    if (options.method !== "POST") return page(message);
    const body = JSON.parse(String(options.body));
    writes.push({ body, key: new Headers(options.headers).get("Idempotency-Key") });
    return Response.json({ message: { ...message, ...body, id: "m2", sequence: 2, sender_id: writes.length === 1 ? "" : "user",
      source_kind: "local_user_chat" }, deliveries: [] });
  }));
  openChat();
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "核对原表" } });
  fireEvent.keyDown(input, { key: "Enter" });
  const retry = await screen.findByRole("button", { name: "重试原消息" });
  const original = screen.getByRole("region", { name: "待确认的原消息" });
  expect(original).toHaveTextContent("发送结果未知");
  expect(original).toHaveTextContent("消息回执与原请求不符");
  expect(input).toHaveValue("核对原表");
  expect(screen.getByRole("region", { name: "消息时间线" })).not.toHaveTextContent("核对原表");
  fireEvent.change(input, { target: { value: "新草稿" } });
  fireEvent.click(retry);
  await waitFor(() => expect(screen.getByRole("region", { name: "消息时间线" })).toHaveTextContent("核对原表"));
  expect(input).toHaveValue("新草稿");
  expect(writes).toHaveLength(2);
  expect(writes[1]).toEqual(writes[0]);
  expect(writes[0].key).toBeTruthy();
});

it.each([true, false])("重试保留原请求，失效的新稿收件人不影响核对（补充本轮 %s）", async steer => {
  const writes = captureMessage();
  const body = { content: "补齐日期", recipient_member_ids: ["former"],
    ...(steer ? { steer_turn_id: "turn-01" } : { references: [{ kind: "task", task_id: "report", title: "核对统计口径" }] }) };
  const root = "/api/v1/projects/p1/channels/c1";
  localStorage.setItem("aw:v1:writes", JSON.stringify([{ method: "POST", path: root + "/messages", key: "original", body }]));
  localStorage.setItem("aw:v1:draft:" + root, JSON.stringify({ content: "另存", recipients: ["missing"] }));
  openChat();
  await screen.findByText(message.content);
  const original = within(screen.getByRole("region", { name: "待确认的原消息" }));
  if (steer) expect(original.getByText("补充本轮")).toBeVisible();
  else expect(original.getByRole("group", { name: "原引用，只读" })).toHaveTextContent("核对统计口径");
  expect(original.getByText("原收件人 成员")).toBeVisible();
  expect(original.queryByText(/turn-01|former/)).toBeNull();
  expect(original.getByRole("button", { name: "查看发送结果" })).toBeEnabled();
  expect(screen.getByRole("button", { name: "移除收件人 成员 missing" })).toHaveTextContent("无法指定");
  fireEvent.click(screen.getByRole("button", { name: "重试原消息" }));
  await waitFor(() => expect(writes).toEqual([{ body, key: "original" }]));
  expect(screen.getByRole("textbox", { name: "消息" })).toHaveValue("另存");
});

it("历史中暂时找不到引用消息时可以再次定位", async () => {
  const reply = { ...message, id: "m2", sequence: 2, content: "已核对", reply_to_message_id: "m1", quote_excerpt: "原文摘要" };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(page(reply)).mockResolvedValueOnce(page()).mockResolvedValueOnce(page(message)));
  openChat();
  const quote = await screen.findByRole("button", { name: "原文摘要" });
  fireEvent.click(quote);
  await screen.findByText("无法定位该消息。");
  fireEvent.click(quote);
  await screen.findByText(message.content);
  expect(screen.queryByRole("alert")).toBeNull();
});

it.each([true, false])("不接收同标识异频道的消息，读取失败重试原定位，回到最新后清除提示（只读 %s）", async readOnly => {
  const reply = { ...message, id: "m2", sequence: 2, content: "已核对", reply_to_message_id: "m1", quote_excerpt: "查看记录" };
  const fetch = vi.fn().mockResolvedValueOnce(page(reply)).mockResolvedValueOnce(page({ ...message, channel_id: "other" }))
    .mockResolvedValueOnce(Response.json({ error: { message: "暂时无法读取此页" } }, { status: 503 }));
  vi.stubGlobal("fetch", fetch);
  render(<Chat {...chat([member]).props} readOnly={readOnly} />);
  fireEvent.click(await screen.findByRole("button", { name: "查看记录" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("无法定位该消息");
  expect(screen.queryByText(message.content)).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "重新定位" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("原消息读取失败：暂时无法读取此页");
  expect(fetch).toHaveBeenCalledTimes(3);
  expect(fetch.mock.calls[1][0]).toEqual(fetch.mock.calls[2][0]);
  fireEvent.click(screen.getByRole("button", { name: "回到最新消息" }));
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.getByRole("region", { name: "消息时间线" })).toHaveFocus();
  expect(screen.queryByRole("button", { name: "回到最新消息" })).toBeNull();
});

it("定位命中与正在回复可同时识别，解除引用后正文不变", async () => {
  const reply = { ...message, id: "m2", sequence: 2, content: "已核对", reply_to_message_id: "m1", quote_excerpt: "回原话" };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(page(message, reply)));
  openChat();
  const row = (await screen.findByText(message.content)).closest("article")!;
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "留在这里" } });
  fireEvent.click(within(row).getByRole("button", { name: "回复" }));
  fireEvent.click(screen.getByRole("button", { name: "回原话" }));
  expect(row).toHaveAttribute("data-located", "true");
  expect(within(row).getByText("正在回复此消息")).toBeInTheDocument();
  fireEvent.click(document.body);
  expect(row).toHaveAttribute("data-located", "false");
  expect(row).toHaveAttribute("data-replying", "true");
  fireEvent.click(screen.getByRole("button", { name: "取消引用" }));
  expect(within(row).queryByText("正在回复此消息")).toBeNull();
  expect(input).toHaveValue("留在这里");
});

it("底部跟随内容和可视高度变化，向上滚动后保留原消息偏移", async () => {
  const observers = new Set<() => void>();
  vi.stubGlobal("ResizeObserver", class {
    constructor(readonly update: () => void) {}
    observe() { observers.add(this.update); }
    disconnect() { observers.delete(this.update); }
  });
  const resize = () => act(() => { observers.forEach(update => update()); });
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(page(message)));
  openChat();
  const row = await screen.findByRole("article");
  const history = screen.getByRole("region", { name: "消息时间线" });
  let height = 200, content = 900, top = 0, rowY = 160;
  Object.defineProperties(history, {
    scrollHeight: { get: () => content },
    clientHeight: { get: () => height },
    scrollTop: { get: () => top, set: value => { top = Math.min(value, content - height); } },
  });
  row.getBoundingClientRect = () => new DOMRect(0, rowY - top, 400, 100);
  resize();
  expect(history.scrollTop).toBe(700);
  height = 170;
  fireEvent.scroll(history);
  resize();
  expect(history.scrollTop).toBe(730);
  history.scrollTop = 185;
  fireEvent.scroll(history);
  rowY += 90;
  content += 200;
  resize();
  expect(row.getBoundingClientRect().top).toBe(-25);
  fireEvent.click(screen.getByRole("button", { name: "回到最新消息" }));
  await waitFor(() => expect(history.scrollTop).toBe(930));
});

it("频道策略核对失败时保留收件人和正文，重试成功后才允许发送", async () => {
  const writes = captureMessage();
  const view = render(chat([whale]));
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: sentence } });
  fireEvent.click(screen.getByRole("button", { name: "选择收件人" }));
  fireEvent.click(screen.getByRole("button", { name: "蓝鲸" }));
  await readyToSend();
  vi.mocked(fetch).mockRejectedValueOnce(new TypeError("offline"));
  await act(async () => { view.rerender(chat([whale], 1)); });
  expect(screen.getByRole("button", { name: "发送" })).toBeDisabled();
  fireEvent.keyDown(input, { key: "Enter" });
  expect(writes).toEqual([]);
  expect(input).toHaveValue(sentence);
  fireEvent.click(screen.getByRole("button", { name: "重新核对收件人" }));
  await readyToSend();
  fireEvent.keyDown(input, { key: "Enter" });
  await within(screen.getByRole("region", { name: "消息时间线" })).findByText("@蓝鲸");
  expect(screen.getByRole("region", { name: "消息时间线" })).toHaveTextContent(sentence);
  expect(writes.map(write => write.body)).toEqual([{ content: sentence, recipient_member_ids: [whale.id] }]);
});

it("只高亮有效收件人的首处正文提及，保留无标记、重名、离开和未知成员的身份", async () => {
  const peer = { ...whale, id: "peer", role: "复核" };
  const content = "请 @林青核对 @林青 和 @蓝鲸。\n\n\u0060@仅代码\u0060";
  const directed = { ...message, content, recipient_member_ids: ["a", "peer", "gone", "other", "code"] };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(page(directed, { ...message, id: "m2", sequence: 2, content: "@林青 只是文字" })));
  render(chat([member, whale, peer, { ...member, id: "gone", name: "离任", status: "left" }, { ...member, id: "code", name: "仅代码" }]));
  const [row, plain] = await screen.findAllByRole("article");
  expect(row.querySelectorAll("mark")).toHaveLength(1);
  expect(row.querySelector("mark")).toHaveTextContent("@林青");
  expect(plain.querySelector("mark")).toBeNull();
  const recipients = within(row).getByLabelText("收件人");
  expect(recipients).not.toHaveTextContent("林青");
  expect(recipients).toHaveTextContent(/蓝鲸 复核.*离任.*other.*仅代码/);
});

it("已处理的补充不显示停止警告，未接收的投递停止仍有警告", async () => {
  const items: Message[] = (["processed", "received", "queued"] as const).map((work_input_state, index) => ({
    ...message, id: "input" + index, sequence: index + 1, source_kind: "local_user_chat", content: "补充" + index,
    route: { status: "resolved", work_input_state, queue_state: "suppressed" },
  }));
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(page(...items)));
  openChat();
  const [processed, received, stopped] = await screen.findAllByLabelText("消息路由状态");
  expect(processed).toHaveTextContent("负责人已处理");
  expect(received).toHaveTextContent("负责人已收到");
  expect(processed).not.toHaveAttribute("data-queue", "suppressed");
  expect(received).not.toHaveAttribute("data-queue", "suppressed");
  expect(stopped).toHaveTextContent("有投递已停止");
  expect(stopped).toHaveAttribute("data-queue", "suppressed");
});

it("排队状态和投递记录按同名收件人的 ID 链接，状态文案不匹配 Bot", async () => {
  const open = vi.fn();
  const avatar = { shape: "star", tint: "blue" };
  const bots = ["one", "two"].map(id => ({ id, name: "林青", avatar }));
  const members = bots.map(bot => ({ ...member, id: "member-" + bot.id, bot_id: bot.id, role: "复核" }));
  const ids = [members[1].id, members[0].id];
  const queued: Message = { ...message, source_kind: "local_user_chat", sender_id: "user", content: "请林青核对",
    route: { status: "resolved", recipient_member_ids: ids, queue_state: "queued",
      delivery_outcomes: ids.map(recipient_member_id => ({ recipient_member_id, status: "queued" })) } };
  vi.stubGlobal("fetch", vi.fn(async (path: string) => path.endsWith("/policy") ? Response.json({}) : page(queued)));
  render(<BotLinks bots={[...bots, { id: "state", name: "排队中", avatar }]} members={members} onOpen={open}>{chat(members)}</BotLinks>);
  const status = await screen.findByLabelText("消息路由状态");
  expect(status).toHaveTextContent("林青 复核 member-two、林青 复核 member-one 排队中");
  expect(within(status).queryByRole("button", { name: "查看 Bot 排队中" })).toBeNull();
  for (const id of ids) {
    const links = within(status).getAllByRole("button", { name: "查看 Bot 林青 复核 " + id });
    expect(links).toHaveLength(2);
    for (const link of links) fireEvent.click(link);
  }
  expect(open.mock.calls).toEqual([["two"], ["two"], ["one"], ["one"]]);
  expect(screen.getByRole("article").querySelector(".chat-markdown button")).toBeNull();
});

it.each([false, true])("频道和群聊的 @ 消息正常投递后仅显示正文，群聊=%s", async botGroup => {
  const items: Message[] = [["a"], ["a", "b"]].map((ids, index) => ({
    ...message, id: "sent-" + index, sequence: index + 1, sender_id: "user", source_kind: "local_user_chat",
    content: index ? "@林青 @李彤 分别核对" : "@林青 核对", recipient_member_ids: ids,
    route: { status: "resolved", queue_state: "settled", recipient_member_ids: ids,
      delivery_outcomes: ids.map(recipient_member_id => ({ recipient_member_id, status: "delivered" })) },
  }));
  vi.stubGlobal("fetch", vi.fn(async () => page(...items)));
  render(<Chat {...chat([member, { ...member, id: "b", name: "李彤" }]).props} botGroup={botGroup} />);
  const rows = await screen.findAllByRole("article");
  expect(rows).toHaveLength(2);
  for (const [index, row] of rows.entries()) {
    expect(row).toHaveTextContent(items[index].content);
    expect(within(row).queryByLabelText("消息路由状态")).toBeNull();
    expect(row.querySelector("time")).toBeNull();
  }
});

it("单独提及负责人时只显示有效回执，其他收件人的停止和失败仍可见", async () => {
  const stopped = { recipient_member_id: "a", status: "suppressed" as const, reason: "投递已停止，成员未继续处理此消息" };
  const route: Message["route"] = { status: "resolved", work_input_state: "processed", queue_state: "suppressed" };
  const input: Message = {
    ...message, source_kind: "local_user_chat", content: "@林青 核对金额", recipient_member_ids: ["a"],
    route: { ...route, recipient_member_ids: ["a"], delivery_outcomes: [stopped] },
  };
  const another: Message = {
    ...input, id: "m2", sequence: 2, recipient_member_ids: ["a", "b"],
    route: { ...route, recipient_member_ids: ["a", "b"], delivery_outcomes: [
      { ...stopped, recipient_member_id: "b" }, { recipient_member_id: "a", status: "failed" },
    ] },
  };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(page(input, another)));
  openChat();
  const [single, multiple] = await screen.findAllByLabelText("消息路由状态");
  expect(single).toHaveTextContent(/^负责人已处理$/);
  expect(multiple).toHaveTextContent("李彤 已停止投递");
  expect(multiple).toHaveTextContent("林青 投递失败");
});

it("普通路由不产生状态行，保留异常、补充和排队的独立事实，系统事件打断归组", async () => {
  const routes: Message["route"][] = [
    { status: "resolved", queue_state: "processing" },
    { status: "resolved", queue_state: "settled", recipient_member_ids: ["a"] },
    { status: "unavailable", detail: "目标成员已退出" },
    { status: "clarification" },
    { status: "resolved", queue_state: "awaiting_reconciliation" },
    { status: "resolved", steer_state: "unknown" },
    { status: "resolved", steer_state: "accepted" },
    { status: "resolved", steer_state: "rejected", queue_state: "queued" },
    { status: "resolved", queue_state: "queued", recipient_member_ids: ["a"] },
  ];
  const items: Message[] = routes.map((route, index) => ({ ...message, id: "r"+index, source_kind: "local_user_chat",
    sequence: index+1, content: "输入"+index, route }));
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(page(...items,
    { ...message, id: "s1", source_kind: "platform", sequence: 10 },
    { ...message, id: "s2", source_kind: "platform", sequence: 11 })));
  openChat();
  const rows = await screen.findAllByRole("article");
  for (const row of rows.slice(0, 2)) expect(within(row).queryByLabelText("消息路由状态")).toBeNull();
  expect(within(rows[2]).getByRole("button", { name: "重新安排" })).toBeVisible();
  expect(rows[2]).toHaveTextContent("目标成员已退出");
  for (const [index, label] of ["等待用户决定", "等待确认结果", "等待确认", "已补充到当前轮", "已排到下一轮", "排队中"].entries()) {
    expect(rows[index+3]).toHaveTextContent(label);
  }
  expect(rows[10]).toHaveAttribute("data-grouped", "false");
  expect(rows[10]).toHaveClass("member-notice");
  expect(rows[10].querySelector(".member-notice-mark")).not.toBeNull();
  expect(rows[10].querySelector(".app-badge")).toBeNull();
  expect(rows[10]).toHaveTextContent(message.content);
  expect(within(rows[2]).queryByText("系统")).toBeNull();
});

it("已安排时按需查看选人说明，澄清问题仅保留一个就地入口，打开不提交", async () => {
  const assigned: Message = { ...message, source_kind: "local_user_chat", route: {
    status: "resolved", recipient_member_ids: ["a"], queue_state: "queued", detail: "模型路由超时" } };
  const text = "需要核对哪些文件？";
  const ask: Message = { ...assigned, id: "m2", sequence: 2, route: { status: "clarification", detail: text } };
  const item: Decision = { ...scope, id: "ask", version: 2, kind: "clarification", relay: "origin_channel", author_member_id: "user",
    source_message_id: ask.id, question: { text, action: "continue_work" }, status: "open" };
  const fetch = vi.fn().mockResolvedValueOnce(page(assigned, ask));
  vi.stubGlobal("fetch", fetch);
  const onDecision = vi.fn();
  render(<Chat {...chat([member]).props} decisionsByMessage={new Map([[ask.id, item]])} onDecision={onDecision} />);
  expect(await screen.findByText("林青 排队中")).toBeVisible();
  expect(screen.getByText("自动选人超时。")).not.toBeVisible();
  fireEvent.click(screen.getByText("安排详情"));
  expect(screen.getByText("自动选人超时。")).toBeVisible();
  expect(screen.getAllByText(/需要核对哪些文件/)).toHaveLength(1);
  const open = screen.getByRole("button", { name: "待答 " + text });
  expect(open).toHaveAccessibleDescription("到侧栏查看待决事项");
  fireEvent.click(open);
  expect(onDecision).toHaveBeenCalledWith(item);
  expect(fetch).toHaveBeenCalledOnce();
});

it.each([undefined, "route:latest"])("重新安排沿用失败记录 %s，未知结果锁定原请求并允许同键核对", async failureId => {
  const failure = failureId ? { failure_id: failureId } : {};
  const original: Message = { ...message, content: "请 @林青 核实", source_kind: "local_user_chat", sender_id: "user",
    recipient_member_ids: ["a"], route: { status: "unavailable", detail: "上次安排失败", ...failure } };
  const posts: { path: string; key: string | null; body: unknown }[] = [];
  vi.stubGlobal("fetch", vi.fn(async (path: string, init: RequestInit) => {
    if (init.method !== "POST") return page(original);
    posts.push({ path, key: new Headers(init.headers).get("Idempotency-Key"), body: JSON.parse(String(init.body)) });
    if (posts.length === 1) return Response.json({ error: { message: "改派请求被拒绝" } }, { status: 403 });
    if (posts.length === 2) throw new TypeError("断线");
    return Response.json({ message: { ...original, route: { status: "resolved", queue_state: "queued", recipient_member_ids: ["b"] } } });
  }));
  openChat();
  fireEvent.click(await screen.findByRole("button", { name: "重新安排" }));
  expect(screen.getByLabelText("重新安排给")).toHaveDisplayValue("沿用上次安排");
  expect(screen.getByLabelText("重新安排给")).toHaveFocus();
  expect(screen.getByRole("button", { name: "确认安排" })).toHaveProperty("type", "submit");
  fireEvent.click(screen.getByRole("button", { name: "确认安排" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("改派请求被拒绝");
  expect(posts[0].body).toEqual(failure);
  expect(screen.getByText(/上次安排失败/)).toBeVisible();
  fireEvent.change(screen.getByLabelText("重新安排给"), { target: { value: "b" } });
  fireEvent.click(screen.getByRole("button", { name: "确认安排" }));
  expect(await screen.findByText("原请求收件人 李彤")).toBeVisible();
  expect(screen.getByRole("alert")).toHaveTextContent("写入结果未知");
  expect(screen.queryByRole("combobox")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "取消" }));
  expect(screen.getByRole("button", { name: "核对原安排" })).toHaveFocus();
  fireEvent.click(screen.getByRole("button", { name: "核对原安排" }));
  expect(screen.queryByRole("combobox")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "重试原安排" }));
  await screen.findByText("李彤 排队中");
  expect(posts).toHaveLength(3);
  expect(posts[1]).toMatchObject({ path: "/api/v1/projects/p1/channels/c1/messages/m1/reroute", body: { ...failure, recipient_member_ids: ["b"] } });
  expect(posts[1].key).toBeTruthy();
  expect(posts[2]).toEqual(posts[1]);
});

it("已归档的路由失败保留原消息，不再提供重新安排", async () => {
  const item: Message = { ...message, source_kind: "local_user_chat", sender_id: "user", route: {
    status: "unavailable", archived: true, failure_id: "route:archived", detail: "成员暂不可用",
  } };
  vi.stubGlobal("fetch", vi.fn(async () => page(item)));
  openChat();
  expect(await screen.findByText(/成员暂不可用/)).toBeVisible();
  expect(screen.queryByRole("button", { name: "重新安排" })).toBeNull();
});

it.each(["pending", "sending", "unknown"] as const)("本轮补充 %s 不得重新安排", async steer_state => {
  const item: Message = { ...message, source_kind: "local_user_chat", sender_id: "user", route: { status: "unavailable", steer_state } };
  vi.stubGlobal("fetch", async () => page(item));
  openChat();
  await screen.findByText(item.content);
  expect(screen.queryByRole("button", { name: "重新安排" })).toBeNull();
});

it("建频道的管理员通知展示可点击的头像和姓名", async () => {
  const content = "已创建管理员 Bot「" + member.name + "」，已加入频道";
  const notice: Message = { ...message, sender_id: member.id, source_kind: "platform", content };
  vi.stubGlobal("fetch", vi.fn(async (path: string) => path.endsWith("/policy") ? Response.json({}) : page(notice)));
  render(chat([member]));
  const row = await screen.findByRole("article");
  expect(row).toHaveClass("member-notice");
  expect(row).toHaveTextContent("新建的管理员「林青」已加入频道");
  expect(row).not.toHaveTextContent("Bot");
  const link = within(row).getByRole("button", { name: "查看成员 林青" });
  expect(link.querySelector("svg")).not.toBeNull();
  const name = within(row).getByText("林青");
  expect(name.tagName).toBe("STRONG");
  expect(name.closest("button")).toBe(link);
  fireEvent.click(link);
  expect(screen.getByRole("menu", { name: "林青" })).toBeVisible();
  expect(name).not.toHaveAttribute("title");
  expect(name).not.toHaveAttribute("data-tip");
});

it("本人消息以无头像、无可见署名、无引导线的气泡展示并支持连续归组，成员消息保持不变", async () => {
  const firstMine: Message = { ...message, id: "u1", sender_id: "local-user", source_kind: "local_user_chat", sequence: 2, content: "请先核对导出格式" };
  const secondMine: Message = { ...message, id: "u2", sender_id: "local-user", source_kind: "local_user_chat", sequence: 3, content: "顺便检查编码" };
  const policyMine: Message = { ...message, id: "u3", sender_id: "local-user", source_kind: "local_user_policy", sequence: 4, content: "按当前方案执行" };
  vi.stubGlobal("fetch", vi.fn(async (path: string) => path.endsWith("/policy") ? Response.json({}) : page(policyMine, secondMine, firstMine, message)));
  render(chat([member]));
  const [theirs, ownFirst, ownGrouped, ownPolicy] = await screen.findAllByRole("article");

  expect(theirs).toHaveAttribute("data-outgoing", "false");
  expect(within(theirs).getByRole("button", { name: "成员头像 林青" })).toBeEnabled();
  expect(theirs.querySelector(".message-rail")).toBeNull();
  expect(theirs.querySelector("header .member-avatar .avatar-art")).toHaveAttribute("width", "32");
  expect(theirs.querySelector("header .member-avatar .avatar-art")).toHaveAttribute("height", "32");
  expect(theirs.querySelector("header")).toHaveTextContent("林青");

  for (const [row, item, isGrouped] of [
    [ownFirst, firstMine, "false"],
    [ownGrouped, secondMine, "true"],
    [ownPolicy, policyMine, "false"],
  ] as const) {
    expect(row).toHaveAttribute("data-outgoing", "true");
    expect(row).toHaveAttribute("data-grouped", isGrouped);
    expect(row.querySelector(".avatar-art, .member-avatar")).toBeNull();
    expect(row.querySelector(".message-rail")).toBeNull();
    expect(row.querySelector("header")).toBeNull();
    expect(row.querySelector(".sr-only")).toHaveTextContent("你");
    expect(within(row).queryByRole("button", { name: /^发送于 / })).toBeNull();
    expect(row).toHaveAccessibleDescription(/^发送于 /);
    expect(within(row).getByText(item.content).closest(".chat-markdown")?.parentElement).toHaveClass("message-body");
  }

  const css = readFileSync(resolve(import.meta.dirname, "chat.css"), "utf8");
  expect(css).toContain('.message:not([data-outgoing="true"]):is(:hover, :focus-within, [data-menu-open="true"]) { background: var(--color-message-hover); }');
  expect(css).not.toMatch(/^\.message:hover,\s*\.message:focus-within/m);
});

it("带内联问题卡或决断回执的用户消息不渲染为气泡，且不与相邻本人气泡归组", async () => {
  const beforeMsg: Message = { ...message, id: "u-before", sender_id: "local-user", source_kind: "local_user_chat", sequence: 1, content: "先发一条普通消息" };
  const questionMsg: Message = { ...message, id: "u-question", sender_id: "local-user", source_kind: "local_user_chat", sequence: 2, content: "确认是否发布" };
  const afterMsg: Message = { ...message, id: "u-after", sender_id: "local-user", source_kind: "local_user_chat", sequence: 3, content: "再补充一条普通消息" };
  const groupedAfterMsg: Message = { ...message, id: "u-after-grouped", sender_id: "local-user", source_kind: "local_user_chat", sequence: 4, content: "继续补充" };
  const receiptMsg: Message = { ...message, id: "u-receipt", sender_id: "local-user", source_kind: "local_user_policy", sequence: 5, content: "同意方案 A" };
  const receiptDecision: Decision = {
    ...scope, id: "d-receipt", version: 1, source_message_id: receiptMsg.id, author_member_id: member.id,
    owner_member_id: member.id, kind: "decision", relay: "origin_channel", status: "answered",
    question: { text: "选择发布方案？" },
    answer_text: "同意方案 A",
    answered_at: scope.created_at,
  };
  const inlineDecision: Decision = {
    ...scope, id: "d-inline", version: 1, source_message_id: questionMsg.id, author_member_id: member.id,
    owner_member_id: member.id, kind: "decision", relay: "origin_channel", status: "open",
    question: { text: "确认是否发布？" },
  };
  vi.stubGlobal("fetch", vi.fn(async (path: string) => path.endsWith("/policy") ? Response.json({}) :
    page(receiptMsg, groupedAfterMsg, afterMsg, questionMsg, beforeMsg)));
  render(<Chat {...chat([member]).props}
    answersByMessage={new Map([[receiptMsg.id, receiptDecision]])}
    decisionsByMessage={new Map([[questionMsg.id, inlineDecision]])}
    onAnswer={vi.fn()} />);
  const [beforeRow, questionRow, afterRow, groupedAfterRow, receiptRow] = await screen.findAllByRole("article");

  expect(beforeRow).toHaveAttribute("data-outgoing", "true");
  expect(beforeRow).toHaveAttribute("data-grouped", "false");

  for (const row of [questionRow, receiptRow]) {
    expect(row).toHaveAttribute("data-outgoing", "false");
    expect(row).toHaveAttribute("data-grouped", "false");
    const avatar = row.querySelector("header .avatar-art");
    expect(avatar).toHaveAttribute("width", "32");
    expect(avatar).toHaveAttribute("height", "32");
    expect(row.querySelector(".message-rail")).toBeNull();
    expect(row.querySelector("header")).toHaveTextContent("你");
    expect(row.querySelector("header strong")).not.toHaveAttribute("data-member-tint");
  }

  expect(afterRow).toHaveAttribute("data-outgoing", "true");
  expect(afterRow).toHaveAttribute("data-grouped", "false");
  expect(afterRow.querySelector(".avatar-art, .member-avatar")).toBeNull();
  expect(afterRow.querySelector(".message-rail")).toBeNull();
  expect(afterRow.querySelector("header")).toBeNull();

  expect(groupedAfterRow).toHaveAttribute("data-outgoing", "true");
  expect(groupedAfterRow).toHaveAttribute("data-grouped", "true");
});

it("Bot 作者重入后区分新旧成员，连续消息、引用、按钮和英文读屏不复述私有角色", async () => {
  const bot = { id: "files", name: "文件检索员", avatar: { shape: "star", tint: "blue" } };
  const active = { ...member, id: "new-member", name: bot.name, bot_id: bot.id, role: "私有角色" };
  const former = { ...active, id: "old-member", status: "left" as const };
  const members = [active, former];
  const first = { ...message, sender_id: former.id };
  const second = { ...first, id: "second", sequence: 2, content: "已经确认" };
  const reply = { ...message, id: "reply", sequence: 3, sender_id: active.id, content: "我来记录",
    reply_to_message_id: first.id, quote_excerpt: first.content };
  const frozen = { ...first, id: "frozen", sequence: 4, inherited_author: "旧分支作者" };
  vi.stubGlobal("fetch", vi.fn(async () => page(frozen, reply, second, first)));
  const open = vi.fn();
  const view = () => <MemberIdentities members={members}><BotLinks members={members} bots={[bot]} onOpen={open}>
    <Chat {...chat(members).props} botGroup />
  </BotLinks></MemberIdentities>;
  const mounted = render(view());
  const [old, grouped, current, inherited] = await screen.findAllByRole("article");
  expect(old.querySelector(".message-author")?.textContent).toBe("文件检索员（已退出）");
  expect(current.querySelector(".message-author")?.textContent).toBe(bot.name);
  expect(grouped).toHaveAttribute("data-grouped", "true");
  expect(grouped.querySelector(".sr-only")).toHaveTextContent("文件检索员（已退出） 成员 old-member");
  expect(inherited.querySelector(".message-author")).toHaveTextContent("旧分支作者");
  expect(inherited.querySelector(".message-heading button")).toBeNull();
  const quote = within(current).getByRole("button", { name: first.content });
  expect(quote).toHaveAccessibleDescription("跳转到文件检索员（已退出）的原消息");
  expect(quote).toHaveTextContent("@文件检索员（已退出）");
  for (const [row, record, name] of [[old, former, "文件检索员（已退出）"], [current, active, bot.name]] as const) {
    const link = within(row).getByRole("button", { name: "查看 Bot " + name });
    const avatar = within(row).getByRole("button", { name: "成员头像 " + name });
    expect(link).toHaveAccessibleDescription("成员 " + record.id);
    expect(avatar).toHaveAccessibleDescription("成员 " + record.id);
    expect(avatar).toHaveProperty("disabled", record.status === "left");
    fireEvent.click(link);
  }
  expect(open.mock.calls).toEqual([[bot.id], [bot.id]]);
  for (const row of [old, grouped, current, inherited]) expect(row.innerHTML).not.toContain("私有角色");
  try {
    await act(async () => { await setLocale("en-US"); });
    mounted.rerender(view());
    expect(within(old).getByRole("button", { name: "View Bot 文件检索员 (left)" })).toHaveAccessibleDescription("Member old-member");
    expect(grouped.querySelector(".sr-only")).toHaveTextContent("文件检索员 (left) Member old-member");
    expect(within(current).getByRole("button", { name: "Member avatar for 文件检索员" })).toHaveAccessibleDescription("Member new-member");
    for (const row of [old, grouped, current]) expect(row.innerHTML).not.toContain("私有角色");
  } finally {
    await act(async () => { await setLocale("zh-CN"); });
  }
});

it("Bot 作者按原 ID 消歧，避开已占用的短号、完整编号和曾用名，名单重排不改点击目标", async () => {
  const entries = [
    ["first-1abcdef", "林青", "林青 1abcdef", "旧主管"], ["second-2abcdef", "林青", "林青 2abcdef", "林青"],
    ["third", "林青 abcdef", "林青 abcdef", "林青 abcdef"], ["code", "林青", "林青 · code", "林青"],
    ["fourth", "林青 code", "林青 code", "林青 code"],
  ];
  const members = entries.map(([id, name]) => ({ ...member, id, name, role: "内部配置", bot_id: "bot-" + id }));
  const bots = members.map((item, i) => ({ id: item.bot_id, name: entries[i][3], avatar: { shape: "star", tint: "blue" } }));
  const messages = members.map((item, i) => ({ ...message, id: "message-" + i, sender_id: item.id, sequence: i + 1 }));
  vi.stubGlobal("fetch", vi.fn(async () => page(...messages.slice().reverse())));
  const open = vi.fn();
  const view = (list: Member[]) => <MemberIdentities members={list}><BotLinks members={list} bots={bots} onOpen={open}>
    {chat(list)}
  </BotLinks></MemberIdentities>;
  const mounted = render(view(members));
  const rows = await screen.findAllByRole("article");
  for (const list of [members, members.slice().reverse()]) {
    mounted.rerender(view(list));
    expect(rows.map(row => row.querySelector(".message-author")?.textContent)).toEqual(entries.map(entry => entry[2]));
    rows.forEach((row, i) => {
      const [id, name, visible, current] = entries[i];
      const link = within(row).getByRole("button", { name: "查看 Bot " + (name === current ? visible : visible + "（" + current + "）") });
      expect(link).toHaveAccessibleDescription("成员 " + id);
      expect(row.innerHTML).not.toContain("内部配置");
      fireEvent.click(link);
    });
  }
  expect(open.mock.calls).toEqual([...bots, ...bots].map(item => [item.id]));
});

it("Bot 作者缺少工作区目录时沿用本频道资料和原收件 ID，头像与快捷菜单不带角色", async () => {
  const author = { ...member, id: whale.id, bot_id: "missing", role: "内部配置" };
  const writes = captureMessage();
  const members = [author];
  render(<MemberIdentities members={members}><BotLinks members={members} onOpen={vi.fn()}>{chat(members)}</BotLinks></MemberIdentities>);
  const row = await screen.findByRole("article");
  const link = within(row).getByRole("button", { name: "查看成员 林青" });
  expect(link).toHaveAccessibleDescription("成员 whale");
  fireEvent.click(link);
  const menu = screen.getByRole("menu", { name: "林青" });
  fireEvent.keyDown(menu, { key: "Escape" });
  expect(link).toHaveFocus();
  const avatar = within(row).getByRole("button", { name: "成员头像 林青" });
  fireEvent.contextMenu(avatar);
  const actions = screen.getByRole("menu", { name: "林青 快捷操作" });
  fireEvent.click(within(actions).getByRole("menuitem", { name: "提及" }));
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "请核对" } });
  await readyToSend();
  fireEvent.keyDown(input, { key: "Enter" });
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0].body).toEqual({ content: "请核对", recipient_member_ids: [author.id] });
});

it("同名同职责且短标识相撞时，姓名、头像和通知均指向各自的身份", async () => {
  const creator = { ...member, id: "creator-suffix", role: "开发" };
  const created = { ...member, id: "created-suffix", role: "开发", creator_id: creator.id };
  const members = [creator, created];
  const content = "林青创建了临时成员「林青」（角色：开发），已加入频道";
  const notice: Message = { ...message, id: "n1", sender_id: created.id, source_kind: "platform", sequence: 1, content };
  const post = { ...message, sender_id: created.id, sequence: 2 };
  vi.stubGlobal("fetch", vi.fn(async (path: string) => path.endsWith("/policy") ? Response.json({}) :
    page({ ...post, id: "m2", sequence: 3, content: "继续核对" }, post, notice)));
  const view = (list: Member[]) => <MemberIdentities members={list}>{chat(list)}</MemberIdentities>;
  const mounted = render(view(members));
  const [line, first, grouped] = await screen.findAllByRole("article");
  expect(line).toHaveTextContent("林青创建了临时成员「林青」，已加入频道");
  expect(line).not.toHaveTextContent("角色：");
  expect(within(line).getAllByRole("button", { name: /查看成员/ })).toHaveLength(2);
  const noticeNames = line.querySelectorAll("strong");
  expect(noticeNames).toHaveLength(2);
  for (const [index, node] of noticeNames.entries()) {
    const identity = index ? "created-suffix" : "creator-suffix";
    const link = node.closest("button")!;
    expect(link).toHaveAccessibleName("查看成员 林青 " + identity);
    expect(link.querySelector("svg")).not.toBeNull();
    fireEvent.click(link);
    const profile = screen.getByRole("menu", { name: "林青 " + identity + " 开发" });
    fireEvent.keyDown(profile, { key: "Escape" });
    expect(node).not.toHaveAttribute("title");
    expect(node).not.toHaveAttribute("data-tip");
  }
  const senderName = first.querySelector("header .shared-sender strong");
  expect(senderName).toHaveTextContent("林青 开发 created-suffix");
  expect(senderName?.closest("button")).toHaveAccessibleName("查看成员 林青 created-suffix");
  expect(senderName).not.toHaveAttribute("title");
  expect(senderName).not.toHaveAttribute("data-tip");
  const avatar = within(first).getByRole("button", { name: "成员头像 林青 created-suffix 开发" });
  expect(avatar).toBeEnabled();
  expect(grouped.querySelector(".sr-only")).toHaveTextContent("林青 开发 created-suffix");
  expect(grouped.querySelector(".member-avatar")).toBeNull();
  fireEvent.keyDown(avatar, { key: "ArrowDown" });
  const menu = screen.getByRole("menu", { name: "林青 created-suffix 开发" });
  expect(menu).toHaveTextContent("林青 created-suffix");
  fireEvent.keyDown(menu, { key: "Escape" });
  expect(avatar).toHaveFocus();
  mounted.rerender(view([{ ...created, status: "left" }, creator]));
  expect(within(first).getByRole("button", { name: /成员头像/ })).toBeDisabled();
  fireEvent.click(within(first).getByRole("button", { name: /查看成员/ }));
  const retired = screen.getByRole("menu", { name: /林青 .*开发/ });
  expect(retired).toHaveTextContent("已退出");
  expect(within(retired).queryByRole("menuitem", { name: /收件人/ })).toBeNull();
  expect(within(line).getAllByRole("button", { name: /查看成员/ })).toHaveLength(2);
  expect(line).toHaveTextContent("林青创建了临时成员「林青」，已加入频道");
});

it("重新入群后只有当前成员通知能插入提及，历史发言人仍打开原 Bot 资料", async () => {
  const bot = { id: "review", name: "林青", avatar: { shape: "star", tint: "blue" } };
  const previous = { ...member, bot_id: bot.id, status: "left" as const };
  const current = { ...member, id: "new", bot_id: bot.id };
  const left: Message = { ...message, source_kind: "platform", id: "m2", sequence: 2, content: "林青 退出了群聊" };
  const joined = { ...left, sender_id: current.id, id: "m3", sequence: 3, content: "林青 加入了群聊" };
  vi.stubGlobal("fetch", vi.fn(async (url: string) => url.endsWith("/policy") ? Response.json({}) : page(joined, left, message)));
  const onOpen = vi.fn();
  render(<Chat {...chat([previous, current]).props} botGroup botLinks={{ bots: [bot], onOpen }} />);
  const [oldLink, newLink] = await screen.findAllByRole("button", { name: "提及 林青" });
  const input = screen.getByRole("textbox", { name: "消息" });
  expect(oldLink).toHaveAttribute("aria-disabled", "true");
  fireEvent.click(oldLink);
  expect(input).toHaveValue("");
  fireEvent.click(newLink);
  expect(input).toHaveValue("@林青 ");
  expect(onOpen).not.toHaveBeenCalled();
  try {
    await act(async () => { await setLocale("en-US"); });
    expect(screen.getAllByRole("button", { name: "Mention 林青" })[0]).toHaveAttribute("aria-disabled", "true");
    fireEvent.click(screen.getByRole("button", { name: "View Bot 林青 (left)" }));
    expect(onOpen).toHaveBeenCalledExactlyOnceWith(bot.id);
  } finally {
    await act(async () => { await setLocale("zh-CN", false); });
  }
});

it.each(["加入了群聊", "退出了群聊"])("同名 Bot %s时从通知打开事件所指的 Bot", async action => {
  const open = vi.fn();
  const bots = ["one", "two"].map(id => ({ id, name: "林青", avatar: { shape: "star", tint: "blue" } }));
  const members = bots.map(bot => ({ ...member, id: "member-" + bot.id, bot_id: bot.id }));
  const notice: Message = { ...message, source_kind: "platform", sender_id: members[1].id, content: "林青 " + action };
  vi.stubGlobal("fetch", vi.fn(async (path: string) => path.endsWith("/policy") ? Response.json({}) : page(notice)));
  render(<BotLinks bots={bots} members={members} onOpen={open}>{chat(members)}</BotLinks>);
  const row = await screen.findByRole("article");
  expect(row).toHaveTextContent(action);
  const button = within(row).getByRole("button", { name: "查看 Bot 林青 member-two" });
  expect(button.querySelector("svg")).not.toBeNull();
  fireEvent.click(button);
  expect(open).toHaveBeenCalledExactlyOnceWith("two");
});

it("成员改名后，入群通知保留原文且仍打开原来的 Bot", async () => {
  const open = vi.fn();
  const avatar = { shape: "star", tint: "blue" };
  const bots = [{ id: "original", name: "小云", avatar }, { id: "another", name: "小圆", avatar }];
  const members = bots.map(bot => ({ ...member, id: "member-" + bot.id, bot_id: bot.id, name: bot.name }));
  const notice: Message = { ...message, source_kind: "platform", sender_id: members[0].id, content: "小圆 加入了群聊" };
  vi.stubGlobal("fetch", vi.fn(async (path: string) => path.endsWith("/policy") ? Response.json({}) : page(notice)));
  render(<BotLinks bots={bots} members={members} onOpen={open}>{chat(members)}</BotLinks>);
  const row = await screen.findByRole("article");
  expect(row).toHaveTextContent(notice.content);
  fireEvent.click(within(row).getByRole("button", { name: "查看 Bot 小圆（小云）" }));
  expect(open).toHaveBeenCalledExactlyOnceWith("original");
});

it("临时成员与创建者改名后，历史通知保留旧名并按两个原始 ID 打开", async () => {
  const open = vi.fn();
  const avatar = { shape: "star", tint: "blue" };
  const bots = ["新主管", "新审核", "旧主管", "旧审核"].map((name, i) => ({ id: String(i), name, avatar }));
  const members = bots.slice(0, 2).map(bot => ({ ...member, name: bot.name, id: "m" + bot.id, bot_id: bot.id,
    creator_id: bot.id === "1" ? "m0" : undefined, role: "核对资料" }));
  const notice: Message = { ...message, source_kind: "platform", sender_id: "m1",
    content: "旧主管创建了临时成员「旧审核」（角色：核对资料），已加入频道" };
  vi.stubGlobal("fetch", vi.fn(async (path: string) => path.endsWith("/policy") ? Response.json({}) : page(notice)));
  render(<BotLinks bots={bots} members={members} onOpen={open}>{chat(members)}</BotLinks>);
  const row = await screen.findByRole("article");
  expect(row.querySelector(".member-notice-text")).toHaveTextContent("旧主管创建了临时成员「旧审核」，已加入频道");
  fireEvent.click(within(row).getByRole("button", { name: "查看 Bot 旧主管（新主管）" }));
  fireEvent.click(within(row).getByRole("button", { name: "查看 Bot 旧审核（新审核）" }));
  expect(open.mock.calls).toEqual([["0"], ["1"]]);
});

it("增员系统消息省略角色详情，不吞掉历史附言，不把子区成员写成加入频道", async () => {
  const role = "核对计划。".repeat(10);
  const created = { ...member, role, task_id: "task-1" };
  const content = "原创建人创建了临时成员「林青」（角色：" + role + "）";
  const notice: Message = { ...message, source_kind: "platform", content };
  vi.stubGlobal("fetch", vi.fn(async () => page({ ...notice, id: "other", sequence: 2, content: content + "，等待复核" }, notice)));
  render(chat([created]));
  const [first, second] = await screen.findAllByRole("article");
  expect(first).not.toHaveTextContent("已加入频道");
  expect(within(first).queryByText("完整角色")).toBeNull();
  expect(first.querySelector("details.notice-details")).toBeNull();
  expect(within(first).queryByText(role)).toBeNull();
  expect(first.querySelector(".member-notice-text")).toHaveTextContent("原创建人创建了临时成员「林青」");
  expect(second).toHaveTextContent(content + "，等待复核");
  expect(within(second).queryByText("完整角色")).toBeNull();
});

it("创建成员系统消息保持单行、省略完整角色折叠和行内时间", async () => {
  const admin: Member = { ...member, id: "admin", name: "频道管理员" };
  const longRole = "输出玩法规则、难度曲线、界面流程和视觉风格方案，供开发落地并持续跟进验收反馈。";
  const designer: Member = {
    ...member, id: "designer", name: "游戏策划与视觉", role: longRole,
    lifecycle: "temporary", creator_id: admin.id, join_kind: "create",
  };
  const adminNotice: Message = {
    ...message, id: "n1", sender_id: admin.id, source_kind: "platform", sequence: 1,
    content: "已创建管理员 Bot「频道管理员」，已加入频道",
  };
  const createNotice: Message = {
    ...message, id: "n2", sender_id: designer.id, source_kind: "platform", sequence: 2,
    content: `频道管理员创建了临时成员「游戏策划与视觉」（角色：${longRole}），已加入频道`,
  };
  vi.stubGlobal("fetch", vi.fn(async () => page(createNotice, adminNotice)));
  render(chat([admin, designer]));
  const [first, second] = await screen.findAllByRole("article");

  for (const [row, expectedText] of [
    [first, "新建的管理员「频道管理员」已加入频道"],
    [second, "频道管理员创建了临时成员「游戏策划与视觉」，已加入频道"],
  ] as const) {
    expect(row).toHaveClass("member-notice");
    expect(row.querySelector("details")).toBeNull();
    expect(within(row).queryByText("完整角色")).toBeNull();
    const body = row.querySelector(".message-body")!;
    expect(body.querySelector(".member-notice-text")).toHaveTextContent(expectedText);
    expect(body.querySelector("time")).toBeNull();
    expect(row).toHaveAccessibleDescription(/^发送于 /);
  }

  const css = readFileSync(resolve(import.meta.dirname, "chat.css"), "utf8");
  const rule = (selector: string) => {
    const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    const match = css.match(new RegExp(`^${escaped}\\s*\\{([^}]*)\\}`, "m"));
    expect(match, `missing rule ${selector}`).not.toBeNull();
    return match![1];
  };
  expect(rule(".message.member-notice > .message-body")).toContain("display: flex;");
  expect(rule(".member-notice-text")).toContain("white-space: nowrap;");
  expect(rule(".member-notice-text")).toContain("text-overflow: ellipsis;");
  expect(rule(".message.member-notice > .message-body > time")).toContain("margin-inline-start: auto;");
  expect(css).toContain(".message.member-notice:hover > .message-body > time");
  expect(css).not.toMatch(/:has\([^)]*:has\(/);
});

it("增员通知显示创建人和新成员的资料入口并省略角色说明", async () => {
  const admin: Member = { ...member, id: "admin", name: "王五" };
  const temp: Member = { ...member, id: "temp", name: "数据工程师", role: "数据工程师", lifecycle: "temporary", creator_id: "admin", join_kind: "create" };
  const content = "王五创建了临时成员「数据工程师」（角色：数据工程师），已加入频道";
  const expected = "王五创建了临时成员「数据工程师」，已加入频道";
  const notice: Message = { ...message, id: "n1", sender_id: temp.id, source_kind: "platform", sequence: 1, content };
  vi.stubGlobal("fetch", vi.fn(async (path: string) => path.endsWith("/policy") ? Response.json({}) : page(notice)));
  const view = render(chat([admin, temp]));
  const row = await screen.findByRole("article");
  expect(row).toHaveClass("message", "member-notice");
  expect(row).toHaveTextContent(expected);
  expect(row).not.toHaveTextContent("角色：");
  expect(row.querySelector(".message-body")?.textContent?.startsWith(expected)).toBe(true);
  expect(within(row).getAllByRole("button", { name: /查看成员/ })).toHaveLength(2);
  const names = [...row.querySelectorAll("strong")];
  expect(names.map(node => node.textContent)).toEqual(["王五", "数据工程师"]);
  for (const node of names) {
    expect(node.closest("button")).toHaveAccessibleName("查看成员 " + node.textContent);
    expect(node).not.toHaveAttribute("title");
    expect(node).not.toHaveAttribute("data-tip");
    fireEvent.click(node);
    const profile = screen.getByRole("menu");
    expect(profile).toHaveTextContent(node.textContent!);
    fireEvent.keyDown(profile, { key: "Escape" });
  }

  view.rerender(chat([admin, { ...temp, status: "left" }]));
  expect(within(row).getAllByRole("button", { name: /查看成员/ })).toHaveLength(2);
  expect(row).toHaveTextContent(expected);

  view.rerender(chat([admin, { ...temp, creator_id: undefined }]));
  expect(within(row).getByRole("button", { name: /查看成员/ })).toHaveTextContent("数据工程师");
  expect([...row.querySelectorAll("strong")].map(node => node.textContent)).toEqual(["数据工程师"]);
  expect(row).toHaveTextContent(expected);
});

it("流式回复和实时进度可从姓名打开资料卡，头像仍可提及", async () => {
  const onMention = vi.fn();
  const work = {
    revision: 0, readOnly: false, onMention, onQuestion: vi.fn(),
    onTask: vi.fn(), onRun: vi.fn(), onHistory: vi.fn(), onUsage: vi.fn(),
  };
  const frame = {
    ...scope, turn_id: "t1", member_id: member.id, sequence: 1, replace: true,
    state: "running", phase: "responding", text: "正在整理结论",
  };
  const live = applyLiveActivity(new Map(), JSON.stringify(frame), "p1", "c1", undefined, Date.parse(scope.created_at));
  vi.stubGlobal("fetch", vi.fn(async (path: string) => path.endsWith("/policy") ? Response.json({}) : page()));
  render(<MemberWork value={work}>
    <Chat {...chat([member]).props} activity={live} activityFresh />
  </MemberWork>);
  await screen.findByText("正在整理结论");

  expect(screen.getAllByRole("button", { name: "查看成员 林青" })).toHaveLength(2);

  const liveRun = screen.getByText("正在整理结论").closest("article")!;
  const liveRunName = liveRun.querySelector("header strong");
  expect(liveRunName).toHaveTextContent("林青");
  expect(liveRunName?.closest("button")).toHaveAccessibleName("查看成员 林青");
  expect(liveRunName).not.toHaveAttribute("title");
  expect(liveRunName).not.toHaveAttribute("data-tip");

  const progress = screen.getByRole("region", { name: "回复进度" });
  const progressName = progress.querySelector(".live-progress strong");
  expect(progressName).toHaveTextContent("林青");
  expect(progressName?.closest("button")).toHaveAccessibleName("查看成员 林青");
  expect(progressName).not.toHaveAttribute("title");
  expect(progressName).not.toHaveAttribute("data-tip");

  const avatars = screen.getAllByRole("button", { name: "成员头像 林青" });
  expect(avatars).toHaveLength(2);
  fireEvent.click(avatars[0]);
  expect(screen.getByRole("menu", { name: "林青" })).toBeVisible();
  fireEvent.contextMenu(avatars[1], { clientX: 20, clientY: 30 });
  const quickMenu = screen.getByRole("menu", { name: "林青 快捷操作" });
  fireEvent.click(within(quickMenu).getByRole("menuitem", { name: "提及" }));
  expect(onMention).toHaveBeenCalledExactlyOnceWith(member.id);
});

it.each(["先终态", "先正文"])("%s时保留流式答复直至正式消息，失败工具跟随该轮，后续发言继续归组", async order => {
  const frame = { ...scope, turn_id: "t1", member_id: member.id, sequence: 1, replace: true, state: "running",
    text: "已核查最新版本", tools: [{ index: 1, kind: "command", name: "执行检查", state: "failed" }] };
  const live = applyLiveActivity(new Map(), JSON.stringify(frame), "p1", "c1", undefined, Date.parse(scope.created_at));
  const closed = applyLiveActivity(live, JSON.stringify({ ...frame, sequence: 2, closed: true, state: "succeeded" }), "p1", "c1");
  const original = { ...message, sender_id: "user", source_kind: "local_user_chat" as const };
  const answer = { ...message, id: "final", sequence: 2, content: frame.text + "，命令未成功。" };
  const next = { ...message, id: "more", sequence: 3, content: "可检查输入再重试。" };
  const sameName = { ...member, id: "b", role: "测试" };
  let finish!: (value: Response) => void;
  const pending = new Promise<Response>(resolve => { finish = resolve; });
  vi.stubGlobal("fetch", vi.fn(async (path: string) => {
    if (path.endsWith("/agent-runs/t1")) return pending;
    return path.includes("after_sequence") ? page(answer, next) : page(original);
  }));
  const show = (activity: typeof live, revision = 0) => <Chat {...chat([{ ...member, role: "开发" }, sameName]).props}
    activity={activity} activityFresh messageRevision={revision} administratorId={member.id} />;
  const view = render(show(live));
  await screen.findByText(original.content);
  expect(screen.getByText(frame.text)).toBeVisible();
  expect(screen.queryByText("管理员")).toBeNull();
  expect(screen.getByRole("img", { name: "管理员" })).toBeVisible();
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "保留草稿" } });
  if (order === "先终态") {
    view.rerender(show(closed));
    expect(screen.getByText(frame.text)).toBeVisible();
    const stream = screen.getByText(frame.text).closest("article")!;
    const avatar = within(stream).getByRole("button", { name: "查看成员 林青" });
    expect(avatar).toHaveTextContent(/^林青 开发$/);
    expect(avatar.querySelector("svg")).toBeVisible();
    fireEvent.click(avatar);
    const menu = screen.getByRole("menu", { name: "林青 开发" });
    fireEvent.keyDown(menu, { key: "Escape" });
    expect(avatar).toHaveFocus();
    expect(screen.queryByRole("group", { name: "工具进度" })).toBeNull();
    expect(screen.queryByRole("button", { name: "停止运行" })).toBeNull();
    view.rerender(show(closed, 1));
  } else {
    view.rerender(show(live, 1));
  }
  await waitFor(() => expect(vi.mocked(fetch).mock.calls.some(([url]) => String(url).endsWith("/agent-runs/t1"))).toBe(true));
  expect(screen.getAllByText(/已核查最新版本/)).toHaveLength(1);
  await act(async () => finish(Response.json({ ...scope, id: "t1", member_id: member.id, state: "succeeded", reply_message_id: answer.id })));
  await screen.findByText(answer.content);
  view.rerender(show(closed, 1));
  const published = screen.getByText(answer.content).closest("article")!;
  expect(within(published).getByRole("button", { name: /查看追踪.*1 个失败/ })).toBeVisible();
  expect(published).toHaveTextContent("林青 开发");
  expect(screen.getAllByText(/已核查最新版本/)).toHaveLength(1);
  expect(screen.getAllByText("1 个失败")).toHaveLength(1);
  expect(screen.getByText(next.content).closest("article")).toHaveAttribute("data-grouped", "true");
  expect(screen.queryByText("本轮运行结束")).toBeNull();
  expect(screen.getAllByRole("article")).toHaveLength(3);
  expect(input).toHaveValue("保留草稿");
});

it("缺少当前页的引用仍按原 ID 读取作者，界面保留短摘并可定位", async () => {
  const reply = { ...message, id: "m2", sequence: 51, sender_id: "b", content: "已复核",
    reply_to_message_id: "m1", quoted_source_kind: "member" as const, quote_excerpt: "请确认版本" };
  const read = vi.fn().mockResolvedValueOnce(page(reply)).mockResolvedValueOnce(page(message)).mockResolvedValueOnce(page(message));
  vi.stubGlobal("fetch", read);
  openChat();
  const quote = await screen.findByRole("button", { name: "请确认版本" });
  expect(await within(quote).findByText("@林青")).toBeVisible();
  expect(read.mock.calls[1][0]).toBe("/api/v1/projects/p1/channels/c1/history?message_id=m1");
  fireEvent.click(quote);
  await waitFor(() => expect(document.querySelector('[data-located="true"]')).toHaveTextContent("请确认版本"));
  const row = document.querySelector('[data-located="true"]')!;
  fireEvent.click(row);
  expect(row).toHaveAttribute("data-located", "true");
  fireEvent.click(document.body);
  expect(row).toHaveAttribute("data-located", "false");
});

it("阅读旧消息时新发言跨过未读分隔，回到底部后才继续归组", async () => {
  vi.spyOn(document, "hasFocus").mockReturnValue(true);
  const second = { ...message, id: "m2", sequence: 2, content: "已确认版本" };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(page(message)).mockResolvedValueOnce(page(second)));
  const view = openChat();
  const row = await screen.findByRole("article");
  const history = screen.getByRole("region", { name: "消息时间线" });
  Object.defineProperties(history, { scrollHeight: { value: 1000 }, clientHeight: { value: 200 } });
  row.getBoundingClientRect = () => new DOMRect(0, 150 - history.scrollTop, 400, 100);
  history.scrollTop = 180;
  fireEvent.scroll(history);
  const onRead = vi.fn();
  const inbox = { ...scope, project_name: "测试", channel_name: "导出", unread: 1, mentions: 0, through_message_id: second.id };
  view.rerender(<Chat {...chat([member]).props} messageRevision={1} inbox={inbox} onRead={onRead} />);
  expect(await screen.findByRole("separator", { name: "以下为新消息" })).toBeVisible();
  expect(screen.getByText(second.content).closest("article")).toHaveAttribute("data-grouped", "false");
  expect(history.scrollTop).toBe(180);
  expect(onRead).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "回到最新消息" }));
  expect(onRead).toHaveBeenCalledWith(inbox);
  expect(screen.queryByRole("separator", { name: "以下为新消息" })).toBeNull();
  expect(screen.getByText(second.content).closest("article")).toHaveAttribute("data-grouped", "true");
});

it("输入区保留多附件和待重试文件，换行和上传失败时均不误发", async () => {
  const path = "/api/v1/projects/p1/channels/c1";
  const attachments = ["甲.csv", "乙.csv"].map((file, index) => ({
    id: `a${index}`, markdown: `[${file}](${path}/attachments/a${index}/content)`,
  }));
  localStorage.setItem("aw:v1:draft:" + path, JSON.stringify({ content: "保留\n换行", recipients: [], attachments }));
  const upload = { file: new File(["失败"], "未完成.txt"), error: "暂时无法上传", path, key: "upload" };
  const retry = vi.fn();
  const fetch = vi.fn().mockResolvedValueOnce(page());
  vi.stubGlobal("fetch", fetch);
  render(<Chat {...chat([member]).props} uploads={[upload]} onRetryUpload={retry} />);
  const input = screen.getByRole("textbox", { name: "消息" });
  await screen.findByText("暂无历史消息");
  expect(input).toHaveValue("保留\n换行");
  expect(fireEvent.keyDown(input, { key: "Enter", shiftKey: true })).toBe(true);
  expect(screen.getByRole("button", { name: "发送" })).toBeDisabled();
  fireEvent.keyDown(input, { key: "Enter" });
  expect(fetch).toHaveBeenCalledTimes(1);
  fireEvent.click(screen.getByRole("button", { name: "重试上传" }));
  expect(retry).toHaveBeenCalledExactlyOnceWith(upload);
  expect(screen.getAllByRole("button", { name: /^移除附件 .+\.csv$/ })).toHaveLength(2);
  expect(screen.getByRole("button", { name: "移除此项 未完成.txt" })).toBeVisible();
  expect(screen.getByRole("alert")).toHaveTextContent("暂时无法上传 暂不能发新消息");
  fireEvent.click(screen.getByRole("button", { name: "移除附件 甲.csv" }));
  expect(input).toHaveFocus();
  expect(screen.queryByText("甲.csv")).toBeNull();
  expect(screen.getByText("乙.csv")).toBeVisible();
  expect(input).toHaveValue("保留\n换行");
  fireEvent.change(input, { target: { value: "" } });
  expect(input).toHaveAttribute("placeholder", "写消息");
});

it("同名成员的同文消息不替代正在回答的人，核对失败时保留正文并可重查原轮", async () => {
  const frame = { ...scope, turn_id: "actual", member_id: member.id, sequence: 1, replace: true, state: "running", text: "正在核查" };
  const live = applyLiveActivity(new Map(), JSON.stringify(frame), "p1", "c1", undefined, Date.parse(scope.created_at));
  const end = applyLiveActivity(live, JSON.stringify({ ...frame, sequence: 2, state: "succeeded", closed: true }), "p1", "c1");
  const unrelated = { ...message, sender_id: "b", content: frame.text };
  const answer = { ...message, id: "answer", sequence: 2, content: "导出目标已确认" };
  const record = { ...scope, id: "actual", member_id: member.id, state: "succeeded", reply: answer, reply_message_id: "answer" };
  const fetch = vi.fn().mockResolvedValueOnce(page(unrelated)).mockResolvedValueOnce(Response.json({ ...record, channel_id: "c2" }))
    .mockResolvedValueOnce(Response.json(record));
  vi.stubGlobal("fetch", fetch);
  const base = chat([{ ...member, role: "开发" }, { ...member, id: "b", role: "复核" }]).props;
  const view = render(<Chat {...base} activity={live} activityFresh />);
  await waitFor(() => expect(screen.getAllByText(frame.text)).toHaveLength(2));
  view.rerender(<Chat {...base} activity={end} activityFresh />);
  const retry = await screen.findByRole("button", { name: "重新核对回复" });
  expect(screen.queryByText(answer.content)).toBeNull();
  expect(screen.getAllByText(frame.text)).toHaveLength(2);
  fireEvent.click(retry);
  await screen.findByText(answer.content);
  expect(screen.getAllByText(frame.text)).toHaveLength(1);
  expect(screen.getByText(frame.text).closest("article")).toHaveTextContent("林青 复核");
  expect(screen.getByText(answer.content).closest("article")).toHaveTextContent("林青 开发");
  expect(fetch.mock.calls.slice(1).map(([url]) => url)).toEqual(Array(2).fill("/api/v1/me/agent-runs/actual"));
});

it.each([["aborted", "已停止"], ["failed", "执行失败"], ["unknown", "运行结果待核对"]])("断线错过 %s 终态时按原轮记录收回未发送片段", async (state, label) => {
  const frame = { ...scope, turn_id: "recover", member_id: member.id, sequence: 1, replace: true, state: "running", text: "尚未发出的片段" };
  const live = applyLiveActivity(new Map(), JSON.stringify(frame), "p1", "c1");
  vi.stubGlobal("fetch", vi.fn(async (url: string) => url.endsWith("/agent-runs/recover")
    ? Response.json({ ...scope, id: "recover", member_id: member.id, state }) : page()));
  const base = chat([member]).props;
  const view = render(<Chat {...base} activity={live} activityFresh />);
  await screen.findByText(frame.text);
  view.rerender(<Chat {...base} activity={live} activityFresh={false} />);
  expect(screen.getByRole("button", { name: "停止运行" })).toBeDisabled();
  view.rerender(<Chat {...base} activity={new Map()} activityFresh />);
  await screen.findByText(label);
  expect(screen.queryByText(frame.text)).toBeNull();
  if (state === "failed") expect(screen.getByText("请先检查已有结果和文件，再决定是否重试。")).toBeVisible();
  expect(screen.queryByText("重新核对回复")).toBeNull();
  expect(screen.queryByRole("button", { name: "停止运行" })).toBeNull();
});

it("工具失败且无正文的成功轮重连，通过运行记录将失败附到确实发出的消息", async () => {
  const frame = { ...scope, turn_id: "fallback", member_id: member.id, sequence: 1, replace: true, state: "running",
    tools: [{ index: 1, kind: "tool", state: "failed", name: "联系队友" }] };
  const live = applyLiveActivity(new Map(), JSON.stringify(frame), "p1", "c1");
  const sent = { ...message, content: "暂未联系到队友" };
  vi.stubGlobal("fetch", vi.fn(async (url: string) => url.endsWith("/agent-runs/fallback")
    ? Response.json({ ...scope, id: "fallback", member_id: member.id, state: "succeeded", messages: [sent] }) : page(sent)));
  const base = chat([member]).props;
  const view = render(<Chat {...base} activity={live} activityFresh />);
  await screen.findByText(sent.content);
  view.rerender(<Chat {...base} activity={live} activityFresh={false} />);
  view.rerender(<Chat {...base} activity={new Map()} activityFresh />);
  await waitFor(() => expect(screen.getByText(sent.content).closest("article")).toHaveTextContent("1 个失败"));
  expect(screen.getAllByRole("article")).toHaveLength(1);
  expect(screen.getAllByText("1 个失败")).toHaveLength(1);
});

it("同一成员同时聊天和执行时，按轮次核实同一前缀的答复", async () => {
  const frame = { ...scope, turn_id: "chat", member_id: member.id, sequence: 1, replace: true, state: "running", text: "我" };
  const time = Date.parse(scope.created_at);
  const chatRun = applyLiveActivity(new Map(), JSON.stringify(frame), "p1", "c1", undefined, time);
  const both = applyLiveActivity(chatRun, JSON.stringify({ ...frame, turn_id: "task", attempt_id: "task-1" }), "p1", "c1", undefined, time);
  const answer = { ...message, content: "我来做", id: "final" };
  vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    if (url.endsWith("/agent-runs/chat")) return Response.json({ ...scope, id: "chat", member_id: member.id, state: "running" });
    if (url.endsWith("/agent-runs/task")) return Response.json({ ...scope, id: "task", member_id: member.id, state: "succeeded", reply_message_id: answer.id });
    return page(answer);
  }));
  render(<Chat {...chat([member]).props} activity={both} activityFresh />);
  await screen.findByText(answer.content);
  await waitFor(() => expect(screen.getAllByText("我", { exact: true })).toHaveLength(1));
  expect(screen.getByText("我", { exact: true }).closest("article")).toHaveAttribute("data-turn", "chat");
  expect(screen.getAllByRole("button", { name: "停止运行" })).toHaveLength(1);
});

it("频道待决列表确认原事项已处理后，原话不再提示等待决定", async () => {
  const source = { ...message, route: { status: "clarification" as const, detail: "等待确认接手人" } };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(page(source)));
  const base = chat([member]).props;
  const view = render(<Chat {...base} />);
  await screen.findByText(/等待确认接手人/);
  view.rerender(<Chat {...base} decisionsByMessage={new Map()} />);
  expect(screen.getByText(source.content)).toBeVisible();
  expect(screen.queryByText(/等待用户决定|等待确认接手人/)).toBeNull();
});

it("仅有工具失败的重放不遮挡其他正式消息，核对未返回时也能阅读", async () => {
  const frame = { ...scope, turn_id: "tool", member_id: member.id, sequence: 1, replace: true, state: "running",
    tools: [{ index: 1, kind: "tool", state: "failed", name: "发送" }] };
  const live = applyLiveActivity(new Map(), JSON.stringify(frame), "p1", "c1", undefined, Date.parse(scope.created_at) - 1000);
  const closed = applyLiveActivity(live, JSON.stringify({ ...frame, sequence: 2, state: "succeeded", closed: true }), "p1", "c1");
  vi.stubGlobal("fetch", vi.fn(async (url: string) => url.endsWith("/agent-runs/tool")
    ? new Promise<Response>(() => {}) : page(message, { ...message, id: "m2", sequence: 2, content: "还有一条" })));
  render(<Chat {...chat([member]).props} activity={closed} activityFresh />);
  await screen.findByText(message.content);
  expect(screen.getByText("还有一条")).toBeVisible();
  expect(screen.getByText("失败")).toBeVisible();
  expect(screen.getAllByRole("button", { name: "回复" })).toHaveLength(2);
});

it("Bot 作者在待核对片段中仍按原成员显示，展开摘要不泄露角色", async () => {
  const owner = { ...member, bot_id: "bot", role: "内部配置" };
  const former = { ...owner, id: "old", status: "left" as const };
  const frame = { ...scope, turn_id: "recheck", member_id: owner.id, sequence: 1, replace: true, state: "running", text: "已核查" };
  const live = applyLiveActivity(new Map(), JSON.stringify(frame), "p1", "c1", undefined, Date.parse(scope.created_at));
  vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    if (url.endsWith("/agent-runs/recheck")) throw new Error("offline");
    return page({ ...message, content: "已核查，完成。" });
  }));
  render(<Chat {...chat([owner, former]).props} activity={live} activityFresh />);
  const header = (await screen.findByText(/待核对片段/)).closest("summary")!;
  expect(header).toHaveTextContent(/^林青 待核对片段$/);
  expect(header).toHaveAccessibleDescription("成员 a");
  expect(header.outerHTML).not.toContain("内部配置");
  fireEvent.click(header);
  expect(screen.getByText(frame.text)).toBeVisible();
  expect(screen.getByRole("button", { name: "重新核对回复" })).toBeEnabled();
});

it("正式消息先到但原轮核对失败时，重合片段可展开，正文只在时间线显示一次", async () => {
  const frame = { ...scope, turn_id: "fallback", member_id: member.id, sequence: 1, replace: true, state: "running", text: "已核查" };
  const live = applyLiveActivity(new Map(), JSON.stringify(frame), "p1", "c1", undefined, Date.parse(scope.created_at));
  const answer = { ...message, content: "已核查，完成。" };
  vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    if (url.endsWith("/agent-runs/fallback")) throw new Error("offline");
    return page(answer);
  }));
  render(<Chat {...chat([member]).props} activity={live} activityFresh />);
  const detail = await screen.findByText("林青 待核对片段");
  const timeline = within(screen.getByRole("region", { name: "消息时间线" }));
  expect(timeline.getAllByText(/已核查/)).toHaveLength(1);
  expect(timeline.getByText(answer.content)).toBeVisible();
  expect(screen.getByText(frame.text)).not.toBeVisible();
  fireEvent.click(detail);
  expect(screen.getByText(frame.text)).toBeVisible();
  expect(screen.getByText("轮次 fallback")).toBeVisible();
  expect(screen.getByRole("button", { name: "重新核对回复" })).toBeEnabled();
});

it("同轮的一个问题仍待答时保留步骤，过期、其他成员和历史问题不算", async () => {
  const steps = { turn_id: "checking", task_id: "task", state: "succeeded" as const, count: 1,
    tools: [{ index: 1, kind: "read" as const, name: "读取列名", state: "succeeded" as const }] };
  const completed = { ...message, reply_steps: steps };
  const question = { ...scope, id: "q1", version: 1, source_message_id: "source", author_turn_id: steps.turn_id,
    author_member_id: member.id, owner_member_id: member.id, kind: "decision" as const, task_id: "task", relay: "task_owner" as const,
    status: "open" as const, question: { text: "要导出哪一列？" } };
  const read = vi.fn().mockResolvedValueOnce(page(completed));
  vi.stubGlobal("fetch", read);
  const show = (...questions: Decision[]) =>
    <Chat {...chat([member]).props} decisionsByMessage={new Map(questions.map(item => [item.source_message_id, item]))} />;
  const view = render(show());
  const progress = await screen.findByLabelText("回复步骤");
  for (const invalid of [
    { status: "answered" as const }, { author_turn_id: "another" }, { channel_id: "another" }, { project_id: "another" },
    { owner_member_id: "another" }, { author_member_id: "another" }, { task_id: "another" }, { kind: "handover" as const },
    { expires_at: "2001-02-03T00:00:00Z" },
  ]) {
    view.rerender(show({ ...question, ...invalid }));
    expect(progress).not.toHaveTextContent("等待回答");
  }
  const other = { ...question, id: "q2", source_message_id: "second", question: { ...question.question, action: "native_reply" as const } };
  view.rerender(show(question, other));
  expect(screen.getByText("读取列名")).not.toBeVisible();
  fireEvent.click(screen.getByText("最近 1 项"));
  expect(await screen.findByText("读取列名")).toBeVisible();
  expect(screen.getByText(/等待回答/)).toBeVisible();
  view.rerender(show(other));
  expect(screen.getByText("读取列名")).toBeVisible();
  view.rerender(show());
  await waitFor(() => expect(screen.queryByText("读取列名")).toBeNull());
  expect(screen.getByText("1 个步骤")).toBeVisible();
  vi.useFakeTimers();
  try {
    view.rerender(show({ ...question, expires_at: new Date(Date.now() + 60000).toISOString() }));
    expect(screen.getByText(/等待回答/)).toBeVisible();
    act(() => { vi.advanceTimersByTime(60001); });
    expect(screen.queryByText(/等待回答/)).toBeNull();
    expect(screen.getByText("1 个步骤")).toBeVisible();
  } finally {
    vi.useRealTimers();
  }
  expect(read).toHaveBeenCalledTimes(1);
});

it("运行结束后才到的待答目录能找到只有问题的步骤，不发起第二次核对", async () => {
  const frame = { ...scope, turn_id: "finished", member_id: member.id, sequence: 1, replace: true, state: "running",
    tools: [{ index: 1, kind: "read", state: "running", name: "核对列名" }] };
  const live = applyLiveActivity(new Map(), JSON.stringify(frame), "p1", "c1");
  const tools = [{ ...frame.tools[0], state: "succeeded" }];
  const closed = applyLiveActivity(live, JSON.stringify({ ...frame, sequence: 2, tools, state: "succeeded", closed: true }), "p1", "c1");
  const read = vi.fn(async (url: string) => url.endsWith("/agent-runs/finished")
    ? Response.json({ ...scope, id: "finished", state: "succeeded", member_id: member.id, receipt: { tools } })
    : page(message));
  vi.stubGlobal("fetch", read);
  const base = chat([member]).props;
  const view = render(<Chat {...base} activity={live} activityFresh />);
  const row = within((await screen.findByText(message.content)).closest("article")!);
  view.rerender(<Chat {...base} activity={closed} activityFresh />);
  await waitFor(() => expect(read).toHaveBeenCalledTimes(2));
  const decision: Decision = { ...scope, id: "pending", version: 1, source_message_id: message.id, author_turn_id: frame.turn_id,
    author_member_id: member.id, owner_member_id: member.id, kind: "decision", relay: "origin_channel", status: "open",
    question: { text: message.content } };
  view.rerender(<Chat {...base} activity={closed} activityFresh decisionsByMessage={new Map([[message.id, decision]])} />);
  expect(await row.findByText(/等待回答/)).toBeVisible();
  expect(row.getByText("核对列名")).not.toBeVisible();
  fireEvent.click(row.getByText("最近 1 项"));
  expect(row.getByText("核对列名")).toBeVisible();
  view.rerender(<Chat {...base} activity={closed} activityFresh decisionsByMessage={new Map()} />);
  expect(await row.findByText("1 个步骤")).toBeVisible();
  expect(read).toHaveBeenCalledTimes(2);
});

it("长轮次只展示最近的步骤预览，按需打开完整追踪", async () => {
  const tools = Array.from({ length: 13 }, (_, i) => ({
    index: i + 1, name: "工具 " + (i + 1), kind: "read" as const, state: "succeeded" as const,
  }));
  const published = { ...message, reply_steps: { turn_id: "long", state: "succeeded" as const, count: 13, tools: tools.slice(-12) } };
  const question: Decision = { ...scope, id: "pending", version: 1, source_message_id: "question", author_turn_id: "long",
    author_member_id: member.id, owner_member_id: member.id, kind: "decision", relay: "origin_channel", status: "open",
    question: { text: "是否继续？" } };
  const record = { ...scope, id: "long", state: "succeeded" as const, member_id: member.id,
    reply_message_id: message.id, receipt: { tools } };
  const read = vi.fn().mockResolvedValueOnce(page(published))
    .mockResolvedValueOnce(Response.json(record))
    .mockResolvedValueOnce(traceResponse(record, member.name!, tools.length));
  vi.stubGlobal("fetch", read);
  render(<Chat {...chat([member]).props} decisionsByMessage={new Map([["question", question]])} />);
  const recent = await screen.findByText("最近 12 项，共记录 13 项");
  expect(recent).toBeVisible();
  expect(screen.getByText("工具 13")).not.toBeVisible();
  fireEvent.click(recent);
  expect(screen.getByText("工具 13")).toBeVisible();
  expect(screen.queryByText("工具 1")).toBeNull();
  expect(read).toHaveBeenCalledTimes(1);
  fireEvent.click(screen.getByRole("button", { name: /查看追踪/ }));
  const trace = await screen.findByRole("dialog", { name: "追踪" }, { timeout: 5000 });
  expect(await within(trace).findByText("工具 1", { exact: true })).toBeVisible();
  expect(within(trace).getByText("工具调用").nextElementSibling).toHaveTextContent("13");
  const path = "/api/v1/me/agent-runs/long";
  expect(read.mock.calls.slice(1).map(([url]) => url)).toEqual([path, path + "/trace"]);
});

it("待答预览只折叠正常步骤，不隐藏失败、结果未知和提出问题的操作", async () => {
  const tools = [
    { index: 1, kind: "read" as const, name: "读取样本", state: "succeeded" as const },
    { index: 2, kind: "write" as const, name: "保存样本", state: "failed" as const },
    { index: 3, kind: "command" as const, name: "检查数据", state: "running" as const },
    { index: 4, kind: "connector" as const, operation: "propose_task_decision", state: "succeeded" as const },
  ];
  const item = { ...message, reply_steps: { turn_id: "turn", state: "succeeded" as const, count: 4, failed: 1, uncertain: 1, tools,
    question_message_id: message.id } };
  const question: Decision = { ...scope, id: "ask", version: 2, source_message_id: message.id, author_turn_id: "turn",
    author_member_id: member.id, owner_member_id: member.id, kind: "decision", relay: "origin_channel", status: "open",
    question: { text: "允许继续吗？" } };
  const fetch = vi.fn().mockResolvedValueOnce(page(item));
  vi.stubGlobal("fetch", fetch);
  const view = render(<Chat {...chat([member]).props} onAnswer={vi.fn()} decisionsByMessage={new Map([[message.id, question]])} />);
  const steps = await screen.findByLabelText("回复步骤");
  expect(screen.getByText("等待回答").closest(".decision-card")).not.toBeNull();
  expect(steps).not.toHaveTextContent("等待回答");
  expect(within(steps).getByText("读取样本")).not.toBeVisible();
  for (const name of ["保存样本", "检查数据", "结果待核对", "请求决定"]) {
    expect(within(steps).getByText(name)).toBeVisible();
  }
  const recent = within(steps).getByText("最近 4 项 另 1 项已完成");
  expect(recent).toHaveAccessibleDescription("最近 4 项");
  fireEvent.click(recent);
  expect(within(steps).getByText("读取样本")).toBeVisible();
  expect(within(steps).getAllByText("保存样本")).toHaveLength(1);
  view.rerender(<Chat {...chat([member]).props} decisionsByMessage={new Map()} />);
  expect(screen.queryByText("等待回答")).toBeNull();
  expect(screen.queryByText("保存样本")).toBeNull();
  expect(steps).toHaveTextContent("1 个失败");
  expect(steps).toHaveTextContent("1 个待核对");
  expect(fetch).toHaveBeenCalledOnce();
});

it("刷新后有失败的回复只显示步骤、失败数和本轮用时，点击一次打开追踪", async () => {
  const steps = { turn_id: "done", state: "succeeded" as const, count: 3, failed: 1, elapsed_ms: 25000 };
  const tools = ["succeeded", "failed", "succeeded"].map((state, i) => ({ index: i + 1, kind: "read", name: "核对文件", state }));
  const record = { ...scope, id: "done", member_id: member.id, state: steps.state, reply_message_id: message.id, receipt: { tools } };
  const read = vi.fn().mockResolvedValueOnce(page({ ...message, reply_steps: steps }))
    .mockResolvedValueOnce(Response.json(record))
    .mockResolvedValueOnce(traceResponse(record, member.name!, tools.length));
  vi.stubGlobal("fetch", read);
  openChat();
  const summary = await screen.findByRole("button", { name: /查看追踪.*3 个步骤.*1 个失败.*25 秒/ });
  expect(screen.queryByText("核对文件")).toBeNull();
  expect(read).toHaveBeenCalledTimes(1);
  fireEvent.click(summary);
  const dialog = await screen.findByRole("dialog", { name: "追踪" }, { timeout: 5000 });
  expect(await within(dialog).findByText("工具调用")).toBeVisible();
  expect(dialog.parentElement).toBe(document.body);
  expect(screen.queryByText("正在打开追踪…")).toBeNull();
  fireEvent.click(within(dialog).getByRole("button", { name: "关闭追踪" }));
  expect(summary).toHaveFocus();
  expect(read.mock.calls.slice(1).map(([url]) => url)).toEqual(["/api/v1/me/agent-runs/done", "/api/v1/me/agent-runs/done/trace"]);
});

it("只读当前回复的追踪，连点或重试时不保留旧错误或采纳错配正文", async () => {
  const steps = { turn_id: "turn", state: "succeeded" as const, count: 2, elapsed_ms: 0, task_id: "t" };
  const completed = { ...message, task_id: "t", reply_steps: steps };
  const record = { ...scope, id: "turn", task_id: "t", member_id: member.id, state: "succeeded", reply_message_id: message.id,
    reply: completed, receipt: { tools: [{ index: 1 }, { index: 2 }], text: "不匹配的回执" } };
  let answer!: (value: Response) => void;
  const read = vi.fn().mockResolvedValueOnce(page(completed))
    .mockResolvedValueOnce(Response.json({ ...record, task_id: "other" }))
    .mockImplementationOnce(() => new Promise<Response>(resolve => { answer = resolve; }));
  vi.stubGlobal("fetch", read);
  openChat();
  const open = await screen.findByRole("button", { name: /查看追踪.*2 个步骤.*0 秒/ });
  expect(within(open).getByText("0 秒")).not.toHaveClass("sr-only");
  fireEvent.click(open);
  const retry = await screen.findByRole("button", { name: "重试读取追踪" });
  fireEvent.click(retry);
  expect(open).toHaveFocus();
  expect(open).toHaveAttribute("aria-disabled", "true");
  expect(open).toHaveAttribute("aria-busy", "true");
  expect(screen.queryByText("无法核对本轮步骤。")).toBeNull();
  expect(screen.queryByText("正在读取追踪…")).toBeNull();
  expect(screen.queryByText("正在打开追踪…")).toBeNull();
  fireEvent.click(open);
  expect(read).toHaveBeenCalledTimes(3);
  await act(async () => answer(Response.json({ ...record, reply: { ...completed, sender_id: "b" } })));
  expect(await screen.findByText("无法核对本轮步骤。")).toBeVisible();
  expect(open).not.toHaveAttribute("aria-busy");
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.queryByText("不匹配的回执")).toBeNull();
  expect(read.mock.calls.slice(1).map(([url, init]) => [url, init.method ?? "GET"])).toEqual([
    ["/api/v1/me/agent-runs/turn", "GET"], ["/api/v1/me/agent-runs/turn", "GET"],
  ]);
});

it("读取回复追踪时不显示行内等待提示，按 Esc 可中止本次读取", async () => {
  const steps = { turn_id: "turn", state: "succeeded" as const, count: 1 };
  const completed = { ...message, reply_steps: steps };
  const record = { ...scope, id: "turn", member_id: member.id, state: "succeeded" as const, reply_message_id: completed.id,
    receipt: { tools: [{ index: 1, kind: "read", name: "读取表头", state: "succeeded" }] } };
  let answer!: (value: Response) => void;
  const read = vi.fn().mockResolvedValueOnce(page(completed))
    .mockImplementationOnce(() => new Promise<Response>(resolve => { answer = resolve; }));
  vi.stubGlobal("fetch", read);
  openChat();
  const open = await screen.findByRole("button", { name: /查看追踪.*1 个步骤/ });
  open.focus();
  fireEvent.click(open);
  expect(open).toHaveAttribute("aria-disabled", "true");
  expect(open).toHaveAttribute("aria-busy", "true");
  expect(screen.queryByText("正在读取追踪…")).toBeNull();
  expect(screen.queryByText("正在打开追踪…")).toBeNull();
  fireEvent.keyDown(open, { key: "Escape", isComposing: true });
  fireEvent.keyDown(open, { key: "Escape", keyCode: 229 });
  expect(open).toHaveAttribute("aria-disabled", "true");
  expect(open).toHaveAttribute("aria-busy", "true");
  fireEvent.keyDown(open, { key: "Escape" });
  expect(open).not.toHaveAttribute("aria-disabled");
  expect(open).not.toHaveAttribute("aria-busy");
  await act(async () => answer(Response.json(record)));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(read).toHaveBeenCalledTimes(2);
});

it("只有真实步骤才显示摘要，点击直达本轮追踪，错配时允许重试", async () => {
  const completed = { ...message, reply_steps: { turn_id: "finished", state: "succeeded" as const, count: 1 } };
  const plain = { ...message, id: "plain", content: "继续讨论", sequence: 2 };
  const record = { ...scope, id: "finished", member_id: member.id, state: "succeeded" as const, reply_message_id: completed.id,
    receipt: { tools: [{ index: 1, kind: "read", name: "读取表头", summary: "表头.csv", state: "succeeded",
      key: "private-native-call", output: "private-result" }], text: "private-diagnostic" } };
  const read = vi.fn().mockResolvedValueOnce(page(completed, plain))
    .mockResolvedValueOnce(Response.json({ ...record, reply_message_id: plain.id }))
    .mockResolvedValueOnce(Response.json(record))
    .mockResolvedValueOnce(traceResponse(record, member.name!));
  vi.stubGlobal("fetch", read);
  openChat();
  const summary = await screen.findByRole("button", { name: /查看追踪.*1 个步骤/ });
  expect(summary).not.toHaveTextContent("秒");
  expect(within(screen.getByText(plain.content).closest("article")!).queryByLabelText("回复步骤")).toBeNull();
  expect(read).toHaveBeenCalledTimes(1);
  expect(screen.queryByText("读取表头")).toBeNull();
  fireEvent.click(summary);
  await screen.findByText("无法核对本轮步骤。");
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.queryByText("读取表头")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "重试读取追踪" }));
  const dialog = await screen.findByRole("dialog", { name: "追踪" }, { timeout: 5000 });
  await within(dialog).findByText(/读取表头.*表头\.csv/);
  expect(dialog).toHaveTextContent("林青");
  expect(dialog).toHaveTextContent("读取表头 表头.csv");
  expect(dialog).not.toHaveTextContent(/private-|继续讨论/);
  fireEvent.click(within(dialog).getByRole("button", { name: "关闭追踪" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(summary).toHaveFocus();
  expect(summary.closest("article")).not.toHaveTextContent(/读取表头|表头.csv|private-/);
  const path = "/api/v1/me/agent-runs/finished";
  expect(read.mock.calls.slice(1).map(([url]) => url)).toEqual([path, path, path + "/trace"]);
});

it.each(["failed", "unknown", "succeeded"] as const)("重连后 %s 轮次中结果不明的操作只出现在已发布的对应消息下", async state => {
  const frame = { ...scope, turn_id: "published", member_id: member.id, sequence: 1, closed: true, state,
    tools: [{ index: 1, kind: "read", state: "running", name: "检查列名" }] };
  const live = applyLiveActivity(new Map(), JSON.stringify(frame), "p1", "c1");
  const sent = { ...message, reply_steps: { turn_id: "published", state, count: 1, uncertain: 1 } };
  vi.stubGlobal("fetch", vi.fn(async (url: string) => url.endsWith("/agent-runs/published")
    ? Response.json({ ...scope, id: "published", state, member_id: member.id, messages: [message],
      receipt: { tools: frame.tools } }) : page(sent)));
  render(<Chat {...chat([member]).props} activity={live} activityFresh />);
  const published = within((await screen.findByText(message.content)).closest("article")!);
  expect(await published.findByRole("button", { name: /查看追踪.*1 个待核对/ })).toBeVisible();
  expect(screen.queryByText("检查列名")).toBeNull();
  expect(screen.queryByText("进行中")).toBeNull();
  expect(screen.queryByRole("region", { name: "当前运行" })).toBeNull();
});

it("有步骤的正式回复抢先到达时，重合的流式文字不重复显示，其他轮次不受影响", async () => {
  const frame = { ...scope, turn_id: "reported", member_id: member.id, sequence: 1, replace: true, state: "running", text: "请确认" };
  const live = applyLiveActivity(new Map(), JSON.stringify(frame), "p1", "c1", undefined, Date.parse(scope.created_at));
  const both = applyLiveActivity(live, JSON.stringify({ ...frame, turn_id: "active", text: "继续检查" }), "p1", "c1");
  const read = vi.fn().mockResolvedValueOnce(page({ ...message, reply_steps: { turn_id: "reported", state: "succeeded", count: 1 } }));
  vi.stubGlobal("fetch", read);
  render(<Chat {...chat([member]).props} activity={both} activityFresh />);
  expect(await screen.findByText("1 个步骤")).toBeVisible();
  expect(screen.getAllByText(/请确认/)).toHaveLength(1);
  expect(screen.getByText("继续检查")).toBeVisible();
  expect(screen.getAllByRole("button", { name: "停止运行" })).toHaveLength(1);
  expect(read).toHaveBeenCalledTimes(1);
});

it("成员先通过工具发言，轮次失败后将步骤归入已发出的消息", async () => {
  const frame = { ...scope, turn_id: "sent", member_id: member.id, sequence: 1, replace: true, state: "running",
    tools: [{ index: 1, kind: "command", state: "running", name: "核对表头" }] };
  const live = applyLiveActivity(new Map(), JSON.stringify(frame), "p1", "c1");
  const tools = [{ ...frame.tools[0], state: "failed" }];
  const closed = applyLiveActivity(live, JSON.stringify({ ...frame, sequence: 2, tools, state: "failed", closed: true }), "p1", "c1");
  vi.stubGlobal("fetch", vi.fn(async (url: string) => url.endsWith("/agent-runs/sent")
    ? Response.json({ ...scope, id: "sent", state: "failed", elapsed_ms: 650, member_id: member.id, messages: [message], receipt: { tools } })
    : page(message)));
  const base = chat([member]).props;
  const view = render(<Chat {...base} activity={live} activityFresh />);
  await screen.findByText(message.content);
  view.rerender(<Chat {...base} activity={closed} activityFresh />);
  const published = within(screen.getByText(message.content).closest("article")!);
  expect(await published.findByRole("button", { name: /查看追踪.*1 个步骤.*1 个失败.*650 毫秒.*运行失败/ })).toBeVisible();
  expect(screen.queryByText("核对表头")).toBeNull();
});

it("未知轮次重连时以已对账记录为准，不重复请求同一回执", async () => {
  const tools = [{ index: 1, kind: "read", state: "failed", name: "核对账单" }];
  const frame = { ...scope, turn_id: "reconciled", member_id: member.id, sequence: 1, state: "unknown", closed: true, tools };
  const live = applyLiveActivity(new Map(), JSON.stringify(frame), "p1", "c1");
  const read = vi.fn().mockResolvedValueOnce(page(message)).mockResolvedValueOnce(Response.json({
    ...scope, id: "reconciled", member_id: member.id, state: "failed_reconciled", messages: [message], receipt: { tools },
  }));
  vi.stubGlobal("fetch", read);
  render(<Chat {...chat([member]).props} activity={live} activityFresh />);
  expect(await screen.findByText(/运行失败/)).toBeVisible();
  expect(screen.queryByText("运行结果待核对")).toBeNull();
  expect(read).toHaveBeenCalledTimes(2);
});

it("成员用独立方案标题展示建议，正文、链接和复制保留原意，没有确认或执行操作", async () => {
  const content = "## 方案\n\n保留 **原表头**。\n\n1. 参照[规范](https://example.invalid/guide)，拒绝[异常链接](javascript:alert)。\n2. 只补充示例。\n\n## 其他\n\n另议。";
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(page({ ...message, content })));
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  openChat();
  const card = await screen.findByRole("region", { name: "方案" });
  expect(card).not.toHaveClass("message-plan");
  expect(within(card).getByRole("heading", { level: 2, name: "方案" })).toBeVisible();
  expect(card.nextElementSibling).toBe(screen.getByRole("heading", { level: 2, name: "其他" }));
  expect(within(card).getAllByRole("listitem")).toHaveLength(2);
  expect(within(card).getByRole("link", { name: "规范" })).toHaveAttribute("href", "https://example.invalid/guide");
  expect(within(card).queryByRole("link", { name: "异常链接" })).toBeNull();
  expect(within(card).queryByRole("button")).toBeNull();
  expect(within(card).queryByText("另议。")).toBeNull();
  expect(screen.getByText("另议。")).toBeVisible();
  expect(screen.queryByText(/已完成.*步骤|查看追踪/)).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "复制消息" }));
  await screen.findByText("消息已复制");
  expect(writeText).toHaveBeenCalledWith(content);
  fireEvent.click(screen.getByRole("button", { name: "回复" }));
  expect(screen.getByRole("button", { name: /回复 林青 方案 保留\s*原表头/ })).toBeVisible();
});

it("长回复仅省略输入框预览，原消息和取消入口保留", async () => {
  const content = "很长的回复".repeat(50);
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(page({ ...message, content })));
  openChat();
  expect(await screen.findByText(content)).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "回复" }));
  const preview = screen.getByRole("button", { name: /回复 林青 .*…$/ });
  expect(preview).not.toHaveTextContent(content);
  fireEvent.click(screen.getByRole("button", { name: "取消引用" }));
  expect(preview).not.toBeInTheDocument();
});

it("同条消息的方案和实际步骤各自展示，建议条数不计入运行记录", async () => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(page({ ...message, content: "## 方案\n1. 检查表头\n2. 增加示例",
    reply_steps: { turn_id: "finished", state: "succeeded", count: 1 } })));
  openChat();
  const card = await screen.findByRole("region", { name: "方案" });
  expect(within(card).getAllByRole("listitem")).toHaveLength(2);
  expect(card).not.toContainElement(screen.getByText("1 个步骤"));
});

it("用户、任务、问题、普通列表、引用、代码样例和空标题保持原样", async () => {
  const content = "## 方案\n\n保留原表头。";
  const items: Partial<Message>[] = [
    { source_kind: "local_user_chat", sender_id: "user", content },
    { content },
    { source_kind: "platform", content },
    { task_id: "task", content },
    { content: "1. 先填表头\n2. 再写正文" },
    { content: "> ## 方案\n> 这是引用。" },
    { content: "```md\n" + content + "\n```" },
    { content: "## 方案\n\n<!-- 仅注释 -->" },
    { content: "## 方案\n\n## 下一节\n\n暂未定稿。" },
    { content: "## 方案" },
    { content: "## 方案可行吗？\n\n还有其他建议吗？" },
  ];
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(page(...items.map((item, i) =>
    ({ ...message, ...item, id: String(i), sequence: i + 1 })))));
  const question: Decision = {
    ...scope, id: "q", author_member_id: member.id, kind: "decision", relay: "origin_channel", status: "open",
    source_message_id: "1", question: { text: content }, version: 1,
  };
  render(<Chat {...chat([member]).props} decisionsByMessage={new Map([[question.source_message_id, question]])} />);
  await screen.findByText("还有其他建议吗？");
  expect(screen.getByText("这是引用。")).toBeVisible();
  expect(screen.getByRole("button", { name: "复制代码" })).toBeVisible();
  expect(screen.queryAllByRole("region", { name: "方案" })).toHaveLength(0);
});

it("右键消息中的成员头像和姓名只打开提及菜单", async () => {
  vi.stubGlobal("fetch", vi.fn().mockImplementation((url: string) =>
    Promise.resolve(url.endsWith("/policy") ? Response.json({}) : page(message))));
  openChat();
  await screen.findByText(message.content);
  const row = screen.getByRole("article");
  const avatarButton = screen.getByRole("button", { name: "成员头像 林青" });
  const name = row.querySelector("header strong")!;
  expect(name).toHaveTextContent("林青");
  expect(name.closest("button")).toHaveAccessibleName("查看成员 林青");
  expect(name).not.toHaveAttribute("title");
  expect(name).not.toHaveAttribute("data-tip");

  fireEvent.click(avatarButton);
  expect(screen.getByRole("menu", { name: "林青" })).toBeVisible();

  fireEvent.contextMenu(avatarButton, { clientX: 20, clientY: 30 });
  const avatarMenus = screen.getAllByRole("menu");
  expect(avatarMenus).toHaveLength(1);
  expect(avatarMenus[0]).toHaveAccessibleName("林青 快捷操作");
  expect(within(avatarMenus[0]).getAllByRole("menuitem").map(item => item.textContent)).toEqual(["提及"]);
  expect(screen.queryByRole("menuitem", { name: "设为「导出」的收件人" })).toBeNull();
  expect(screen.queryByRole("menuitem", { name: "回复" })).toBeNull();
  expect(screen.queryByRole("menuitem", { name: "复制消息" })).toBeNull();
  expect(row).not.toHaveAttribute("data-menu-open");

  fireEvent.click(within(avatarMenus[0]).getByRole("menuitem", { name: "提及" }));
  const input = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "消息" });
  expect(input).toHaveValue("@林青 ");
  expect(input).toHaveFocus();
  expect(input.selectionStart).toBe(4);
  expect(screen.queryByRole("group", { name: "指定成员" })).toBeNull();

  fireEvent.click(name);
  expect(screen.getByRole("menu", { name: "林青" })).toBeVisible();

  fireEvent.contextMenu(name, { clientX: 60, clientY: 30 });
  const menus = screen.getAllByRole("menu");
  expect(menus).toHaveLength(1);
  expect(menus[0]).toHaveAccessibleName("林青 快捷操作");
  expect(row).not.toHaveAttribute("data-menu-open");
  fireEvent.click(within(menus[0]).getByRole("menuitem", { name: "提及" }));
  expect(input).toHaveValue("@林青 ");
});

it("开关侧栏不重复渲染未变的消息按钮，操作仍使用最新草稿、回调和权限", async () => {
  const rendered = vi.spyOn(buttons, "Button");
  const labels = ["回复", "复制消息", "消息操作"];
  const actions = () => rendered.mock.calls.map(([props]) => props["aria-label"]).filter(label => label && labels.includes(label));
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  const fetcher = vi.fn(async (_path: string, _init?: RequestInit) => page({ ...message, task_id: "t1" }));
  vi.stubGlobal("fetch", fetcher);
  const props = chat([member]).props;
  const previous = vi.fn(), current = vi.fn();
  const view = render(<Chat {...props} layoutSignal="closed" onOpenTask={previous} />);
  const row = await screen.findByRole("article");
  const button = (name: string) => within(row).getByRole("button", { name });
  const trigger = button("消息操作");
  const reply = button("回复");
  const copy = button("复制消息");
  expect(new Set(actions())).toEqual(new Set(labels));
  const draft = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(draft, { target: { value: "刚编辑的文字" } });
  rendered.mockClear();
  view.rerender(<Chat {...props} layoutSignal="open" onOpenTask={current} />);
  expect(actions()).toEqual([]);
  expect(button("消息操作")).toBe(trigger);
  expect(button("回复")).toBe(reply);
  expect(button("复制消息")).toBe(copy);
  fireEvent.keyDown(trigger, { key: "ArrowDown" });
  expect(trigger).toHaveAttribute("aria-expanded", "true");
  fireEvent.click(screen.getByRole("menuitem", { name: "查看关联任务" }));
  expect(current).toHaveBeenCalledExactlyOnceWith("t1");
  expect(previous).not.toHaveBeenCalled();
  expect(trigger).toHaveAttribute("aria-expanded", "false");
  fireEvent.click(reply);
  expect(draft).toHaveValue("刚编辑的文字");
  expect(draft).toHaveFocus();
  expect(row).toHaveAttribute("data-replying", "true");
  fireEvent.click(copy);
  await within(row).findByText("消息已复制");
  expect(writeText).toHaveBeenCalledExactlyOnceWith(message.content);
  try {
    await act(async () => { await setLocale("en-US"); });
    expect(button("Message actions")).toBe(trigger);
    expect(button("Copy message")).toBe(copy);
    expect(button("Reply")).toBe(reply);
  } finally {
    await act(async () => { await setLocale("zh-CN"); });
  }
  view.rerender(<Chat {...props} layoutSignal="open" readOnly onOpenTask={current} />);
  expect(within(row).queryByRole("button", { name: "回复" })).toBeNull();
  expect(button("复制消息")).toBe(copy);
  expect(button("消息操作")).toBe(trigger);
  fireEvent.keyDown(trigger, { key: "ArrowDown" });
  expect(screen.getAllByRole("menuitem").map(item => item.textContent)).toEqual(["复制消息", "其他复制方式", "查看关联任务"]);
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
  expect(trigger).toHaveFocus();
  expect(fetcher.mock.calls.every(([, init]) => !init?.method || init.method === "GET")).toBe(true);
});

it("消息菜单保留原文复制，并可将多行消息转为引用或单独复制编号", async () => {
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  vi.stubGlobal("fetch", vi.fn(async () => page({ ...message, content: "一行\r\n\n另一行" })));
  openChat();
  const trigger = await screen.findByRole("button", { name: "消息操作" });
  fireEvent.click(trigger);
  fireEvent.click(screen.getByRole("menuitem", { name: "其他复制方式" }));
  fireEvent.click(screen.getByRole("menuitem", { name: "复制为引用" }));
  expect(writeText).toHaveBeenCalledExactlyOnceWith("> 一行\n> \n> 另一行");
  expect(screen.queryByRole("menu")).toBeNull();
  await waitFor(() => expect(trigger).toHaveFocus());
  fireEvent.click(trigger);
  fireEvent.keyDown(screen.getByRole("menuitem", { name: "复制消息" }), { key: "ArrowRight" });
  fireEvent.click(screen.getByRole("menuitem", { name: "复制消息编号" }));
  expect(writeText).toHaveBeenLastCalledWith(message.id);
  await waitFor(() => expect(trigger).toHaveFocus());
});

it("右键消息打开分组上下文菜单并仅暴露已有操作", async () => {
  const localMsg: Message = { ...scope, id: "m1", sender_id: "me", source_kind: "local_user_chat", sequence: 1, content: "本地消息" };
  const memberMsg: Message = { ...scope, id: "m2", sender_id: "a", source_kind: "member", sequence: 2, content: "成员消息" };
  const oldTaskMsg: Message = { ...scope, id: "m3", sender_id: "a", source_kind: "member", sequence: 3, task_id: "t1", content: "旧任务进度" };
  const latestTaskMsg: Message = { ...scope, id: "m4", sender_id: "a", source_kind: "member", sequence: 4, task_id: "t1", content: "最新任务与待决" };
  const noticeMsg: Message = { ...scope, id: "m5", sender_id: "a", source_kind: "platform", sequence: 5, content: "林青加入了频道" };
  const decision: Decision = {
    ...scope, id: "d4", version: 1, author_member_id: "a", kind: "decision", relay: "origin_channel",
    status: "open", source_message_id: "m4", question: { text: "是否发布？" },
  };
  const onOpenTask = vi.fn();
  const onDecision = vi.fn();
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(page(localMsg, memberMsg, oldTaskMsg, latestTaskMsg, noticeMsg)));

  render(<Chat {...chat([member]).props} decisionsByMessage={new Map([[decision.source_message_id, decision]])}
    onOpenTask={onOpenTask} onDecision={onDecision} />);
  const rows = await screen.findAllByRole("article");

  const trigger = within(rows[0]).getByRole("button", { name: "消息操作" });
  fireEvent.keyDown(trigger, { key: "F10", shiftKey: true, isComposing: true });
  expect(screen.queryByRole("menu", { name: "消息操作" })).toBeNull();
  expect(within(rows[0]).queryByRole("button", { name: "收录项目经验" })).toBeNull();
  expect(within(rows[0]).queryByRole("button", { name: "同步到子区" })).toBeNull();
  fireEvent.click(trigger);
  expect(trigger).toHaveAttribute("aria-expanded", "true");
  const tap = screen.getByRole("menu", { name: "消息操作" });
  expect(within(tap).getByRole("menuitem", { name: "回复" })).toHaveFocus();
  fireEvent.keyDown(tap, { key: "Escape" });
  expect(trigger).toHaveFocus();
  expect(trigger).toHaveAttribute("aria-expanded", "false");
  fireEvent.keyDown(trigger, { key: "F10", shiftKey: true });
  const keyboard = screen.getByRole("menu", { name: "消息操作" });
  expect(within(keyboard).getByRole("menuitem", { name: "同步到子区" })).toBeVisible();
  fireEvent.keyDown(keyboard, { key: "Escape" });
  expect(trigger).toHaveFocus();
  fireEvent.contextMenu(rows[0], { clientX: 50, clientY: 50 });
  expect(rows[0]).toHaveAttribute("data-menu-open", "true");
  const localMenu = screen.getByRole("menu", { name: "消息操作" });
  expect(within(localMenu).getAllByRole("menuitem").map(item => item.textContent)).toEqual(["回复", "同步到子区", "复制消息", "其他复制方式", "收录项目经验"]);
  expect(within(localMenu).getAllByRole("separator")).toHaveLength(1);

  fireEvent.contextMenu(rows[1], { clientX: 50, clientY: 50 });
  expect(rows[0]).not.toHaveAttribute("data-menu-open");
  expect(rows[1]).toHaveAttribute("data-menu-open", "true");
  const memberMenu = screen.getByRole("menu", { name: "消息操作" });
  expect(within(memberMenu).getAllByRole("menuitem").map(item => item.textContent)).toEqual(["回复", "复制消息", "其他复制方式", "收录项目经验"]);
  expect(within(memberMenu).getAllByRole("separator")).toHaveLength(1);

  fireEvent.click(within(memberMenu).getByRole("menuitem", { name: "回复" }));
  expect(screen.getByRole("button", { name: /回复 林青 成员消息/ })).toBeVisible();
  expect(screen.queryByRole("menu")).toBeNull();
  expect(rows[1]).not.toHaveAttribute("data-menu-open");

  fireEvent.contextMenu(rows[1], { clientX: 60, clientY: 60 });
  fireEvent.click(screen.getByRole("menuitem", { name: "复制消息" }));
  expect(writeText).toHaveBeenCalledWith("成员消息");
  await within(rows[1]).findByText("消息已复制");

  fireEvent.contextMenu(rows[1], { clientX: 60, clientY: 60 });
  fireEvent.click(screen.getByRole("menuitem", { name: "收录项目经验" }));
  const dialog = screen.getByRole("dialog", { name: "收录项目经验" });
  expect(dialog).toBeVisible();
  fireEvent.click(within(dialog).getByRole("button", { name: "取消" }));
  await waitFor(() => expect(within(rows[1]).getByRole("button", { name: "消息操作" })).toHaveFocus());

  fireEvent.contextMenu(rows[2], { clientX: 70, clientY: 70 });
  expect(within(screen.getByRole("menu", { name: "消息操作" })).getAllByRole("menuitem").map(item => item.textContent))
    .toEqual(["回复", "复制消息", "其他复制方式", "收录项目经验"]);

  fireEvent.contextMenu(rows[3], { clientX: 80, clientY: 80 });
  const latestMenu = screen.getByRole("menu", { name: "消息操作" });
  expect(within(latestMenu).getAllByRole("menuitem").map(item => item.textContent))
    .toEqual(["回复", "复制消息", "其他复制方式", "收录项目经验", "查看关联任务", "查看待决事项"]);
  expect(within(latestMenu).getAllByRole("separator")).toHaveLength(2);
  fireEvent.click(within(latestMenu).getByRole("menuitem", { name: "查看关联任务" }));
  expect(onOpenTask).toHaveBeenCalledWith("t1");

  fireEvent.contextMenu(rows[3], { clientX: 80, clientY: 80 });
  fireEvent.click(screen.getByRole("menuitem", { name: "查看待决事项" }));
  expect(onDecision).toHaveBeenCalledWith(decision);

  fireEvent.contextMenu(rows[4], { clientX: 90, clientY: 90 });
  expect(rows[4]).toHaveAttribute("data-menu-open", "true");
  expect(within(screen.getByRole("menu", { name: "消息操作" })).getAllByRole("menuitem").map(item => item.textContent))
    .toEqual(["回复", "复制消息", "其他复制方式", "收录项目经验"]);
});

it("只读模式下消息右键菜单仅保留复制与关联任务，编辑控件保留原生右键菜单", async () => {
  const localMsg: Message = { ...scope, id: "m1", sender_id: "me", source_kind: "local_user_chat", sequence: 1, content: "归档消息" };
  const taskMsg: Message = { ...scope, id: "m2", sender_id: "a", source_kind: "member", sequence: 2, task_id: "t1", content: "归档任务消息" };
  const decision: Decision = {
    ...scope, id: "d2", version: 1, author_member_id: "a", owner_member_id: "a", kind: "decision", relay: "origin_channel",
    status: "open", source_message_id: "m2", question: { text: "选择方案", options: [{ label: "方案 A" }] },
  };
  const onOpenTask = vi.fn();
  vi.stubGlobal("fetch", vi.fn().mockImplementation(() => Promise.resolve(page(localMsg, taskMsg))));

  const readOnlyView = render(<Chat {...chat([member]).props} readOnly
    decisionsByMessage={new Map([[decision.source_message_id, decision]])} onOpenTask={onOpenTask} />);
  const rows = await screen.findAllByRole("article");

  fireEvent.contextMenu(rows[0], { clientX: 40, clientY: 40 });
  const localMenu = screen.getByRole("menu", { name: "消息操作" });
  expect(within(localMenu).getAllByRole("menuitem").map(item => item.textContent)).toEqual(["复制消息", "其他复制方式"]);
  expect(within(localMenu).queryAllByRole("separator")).toHaveLength(0);

  fireEvent.contextMenu(rows[1], { clientX: 40, clientY: 80 });
  const taskMenu = screen.getByRole("menu", { name: "消息操作" });
  expect(within(taskMenu).getAllByRole("menuitem").map(item => item.textContent)).toEqual(["复制消息", "其他复制方式", "查看关联任务"]);
  expect(within(taskMenu).getAllByRole("separator")).toHaveLength(1);
  fireEvent.click(within(taskMenu).getByRole("menuitem", { name: "查看关联任务" }));
  expect(onOpenTask).toHaveBeenCalledWith("t1");
  readOnlyView.unmount();

  render(<Chat {...chat([member]).props}
    decisionsByMessage={new Map([[decision.source_message_id, decision]])} onAnswer={vi.fn()} />);
  const radio = await screen.findByRole("radio");
  const radioEvent = new MouseEvent("contextmenu", { bubbles: true, cancelable: true });
  fireEvent(radio, radioEvent);
  expect(radioEvent.defaultPrevented).toBe(false);
  expect(screen.queryByRole("menu")).toBeNull();

  const answerBox = screen.getByRole("textbox", { name: "答复" });
  const textEvent = new MouseEvent("contextmenu", { bubbles: true, cancelable: true });
  fireEvent(answerBox, textEvent);
  expect(textEvent.defaultPrevented).toBe(false);
  expect(screen.queryByRole("menu")).toBeNull();
});

it("主聊天时间线静止及程序恢复位置时不显示滚动条，仅在用户滚动时显现并在停滚后自动隐藏", async () => {
  const observers = new Set<() => void>();
  vi.stubGlobal("ResizeObserver", class {
    constructor(readonly update: () => void) {}
    observe() { observers.add(this.update); }
    disconnect() { observers.delete(this.update); }
  });
  const resize = () => act(() => { observers.forEach(update => update()); });
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(page(message)));
  openChat();
  const row = await screen.findByRole("article");
  const history = screen.getByRole("region", { name: "消息时间线" });
  let width = 600, height = 200, content = 900, top = 0;
  Object.defineProperties(history, {
    clientWidth: { get: () => width },
    clientHeight: { get: () => height },
    scrollHeight: { get: () => content },
    scrollTop: { get: () => top, set: value => { top = Math.max(0, Math.min(value, content - height)); } },
  });
  row.getBoundingClientRect = () => new DOMRect(0, 160 - top, width, 100);

  expect(history).not.toHaveAttribute("data-scrolling");

  vi.useFakeTimers();
  try {
    resize();
    fireEvent.scroll(history);
    expect(history).not.toHaveAttribute("data-scrolling");

    width = 520;
    fireEvent.scroll(history);
    expect(history).not.toHaveAttribute("data-scrolling");
    fireEvent.scroll(history);
    expect(history).not.toHaveAttribute("data-scrolling");

    height = 240;
    top = content - height;
    fireEvent.scroll(history);
    expect(history).not.toHaveAttribute("data-scrolling");

    history.scrollTop = 200;
    fireEvent.scroll(history);
    expect(history).toHaveAttribute("data-scrolling", "true");

    act(() => { vi.advanceTimersByTime(600); });
    expect(history).toHaveAttribute("data-scrolling", "true");

    history.scrollTop = 140;
    fireEvent.scroll(history);
    act(() => { vi.advanceTimersByTime(600); });
    expect(history).toHaveAttribute("data-scrolling", "true");

    act(() => { vi.advanceTimersByTime(300); });
    expect(history).not.toHaveAttribute("data-scrolling");

    fireEvent.click(screen.getByRole("button", { name: "回到最新消息" }));
    fireEvent.scroll(history);
    expect(history).not.toHaveAttribute("data-scrolling");
  } finally {
    vi.useRealTimers();
  }
});

it("按住滚动条期间保持可见，松开后自动隐藏；隐藏面板或未溢出时不显示滚动条", async () => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(page(message)));
  const view = render(chat([member]));
  const row = await screen.findByRole("article");
  const history = screen.getByRole("region", { name: "消息时间线" });
  let height = 200, content = 180, top = 0;
  Object.defineProperties(history, {
    clientWidth: { get: () => 600 },
    clientHeight: { get: () => height },
    scrollHeight: { get: () => content },
    scrollTop: { get: () => top, set: value => { top = value; } },
  });
  row.getBoundingClientRect = () => new DOMRect(0, 20 - top, 600, 80);

  vi.useFakeTimers();
  try {
    history.scrollTop = 10;
    fireEvent.scroll(history);
    expect(history).not.toHaveAttribute("data-scrolling");

    content = 900;
    fireEvent.pointerDown(history, { button: 0 });
    history.scrollTop = 300;
    fireEvent.scroll(history);
    expect(history).toHaveAttribute("data-scrolling", "true");

    act(() => { vi.advanceTimersByTime(2000); });
    expect(history).toHaveAttribute("data-scrolling", "true");

    fireEvent.pointerUp(window);
    act(() => { vi.advanceTimersByTime(799); });
    expect(history).toHaveAttribute("data-scrolling", "true");
    act(() => { vi.advanceTimersByTime(1); });
    expect(history).not.toHaveAttribute("data-scrolling");

    fireEvent.pointerDown(history, { button: 2 });
    history.scrollTop = 220;
    fireEvent.scroll(history);
    expect(history).toHaveAttribute("data-scrolling", "true");
    act(() => { vi.advanceTimersByTime(900); });
    expect(history).not.toHaveAttribute("data-scrolling");

    history.scrollTop = 160;
    fireEvent.scroll(history);
    expect(history).toHaveAttribute("data-scrolling", "true");
    view.rerender(<Chat {...chat([member]).props} visible={false} />);
    expect(history).not.toHaveAttribute("data-scrolling");
  } finally {
    vi.useRealTimers();
  }
});

it("右侧面板开关导致宽度变化时在绘制前同步恢复底部与阅读锚点且不触发滚动条闪烁", async () => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(page(message)));
  const view = render(<Chat {...chat([member]).props} layoutSignal="full:" />);
  const row = await screen.findByRole("article");
  const history = screen.getByRole("region", { name: "消息时间线" });
  let width = 840, height = 240, content = 900, top = 0, rowY = 260;
  Object.defineProperties(history, {
    clientWidth: { get: () => width },
    clientHeight: { get: () => height },
    scrollHeight: { get: () => content },
    scrollTop: { get: () => top, set: value => { top = Math.max(0, Math.min(value, content - height)); } },
  });
  history.getBoundingClientRect = () => new DOMRect(0, 100, width, height);
  row.getBoundingClientRect = () => new DOMRect(0, 100 + rowY - top, width, 120);

  view.rerender(<Chat {...chat([member]).props} layoutSignal="full:init" />);
  expect(history.scrollTop).toBe(660);

  width = 520;
  content = 1280;
  view.rerender(<Chat {...chat([member]).props} layoutSignal="full:tasks" />);
  expect(history.scrollTop).toBe(1040);
  fireEvent.scroll(history);
  expect(history).not.toHaveAttribute("data-scrolling");

  width = 840;
  content = 900;
  top = 660;
  view.rerender(<Chat {...chat([member]).props} layoutSignal="full:" />);
  expect(history.scrollTop).toBe(660);
  fireEvent.scroll(history);
  expect(history).not.toHaveAttribute("data-scrolling");

  vi.useFakeTimers();
  try {
    history.scrollTop = 280;
    fireEvent.scroll(history);
    expect(row.getBoundingClientRect().top - history.getBoundingClientRect().top).toBe(-20);
    act(() => { vi.advanceTimersByTime(900); });
    expect(history).not.toHaveAttribute("data-scrolling");

    width = 520;
    content = 1280;
    rowY = 420;
    view.rerender(<Chat {...chat([member]).props} layoutSignal="full:history" />);
    expect(history.scrollTop).toBe(440);
    expect(row.getBoundingClientRect().top - history.getBoundingClientRect().top).toBe(-20);
    fireEvent.scroll(history);
    expect(history).not.toHaveAttribute("data-scrolling");

    width = 840;
    content = 900;
    rowY = 260;
    view.rerender(<Chat {...chat([member]).props} layoutSignal="full:" />);
    expect(history.scrollTop).toBe(280);
    expect(row.getBoundingClientRect().top - history.getBoundingClientRect().top).toBe(-20);
    fireEvent.scroll(history);
    expect(history).not.toHaveAttribute("data-scrolling");

    content = 720;
    top = 480;
    fireEvent.scroll(history);
    expect(history).not.toHaveAttribute("data-scrolling");
  } finally {
    vi.useRealTimers();
  }
});

it("输入 # 懒加载并筛选频道任务，键盘选择插入标题与结构化引用且不触发发送", async () => {
  const tasks: Task[] = [
    {
      ...scope, id: "t-old", title: "导出月报 CSV", status: "queued", revision: 1,
      assignee_member_id: "a", created_at: "2026-12-01T10:00:00Z",
    },
    {
      ...scope, id: "t-new", title: "导出周报汇总", status: "running", revision: 3,
      created_at: "2026-12-02T12:00:00Z",
    },
    {
      ...scope, id: "t-other", title: "清理缓存脚本", status: "completed", revision: 2,
      created_at: "2026-12-02T09:00:00Z",
    },
  ];
  const writes: unknown[] = [];
  const fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
    if (url.includes("/tasks")) return Response.json({ items: tasks, next_cursor: "" });
    if (url.endsWith("/policy")) return Response.json({});
    if (init?.method === "POST") {
      const body = JSON.parse(String(init.body));
      writes.push(body);
      return Response.json({ message: { ...message, ...body, id: "m-sent", sequence: 2, source_kind: "local_user_chat" }, deliveries: [] });
    }
    return page(message);
  });
  vi.stubGlobal("fetch", fetchMock);
  openChat();
  await screen.findByText(message.content);
  const taskReads = () => fetchMock.mock.calls.filter(([url]) => String(url).includes("/tasks"));
  const policyReads = () => fetchMock.mock.calls.filter(([url]) => String(url).endsWith("/policy"));
  expect(taskReads()).toHaveLength(0);

  const input = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "请先看 #" } });
  expect(taskReads()).toHaveLength(1);
  expect(policyReads()).toHaveLength(0);
  expect(screen.getByRole("button", { name: "发送" })).toBeDisabled();

  const list = await screen.findByLabelText("选择要引用的任务");
  const buttons = await within(list).findAllByRole("button", { name: /导出|清理/ });
  expect(buttons.map(btn => btn.querySelector(".composer-popover-item-title")?.textContent)).toEqual([
    "导出周报汇总", "清理缓存脚本", "导出月报 CSV",
  ]);
  expect(buttons[0]).toHaveAttribute("data-selected", "true");
  expect(buttons[2]).toHaveTextContent("待开始 · 林青");
  expect(document.getElementById(input.getAttribute("aria-controls")!)).toContainElement(buttons[0]);
  expect(document.getElementById(input.getAttribute("aria-activedescendant")!)).toBe(buttons[0]);

  fireEvent.change(input, { target: { value: "请先看 #导出" } });
  const filtered = within(list).getAllByRole("button", { name: /导出/ });
  expect(filtered).toHaveLength(2);
  fireEvent.keyDown(input, { key: "ArrowDown" });
  expect(filtered[1]).toHaveAttribute("data-selected", "true");
  fireEvent.keyDown(input, { key: "ArrowUp" });
  expect(filtered[0]).toHaveAttribute("data-selected", "true");
  fireEvent.keyDown(input, { key: "ArrowDown" });
  fireEvent.keyDown(input, { key: "Enter" });

  expect(writes).toEqual([]);
  expect(screen.queryByLabelText("选择要引用的任务")).toBeNull();
  expect(input).toHaveValue("请先看 #导出月报 CSV ");
  await waitFor(() => {
    expect(document.querySelector('.composer-token[data-kind="task"]')).toHaveTextContent("#导出月报 CSV");
  });

  fireEvent.change(input, { target: { value: "请先看 #导出月报 CSV 和 #导出" } });
  const remaining = within(screen.getByLabelText("选择要引用的任务")).getAllByRole("button", { name: /导出/ });
  expect(remaining).toHaveLength(1);
  expect(remaining[0]).toHaveTextContent("导出周报汇总");

  fireEvent.keyDown(input, { key: "Escape" });
  expect(screen.queryByLabelText("选择要引用的任务")).toBeNull();
  expect(input).toHaveFocus();

  fireEvent.change(input, { target: { value: "请先看 #导出月报 CSV" } });
  fireEvent.keyDown(input, { key: "Enter" });
  await screen.findByText("请先看 #导出月报 CSV");
  expect(writes).toEqual([{
    content: "请先看 #导出月报 CSV",
    references: [{ kind: "task", task_id: "t-old", title: "导出月报 CSV", revision: 1 }],
  }]);
});

it("## 标题、HTML 实体与 URL 片段不触发任务选择，输入法组词期间不触发且达 16 项上限时提示", async () => {
  const fetchMock = vi.fn(async (url: string) => {
    if (url.includes("/tasks")) {
      return Response.json({ items: [{ ...scope, id: "t1", title: "核对清单", status: "queued", revision: 1 }], next_cursor: "" });
    }
    return page(message);
  });
  vi.stubGlobal("fetch", fetchMock);
  const view = openChat();
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });

  for (const text of ["##", "## ", "## 标题", "&#123;", "example.com/#foo", "https://x.com/#top", "https://x.com/?#top", "foo#bar"]) {
    fireEvent.change(input, { target: { value: text } });
    expect(screen.queryByLabelText("选择要引用的任务")).toBeNull();
  }
  expect(fetchMock.mock.calls.filter(([url]) => String(url).includes("/tasks"))).toHaveLength(0);

  fireEvent.change(input, { target: { value: "看 #" } });
  fireEvent.compositionStart(input);
  fireEvent.change(input, { target: { value: "看 #核" } });
  expect(screen.queryByLabelText("选择要引用的任务")).toBeNull();
  fireEvent.compositionEnd(input);
  expect(await screen.findByRole("button", { name: /核对清单/ })).toBeVisible();

  view.unmount();
  const fullRefs = Array.from({ length: 16 }, (_, i) => ({ kind: "task", task_id: `ref-${i}`, title: `任务 ${i}` }));
  localStorage.setItem("aw:v1:draft:/api/v1/projects/p1/channels/c1", JSON.stringify({ content: "", recipients: [], references: fullRefs }));
  openChat();
  await screen.findByText(message.content);
  const fullInput = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(fullInput, { target: { value: "#" } });
  expect(screen.getByText("文件和任务合计最多 16 项，请先移除已有引用。")).toBeVisible();
  expect(screen.queryByRole("button", { name: /核对清单/ })).toBeNull();
});

it("命令没有匹配时不显示关闭按钮，回车不写入，Esc 保留原文", async () => {
  const writes = captureMessage();
  openChat();
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  for (const [value, status] of [
    ["保留 @不存在的成员", "没有其他匹配的成员"],
    ["保留 #不存在的任务", "没有匹配的可引用任务"],
    ["保留 /不存在的技能", "没有匹配的技能"],
  ]) {
    fireEvent.change(input, { target: { value } });
    const empty = await screen.findByText(status);
    expect(screen.queryByText("关闭并保留文字")).toBeNull();
    fireEvent.keyDown(input, { key: "Enter" });
    expect(empty).toBeVisible();
    fireEvent.keyDown(input, { key: "Escape" });
    expect(input).toHaveFocus();
    expect(input).toHaveValue(value);
    expect(screen.queryByText(status)).toBeNull();
    expect(writes).toEqual([]);
  }
});

it("任务读取失败保留原因，退出后重新输入井号仅重读一次", async () => {
  let attempts = 0;
  vi.stubGlobal("fetch", vi.fn(async (path: string) => {
    if (!path.includes("/tasks")) return page(message);
    if (!attempts++) return Response.json({ error: { message: "目录暂不可用" } }, { status: 503 });
    return Response.json({ items: [] });
  }));
  openChat();
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "保留 #" } });
  expect(await screen.findByRole("alert")).toHaveTextContent(/目录暂不可用.*重新输入 #/);
  fireEvent.click(screen.getByRole("button", { name: "关闭任务选择" }));
  expect(input).toHaveValue("保留 #");
  fireEvent.change(input, { target: { value: "保留 # #" } });
  expect(await screen.findByText("没有匹配的可引用任务")).toBeVisible();
  expect(attempts).toBe(2);
});

it("有消息时不显示占位欢迎横幅，系统通知无色块徽章，管理员以图形标识区分且 Bot 名称带头像相近色系标记", async () => {
  const admin: Member = { ...scope, id: "admin", name: "频道管理员", lifecycle: "permanent", status: "active", join_kind: "manual" };
  const notice: Message = { ...scope, id: "n1", sender_id: "admin", source_kind: "platform", sequence: 1, content: "已创建管理员 Bot「频道管理员」，已加入频道" };
  const adminMsg: Message = { ...scope, id: "m-admin", sender_id: "admin", source_kind: "member", sequence: 2, content: "已安排开发" };
  const memberMsg: Message = { ...scope, id: "m-member", sender_id: "a", source_kind: "member", sequence: 3, content: "本轮已完成" };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(page(notice, adminMsg, memberMsg)));
  const view = render(<Chat channelName="日常" administratorId="admin" path="/api/v1/projects/p1/channels/c1" messageRevision={0} visible
    members={[admin, member]} uploads={[]} onUpload={vi.fn()} onRemoveUpload={vi.fn()}
    onRetryUpload={vi.fn()} onDecision={vi.fn()} onOpenTask={vi.fn()} onSent={vi.fn()} />);
  await screen.findByText("本轮已完成");
  expect(view.container.querySelector(".channel-welcome")).toBeNull();
  const rows = screen.getAllByRole("article");
  expect(within(rows[0]).queryByText("系统")).toBeNull();
  expect(rows[0].querySelector(".member-notice-mark")).not.toBeNull();
  expect(within(rows[1]).queryByText("管理员")).toBeNull();
  const adminMark = within(rows[1]).getByRole("img", { name: "管理员" });
  expect(adminMark).toBeVisible();
  expect(adminMark).toHaveAttribute("data-tip", "管理员");
  expect(adminMark.querySelector("svg")).not.toBeNull();
  expect(within(rows[2]).queryByText("应用")).toBeNull();
  expect(within(rows[2]).queryByRole("img", { name: "管理员" })).toBeNull();
  const memberName = rows[2].querySelector("header strong");
  expect(memberName).not.toHaveAttribute("style");
  expect(memberName).toHaveAttribute("data-member-tint", "blue");
});

it("聊天消息不渲染垂直引导线，头像与名称同处标题行且标题与正文间距放大，时间位于右上角与悬停操作共用槽位", async () => {
  const notice: Message = { ...scope, id: "n1", sender_id: member.id, source_kind: "platform", sequence: 1, content: "林青 已加入频道" };
  const head: Message = { ...message, id: "m1", sequence: 2, content: "第一段说明" };
  const grouped: Message = { ...message, id: "m2", sequence: 3, content: "紧接补充" };
  const systemMsg: Message = { ...scope, id: "m3", sender_id: "platform", source_kind: "platform", sequence: 4, content: "系统消息" };
  const userMsg: Message = { ...scope, id: "m4", sender_id: "me", source_kind: "local_user_chat", sequence: 5, content: "用户消息" };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(page(notice, head, grouped, systemMsg, userMsg)));
  render(<MemberIdentities members={[member]}>
    {chat([member])}
  </MemberIdentities>);
  await screen.findByText("用户消息");
  const rows = screen.getAllByRole("article");
  for (const row of rows) {
    expect(row.querySelector(".message-rail")).toBeNull();
  }

  expect(rows[1]).toHaveAttribute("data-grouped", "false");
  const header = rows[1].querySelector(".message-body > header")!;
  expect(header.children).toHaveLength(2);
  expect(header.children[0]).toHaveClass("message-heading");
  expect(header.children[0]).toHaveTextContent("林青");
  expect(header.children[1].tagName).toBe("TIME");

  const avatarButton = within(header as HTMLElement).getByRole("button", { name: "成员头像 林青" });
  expect(header.children[0]).toContainElement(avatarButton);
  const memberArt = avatarButton.querySelector(".avatar-art")!;
  expect(memberArt).toHaveAttribute("width", "32");
  expect(memberArt).toHaveAttribute("height", "32");
  expect(memberArt).not.toHaveAttribute("data-mood");
  fireEvent.pointerEnter(avatarButton, { pointerType: "mouse", clientX: 20, clientY: 20 });
  expect(memberArt).toHaveAttribute("data-mood", "idle");
  fireEvent.pointerLeave(avatarButton, { pointerType: "mouse" });
  expect(memberArt).not.toHaveAttribute("data-mood");
  expect(header.querySelector("strong")).toHaveAttribute("data-member-tint", "blue");

  expect(rows[2]).toHaveAttribute("data-grouped", "true");
  expect(rows[2].querySelector(".avatar-art, .member-avatar")).toBeNull();

  const systemArt = rows[3].querySelector("header .message-heading > .avatar-art");
  expect(systemArt).toHaveAttribute("width", "32");
  expect(systemArt).toHaveAttribute("height", "32");
  expect(rows[3].querySelector("header strong")).not.toHaveAttribute("data-member-tint");

  expect(rows[4]).toHaveAttribute("data-outgoing", "true");
  expect(rows[4].querySelector(".avatar-art, .member-avatar")).toBeNull();

  const css = readFileSync(resolve(import.meta.dirname, "chat.css"), "utf8");
  const rule = (selector: string) => {
    const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    const match = css.match(new RegExp(`^${escaped}\\s*\\{([^}]*)\\}`, "m"));
    expect(match, `missing rule ${selector}`).not.toBeNull();
    return match![1];
  };

  expect(rule(".message:not(.member-notice)")).toContain("grid-template-columns: minmax(0, 1fr);");
  expect(rule(".message-heading > .avatar-art, .message-heading > .member-avatar-menu")).toContain("align-self: center;");
  expect(rule(".message .member-avatar")).toContain("width: 32px;");
  expect(rule(".message .member-avatar")).toContain("height: 32px;");
  expect(rule(".message .member-avatar")).toContain("padding: 0;");
  expect(rule(".message .member-avatar")).toContain("border: 0;");
  expect(rule(".message .member-avatar")).toContain("background: transparent;");
  expect(rule(".message-heading > .avatar-art")).not.toContain("border:");
  expect(rule(".message-heading .avatar-art[data-shape]")).toContain("transform: scale(1.5);");
  expect(rule(".message-heading .avatar-art[data-shape]")).toContain("transform-origin: center;");
  expect(rule(".message-body > header")).toContain("margin-bottom: var(--speaker-gap);");
  expect(rule(".message-body > header > time")).toContain("margin-inline-start: auto;");
  expect(rule(".message-body > header > time")).toContain("opacity: var(--header-time-opacity, 1);");
  expect(rule(".message-body > header > time")).toContain("pointer-events: var(--header-time-pointer, auto);");
  expect(rule(".message-body > header > time")).toContain("opacity var(--motion-fast) var(--motion-ease)");
  expect(rule(".message-actions")).toContain("transition: opacity var(--motion-fast) var(--motion-ease);");
  expect(css).toContain(".message:hover > .message-body > header > time {\n    --header-time-opacity: 0;\n    --header-time-pointer: none;\n  }");
  expect(css).toContain(".message > .message-body > header > time:focus-within {\n    --header-time-opacity: 1;\n    --header-time-pointer: auto;\n  }");
  expect(css).not.toMatch(/:has\([^)]*:has\(/);
});

it("两个编辑器的提及列表和当前候选各自关联", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => page(message)));
  render(<>{chat([member])}{chat([member])}</>);
  await screen.findAllByText(message.content);
  const inputs = screen.getAllByRole("textbox", { name: "消息" });
  for (const input of inputs) {
    fireEvent.change(input, { target: { value: "请 @林" } });
    fireEvent.keyDown(input, { key: "ArrowDown" });
  }
  const pickers = screen.getAllByRole("group", { name: "选择要提及的成员" });
  expect(pickers).toHaveLength(2);
  inputs.forEach((input, index) => {
    const button = within(pickers[index]).getByRole("button", { name: "林青" });
    expect(document.getElementById(input.getAttribute("aria-controls")!)).toContainElement(button);
    expect(document.getElementById(input.getAttribute("aria-activedescendant")!)).toBe(button);
  });
});

it("文件菜单支持方向键与首尾键导航，按 Esc 归还触发器焦点，点击外部关闭不抢回焦点", async () => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(page(message)));
  const view = openChat();
  await screen.findByText(message.content);
  const trigger = screen.getByRole("button", { name: "添加附件或引用文件、任务" });
  const input = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "消息" });

  trigger.focus();
  expect(trigger).toHaveAttribute("aria-expanded", "false");
  fireEvent.keyDown(trigger, { key: "ArrowDown" });
  expect(trigger).toHaveAttribute("aria-expanded", "true");

  const menu = screen.getByRole("menu", { name: "文件操作" });
  const attach = within(menu).getByRole("menuitem", { name: "添加附件" });
  const reference = within(menu).getByRole("menuitem", { name: "引用文件或任务" });
  expect(menu).toHaveFocus();
  expect(menu).toHaveAttribute("aria-activedescendant", attach.id);
  expect(attach).toHaveAttribute("data-active", "true");
  fireEvent.keyDown(menu, { key: "Escape", isComposing: true });
  fireEvent.keyDown(menu, { key: "ArrowDown", keyCode: 229 });
  expect(menu).toHaveAttribute("aria-activedescendant", attach.id);

  fireEvent.keyDown(menu, { key: "ArrowDown" });
  expect(menu).toHaveAttribute("aria-activedescendant", reference.id);
  expect(reference).toHaveAttribute("data-active", "true");
  fireEvent.keyDown(menu, { key: "ArrowDown" });
  expect(menu).toHaveAttribute("aria-activedescendant", attach.id);
  fireEvent.keyDown(menu, { key: "ArrowUp" });
  expect(menu).toHaveAttribute("aria-activedescendant", reference.id);
  fireEvent.keyDown(menu, { key: "Home" });
  expect(menu).toHaveAttribute("aria-activedescendant", attach.id);
  fireEvent.keyDown(menu, { key: "End" });
  expect(menu).toHaveAttribute("aria-activedescendant", reference.id);

  fireEvent.keyDown(menu, { key: "Escape" });
  expect(screen.queryByRole("menu", { name: "文件操作" })).toBeNull();
  expect(trigger).toHaveAttribute("aria-expanded", "false");
  expect(trigger).toHaveFocus();

  fireEvent.click(trigger);
  expect(screen.getByRole("menu", { name: "文件操作" })).toHaveFocus();
  fireEvent.pointerDown(trigger);
  fireEvent.click(trigger);
  expect(screen.queryByRole("menu", { name: "文件操作" })).toBeNull();

  fireEvent.click(trigger);
  expect(screen.getByRole("menu", { name: "文件操作" })).toHaveFocus();
  fireEvent.pointerDown(input);
  input.focus();
  fireEvent.click(input);
  expect(screen.queryByRole("menu", { name: "文件操作" })).toBeNull();
  expect(trigger).toHaveAttribute("aria-expanded", "false");
  expect(trigger).not.toHaveFocus();
  expect(input).toHaveFocus();

  fireEvent.click(trigger);
  expect(screen.getByRole("menu", { name: "文件操作" })).toBeVisible();
  view.rerender(<Chat {...chat([]).props} path="/api/v1/projects/p1/channels/c2" />);
  expect(screen.queryByRole("menu", { name: "文件操作" })).toBeNull();
});

it("引用满 16 项时禁用引用入口、方向键跳过禁用项并保留可读原因", async () => {
  const fullRefs = Array.from({ length: 16 }, (_, i) => ({ kind: "task", task_id: `ref-${i}`, title: `任务 ${i}` }));
  localStorage.setItem("aw:v1:draft:/api/v1/projects/p1/channels/c1", JSON.stringify({ content: "", recipients: [], references: fullRefs }));
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(page(message)));
  openChat();
  await screen.findByText(message.content);

  const trigger = screen.getByRole("button", { name: "添加附件或引用文件、任务" });
  trigger.focus();
  fireEvent.keyDown(trigger, { key: "ArrowDown" });

  const menu = screen.getByRole("menu", { name: "文件操作" });
  const attach = within(menu).getByRole("menuitem", { name: "添加附件" });
  const reference = within(menu).getByRole("menuitem", { name: "引用文件或任务" });
  expect(menu).toHaveFocus();
  expect(attach).toBeEnabled();
  expect(menu).toHaveAttribute("aria-activedescendant", attach.id);
  expect(attach).toHaveAttribute("data-active", "true");
  expect(reference).toBeDisabled();
  expect(reference).toHaveAccessibleDescription("文件和任务合计最多 16 项，请先移除一个来源。");
  expect(screen.getByRole("status", { name: "引用上限" })).toHaveTextContent("文件和任务合计最多 16 项，请先移除一个来源。");

  for (const key of ["ArrowDown", "ArrowUp", "End", "Home"]) {
    fireEvent.keyDown(menu, { key });
    expect(menu).toHaveAttribute("aria-activedescendant", attach.id);
    expect(reference).not.toHaveAttribute("data-active");
  }

  fireEvent.click(reference);
  expect(screen.queryByRole("dialog", { name: "引用文件或任务" })).toBeNull();
});

it("打开引用弹窗后按 Esc 关闭并回到消息输入框，保留草稿内容与选区", async () => {
  vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    if (url.includes("/references")) return Response.json({ items: [] });
    if (url.includes("/tasks")) return Response.json({ items: [] });
    return page(message);
  }));
  openChat();
  await screen.findByText(message.content);

  const input = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "消息" });
  input.focus();
  fireEvent.change(input, { target: { value: "核对导出表头和格式" } });
  input.setSelectionRange(2, 6);
  expect(input.selectionStart).toBe(2);
  expect(input.selectionEnd).toBe(6);

  fireEvent.click(screen.getByRole("button", { name: "添加附件或引用文件、任务" }));
  fireEvent.click(screen.getByRole("menuitem", { name: "引用文件或任务" }));
  const dialog = screen.getByRole("dialog", { name: "引用文件或任务" });
  const search = within(dialog).getByRole("searchbox", { name: "搜索项目文件" });
  expect(search).toHaveFocus();

  if (fireEvent.keyDown(search, { key: "Escape" }) && dialog instanceof HTMLDialogElement && dialog.open) {
    const cancel = new Event("cancel", { cancelable: true });
    if (fireEvent(dialog, cancel) && dialog.open) act(() => { dialog.close(); });
  }

  expect(dialog).not.toBeInTheDocument();
  expect(screen.queryByRole("dialog", { name: "引用文件或任务" })).toBeNull();
  expect(input).toHaveFocus();
  expect(input).toHaveValue("核对导出表头和格式");
  expect(input.selectionStart).toBe(2);
  expect(input.selectionEnd).toBe(6);
});

it("改用 Ctrl + Enter 后，按 Enter 换行，输入法确认不发出请求", async () => {
  const writes = captureMessage();
  const view = openChat();
  try {
    await screen.findByText(message.content);
    const input = screen.getByRole("textbox", { name: "消息" });
    act(() => setPreferences({ sendKey: "ctrl" }));
    expect(input).toHaveAttribute("placeholder", "描述任务，或 @ 提及 Bot · Ctrl + Enter 发送");
    expect(input).toHaveAccessibleDescription("发到 #导出。Ctrl + Enter 发送，Enter 换行");
    expect(screen.getByRole("button", { name: "发送" })).toHaveAccessibleDescription("发到 #导出。Ctrl + Enter 发送，Enter 换行");
    fireEvent.change(input, { target: { value: "新行" } });
    await readyToSend();
    expect(fireEvent.keyDown(input, { key: "Enter" })).toBe(true);
    fireEvent.keyDown(input, { key: "Enter", ctrlKey: true, isComposing: true });
    fireEvent.keyDown(input, { key: "Enter", ctrlKey: true, keyCode: 229 });
    fireEvent.keyDown(input, { key: "Enter", ctrlKey: true, repeat: true });
    expect(writes).toEqual([]);
    fireEvent.keyDown(input, { key: "Enter", ctrlKey: true });
    await within(screen.getByRole("region", { name: "消息时间线" })).findByText("新行");
    expect(writes.map(write => write.body)).toEqual([{ content: "新行" }]);
  } finally {
    view.unmount();
    localStorage.clear();
    restorePreferences();
  }
});

it("输入法组词期间按回车不发送消息，组词结束后按回车正常提交", async () => {
  const writes = captureMessage();
  openChat();
  await screen.findByText(message.content);

  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "核对交付清单" } });
  await readyToSend();

  fireEvent.compositionStart(input);
  fireEvent.keyDown(input, { key: "Enter" });
  fireEvent.keyDown(input, { key: "Enter", isComposing: true });
  expect(writes).toEqual([]);
  expect(input).toHaveValue("核对交付清单");

  fireEvent.compositionEnd(input);
  fireEvent.keyDown(input, { key: "Enter", isComposing: true });
  fireEvent.keyDown(input, { key: "Enter", keyCode: 229 });
  expect(writes).toEqual([]);
  expect(input).toHaveValue("核对交付清单");

  fireEvent.keyDown(input, { key: "Enter" });
  await within(screen.getByRole("region", { name: "消息时间线" })).findByText("核对交付清单");
  expect(writes.map(write => write.body)).toEqual([{ content: "核对交付清单" }]);
});

it("输入 / 懒加载技能并插入中性技能胶囊，工具栏仅保留加号与发送按钮", async () => {
  const skills = [
    {
      id: "sk-1",
      name: "summarize",
      description: "提炼当前讨论的结论、风险点与下一步待办事项并保持单行省略显示",
      path: "/skills/summarize/SKILL.md",
      source: "workspace",
      available: true,
    },
    {
      id: "sk-2",
      name: "review",
      description: "代码审查与回归核对",
      path: "/skills/review/SKILL.md",
      source: "workspace",
      available: true,
    },
  ];
  const fetchMock = vi.fn(async (url: string) => {
    if (url.startsWith("/api/v1/skills")) return Response.json({ items: skills, next_cursor: "" });
    return page(message);
  });
  vi.stubGlobal("fetch", fetchMock);
  const { container } = openChat();
  await screen.findByText(message.content);

  const form = screen.getByRole("form", { name: "发到 #导出" });
  const toolbarButtons = within(form).getAllByRole("button");
  expect(toolbarButtons.map(btn => btn.getAttribute("aria-label"))).toEqual([
    "添加附件或引用文件、任务",
    "发送",
  ]);
  expect(form).not.toHaveTextContent("@ to mention");
  expect(form).not.toHaveTextContent("/ for commands");

  const input = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "/su", selectionStart: 3, selectionEnd: 3 } });
  const picker = await screen.findByRole("group", { name: "选择技能" });
  const skillBtn = await within(picker).findByRole("button", { name: "/summarize" });
  expect(within(picker).getByText("技能")).toBeVisible();
  expect(skillBtn).toBeVisible();
  expect(fetchMock.mock.calls.some(([url]) => String(url).includes("/api/v1/skills") && String(url).includes("project_id=p1") && String(url).includes("channel_id=c1"))).toBe(true);

  fireEvent.click(skillBtn);
  expect(input).toHaveValue("/summarize ");
  expect(screen.queryByRole("group", { name: "选择技能" })).toBeNull();
  await waitFor(() => {
    expect(container.querySelector('.composer-token[data-kind="skill"]')).toHaveTextContent("/summarize");
  });
});

it("输入 @ 默认分类展示本频道 Bot 与任务，输入文件名可 @ 出文件并展示在输入框上方胶囊栏", async () => {
  const writes: unknown[] = [];
  const task: Task = {
    ...scope,
    id: "t-export",
    title: "整理季度导出报告并核对所有字段口径避免超长任务标题换行",
    status: "running",
    revision: 2,
    assignee_member_id: member.id,
  };
  const fileRef = {
    kind: "file" as const,
    copy_id: "copy-1",
    copy_name: "项目原目录",
    path: "assets/tea-towel-reorder.xlsx",
  };
  const fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
    if (url.endsWith("/policy")) return Response.json({});
    if (url.includes("/references")) return Response.json({ items: [fileRef] });
    if (init?.method === "POST") {
      const body = JSON.parse(String(init.body));
      writes.push(body);
      return Response.json({ message: { ...message, ...body, id: "m-file", sequence: 2, source_kind: "local_user_chat" }, deliveries: [] });
    }
    return page(message);
  });
  vi.stubGlobal("fetch", fetchMock);
  render(
    <Chat
      {...chat([
        { ...member, role: "超长角色简介用于验证弹出框中的说明文本始终保持单行省略号显示绝不换行", model: "claude-sonnet" },
        whale,
      ]).props}
      tasksById={new Map([[task.id, task]])}
    />,
  );
  await screen.findByText(message.content);

  const input = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "@", selectionStart: 1, selectionEnd: 1 } });
  const picker = screen.getByRole("group", { name: "选择要提及的成员" });
  expect(within(picker).getByText("本频道 Bot")).toBeVisible();
  expect(within(picker).getByText("任务")).toBeVisible();
  expect(within(picker).getByRole("button", { name: /^林青/ })).toBeVisible();
  expect(within(picker).getByRole("button", { name: new RegExp(task.title) })).toBeVisible();

  fireEvent.change(input, { target: { value: "核对 @tea-towel", selectionStart: 13, selectionEnd: 13 } });
  const fileButton = await within(picker).findByRole("button", { name: "项目原目录 assets/tea-towel-reorder.xlsx" });
  expect(within(picker).getByText("文件")).toBeVisible();

  fireEvent.click(fileButton);
  expect(input).toHaveValue("核对 ");
  expect(screen.queryByRole("group", { name: "选择要提及的成员" })).toBeNull();
  const tray = screen.getByRole("list", { name: "聊天框文件与附件" });
  expect(within(tray).getByText("tea-towel-reorder.xlsx")).toBeVisible();
  expect(within(tray).getByRole("button", { name: "移除引用 项目原目录 assets/tea-towel-reorder.xlsx" })).toBeVisible();

  fireEvent.change(input, { target: { value: "核对表格内容", selectionStart: 6, selectionEnd: 6 } });
  await readyToSend();
  fireEvent.keyDown(input, { key: "Enter" });
  await within(screen.getByRole("region", { name: "消息时间线" })).findByText("核对表格内容");
  expect(writes).toEqual([{ content: "核对表格内容", references: [fileRef] }]);
});

it("胶囊后删去尾随空格重新打开候选框，再次按退格整块删除胶囊并解绑收件人", async () => {
  const writes = captureMessage();
  const { container } = render(chat([whale, member]));
  await screen.findByText(message.content);

  const input = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "请 @蓝", selectionStart: 4, selectionEnd: 4 } });
  fireEvent.click(screen.getByRole("button", { name: "蓝鲸" }));
  await readyToSend();
  expect(input).toHaveValue("请 @蓝鲸 ");

  expect(screen.queryByRole("group", { name: "选择要提及的成员" })).toBeNull();

  fireEvent.change(input, { target: { value: "请 @蓝鲸", selectionStart: 5, selectionEnd: 5 } });
  expect(screen.getByRole("group", { name: "选择要提及的成员" })).toBeVisible();

  input.setSelectionRange(5, 5);
  fireEvent.keyDown(input, { key: "Backspace" });
  expect(input).toHaveValue("请 ");
  expect(container.querySelector(".composer-token")).toBeNull();
  expect(screen.queryByRole("group", { name: "选择要提及的成员" })).toBeNull();

  fireEvent.change(input, { target: { value: "请确认版本说明", selectionStart: 7, selectionEnd: 7 } });
  await readyToSend();
  fireEvent.keyDown(input, { key: "Enter" });
  await within(screen.getByRole("region", { name: "消息时间线" })).findByText("请确认版本说明");
  expect(writes.map(write => write.body)).toEqual([{ content: "请确认版本说明" }]);
});

it("从 @ 选择任务不误报普通 @ 提示，跨类型替换重开胶囊正确解绑旧绑定，且保留并发附件更新、防抖清空与 16 项上限空态", async () => {
  const writes: unknown[] = [];
  const task: Task = {
    ...scope,
    id: "t-sync",
    title: "核对导出口径",
    status: "running",
    revision: 2,
    assignee_member_id: member.id,
  };
  const matchingBot: Member = { ...whale, role: "核对导出口径" };
  const whaleFile = {
    kind: "file" as const,
    copy_id: "copy-1",
    copy_name: "项目原目录",
    path: "sheets/蓝鲸.xlsx",
  };
  const teaFile = {
    kind: "file" as const,
    copy_id: "copy-1",
    copy_name: "项目原目录",
    path: "sheets/tea-towel-reorder.xlsx",
  };
  const fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
    if (url.endsWith("/policy")) return Response.json({});
    if (url.includes("/references")) {
      const q = new URL(url, "http://localhost").searchParams.get("q") ?? "";
      if (q.includes("蓝鲸")) return Response.json({ items: [whaleFile] });
      if (q.includes("tea")) return Response.json({ items: [teaFile] });
      return Response.json({ items: [] });
    }
    if (init?.method === "POST") {
      const body = JSON.parse(String(init.body));
      writes.push(body);
      return Response.json({ message: { ...message, ...body, id: "m-cross", sequence: 2, source_kind: "local_user_chat" }, deliveries: [] });
    }
    return page(message);
  });
  vi.stubGlobal("fetch", fetchMock);
  const view = render(
    <Chat
      {...chat([matchingBot, member]).props}
      tasksById={new Map([[task.id, task]])}
    />,
  );
  await screen.findByText(message.content);

  const input = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "@核对", selectionStart: 3, selectionEnd: 3 } });
  const picker = screen.getByRole("group", { name: "选择要提及的成员" });
  fireEvent.click(within(picker).getByRole("button", { name: /^核对导出口径/ }));
  expect(input).toHaveValue("@核对导出口径 ");
  expect(screen.queryByText(/未指定收件人/)).toBeNull();

  fireEvent.change(input, { target: { value: "@核对导出口径", selectionStart: 7, selectionEnd: 7 } });
  const reopenedTask = screen.getByRole("group", { name: "选择要提及的成员" });
  const draftKey = "aw:v1:draft:/api/v1/projects/p1/channels/c1";
  const currentStored = JSON.parse(localStorage.getItem(draftKey) || "{}");
  localStorage.setItem(draftKey, JSON.stringify({
    ...currentStored,
    attachments: [{ id: "att-bg", markdown: "[note.txt](/api/v1/projects/p1/channels/c1/attachments/att-bg/content)" }],
  }));
  act(() => {
    window.dispatchEvent(new Event("aw:draft-changed"));
  });
  fireEvent.click(within(reopenedTask).getByRole("button", { name: /^蓝鲸/ }));
  await readyToSend();
  expect(input).toHaveValue("@蓝鲸 ");
  expect(screen.getByRole("button", { name: "note.txt" })).toBeVisible();
  expect(screen.queryByRole("button", { name: /移除引用 任务/ })).toBeNull();

  fireEvent.change(input, { target: { value: "@蓝鲸", selectionStart: 3, selectionEnd: 3 } });
  const reopenedBot = screen.getByRole("group", { name: "选择要提及的成员" });
  const whaleFileBtn = await within(reopenedBot).findByRole("button", { name: "项目原目录 sheets/蓝鲸.xlsx" });
  fireEvent.click(whaleFileBtn);
  expect(input).toHaveValue("");
  expect(screen.queryByRole("button", { name: /移除收件人/ })).toBeNull();
  expect(within(screen.getByRole("list", { name: "聊天框文件与附件" })).getByText("蓝鲸.xlsx")).toBeVisible();

  fireEvent.change(input, { target: { value: "核对 @tea", selectionStart: 7, selectionEnd: 7 } });
  const filePicker = screen.getByRole("group", { name: "选择要提及的成员" });
  expect(await within(filePicker).findByRole("button", { name: "项目原目录 sheets/tea-towel-reorder.xlsx" })).toBeVisible();
  fireEvent.change(input, { target: { value: "核对 @other", selectionStart: 9, selectionEnd: 9 } });
  expect(within(filePicker).queryByRole("button", { name: /tea-towel-reorder\.xlsx/ })).toBeNull();
  fireEvent.keyDown(input, { key: "Escape" });

  fireEvent.change(input, { target: { value: "最终发送正文", selectionStart: 6, selectionEnd: 6 } });
  await readyToSend();
  fireEvent.keyDown(input, { key: "Enter" });
  await within(screen.getByRole("region", { name: "消息时间线" })).findByText("最终发送正文");
  expect(writes).toEqual([{
    content: "最终发送正文\n\n[note.txt](/api/v1/projects/p1/channels/c1/attachments/att-bg/content)",
    attachment_ids: ["att-bg"],
    references: [whaleFile],
  }]);

  view.unmount();
  const fullRefs = Array.from({ length: 16 }, (_, i) => ({ kind: "task", task_id: `ref-${i}`, title: `任务 ${i}` }));
  localStorage.setItem(draftKey, JSON.stringify({ content: "", recipients: [], references: fullRefs }));
  render(<Chat {...chat([whale]).props} />);
  await screen.findByText(message.content);
  const fullInput = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "消息" });
  fireEvent.change(fullInput, { target: { value: "@不存在文件", selectionStart: 6, selectionEnd: 6 } });
  expect(screen.getByText("没有其他匹配的成员")).toBeVisible();
  expect(screen.queryByText("正在查找…")).toBeNull();
});

it("子区默认保留换人等任务指令，显式选定的运行随草稿恢复", async () => {
  const writes: unknown[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, options?: RequestInit) => {
    if (url.endsWith("/messages") && options?.method === "POST") {
      const body = JSON.parse(String(options.body));
      writes.push(body);
      return Response.json({ message: { ...message, ...body, id: "sent-" + writes.length, sequence: writes.length, source_kind: "local_user_chat" } });
    }
    return page();
  }));
  const props: Parameters<typeof Chat>[0] = { ...chat([member]).props, subareaId: "area", runTargets: {
    items: [{ task_id: "area", turn_id: "owner", member_id: "a", state: "running", delegated: false, steerable: true }],
    retry: vi.fn(), loading: false, failed: false,
  } };
  const first = render(<Chat {...props} />);
  const choose = () => screen.getByRole("combobox", { name: "消息目标" });
  const field = () => screen.getByRole("textbox", { name: "消息" });
  expect(choose()).toHaveValue("");
  fireEvent.change(field(), { target: { value: "交给其他成员" } });
  fireEvent.keyDown(field(), { key: "Enter" });
  await waitFor(() => expect(field()).toHaveValue(""));
  expect(writes).toEqual([{ content: "交给其他成员", subarea_id: "area" }]);
  fireEvent.change(choose(), { target: { value: "owner" } });
  fireEvent.change(field(), { target: { value: "补充一项" } });
  first.unmount();
  const view = render(<Chat {...props} />);
  expect(choose()).toHaveValue("owner");
  expect(field()).toHaveValue("补充一项");
  view.rerender(<Chat {...props} runTargets={props.runTargets && { ...props.runTargets, failed: true }} />);
  expect(screen.getByText(/暂时无法核对当前运行/)).toBeVisible();
  fireEvent.keyDown(field(), { key: "Enter" });
  expect(writes).toHaveLength(1);
  view.rerender(<Chat {...props} />);
  fireEvent.keyDown(field(), { key: "Enter" });
  await waitFor(() => expect(writes[1]).toEqual({ content: "补充一项", subarea_id: "area", queue_turn_id: "owner" }));
});

it("插话回落结束时收件人和消息状态不再显示排队", async () => {
  const notes: Message[] = (["delivered", "failed"] as const).map((status, index) => ({
    ...message, sequence: index + 1, id: "fallback-" + index, content: "补充要求" + index,
    source_kind: "local_user_chat", sender_id: "user", recipient_member_ids: [member.id],
    route: { status: "resolved", steer_state: "rejected", queue_state: "settled",
      delivery_outcomes: [{ recipient_member_id: member.id, status, reason: index ? "成员未确认接收此消息" : "" }] },
  }));
  vi.stubGlobal("fetch", vi.fn(async () => page(...notes)));
  openChat();
  const rows = await screen.findAllByLabelText("消息路由状态");
  expect(rows).toHaveLength(2);
  expect(rows[0]).toHaveTextContent("成员已收到后续消息");
  expect(rows[0]).not.toHaveTextContent("已投递");
  expect(rows[1]).toHaveTextContent("后续投递失败");
  expect(rows[1]).toHaveTextContent("林青 投递失败 · 成员未确认接收此消息");
  for (const row of rows) expect(row).not.toHaveTextContent(/排队|已排到下一轮|已补充到当前轮/);
});

it("委派目标切回普通聊天后手动补充到当前对话只清除已发送的草稿", async () => {
  const posts: unknown[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit) => {
    if (url.endsWith("/policy")) return Response.json({ ...scope, revision: 1 });
    if (init.method !== "POST") return page();
    const body = JSON.parse(String(init.body));
    posts.push(body);
    return Response.json({ message: { ...message, ...body, sender_id: "user", source_kind: "local_user_chat" }, deliveries: [] });
  }));
  const activity = applyLiveActivity(new Map(), JSON.stringify({ ...scope, turn_id: "chat", member_id: member.id,
    sequence: 1, replace: true, state: "running", phase: "responding", steerable: true }), "p1", "c1");
  render(<Chat {...chat([member]).props} activity={activity} activityFresh mention={{ id: member.id, ticket: 1 }} runTargets={{
    items: [{ task_id: "task", turn_id: "work", member_id: member.id, state: "running", delegated: true, steerable: true }],
    retry: vi.fn(), loading: false, failed: false,
  }} />);
  const chooser = await screen.findByRole("combobox", { name: "消息目标" });
  expect(screen.getByRole("textbox", { name: "消息" })).toHaveValue("@林青 ");
  expect(chooser).toHaveValue("work");
  fireEvent.change(chooser, { target: { value: "" } });
  const field = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(field, { target: { value: "补充一条新信息" } });
  const steer = await screen.findByRole("button", { name: "补充到林青的当前回复" });
  await waitFor(() => expect(steer).toBeEnabled());
  fireEvent.click(steer);
  await waitFor(() => expect(posts).toEqual([{ content: "补充一条新信息", recipient_member_ids: [member.id], steer_turn_id: "chat" }]));
  await waitFor(() => expect(field).toHaveValue(""));
});

it("消息流跨消息悬停热切换同一时刻仅开一张只读卡，输入草稿不破坏历史正文节点且零悬停请求", async () => {
  const first: Message = {
    ...message, id: "hc-1", sequence: 1, content: "请 @林青 检查 https://docs.example.com/spec",
    recipient_member_ids: [member.id],
  };
  const second: Message = {
    ...message, id: "hc-2", sequence: 2, content: "已关联 #导出月报 CSV",
    references: [{ kind: "task", task_id: "t1", title: "导出月报 CSV", revision: 2 }],
  };
  const task: Task = {
    ...scope, id: "t1", title: "导出月报 CSV", status: "running", revision: 2, assignee_member_id: member.id,
    created_at: message.created_at,
  };
  const fetcher = vi.fn(async () => page(first, second));
  vi.stubGlobal("fetch", fetcher);

  render(<Chat {...chat([member]).props} tasksById={new Map([[task.id, task]])} />);
  await screen.findByText(/检查/);
  const callsAfterLoad = fetcher.mock.calls.length;

  const mention = document.querySelector('mark[data-member-id="a"]')!;
  const taskRef = document.querySelector('span[data-task-id="t1"]')!;
  const link = screen.getByRole("link", { name: "https://docs.example.com/spec" });
  expect(mention).toBeTruthy();
  expect(taskRef).toBeTruthy();

  const field = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(field, { target: { value: "正在输入草稿" } });
  expect(document.querySelector('mark[data-member-id="a"]')).toBe(mention);
  expect(document.querySelector('span[data-task-id="t1"]')).toBe(taskRef);

  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
  try {
    fireEvent.pointerEnter(mention, { pointerType: "mouse", buttons: 0 });
    act(() => vi.advanceTimersByTime(500));
    expect(screen.getAllByRole("dialog")).toHaveLength(1);
    expect(screen.getByRole("dialog", { name: "成员预览 林青" })).toBeInTheDocument();

    fireEvent.pointerLeave(mention, { pointerType: "mouse" });
    fireEvent.pointerEnter(taskRef, { pointerType: "mouse", buttons: 0 });
    expect(screen.queryByRole("dialog", { name: "成员预览 林青" })).toBeNull();
    expect(screen.getAllByRole("dialog")).toHaveLength(1);
    expect(screen.getByRole("dialog", { name: "任务预览 导出月报 CSV" })).toBeInTheDocument();

    fireEvent.pointerLeave(taskRef, { pointerType: "mouse" });
    fireEvent.pointerEnter(link, { pointerType: "mouse", buttons: 0 });
    expect(screen.getAllByRole("dialog")).toHaveLength(1);
    expect(screen.getByRole("dialog", { name: "外部链接预览 docs.example.com" })).toBeInTheDocument();
  } finally {
    vi.useRealTimers();
  }
  expect(fetcher.mock.calls.length).toBe(callsAfterLoad);
});

it.each([0, 44])("顶栏遮挡 %ipx 时对话刻度按提问定位，优先显示原问题的回复，拖动气泡只显示日期", async inset => {
  const observers = new Set<() => void>();
  vi.stubGlobal("ResizeObserver", class {
    constructor(readonly update: () => void) {}
    observe() { observers.add(this.update); }
    disconnect() { observers.delete(this.update); }
  });
  vi.stubGlobal("matchMedia", (media: string) => ({ matches: media.includes("pointer: fine"), addEventListener() {}, removeEventListener() {} }));
  const first: Message = { ...message, id: "q1", source_kind: "local_user_chat", sender_id: "user", content: "能发布吗" };
  const second = { ...first, id: "q2", sequence: 2, content: "更新了吗", created_at: "2026-12-03T10:00:00" };
  const reply = { ...message, id: "r1", sequence: 3, reply_to_message_id: first.id, created_at: second.created_at };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(page(reply, second, first)));
  openChat();
  const row = (await screen.findByText("能发布吗")).closest("article")!;
  const list = screen.getByRole("region", { name: "消息时间线" });
  list.style.paddingTop = inset + "px";
  let top = 0;
  Object.defineProperties(list, {
    clientWidth: { value: 400 },
    clientHeight: { value: 200 + inset },
    scrollHeight: { value: 900 + inset },
    scrollTop: { get: () => top, set: n => { top = Math.min(n, 700); } },
  });
  row.getBoundingClientRect = () => new DOMRect(0, inset + 60 - top, 400, 80);
  const dates = within(list).getAllByRole("separator");
  dates[0].getBoundingClientRect = () => new DOMRect(0, inset + 10 - top, 400, 20);
  dates[1].getBoundingClientRect = () => new DOMRect(0, inset + 410 - top, 400, 20);
  act(() => { observers.forEach(update => update()); });
  const mark = within(list).getByRole("button", { name: "跳转到第 1 轮提问" });
  act(() => list.focus());
  const reading = list.scrollTop;
  act(() => mark.focus());
  expect(mark).toHaveFocus();
  expect(list.scrollTop).toBe(reading);
  expect(screen.getByRole("tooltip")).toHaveTextContent("问 能发布吗 答 请确认版本");
  fireEvent.keyDown(mark, { key: "ArrowDown" });
  const next = within(list).getByRole("button", { name: "跳转到第 2 轮提问" });
  expect(next).toHaveFocus();
  expect(screen.getByRole("tooltip")).toHaveTextContent(/^问 更新了吗$/);
  fireEvent.keyDown(next, { key: "ArrowUp" });
  expect(mark).toHaveFocus();
  fireEvent.click(mark, { detail: 0 });
  expect(row).toHaveAttribute("aria-current", "location");
  expect(row).toHaveFocus();
  expect(list.scrollTop).toBe(60);
  act(() => list.focus());
  fireEvent.pointerEnter(mark);
  fireEvent.click(mark, { detail: 1 });
  expect(list).toHaveFocus();
  fireEvent.pointerLeave(mark);
  const thumb = list.querySelector<HTMLElement>(".scroll-thumb")!;
  const track = thumb.parentElement!;
  expect(track.style.height).toBe("194px");
  track.setPointerCapture = vi.fn();
  fireEvent.pointerDown(thumb, { pointerId: 1, button: 0, clientY: 20 });
  expect(screen.getByRole("tooltip")).toHaveTextContent("2026年12月2日");
  fireEvent.pointerMove(track, { pointerId: 1, clientY: 180 });
  expect(screen.getByRole("tooltip")).toHaveTextContent("2026年12月3日");
  fireEvent.lostPointerCapture(track, { pointerId: 1 });
  expect(screen.queryByRole("tooltip")).toBeNull();
});

it("群聊 @everyone 显示当前活跃名单，成员变更不会扩大已选的收件范围", async () => {
  const writes = captureMessage();
  const former = { ...member, id: "former", name: "旧人", status: "left" as const };
  const team = [member, whale, former];
  const props = chat(team).props;
  const { rerender } = render(<Chat {...props} botGroup />);
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "核对 @everyone" } });
  fireEvent.click(screen.getByRole("button", { name: /@everyone/ }));
  expect(input).toHaveValue("核对 @林青 @蓝鲸 ");
  expect(screen.queryByRole("group", { name: "指定成员" })).toBeNull();
  rerender(<Chat {...props} botGroup members={[...team, { ...member, id: "new", name: "新人" }]} />);
  await readyToSend();
  fireEvent.keyDown(input, { key: "Enter" });
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0].body).toEqual({ content: "核对 @林青 @蓝鲸", recipient_member_ids: [member.id, whale.id] });
});

it("只有群聊开头未绑定收件人的 @everyone 提示群发", async () => {
  captureMessage();
  const props = chat([member, whale]).props;
  const { rerender } = render(<Chat {...props} botGroup />);
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "@everyone 核对材料" } });
  expect(screen.getByText("将发送给群内全部 Bot")).toBeVisible();
  fireEvent.change(input, { target: { value: "@林青 @蓝鲸 核对材料" } });
  expect(screen.getByText("将按开头 @ 的群成员名称发送")).toBeVisible();
  fireEvent.change(input, { target: { value: "消息中有 @everyone 这个词" } });
  expect(screen.getByText(/未指定收件人/)).toBeVisible();
  rerender(<Chat {...props} />);
  fireEvent.change(input, { target: { value: "@everyone 核对材料" } });
  expect(screen.getByText(/未指定收件人/)).toBeVisible();
  fireEvent.change(input, { target: { value: "@everyone" } });
  expect(screen.queryByRole("button", { name: /@everyone/ })).toBeNull();
});

it("群聊开头的群发词和曾用名不指向同名的其他 Bot，已核对的收件人和正文可分别打开", async () => {
  const open = vi.fn();
  const avatar = { shape: "star", tint: "blue" };
  const bots = [
    { id: "original", name: "林青", avatar }, { id: "review", name: "蓝鲸", avatar },
    { id: "another", name: "小青", avatar }, { id: "outside", name: "everyone", avatar },
  ];
  const members = [{ ...member, bot_id: bots[0].id }, { ...whale, bot_id: bots[1].id }];
  const ids = members.map(item => item.id);
  const sent: Message = { ...message, sender_id: "self", source_kind: "local_user_chat",
    content: "@everyone，给 everyone 留言", recipient_member_ids: ids };
  const renamed = { ...sent, id: "m2", sequence: 2, content: "@小青 @小青 @蓝鲸 核对，也问问小青。" };
  const missing = { ...sent, id: "m3", sequence: 3, content: "@小青 核对", recipient_member_ids: ["missing"] };
  const confirmed = { ...sent, id: "m4", sequence: 4, content: "@林青，@林青 @蓝鲸 核对" };
  const exchanged = { ...confirmed, id: "m5", sequence: 5, recipient_member_ids: [whale.id, member.id] };
  const reply = { ...message, id: "m6", sequence: 6, content: "@小青 收到" };
  vi.stubGlobal("fetch", vi.fn(async () => page(reply, exchanged, confirmed, missing, renamed, sent)));
  render(<BotLinks bots={bots} members={members} onOpen={open}>
    <Chat {...chat(members).props} botGroup />
  </BotLinks>);
  const rows = await screen.findAllByRole("article");
  const bodies = rows.map(row => row.querySelector<HTMLElement>(".chat-markdown p")!);
  expect(bodies.map(item => item.textContent)).toEqual([sent, renamed, missing, confirmed, exchanged, reply].map(item => item.content));
  const links = bodies.map(item => within(item).queryAllByRole("button"));
  expect(links.map(list => list.map(link => link.textContent))).toEqual([
    ["everyone"], ["@蓝鲸", "小青"], [], ["@林青", "@蓝鲸"], [], ["@小青"],
  ]);
  const recipients = [rows[0], rows[1], rows[2], rows[4]].map(row => row.querySelector<HTMLElement>(".message-mentions")!);
  expect(recipients.map(item => item.textContent)).toEqual(["@林青@蓝鲸", "@林青", "@成员 missing", "@蓝鲸@林青"]);
  fireEvent.click(within(recipients[0]).getByRole("button", { name: "查看 Bot 林青" }));
  fireEvent.click(within(recipients[0]).getByRole("button", { name: "查看 Bot 蓝鲸" }));
  fireEvent.click(within(recipients[1]).getByRole("button", { name: "查看 Bot 林青" }));
  expect(within(recipients[2]).queryByRole("button")).toBeNull();
  fireEvent.click(within(recipients[3]).getByRole("button", { name: "查看 Bot 蓝鲸" }));
  fireEvent.click(within(recipients[3]).getByRole("button", { name: "查看 Bot 林青" }));
  for (const link of links.flat()) fireEvent.click(link);
  expect(open.mock.calls).toEqual([
    ["original"], ["review"], ["original"], ["review"], ["original"],
    ["outside"], ["review"], ["another"], ["original"], ["review"], ["another"],
  ]);
});

it("群聊进退通知可切换语言，保留历史名称和同文的普通消息", async () => {
  const joined: Message = { ...message, source_kind: "platform", content: "小青 加入了群聊" };
  const left = { ...joined, id: "m2", sequence: 2, content: "小青 退出了群聊" };
  const unknown = { ...joined, id: "m3", sequence: 3, sender_id: "missing" };
  const ordinary = { ...message, id: "m4", sequence: 4, content: joined.content };
  vi.stubGlobal("fetch", vi.fn(async () => page(ordinary, unknown, left, joined)));
  const open = vi.fn();
  const avatar = { shape: "star", tint: "blue" };
  const bots = [{ id: "original", name: "林青", avatar }, { id: "another", name: "小青", avatar }];
  const members = [{ ...member, bot_id: bots[0].id }];
  const pageView = () => <BotLinks bots={bots} members={members} onOpen={open}>
    <Chat {...chat(members).props} botGroup />
  </BotLinks>;
  const view = render(pageView());
  const rows = await screen.findAllByRole("article");
  expect(rows).toHaveLength(4);
  const events = rows.slice(0, 3).map(row => row.querySelector<HTMLElement>(".member-notice-text")!);
  expect(events[0]).toHaveTextContent(/^小青 加入了群聊$/);
  expect(events[1]).toHaveTextContent(/^小青 退出了群聊$/);
  expect(events[1]).toBeVisible();
  fireEvent.click(within(events[0]).getByRole("button", { name: "查看 Bot 小青（林青）" }));
  try {
    await act(async () => { await setLocale("en-US"); });
    view.rerender(pageView());
    expect(events[0]).toHaveTextContent(/^小青 joined the group$/);
    expect(events[1]).toHaveTextContent(/^小青 left the group$/);
    expect(events[2]).toHaveTextContent(/^小青 joined the group$/);
    for (const event of events) expect(event).toBeVisible();
    fireEvent.click(within(events[1]).getByRole("button", { name: "View Bot 小青 (林青)" }));
    expect(within(events[2]).queryByRole("button")).toBeNull();
    const body = rows[3].querySelector<HTMLElement>(".chat-markdown")!;
    expect(body).toBeVisible();
    expect(body.textContent).toBe(ordinary.content);
    fireEvent.click(within(body).getByRole("button", { name: "View Bot 小青" }));
    expect(open.mock.calls).toEqual([["original"], ["original"], ["another"]]);
  } finally {
    await act(async () => { await setLocale("zh-CN"); });
  }
});

it.each(["核对导出口径", "everyone"])("群聊里用 @ 选择任务 %s 不会变成点名或群发", async title => {
  const writes = captureMessage();
  const task: Task = { ...scope, id: "t-sync", title, status: "running", revision: 2, assignee_member_id: member.id };
  render(<Chat {...chat([member, whale]).props} botGroup tasksById={new Map([[task.id, task]])} />);
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "@", selectionStart: 1, selectionEnd: 1 } });
  const picker = screen.getByRole("group", { name: "选择要提及的成员" });
  fireEvent.click(within(picker).getByRole("button", { name: new RegExp("^" + title) }));
  expect(input).toHaveValue("#" + title + " ");
  expect(screen.queryByText(/将按开头|将发送给群内|未指定收件人/)).toBeNull();
  await readyToSend();
  fireEvent.keyDown(input, { key: "Enter" });
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0].body).toEqual({ content: "#" + title, references: [{ kind: "task", task_id: task.id, title, revision: 2 }] });
});

it("群聊恢复 @everyone 任务旧草稿时保留引用和原文，不提示全员投递", async () => {
  const writes = captureMessage();
  const references = [{ kind: "task", task_id: "t-sync", title: "everyone", revision: 2 }];
  const content = "@everyone 看一下进度";
  const props = chat([member, whale]).props;
  localStorage.setItem("aw:v1:draft:" + props.path, JSON.stringify({ content, references, recipients: [] }));
  render(<Chat {...props} botGroup />);
  await screen.findByText(message.content);
  expect(screen.getByRole("textbox", { name: "消息" })).toHaveValue(content);
  expect(screen.queryByText(/将按开头|将发送给群内/)).toBeNull();
  await readyToSend();
  fireEvent.click(screen.getByRole("button", { name: "发送" }));
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0].body).toEqual({ content, references });
});

it("群聊满七分钟和跨日分段，逐条菜单保留完整时间和原发言人", async () => {
  const first = { ...message, created_at: "2026-12-02T23:45:00" };
  const second = { ...message, id: "m2", sequence: 2, sender_id: whale.id, content: "我来核对", created_at: "2026-12-02T23:51:59" };
  const joined: Message = { ...message, id: "m3", sequence: 3, source_kind: "platform", content: "林青 加入了群聊", created_at: "2026-12-02T23:58:59" };
  const mine: Message = { ...message, id: "m4", sequence: 4, source_kind: "local_user_chat", sender_id: "me", content: "继续", created_at: "2026-12-03T00:01:00" };
  const quoted = { ...second, id: "m5", sequence: 5, reply_to_message_id: first.id, quote_excerpt: first.content, created_at: "2026-12-03T00:01:01" };
  const messages = [first, second, joined, mine, quoted];
  vi.stubGlobal("fetch", vi.fn(async () => page(...messages)));
  render(<Chat {...chat([member, whale]).props} botGroup browserSharing />);
  const rows = await screen.findAllByRole("article");
  expect(rows).toHaveLength(messages.length);
  expect(screen.queryByRole("button", { name: "分享网页" })).toBeNull();
  expect(rows[2]).toHaveAttribute("data-message", joined.id);
  const notice = rows[2].querySelector<HTMLElement>(".member-notice-text")!;
  expect(notice).toBeVisible();
  expect(notice.textContent).toBe(joined.content);
  const identity = within(notice).getByRole("button", { name: "查看成员 " + member.name });
  expect(identity).toBeVisible();
  expect(within(identity).getByText("林青")).toBeVisible();
  const portrait = identity.querySelector("svg.avatar-art[data-shape]")!;
  const sender = within(rows[0]).getByRole("button", { name: "成员头像 " + member.name });
  const original = sender.querySelector("svg.avatar-art[data-shape]")!;
  expect(portrait).toBeVisible();
  expect(original).toBeVisible();
  expect(portrait.getAttribute("data-shape")).toBe(original.getAttribute("data-shape"));
  expect(portrait.getAttribute("fill")).toBe(original.getAttribute("fill"));
  expect(screen.getAllByRole("separator").map(node => node.querySelector("time")?.dateTime)).toEqual(
    [first.created_at, joined.created_at, mine.created_at]);
  expect(screen.queryByRole("button", { name: /^发送于 / })).toBeNull();
  for (const [index, row] of rows.entries()) {
    const stamp = "发送于 " + new Date(messages[index].created_at).toLocaleString("zh-CN");
    expect(row).toHaveAccessibleDescription(stamp);
    fireEvent.click(within(row).getByRole("button", { name: "消息操作" }));
    const menu = screen.getByRole("menu", { name: "消息操作" });
    expect(within(menu).getByText(stamp)).toBeVisible();
    expect(within(menu).getByRole("menuitem", { name: "回复" })).toBeEnabled();
    fireEvent.keyDown(menu, { key: "Escape" });
  }
  for (const [row, author] of [[rows[0], "林青"], [rows[1], "蓝鲸"], [rows[4], "蓝鲸"]] as const) {
    expect(within(row).getByRole("button", { name: "成员头像 " + author })).toBeVisible();
    expect(within(row).getByText(author)).toBeVisible();
  }
  expect(within(rows[4]).getByRole("button", { name: first.content })).toHaveAccessibleDescription("跳转到林青的原消息");
});

it("群聊的任务子区仍逐条显示时间", async () => {
  const taskMessage = { ...message, task_id: "task", subarea_id: "task" };
  vi.stubGlobal("fetch", vi.fn(async () => page(taskMessage)));
  render(<Chat {...chat([member]).props} botGroup subareaId="task" />);
  const row = await screen.findByRole("article");
  expect(within(row).getByRole("button", { name: /^发送于 / })).toBeVisible();
  expect(screen.getByRole("separator")).toHaveTextContent("2026年12月2日");
});

it("名册查询断线时隐藏当前职责和入口，重连后迟到结果不能覆盖新身份", async () => {
  const bot = { id: "peer", name: "小圆", avatar: { shape: "star", tint: "blue" } };
  const direct = { id: "chat-a", bot_id: "lead", bot_name: "总管", bot_avatar: bot.avatar,
    title: "公开名册", unread: 0, created_at: scope.created_at, updated_at: scope.created_at };
  const path = "/api/v1/direct-chats/" + direct.id;
  const notice: Message = { id: "notice", project_id: "", direct_chat_id: direct.id, sequence: 1,
    source_kind: "platform", sender_id: "platform", content: "查询时在当前工作区找到了「小圆」。", created_at: scope.created_at, has_bot_lookup: true };
  const result = { chat_id: direct.id, message_id: notice.id, state: "found", name: bot.name, bot_id: bot.id };
  let release!: (response: Response) => void;
  const pending = new Promise<Response>(resolve => { release = resolve; });
  const read = vi.fn<() => Promise<Response>>()
    .mockResolvedValueOnce(Response.json({ ...result, public_role: "整理材料" }))
    .mockReturnValueOnce(pending)
    .mockResolvedValueOnce(Response.json({ ...result, public_role: "审核清单" }));
  vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    if (url === path + "/bot-lookups/notice") return read();
    return page(notice);
  }));
  const view = (online: boolean, readOnly = false) => <BotLinks bots={[bot]} onOpen={vi.fn()}>
    <Chat {...chat([]).props} path={path} direct={{ ...direct, read_only: readOnly }} activityFresh={online} />
  </BotLinks>;
  const mounted = render(view(true));
  expect(await screen.findByText("整理材料")).toBeVisible();
  mounted.rerender(view(false));
  expect(screen.queryByText("整理材料")).toBeNull();
  expect(screen.queryByRole("button", { name: "查看 Bot 小圆" })).toBeNull();
  expect(screen.getByText(notice.content)).toBeVisible();
  mounted.rerender(view(true));
  await waitFor(() => expect(read).toHaveBeenCalledTimes(2));
  mounted.rerender(view(false));
  mounted.rerender(view(true));
  expect(await screen.findByText("审核清单")).toBeVisible();
  await act(async () => { release(Response.json({ ...result, public_role: "失效职责" })); });
  expect(screen.queryByText("失效职责")).toBeNull();
  expect(screen.getByText("审核清单")).toBeVisible();
  mounted.rerender(view(true, true));
  expect(screen.getByText(notice.content)).toBeVisible();
  expect(screen.queryByText("审核清单")).toBeNull();
  expect(screen.queryByRole("button", { name: "查看 Bot 小圆" })).toBeNull();
  expect(read).toHaveBeenCalledTimes(3);
});

it("原消息旁查看结果只查回执，恢复原消息后保留新的草稿", async () => {
  const body = { content: "原发言" };
  const write = { method: "POST", path: "/api/v1/projects/p1/channels/c1/messages", key: "lost", body };
  localStorage.setItem("aw:v1:writes", JSON.stringify([write]));
  const requests: string[] = [];
  vi.stubGlobal("fetch", async (path: string, options: RequestInit) => {
    if (options.method !== "POST") return page(message);
    requests.push(path);
    return Response.json({ message: { ...message, ...body, id: "m2", sender_id: "user", sequence: 2, source_kind: "local_user_chat" }, deliveries: [] });
  });
  openChat();
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "新的原稿" } });
  fireEvent.click(screen.getByRole("button", { name: "查看发送结果" }));
  await waitFor(() => expect(screen.queryByRole("button", { name: "重试原消息" })).toBeNull());
  expect(screen.getByRole("region", { name: "消息时间线" })).toHaveTextContent(body.content);
  expect(requests).toEqual([write.path + "/receipt"]);
  expect(input).toHaveValue("新的原稿");
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([]);
});
