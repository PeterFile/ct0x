import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { App } from "../../App";
import { pendingWrites } from "../../api/client";
import type { DirectChat, DirectDecision, Message } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";

stubDialogMethods();

const base = "/api/v1";
const direct = base + "/direct-chats";
const primary = base + "/bots/bot/primary-chat";
const a = "a".repeat(32);
const b = "b".repeat(32);
const project = { id: "p", name: "周报", workspace_id: "ws", node_id: "home", created_at: "2026-12-26" };
const bot = { id: "bot", name: "林青", role: "资料校对", provider_id: "local", avatar: { shape: "cloud", tint: "blue" } };
const chat = (id: string, title: string): DirectChat => ({
  id, title, bot_id: bot.id, bot_name: bot.name, bot_avatar: bot.avatar, unread: 0, created_at: "2026-12-26", updated_at: "2026-12-26",
});
const message = (id: string, content: string, sequence = 1): Message => ({
  id: "m" + sequence, direct_chat_id: id, project_id: "", sequence, source_kind: "member",
  sender_id: bot.id, content, created_at: "2026-12-26T10:00:00Z",
});
const question = (id: string, text: string): DirectDecision => ({
  id: "dq_" + id, relay: "direct_chat", kind: "decision", direct_chat_id: id, direct_chat_title: "校对", project_id: "",
  source_message_id: "m1", bot_id: bot.id, author_member_id: "", author_turn_id: "turn", author_name: bot.name, version: 1, status: "open",
  created_at: "2026-12-26T10:00:00Z", question: { text, action: "native_reply" },
});
const page = (items: unknown[]) => Response.json({ items, next_cursor: "" });
const button = (name: string) => screen.getByRole("button", { name });
const input = () => screen.getByRole("textbox", { name: "消息" });
const type = (value: string) => fireEvent.change(input(), { target: { value } });

class Events extends EventTarget {
  static current: Events;
  onopen?: () => void;
  constructor() {
    super();
    Events.current = this;
  }
  close() {}
  static change(entity_id: string) {
    const data = JSON.stringify({ type: "direct_chat", entity_id, id: crypto.randomUUID() });
    Events.current.dispatchEvent(new MessageEvent("direct_chat", { data }));
  }
  static projectChanged() {
    const data = JSON.stringify({ type: "project", entity_id: project.id, id: crypto.randomUUID() });
    Events.current.dispatchEvent(new MessageEvent("project", { data }));
  }
}

beforeEach(() => {
  history.replaceState(null, "", "/");
  localStorage.clear();
  vi.stubGlobal("EventSource", Events);
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

function setup(chats: DirectChat[] = [], withProject = false, peers: (typeof bot)[] = []) {
  const reads: string[] = [];
  const writes: { path: string; body: unknown; key: string | null }[] = [];
  const feeds = new Map<string, Message[]>();
  const questions: DirectDecision[] = [];
  const activities = new Map<string, unknown>();
  const reconcile = vi.fn<() => Promise<Response>>();
  const options = { offline: false, failed: false, unavailable: false, botFailure: false, questionFailure: false, wrongReceipt: false };
  const fetcher = vi.fn(async (url: string, init?: RequestInit) => {
    const { pathname: path, searchParams } = new URL(url, "http://localhost");
    const id = path.split("/")[4];
    const feed = feeds.get(id) ?? [];
    if (init?.method === "POST") {
      const body = typeof init.body === "string" ? JSON.parse(init.body) : init.body;
      const key = new Headers(init.headers).get("Idempotency-Key")!;
      writes.push({ path, body, key });
      if (path === primary) {
        if (!chats.length) chats.push(chat(a, bot.name));
        if (options.offline) throw new Error("断线");
        return Response.json(chats[0]);
      }
      if (options.offline) throw new Error("断线");
      if (options.failed) return Response.json({ error: { message: "项目已归档", code: "forbidden" } }, { status: 403 });
      if (path.endsWith("/answer")) {
        const item = questions.find(value => path === base + "/me/decisions/" + value.id + "/answer")!;
        const reply = { ...item, status: "answered" as const, answer_id: "answer-" + item.id, answer_message_id: "m2",
          answered_at: "2026-12-26T10:02:00Z", answer_progress: "saved" as const, answer_text: body.text };
        if (options.wrongReceipt) return Response.json({ ...reply, direct_chat_id: b });
        Object.assign(item, reply);
        const origin = item.direct_chat_id;
        feeds.set(origin, [...feeds.get(origin) ?? [], { ...message(origin, body.text, 2), source_kind: "local_user_chat",
          sender_id: "user", reply_to_message_id: item.source_message_id }]);
        return Response.json(reply);
      }
      if (path.endsWith("/reconcile")) return reconcile();
      if (path.endsWith("/attachments")) return Response.json({ id: "attachment", direct_chat_id: id });
      if (path.endsWith("/messages")) {
        const sent = { ...message(id, body.content, feed.length + 1), sender_id: "user", source_kind: "local_user_chat" as const,
          reply_to_message_id: body.reply_to_message_id };
        feeds.set(id, [...feed, sent]);
        return Response.json({ message: sent, deliveries: [] });
      }
      if (path.endsWith("/read")) {
        const item = chats.find(chat => chat.id === id)!;
        Object.assign(item, { through_message_id: body.through_message_id, unread: 0, first_unread_message_id: undefined });
        return Response.json(item);
      }
      throw new Error(path);
    }
    reads.push(url);
    if (path === base + "/workspace") return Response.json({ id: "ws", name: "本机工作台" });
    if (path === base + "/conversations") return options.botFailure ? Response.json({ error: { message: "目录不可用" } }, { status: 503 }) : Response.json({
      bots: [{ ...bot, primary_chat_id: chats[0]?.id }, ...peers],
      items: [...chats.map(chat => ({ direct_chat_id: chat.id, pinned: false })),
        ...withProject ? [{ channel: { id: "c", project_id: project.id, name: "日常" }, pinned: false }] : []],
    });
    if (path === base + "/projects") return page(withProject ? [project, { ...project, id: "old", name: "旧项目", archived_at: "2026-12-26" },
      { ...project, id: "blank", name: "未归属项目", unassigned: true }] : []);
    if (path.endsWith("/channels")) return page([{ id: "c", project_id: project.id, name: "日常" }]);
    if (path === base + "/bots") return page([bot]);
    if (path.startsWith(base + "/providers") || path === base + "/me/inbox") return Response.json([]);
    if (path === base + "/me/quotas") return Response.json({ items: [], alerts: [] });
    if (path === direct) return options.unavailable ? Response.json({ error: { message: "暂不可用" } }, { status: 503 }) : page(chats);
    if (path === base + "/me/pending-decisions") return page(questions.filter(item => item.status === (searchParams.get("status") || "open")));
    if (path.endsWith("/decisions")) return options.questionFailure ? Response.json({ error: { message: "稍后重试" } }, { status: 503 }) : page(questions);
    if (path.endsWith("/activity")) return Response.json(activities.get(id) ?? {});
    if (path.endsWith("/messages")) return page(feed.filter(item => item.sequence > Number(searchParams.get("after_sequence"))));
    if (path.endsWith("/content")) return Response.json({ encoding: "utf-8", content: "私聊附件正文" });
    return page([]);
  });
  vi.stubGlobal("fetch", fetcher);
  return { reads, writes, feeds, activities, options, fetcher, reconcile, questions };
}

it("交接回报显示实际收件人的头像和姓名，只读收件会话保留核对入口", async () => {
  const peer = { ...chat(b, "校对记录"), handoff: true, bot_id: "peer", bot_name: "小月", bot_avatar: { shape: "leaf", tint: "cyan" } };
  const { feeds, activities, writes } = setup([chat(a, "工作日报"), peer], false, [
    { ...bot, id: peer.bot_id, name: peer.bot_name, avatar: peer.bot_avatar },
    { ...bot, id: "replacement", name: "小圆" },
  ]);
  feeds.set(a, [
    { ...message(a, "@小圆：核对名单"), sender_id: "user", source_kind: "local_user_chat", handoff_request: true },
    { ...message(a, "收到 小圆 的回复", 2), sender_id: "platform", source_kind: "platform" },
    { ...message(a, "漏了两行日期", 3), sender_id: peer.bot_id },
  ]);
  feeds.set(b, [{ ...message(b, "仅供核对"), sender_id: peer.bot_id }]);
  activities.set(b, { turn_id: "unconfirmed", state: "unknown" });
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 工作日报" }));
  const report = (await screen.findByText("漏了两行日期")).closest("article")!;
  expect(await screen.findByRole("button", { name: "分享网页" })).toBeVisible();
  expect(report.querySelector("header svg.avatar-art")).toHaveAttribute("data-shape", "leaf");
  expect(within(report).getByText("小月")).toHaveAttribute("data-member-tint", "cyan");
  expect(within(report).getByRole("button", { name: "查看 Bot 小月" })).toBeVisible();
  expect(screen.getByText("收到 小圆 的回复").closest("article")).toHaveAttribute("data-system", "true");
  for (const text of ["@小圆：核对名单", "收到 小圆 的回复"]) {
    const original = screen.getByText(text).closest("article")!;
    expect(within(original).queryByRole("button", { name: "查看 Bot 小圆" })).toBeNull();
    expect(within(original).queryByRole("button", { name: "与小圆私聊" })).toBeNull();
  }
  fireEvent.click(button("私聊 校对记录"));
  expect(await screen.findByText("此交接会话仅供核对，请在原私聊继续。")).toBeVisible();
  expect(screen.getByRole("heading", { name: "校对记录" })).toHaveAccessibleDescription(/只读/);
  expect(screen.queryByRole("textbox", { name: "消息" })).toBeNull();
  expect(screen.queryByRole("button", { name: "分享网页" })).toBeNull();
  expect(await screen.findByRole("button", { name: "核对私聊执行" })).toBeVisible();
  const row = (await screen.findByText("仅供核对")).closest("article")!;
  fireEvent.click(within(row).getByRole("button", { name: "消息操作" }));
  expect(screen.getByRole("menu", { name: "消息操作" })).not.toHaveTextContent("从此处分支");
  expect(writes).toEqual([]);
});

it("私聊按时间间隔分段，系统通知保留操作，执行步骤跟随本轮活动", async () => {
  const { feeds, activities } = setup([chat(a, "整理文档")]);
  const first = message(a, "开始核对");
  const second = { ...message(a, "清单已经备好", 2), created_at: "2026-12-26T10:03:00Z" };
  const notice = { ...message(a, "已创建定时任务 每日检索", 3), source_kind: "platform" as const, sender_id: "platform",
    created_at: "2026-12-26T10:04:00Z" };
  const next = { ...message(a, "稍后发给我", 4), source_kind: "local_user_chat" as const, sender_id: "user",
    created_at: "2026-12-26T10:14:00Z" };
  feeds.set(a, [first, second, notice, next]);
  activities.set(a, { turn_id: "t", state: "running", phase: "working",
    tool: { index: 1, kind: "read", state: "running" } });
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 整理文档" }));
  const list = within(await screen.findByRole("region", { name: "消息时间线" }));
  const system = within((await list.findByText(notice.content)).closest("article")!);
  const action = system.getByRole("button", { name: "消息操作" });
  expect(action).toBeVisible();
  expect(list.getAllByRole("separator").map(node => node.querySelector("time")?.dateTime)).toEqual(
    [first.created_at, next.created_at]);
  expect(list.queryByRole("button", { name: /^发送于/ })).toBeNull();
  fireEvent.click(action);
  const menu = within(screen.getByRole("menu", { name: "消息操作" }));
  expect(menu.getByText(`发送于 ${new Date(notice.created_at).toLocaleString("zh-CN")}`)).toBeVisible();
  const activity = within(await list.findByRole("region", { name: "当前运行" }));
  expect(activity.getByRole("status")).toHaveTextContent("读取文件");
  activities.set(a, { turn_id: "t", state: "running", phase: "responding", text: "已完成核对。" });
  Events.change(a);
  expect(await activity.findByText("正在回复")).toBeVisible();
  expect(activity.queryByText("读取文件")).toBeNull();
  expect(await activity.findByText("已完成核对。")).toBeVisible();
});

it("主 Bot 名册查询只在平台结果中按原 ID 显示当前公开职责，撤回和旧名接管不误链", async () => {
  const { feeds, fetcher, writes } = setup([chat(a, "名册查询")]);
  const question = { ...message(a, "我能找到林青吗"), source_kind: "local_user_chat" as const, sender_id: "user", has_bot_lookup: true };
  const reply = { ...message(a, "查询时在当前工作区找到了「林青」。", 2), source_kind: "platform" as const,
    sender_id: "platform", has_bot_lookup: true };
  feeds.set(a, [question, reply]);
  const path = direct + "/" + a + "/bot-lookups/m2";
  const found = { chat_id: a, message_id: "m2", state: "found", bot_id: bot.id, name: bot.name };
  const lookup = vi.fn<() => Promise<Response>>()
    .mockResolvedValueOnce(Response.json({ ...found, public_role: "整理版本差异" }))
    .mockResolvedValueOnce(Response.json(found))
    .mockResolvedValueOnce(Response.json({ chat_id: a, message_id: "m2", state: "changed", name: bot.name }));
  vi.stubGlobal("fetch", (url: string, init?: RequestInit) => url === path ? lookup() : fetcher(url, init));
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 名册查询" }));
  const timeline = within(await screen.findByRole("region", { name: "消息时间线" }));
  act(() => { Events.current.onopen?.(); });
  const [input, answer] = await timeline.findAllByRole("article");
  expect(input).toHaveTextContent(question.content);
  expect(input.querySelector(".chat-bot-link")).toBeNull();
  expect(answer).toHaveAttribute("data-system", "true");
  expect(await within(answer).findByText("整理版本差异")).toBeVisible();
  const link = within(answer).getByRole("button", { name: "查看 Bot 林青" });
  expect(link.querySelector("svg")).toBeVisible();
  expect(answer.textContent).not.toContain(bot.role);
  const change = () => act(() => {
    Events.current.dispatchEvent(new MessageEvent("bot", { data: JSON.stringify({ type: "bot", entity_id: bot.id, id: crypto.randomUUID() }) }));
  });
  change();
  expect(await within(answer).findByText("尚未公开职责。")).toBeVisible();
  expect(answer).not.toHaveTextContent("整理版本差异");
  change();
  expect(await within(answer).findByText("这位 Bot 已改名或不再可见，请重新查询。")).toBeVisible();
  expect(answer.querySelector(".chat-bot-link")).toBeNull();
  expect(input.querySelector(".chat-bot-link")).toBeNull();
  expect(lookup).toHaveBeenCalledTimes(3);
  expect(writes).toEqual([]);
});

it("私聊系统事件与流式正文可点 Bot，执行头像只打开正在回复的 Bot", async () => {
  const { feeds, activities, writes } = setup([chat(a, "日常整理")]);
  const notice = { ...message(a, "林青已添加例行任务"), source_kind: "platform" as const, sender_id: "platform" };
  feeds.set(a, [notice]);
  activities.set(a, { turn_id: "t", state: "running", phase: "responding",
    text: "林青核对了 git://host/归档(@林青)/ref 和 `林青`。" });
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 日常整理" }));
  const list = await screen.findByRole("region", { name: "消息时间线" });
  const event = await within(list).findByRole("article", { name: "" });
  expect(event).toHaveAccessibleDescription(`发送于 ${new Date(notice.created_at).toLocaleString("zh-CN")}`);
  expect(event).toHaveTextContent("林青已添加例行任务");
  expect(await within(event).findByRole("button", { name: "与林青私聊" })).toHaveTextContent("林青");
  const current = within(await within(list).findByRole("region", { name: "当前运行" }));
  expect(current.getByRole("status")).toHaveTextContent("正在回复");
  const link = await current.findByRole("button", { name: "与林青私聊" });
  expect(link).toHaveTextContent(/^林青$/);
  fireEvent.click(link);
  expect(new URLSearchParams(location.hash.slice(4)).get("direct")).toBe(a);
  expect(new URLSearchParams(location.hash.slice(4)).get("bot")).toBeNull();
  const actor = await current.findByRole("button", { name: "查看 Bot 林青" });
  expect(actor.textContent).toBe("");
  expect(actor.querySelector("svg")).toBeVisible();
  fireEvent.click(actor);
  expect(new URLSearchParams(location.hash.slice(4)).get("bot")).toBe(bot.id);
  expect(new URLSearchParams(location.hash.slice(4)).get("direct")).toBe(a);
  expect(writes).toEqual([]);
});

it("只有原聊的已绑定通知可点，打开资料后仍保留原会话且不发送消息", async () => {
  const peer = { ...bot, id: "peer", name: "星🌙助理" };
  const { feeds, writes, fetcher } = setup([chat(a, "分工记录")], false, [peer, { ...bot, id: "short", name: "星🌙" }]);
  const notice = { ...message(a, "收到 星🌙助理 的回复"), source_kind: "platform" as const, sender_id: "platform" };
  feeds.set(a, [
    notice,
    { ...notice, id: "m2", sequence: 2, direct_bot_parts: [{ start: 3, length: 4, bot_id: peer.id }] },
    { ...notice, id: "m3", sequence: 3, direct_bot_parts: [{ start: 3, length: 4, bot_id: "" }] },
  ]);
  vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
    if (url === base + "/bots/peer") return Response.json({ ...peer, workspace_id: "ws" });
    return fetcher(url, init);
  });
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 分工记录" }));
  const timeline = within(await screen.findByRole("region", { name: "消息时间线" }));
  act(() => { Events.current.onopen?.(); });
  const link = await timeline.findByRole("button", { name: "查看 Bot 星🌙助理" });
  expect(link.closest("article")).toHaveAttribute("data-message", "m2");
  expect(timeline.getAllByRole("button", { name: /^查看 Bot / })).toHaveLength(1);
  link.focus();
  fireEvent.click(link);
  await waitFor(() => expect(new URLSearchParams(location.hash.slice(4)).get("bot")).toBe("peer"));
  expect(new URLSearchParams(location.hash.slice(4)).get("direct")).toBe(a);
  expect(writes.filter(write => !write.path.endsWith("/read"))).toEqual([]);
});

it("私聊普通事件核实当前身份，旧交接提示即使同名也不自动跳转", async () => {
  const stale = { ...chat(b, "更名前的私聊"), bot_id: "old" };
  const { feeds, writes } = setup([chat(a, "原私聊"), stale], false, [
    { ...bot, id: "old", name: "新名字" }, { ...bot, id: "long", name: "林青山" },
  ]);
  const notices = [
    "已创建 Bot 林青山。", "已创建 Bot 赵林青。", "林青山已添加例行任务",
    "等待你确认是否发给 林青", "已发消息给 林青", "已取消发给 林青 的消息", "收到 林青 的回复",
    "来自 林青 私聊的交接", "林青 的交接结果未知，请在交接会话核对原执行", "林青 未完成交接，授权已变化",
    "已记住，林青 联系其他 Bot 前会先问你", "已记住，林青 不会再私下联系其他 Bot", "已允许 林青 按你的指令联系其他 Bot",
  ];
  const event = (chatId: string, text: string, seq = 1) => ({
    ...message(chatId, text, seq), source_kind: "platform" as const, sender_id: "platform",
  });
  feeds.set(a, [...notices, "林青已添加例行任务"].map((text, index) => event(a, text, index + 1)));
  feeds.set(b, [event(b, "林青已更新例行任务")]);
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 原私聊" }));
  const list = within(await screen.findByRole("region", { name: "消息时间线" }));
  const ordinary = await list.findByRole("button", { name: "与林青私聊" });
  expect(ordinary).toHaveTextContent(/^林青$/);
  expect(ordinary.closest("article")).toHaveTextContent("林青已添加例行任务");
  for (const text of notices) {
    const row = list.getByText(text).closest("article")!;
    expect(within(row).queryByRole("button", { name: /^查看 Bot / })).toBeNull();
    expect(within(row).queryByRole("button", { name: /^与.+私聊$/ })).toBeNull();
  }
  fireEvent.click(button("私聊 更名前的私聊"));
  const staleRow = (await screen.findByText("林青已更新例行任务")).closest("article")!;
  expect(within(staleRow).queryByRole("button", { name: "查看 Bot 林青" })).toBeNull();
  expect(within(staleRow).queryByRole("button", { name: "与林青私聊" })).toBeNull();
  expect(writes).toEqual([]);
});

it("同一 Bot 的两段同名私聊分别作答，跨收件箱和刷新只复用原题草稿，回执跳到原提问和原答复", async () => {
  const { feeds, questions, writes } = setup([chat(a, "校对"), chat(b, "校对")]);
  const first = "按哪个月汇总？";
  const second = "书单怎么排序？";
  feeds.set(a, [message(a, first)]);
  feeds.set(b, [message(b, second)]);
  questions.push(question(a, first), question(b, second));
  const app = render(<App />);
  const answer = () => screen.findByRole("textbox", { name: "回复全部问题" });
  fireEvent.click(await screen.findByRole("button", { name: "私聊 校对" }));
  fireEvent.change(await answer(), { target: { value: "十二月" } });
  type("留给后续的普通消息");
  fireEvent.click(button("私聊 校对 2"));
  expect(await answer()).toHaveValue("");
  expect(input()).toHaveValue("");
  expect(screen.queryByText(first)).toBeNull();
  fireEvent.change(await answer(), { target: { value: "按作者" } });
  fireEvent.click(button("收件箱"));
  const inbox = within(screen.getByRole("dialog", { name: "收件箱" }));
  fireEvent.click(inbox.getByRole("tab", { name: "待我处理" }));
  const group = within(inbox.getByRole("region", { name: "私聊" }));
  const title = group.getByRole("heading", { name: "私聊" });
  expect(title.textContent).toBe("私聊");
  expect(title.querySelector("svg")).toBeInTheDocument();
  expect(group.getByRole("button", { name: "私聊 校对" })).toHaveTextContent("林青");
  expect(group.getByRole("button", { name: "私聊 校对 2" })).toBeVisible();
  const form = within(await group.findByRole("form", { name: first }));
  expect(form.getByRole("textbox")).toHaveValue("十二月");
  fireEvent.click(form.getByRole("button", { name: "确认答复" }));
  await waitFor(() => expect(button("收件箱")).toHaveTextContent("待办 1"));
  expect(button("收件箱")).toHaveAccessibleDescription(/待我处理 1 项/);
  expect(writes[0]).toMatchObject({ path: base + "/me/decisions/dq_" + a + "/answer",
    body: { version: 1, text: "十二月", direct_source: { direct_chat_id: a, message_id: "m1" } } });
  fireEvent.click(inbox.getByRole("button", { name: "关闭收件箱" }));
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "收件箱" })).toBeNull());
  app.unmount();
  render(<App />);
  expect(await answer()).toHaveValue("按作者");
  fireEvent.click(button("确认答复"));
  expect(await screen.findByText("答复已保存 按作者")).toBeVisible();
  expect(writes[1].body).toEqual({ version: 1, text: "按作者", direct_source: { direct_chat_id: b, message_id: "m1" } });
  questions[0].answer_progress = questions[0].native_reply_state = "received";
  questions[1].answer_progress = questions[1].native_reply_state = "resumed";
  act(() => Events.change(b));
  expect(await screen.findByText("工作已恢复 按作者")).toBeVisible();
  fireEvent.click(button("收件箱"));
  const receipts = within(screen.getByRole("dialog", { name: "收件箱" }));
  fireEvent.click(receipts.getByRole("tab", { name: "已答回执" }));
  const firstCard = within((await receipts.findByText("答复已接收 十二月")).closest("article")!);
  expect(receipts.getByText("工作已恢复 按作者")).toBeVisible();
  fireEvent.click(firstCard.getByRole("button", { name: "查看原提问" }));
  await waitFor(() => expect(location.hash).toBe("#aw?direct=" + a));
  expect(input()).toHaveValue("留给后续的普通消息");
  await waitFor(() => expect(screen.getByText("答复已接收 十二月").closest("article")).toHaveAttribute("aria-current", "location"));
  expect(screen.getByText("答复已接收 十二月").closest("article")?.contains(document.activeElement)).toBe(false);
  fireEvent.click(button("收件箱"));
  const again = within(screen.getByRole("dialog", { name: "收件箱" }));
  fireEvent.click(again.getByRole("tab", { name: "已答回执" }));
  fireEvent.click(within((await again.findByText("工作已恢复 按作者")).closest("article")!).getByRole("button", { name: "查看私聊答复" }));
  await waitFor(() => expect(screen.getByText("按作者").closest("article")).toHaveAttribute("aria-current", "location"));
  expect(input()).toHaveValue("");
  expect(writes).toHaveLength(2);
});

it("仅当前轮次有待答问题时显示等待回答，保留已有进展，撤回或切换轮次后恢复运行状态", async () => {
  const { feeds, questions, activities } = setup([chat(a, "校对")]);
  const current = { state: "running", turn_id: "turn", text: "已核对前两页" };
  activities.set(a, current);
  feeds.set(a, [message(a, "继续核对附录？")]);
  questions.push({ ...question(a, "继续核对附录？"), author_turn_id: "turn" });
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 校对" }));
  const activity = within(await screen.findByRole("region", { name: "当前运行" }));
  expect(await activity.findByText("等待回答")).toBeVisible();
  expect(activity.getByText("已核对前两页")).toBeVisible();
  expect(activity.queryByText("生成中")).toBeNull();
  activities.set(a, { ...current, turn_id: "next", text: "正在核对下一份文档" });
  act(() => Events.change(a));
  expect(await activity.findByText("正在核对下一份文档")).toBeVisible();
  expect(activity.getByText("生成中")).toBeVisible();
  activities.set(a, current);
  questions[0].status = "withdrawn";
  act(() => Events.change(a));
  expect(await screen.findByText(/问题已撤回/)).toBeVisible();
  expect(await activity.findByText("已核对前两页")).toBeVisible();
  expect(activity.getByText("生成中")).toBeVisible();
  expect(activity.queryByText("等待回答")).toBeNull();
});

it("异聊回执和刷新失败保留原答复，恢复后才能手动重试", async () => {
  const { feeds, questions, writes, options } = setup([chat(a, "校对")]);
  feeds.set(a, [message(a, "导出范围？")]);
  questions.push(question(a, "导出范围？"));
  options.wrongReceipt = true;
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 校对" }));
  fireEvent.change(await screen.findByRole("textbox", { name: "回复全部问题" }), { target: { value: "仅工作日" } });
  fireEvent.click(button("确认答复"));
  await screen.findByRole("button", { name: "重试原答复" });
  const key = "aw:v1:answer:dq_" + a + ":1";
  expect(localStorage.getItem(key)).toContain("仅工作日");
  const saved = pendingWrites();
  expect(saved).toHaveLength(1);
  options.questionFailure = true;
  act(() => Events.change(a));
  await screen.findByText(/私聊问题读取失败/);
  expect(screen.queryByRole("button", { name: "重试原答复" })).toBeNull();
  expect(pendingWrites()).toEqual(saved);
  options.questionFailure = false;
  options.wrongReceipt = false;
  fireEvent.click(button("重新读取问题"));
  fireEvent.click(await screen.findByRole("button", { name: "重试原答复" }));
  await screen.findByText("答复已保存 仅工作日");
  expect(writes).toEqual([writes[0], writes[0]]);
  expect(localStorage.getItem(key)).toBeNull();
  expect(pendingWrites()).toEqual([]);
});

it("关联项目删除后保留撤回问题的文字和已答历史，隐藏旧授权与其他 Bot 的题目", async () => {
  const { feeds, questions, writes } = setup([{ ...chat(a, "校对"), read_only: true, project_name: "周报" }]);
  feeds.set(a, [message(a, "补交哪些资料？"), message(a, "选哪个月？", 2), message(a, "旧操作", 3)]);
  questions.push(
    { ...question(a, "补交哪些资料？"), status: "withdrawn" },
    { ...question(a, "选哪个月？"), id: "dq_received", source_message_id: "m2", status: "answered", answer_id: "answer",
      answer_message_id: "m4", answer_text: "十二月", answer_progress: "received", native_reply_state: "received", answered_at: "2026-12-26T10:01:00Z" },
    { ...question(a, "旧操作"), id: "dq_old", source_message_id: "m3", question: {
      permission: true, action: "native_reply", text: "允许执行？", facts: "更新目录",
      options: [{ label: "拒绝本次", effect: "deny_once" }, { label: "仅允许本次", effect: "allow_once" }] } },
    { ...question(a, "其他 Bot 的问题"), id: "dq_wrong", bot_id: "other" },
  );
  localStorage.setItem("aw:v1:answer:dq_" + a + ":1", JSON.stringify({ question: { text: "只保留原文" } }));
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 校对" }));
  expect(await screen.findByText(/问题已撤回/)).toHaveTextContent("补交哪些资料");
  expect(screen.getByText(/未发送.*只保留原文/)).toBeVisible();
  expect(screen.getByText("答复已接收 十二月")).toBeVisible();
  expect(screen.queryByText("更新目录")).toBeNull();
  expect(screen.queryByText("其他 Bot 的问题")).toBeNull();
  expect(screen.queryByRole("button", { name: /^(确认答复|仅允许本次|拒绝本次|发送)$/ })).toBeNull();
  expect(writes).toHaveLength(0);
});

async function botRow() {
  const views = within(await screen.findByRole("group", { name: "会话导航" }));
  fireEvent.click(views.getByRole("button", { name: "Bot" }));
  return within(screen.getByRole("navigation", { name: "项目与频道" })).findByRole("button", { name: bot.name });
}

async function back() {
  await act(async () => {
    const changed = new Promise<void>(resolve => window.addEventListener("popstate", () => resolve(), { once: true }));
    history.back();
    await changed;
  });
}

it("首次点 Bot 只创建一次主聊，重进同一主聊保留草稿", async () => {
  const { writes } = setup();
  render(<App />);
  const row = await botRow();
  fireEvent.click(row);
  fireEvent.click(row);
  expect(screen.queryByRole("dialog", { name: "新建私聊" })).toBeNull();
  await screen.findByRole("heading", { name: bot.name });
  expect(location.hash).toBe("#aw?direct=" + a);
  expect(row).toHaveAttribute("aria-current", "page");
  type("主聊草稿");
  fireEvent.click(button("会话"));
  expect(button("私聊 林青")).toHaveAttribute("aria-current", "page");
  fireEvent.click(await botRow());
  expect(input()).toHaveValue("主聊草稿");
  expect(writes).toEqual([{ path: primary, body: {}, key: expect.any(String) }]);
});

it("同一 Bot 主聊与历史私聊的草稿、附件、发送和浏览器历史彼此独立", async () => {
  const { writes, reads } = setup([chat(a, bot.name), chat(b, "林青 2")]);
  const view = render(<App />);
  fireEvent.click(await botRow());
  await screen.findByRole("heading", { name: bot.name });
  expect(location.hash).toBe("#aw?direct=" + a);
  const heading = screen.getByRole("heading", { name: bot.name });
  expect(heading).toHaveTextContent(bot.name);
  expect(heading).toHaveAccessibleDescription("林青 · 未关联项目");
  expect(button("Bot")).toHaveAttribute("aria-pressed", "true");
  fireEvent.click(button("会话"));
  expect(await screen.findByRole("button", { name: "私聊 林青" })).toHaveAttribute("aria-current", "page");
  expect(input()).toHaveAttribute("placeholder", "给 林青 发消息");
  expect(screen.queryByRole("navigation", { name: "频道工具" })).toBeNull();
  expect(screen.queryByRole("button", { name: /引用文件、任务/ })).toBeNull();
  type("@同事");
  expect(screen.queryByRole("listbox")).toBeNull();
  type("#周报");
  expect(screen.queryByRole("listbox")).toBeNull();
  const file = new File(["test"], "表格.txt");
  fireEvent.change(screen.getByLabelText("选择附件文件"), { target: { files: [file] } });
  fireEvent.click(await screen.findByRole("button", { name: "表格.txt" }));
  expect(await screen.findByText("私聊附件正文")).toBeVisible();
  fireEvent.click(button("关闭预览"));
  fireEvent.click(button("私聊 林青 2"));
  await screen.findByRole("heading", { name: "林青 2" });
  expect(input()).toHaveValue("");
  expect(screen.queryByRole("button", { name: "表格.txt" })).toBeNull();
  expect(button("私聊 林青")).toHaveTextContent("草稿");
  type("第二份草稿");
  await back();
  expect(location.hash).toBe("#aw?direct=" + a);
  expect(input()).toHaveValue("#周报");
  fireEvent.click(button("发送"));
  await waitFor(() => expect(input()).toHaveValue(""));
  expect(writes.map(write => write.path)).toEqual([direct + "/" + a + "/attachments", direct + "/" + a + "/messages"]);
  expect(writes[1].body).toEqual({ content: `#周报\n\n[表格.txt](${direct}/${a}/attachments/attachment/content)`, attachment_ids: ["attachment"] });
  expect(reads.some(path => /\/(channels|policy|references|tasks)/.test(path))).toBe(false);
  fireEvent.click(button("私聊 林青 2"));
  view.unmount();
  render(<App />);
  await screen.findByRole("heading", { name: "林青 2" });
  expect(input()).toHaveValue("第二份草稿");
});

it("窄屏进入已关联项目的主聊后可返回列表，引用、发送失败和未确认重试不会串到另一私聊", async () => {
  const media = new EventTarget();
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: 390 < Number(query.match(/[0-9]+/)?.[0]) * 16,
    addEventListener: media.addEventListener.bind(media), removeEventListener: media.removeEventListener.bind(media),
  }));
  const bound = { ...chat(b, "项目复核"), project_id: project.id, project_name: project.name };
  const { writes, feeds, options } = setup([bound, chat(a, "个人")], true);
  feeds.set(b, [{ ...message(b, "校对进度"), project_id: project.id }]);
  render(<App />);
  fireEvent.click(await botRow());
  expect(await screen.findByRole("heading", { name: bound.title })).toHaveAccessibleDescription("林青 · 周报");
  expect(writes).toHaveLength(0);
  const row = within((await screen.findByText("校对进度")).closest("article")!);
  expect(row.getByText("林青")).toBeVisible();
  fireEvent.click(row.getByRole("button", { name: "消息操作" }));
  expect(screen.queryByText("收录项目经验")).toBeNull();
  fireEvent.click(screen.getByRole("menuitem", { name: "回复" }));
  type("原稿");
  options.failed = true;
  fireEvent.click(button("发送"));
  const failure = await screen.findByRole("alert");
  expect(failure).toHaveTextContent("消息未获接受：项目已归档");
  expect(input().closest("form")).not.toContainElement(failure);
  fireEvent.click(within(failure).getByRole("button", { name: "关闭通知" }));
  expect(screen.queryByText(/消息未获接受/)).toBeNull();
  expect(input()).toHaveValue("原稿");
  expect(pendingWrites()).toEqual([]);
  options.failed = false;
  options.offline = true;
  fireEvent.click(button("发送"));
  await screen.findByRole("button", { name: "重试原消息" });
  type("新草稿");
  fireEvent.click(button("展开侧栏"));
  fireEvent.click(button("会话"));
  fireEvent.click(button("私聊 个人"));
  expect(input()).toHaveValue("");
  expect(screen.queryByRole("button", { name: "重试原消息" })).toBeNull();
  fireEvent.click(button("展开侧栏"));
  fireEvent.click(button("私聊 项目复核"));
  options.offline = false;
  fireEvent.click(button("重试原消息"));
  await waitFor(() => expect(pendingWrites()).toEqual([]));
  expect(writes[2]).toEqual(writes[1]);
  expect(writes[1].body).toEqual({ content: "原稿", reply_to_message_id: "m1" });
  expect(input()).toHaveValue("新草稿");
});

it("同名私聊在收件箱分别定位，只把可见消息标为已读，再退回原草稿", async () => {
  const first = { ...chat(a, "校对"), unread: 1, first_unread_message_id: "m1", last_message_id: "m1" };
  const { writes, feeds } = setup([chat(b, "校对"), first]);
  feeds.set(a, [message(a, "第一份终稿")]);
  const focus = vi.spyOn(document, "hasFocus").mockReturnValue(false);
  const observed = new Map<Element, (visible: boolean) => void>();
  vi.stubGlobal("IntersectionObserver", class {
    constructor(private callback: (events: unknown[]) => void) {}
    observe(target: Element) {
      observed.set(target, visible => this.callback([{ target, isIntersecting: visible, intersectionRect: { height: visible ? 16 : 0 } }]));
    }
    disconnect() { observed.clear(); }
  });
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 校对 2" }));
  type("留在原会话");
  expect(button("私聊 校对")).toHaveTextContent("未读 1");
  expect(button("收件箱")).toHaveTextContent("未读 1");
  fireEvent.click(button("收件箱"));
  const inbox = within(screen.getByRole("dialog", { name: "收件箱" }));
  fireEvent.click(inbox.getByRole("button", { name: "私聊 校对" }));
  const row = (await screen.findByText("第一份终稿")).closest("article")!;
  expect(row).toHaveAttribute("aria-current", "location");
  expect(writes).toHaveLength(0);
  focus.mockReturnValue(true);
  fireEvent.focus(window);
  await waitFor(() => expect(observed.has(row)).toBe(true));
  act(() => observed.get(row)!(false));
  expect(writes).toHaveLength(0);
  act(() => observed.get(row)!(true));
  await waitFor(() => expect(button("收件箱")).not.toHaveTextContent("未读"));
  expect(writes).toEqual([{ path: direct + "/" + a + "/read", body: { through_message_id: "m1" }, key: expect.any(String) }]);
  await back();
  expect(input()).toHaveValue("留在原会话");
  expect(button("私聊 校对 2")).toHaveAttribute("aria-current", "page");
});

it("切换期间的旧活动响应和后台事件不会串入当前私聊，终态读取新消息", async () => {
  const { reads, feeds, activities, fetcher } = setup([chat(a, "采访"), chat(b, "周报")]);
  const first = direct + "/" + a;
  const second = direct + "/" + b;
  let finish!: (result: Response) => void;
  vi.stubGlobal("fetch", (url: string, init: RequestInit) => url === first + "/activity"
    ? new Promise<Response>(resolve => { finish = resolve; }) : fetcher(url, init));
  activities.set(b, { turn_id: "t", state: "running", text: "周报的第一行" });
  feeds.set(b, [message(b, "上周记录")]);
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 采访" }));
  fireEvent.click(button("私聊 周报"));
  expect(await screen.findByText("周报的第一行")).toBeVisible();
  await act(async () => finish(Response.json({ turn_id: "old", state: "running", text: "采访内容" })));
  expect(screen.queryByText("采访内容")).toBeNull();
  activities.set(b, { turn_id: "t", state: "running", text: "周报第二行" });
  Events.change(a);
  expect(await screen.findByText("周报第二行")).toBeVisible();
  expect(reads.filter(url => url.startsWith(second + "/messages"))).toHaveLength(1);
  activities.set(b, { turn_id: "t", state: "succeeded" });
  feeds.get(b)!.push(message(b, "周报已确认", 2));
  Events.change(b);
  expect(await screen.findByText("周报已确认")).toBeVisible();
  await waitFor(() => expect(screen.queryByText("周报第二行")).toBeNull());
  expect(reads.some(url => url.startsWith(second + "/messages") && url.includes("after_sequence=1"))).toBe(true);
  activities.set(b, { turn_id: "failed", state: "unknown", reason: "进程退出状态未知" });
  Events.change(b);
  expect(await screen.findByText("执行结果未知")).toBeVisible();
  expect(screen.queryByText("进程退出状态未知")).toBeNull();
});

it("页面隐藏时暂停私聊活动读取，回前台仅展示主机已提交的最终回复", async () => {
  const { reads, feeds, activities } = setup([chat(a, "采访")]);
  const count = () => reads.filter(path => path.endsWith("/activity")).length;
  activities.set(a, { turn_id: "turn", state: "running", text: "未完成的文字" });
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 采访" }));
  expect(await screen.findByText("未完成的文字")).toBeVisible();
  const hidden = vi.spyOn(document, "hidden", "get");
  const before = count();
  vi.useFakeTimers();
  try {
    hidden.mockReturnValue(true);
    act(() => document.dispatchEvent(new Event("visibilitychange")));
    await act(async () => vi.advanceTimersByTimeAsync(1500));
    expect(count()).toBe(before);
    activities.set(a, { turn_id: "turn", state: "succeeded" });
    feeds.set(a, [message(a, "已提交回复")]);
    hidden.mockReturnValue(false);
    await act(async () => { document.dispatchEvent(new Event("visibilitychange")); });
    expect(count()).toBeGreaterThan(before);
    expect(screen.queryByText("未完成的文字")).toBeNull();
    expect(screen.getByText("已提交回复")).toBeVisible();
  } finally {
    vi.useRealTimers();
  }
});

it("列表刷新故障保留当前会话和草稿，来自错误私聊的历史不能展示", async () => {
  const { feeds, options } = setup([chat(a, "采访")]);
  feeds.set(a, [message(b, "其他私聊的内容")]);
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 采访" }));
  expect(await screen.findByText("消息读取失败")).toBeVisible();
  expect(screen.queryByText("其他私聊的内容")).toBeNull();
  feeds.set(a, [message(a, "采访已确认")]);
  fireEvent.click(button("重新读取"));
  await screen.findByText("采访已确认");
  type("采访草稿");
  options.unavailable = true;
  Events.change(b);
  expect(await screen.findByText(/私聊读取失败/)).toBeVisible();
  expect(input()).toHaveValue("采访草稿");
  expect(screen.getByText("采访已确认")).toBeVisible();
});

it("频道切私聊后不沿用成员别名，继承和删除项目的消息不打开当前 Bot", async () => {
  const chats = [chat(a, "个人")];
  const { feeds, fetcher } = setup(chats, true);
  const local = { id: "alias", name: "频道校对", bot_id: bot.id, project_id: project.id, channel_id: "c", status: "active" };
  const content = "频道校对请林青确认";
  vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
    const path = url.split("?")[0];
    if (path.endsWith("/members")) return Promise.resolve(page([local]));
    if (path.endsWith("/channels/c/messages")) return Promise.resolve(page([
      { ...message(a, content), direct_chat_id: undefined, project_id: project.id, channel_id: "c", sender_id: local.id },
    ]));
    return fetcher(url, init);
  });
  feeds.set(a, [{ ...message(a, content), inherited_author: "频道校对" }, message(a, content, 2)]);
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "日常" }));
  const links = () => Array.from(document.querySelectorAll(".message-history .chat-markdown button"), node => node.textContent);
  await waitFor(() => expect(links()).toEqual(["频道校对", "林青"]));
  fireEvent.click(button("私聊 个人"));
  await waitFor(() => expect(links()).toEqual(["林青"]));
  expect(document.querySelector("[data-message=m1] .chat-bot-link")).toBeNull();
  chats[0] = { ...chats[0], read_only: true, project_name: project.name };
  act(() => Events.projectChanged());
  await screen.findByText(/关联项目已永久删除/);
  expect(links()).toEqual([]);
  expect(document.querySelector(".message-history .chat-bot-link")).toBeNull();
});

it("从频道切到私聊、设置和返回时不丢失选择，浏览器再次返回恢复原频道", async () => {
  setup([chat(a, "个人")], true);
  render(<App />);
  const channel = await screen.findByRole("button", { name: "日常" });
  fireEvent.click(channel);
  type("频道草稿");
  fireEvent.click(button("私聊 个人"));
  expect(button("日常")).not.toHaveAttribute("aria-current");
  expect(button("私聊 个人")).toHaveAttribute("aria-current", "page");
  type("私聊草稿");
  fireEvent.click(button("工作区设置"));
  const settings = within(screen.getByRole("region", { name: "工作区设置" }));
  fireEvent.click(settings.getByRole("button", { name: "通用" }));
  expect(location.hash).toContain("direct=" + a);
  await back();
  await back();
  expect(input()).toHaveValue("私聊草稿");
  await back();
  await screen.findByRole("heading", { name: "日常" });
  expect(input()).toHaveValue("频道草稿");
  expect(button("私聊 个人")).not.toHaveAttribute("aria-current");
});

it("离开新建 Bot 草稿前不会创建主聊，确认放弃后只提交一次", async () => {
  const { writes } = setup();
  render(<App />);
  const row = await botRow();
  fireEvent.click(button("新建 Bot"));
  const home = within(screen.getByRole("region", { name: "Bot 工作区" }));
  const name = home.getByLabelText("名称");
  fireEvent.change(name, { target: { value: "草稿" } });
  fireEvent.click(row);
  const keep = home.getByRole("button", { name: "继续编辑" });
  expect(keep).toHaveFocus();
  expect(writes).toHaveLength(0);
  fireEvent.click(keep);
  expect(name).toHaveValue("草稿");
  expect(writes).toHaveLength(0);
  fireEvent.click(row);
  fireEvent.click(home.getByRole("button", { name: "放弃修改" }));
  await screen.findByRole("heading", { name: bot.name });
  expect(writes).toEqual([{ path: primary, body: {}, key: expect.any(String) }]);
  expect(location.hash).toBe("#aw?direct=" + a);
});

it("首次打开主聊回执丢失，重试复用原请求和已创建的私聊", async () => {
  const chats: DirectChat[] = [];
  const { options, writes } = setup(chats);
  options.offline = true;
  render(<App />);
  const row = await botRow();
  fireEvent.click(row);
  expect(await screen.findByRole("alert")).toHaveTextContent("写入结果未知");
  options.offline = false;
  fireEvent.click(row);
  await screen.findByRole("heading", { name: bot.name });
  expect(writes).toHaveLength(2);
  expect(writes[1]).toEqual(writes[0]);
  expect(pendingWrites()).toEqual([]);
  expect(chats).toHaveLength(1);
  expect(row).toHaveAttribute("aria-current", "page");
  expect(location.hash).toBe("#aw?direct=" + a);
});

it("私聊列表不可读时保留未确认写入，重新核对可用后只重放原私聊", async () => {
  const { options, writes } = setup([chat(a, "甲"), chat(b, "乙")]);
  options.offline = true;
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 甲" }));
  type("甲原文");
  fireEvent.click(button("发送"));
  await screen.findByRole("button", { name: "重试原消息" });
  fireEvent.click(button("私聊 乙"));
  type("乙草稿");
  options.offline = false;
  options.unavailable = true;
  Events.change(a);
  await screen.findByText(/私聊读取失败/);
  fireEvent.click(button("收件箱"));
  const journal = within(await screen.findByRole("dialog", { name: "收件箱" }));
  expect(journal.getByRole("button", { name: "重试原请求" })).toBeDisabled();
  expect(journal.queryByRole("button", { name: "清除失效记录" })).toBeNull();
  options.unavailable = false;
  Events.change(a);
  await waitFor(() => expect(journal.getByRole("button", { name: "重试原请求" })).toBeEnabled());
  fireEvent.click(journal.getByRole("button", { name: "重试原请求" }));
  await waitFor(() => expect(pendingWrites()).toEqual([]));
  expect(writes).toHaveLength(2);
  expect(writes[1]).toEqual(writes[0]);
  fireEvent.click(journal.getByRole("button", { name: "关闭收件箱" }));
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "收件箱" })).toBeNull());
  expect(input()).toHaveValue("乙草稿");
  fireEvent.click(button("私聊 甲"));
  expect(input()).toHaveValue("");
  expect(await screen.findByText("甲原文")).toBeVisible();
});

it("同一 Bot 的两段私聊各自恢复上次阅读位置", async () => {
  const { feeds } = setup([chat(a, "周一"), chat(b, "周二")]);
  for (const id of [a, b]) feeds.set(id, Array.from({ length: 8 }, (_, index) => message(id, "记录 " + index, index + 1)));
  const timeline = () => screen.getByRole("region", { name: "消息时间线" });
  vi.spyOn(Element.prototype, "clientHeight", "get").mockImplementation(function (this: Element) {
    return this.getAttribute("aria-label") === "消息时间线" ? 180 : 0;
  });
  vi.spyOn(Element.prototype, "scrollHeight", "get").mockImplementation(function (this: Element) {
    return this.getAttribute("aria-label") === "消息时间线" ? 800 : 0;
  });
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
    const id = this.dataset.message;
    if (!id) return new DOMRect(0, 0, 600, 180);
    const top = this.closest('[aria-label="消息时间线"]')!.scrollTop;
    return new DOMRect(0, (Number(id.slice(1)) - 1) * 100 - top, 600, 100);
  });
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 周一" }));
  await screen.findByText("记录 7");
  fireEvent.scroll(timeline(), { target: { scrollTop: 125 } });
  expect(button("回到最新消息")).toBeVisible();
  fireEvent.click(button("私聊 周二"));
  await screen.findByText("记录 7");
  fireEvent.scroll(timeline(), { target: { scrollTop: 325 } });
  fireEvent.click(button("私聊 周一"));
  await screen.findByText("记录 7");
  expect(timeline().scrollTop).toBe(125);
  fireEvent.click(button("私聊 周二"));
  await screen.findByText("记录 7");
  expect(timeline().scrollTop).toBe(325);
});

it("从私聊进入用量分析，分组切换不泄露会话，后退与退出保留草稿", async () => {
  const { fetcher } = setup([chat(a, "访谈"), chat(b, "周报")]);
  const usage = { input: 10, output: 8, cache_read: 0, cache_write: 0 };
  vi.stubGlobal("fetch", (url: string, init: RequestInit) => {
    if (!url.startsWith(base + "/me/usage?")) return fetcher(url, init);
    return Response.json({
      totals: { ...usage, calls: 1, aggregates: 0, unknown_costs: 1, unknown_cache_writes: 0 },
      rankings: { account: [], model: [{ ...usage, id: "model", name: "校对模型" }],
        agent: [{ ...usage, id: "bot:" + bot.id, name: bot.name }] }, days: [],
    });
  });
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 访谈" }));
  type("访谈草稿");
  fireEvent.click(button("工作区设置"));
  fireEvent.click(button("用量分析"));
  await act(() => vi.dynamicImportSettled());
  const settings = within(screen.getByRole("region", { name: "工作区设置" }));
  expect(await settings.findByRole("option", { name: /校对模型/ })).toBeVisible();
  expect(location.hash).not.toContain(a);
  fireEvent.click(settings.getByRole("button", { name: "按 Agent" }));
  expect(await settings.findByRole("option", { name: /林青/ })).toBeVisible();
  expect(location.hash).not.toContain("direct=");
  expect(settings.queryByRole("button", { name: "查看答复" })).toBeNull();
  await back();
  const previous = within(screen.getByRole("region", { name: "工作区设置" }));
  expect(await previous.findByRole("option", { name: /校对模型/ })).toBeVisible();
  fireEvent.click(previous.getByRole("button", { name: "返回工作区" }));
  expect(input()).toHaveValue("访谈草稿");
});

it("核对私聊执行须明确确认，取消后保留焦点，成功后只更新原轮次和历史", async () => {
  const { activities, reconcile, writes } = setup([chat(a, "复核")]);
  activities.set(a, { turn_id: "old", state: "unknown", reason: "进程退出状态未知" });
  reconcile.mockImplementation(async () => {
    activities.set(a, { turn_id: "next", state: "queued" });
    return Response.json({ direct_chat_id: a, turn_id: "old", state: "failed" });
  });
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 复核" }));
  type("稍后再发");
  await screen.findByText("执行结果未知");
  const trigger = button("核对私聊执行");
  fireEvent.click(trigger);
  const dialog = screen.getByRole("dialog", { name: "核对私聊执行" });
  expect(dialog).toHaveTextContent("复核");
  expect(dialog).not.toHaveTextContent("old");
  expect(dialog).toHaveTextContent(/可能已生效/);
  expect(dialog).toHaveTextContent(/系统核实/);
  expect(dialog).toHaveTextContent(/不会重发原消息/);
  expect(dialog).toHaveTextContent(/排队.*可能/);
  expect(dialog).toHaveTextContent(/费用/);
  expect(within(dialog).getByRole("button", { name: "取消" })).toHaveFocus();
  fireEvent(dialog, new Event("cancel", { cancelable: true }));
  expect(screen.queryByRole("dialog", { name: "核对私聊执行" })).toBeNull();
  expect(trigger).toHaveFocus();
  expect(writes).toHaveLength(0);
  fireEvent.click(trigger);
  fireEvent.click(button("确认标记为失败"));
  expect(await screen.findByText("已将本轮标记为失败，未重发原消息。")).toBeVisible();
  expect(await screen.findByText("排队中")).toBeVisible();
  expect(writes).toEqual([{ path: direct + "/" + a + "/reconcile", body: { turn_id: "old" }, key: expect.any(String) }]);
  expect(pendingWrites()).toEqual([]);
  expect(input()).toHaveValue("稍后再发");
});

it("私聊平台失败消息保留原文引用，接着排队和活动读取失败时都保留在历史中", async () => {
  const { feeds, activities, fetcher } = setup([chat(a, "复核")]);
  const original = { ...message(a, "核对周报"), source_kind: "local_user_chat" as const, sender_id: "user" };
  const notice = { ...message(a, "本轮未启动，缺少执行环境。", 2), sender_id: "platform", source_kind: "platform" as const,
    reply_to_message_id: original.id, quote_excerpt: original.content, quoted_source_kind: original.source_kind };
  feeds.set(a, [original, notice]);
  activities.set(a, { turn_id: "old", state: "failed", reason: notice.content, message_id: notice.id });
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 复核" }));
  const row = within((await screen.findByText("平台")).closest("article")!);
  expect(row.getByText(notice.content)).toBeVisible();
  expect(screen.getAllByText(notice.content)).toHaveLength(1);
  expect(row.getByRole("button", { name: original.content })).toBeVisible();
  expect(screen.queryByRole("region", { name: "当前运行" })).toBeNull();
  activities.set(a, { turn_id: "next", state: "queued" });
  feeds.get(a)!.push(message(a, "下一轮消息", 3));
  Events.change(a);
  expect(await screen.findByText("排队中")).toBeVisible();
  expect(await screen.findByText("下一轮消息")).toBeVisible();
  vi.stubGlobal("fetch", (url: string, init: RequestInit) => url.endsWith("/activity") ?
    Response.json({ error: { message: "暂不可用" } }, { status: 503 }) : fetcher(url, init));
  Events.change(a);
  expect(await screen.findByText(/私聊活动读取失败/)).toBeVisible();
  expect(screen.getByText(notice.content)).toBeVisible();
  fireEvent.click(row.getByRole("button", { name: original.content }));
  expect(screen.getByText(original.content, { selector: "p" }).closest("article")).toHaveAttribute("aria-current", "location");
});

it("不允许核对缺少轮次的旧状态，切换到新的未知轮次后必须重新确认", async () => {
  const { activities, writes, fetcher } = setup([chat(a, "复核")]);
  activities.set(a, { state: "unknown", turn_id: " ", reason: "缺少轮次" });
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 复核" }));
  await screen.findByText("执行结果未知");
  expect(screen.queryByText("缺少轮次")).toBeNull();
  expect(screen.queryByRole("button", { name: "核对私聊执行" })).toBeNull();
  activities.set(a, { state: "unknown", turn_id: "old" });
  Events.change(a);
  fireEvent.click(await screen.findByRole("button", { name: "核对私聊执行" }));
  const confirm = button("确认标记为失败");
  activities.set(a, { state: "unknown", turn_id: "new", reason: "新的未知轮次" });
  Events.change(a);
  await waitFor(() => expect(confirm).not.toBeInTheDocument());
  expect(screen.queryByRole("dialog", { name: "核对私聊执行" })).toBeNull();
  fireEvent.click(confirm);
  fireEvent.click(button("核对私聊执行"));
  expect(screen.getByRole("dialog", { name: "核对私聊执行" })).not.toHaveTextContent("new");
  fireEvent.click(button("取消"));
  vi.stubGlobal("fetch", (url: string, init: RequestInit) => url.endsWith("/activity") ?
    Response.json({ error: { message: "暂不可用" } }, { status: 503 }) : fetcher(url, init));
  Events.change(a);
  await screen.findByText(/私聊活动读取失败/);
  expect(screen.queryByRole("button", { name: "核对私聊执行" })).toBeNull();
  expect(writes).toEqual([]);
});

it("无法核实退出时保留原稿，错配回执只能由用户按原轮次与标识重试", async () => {
  const { activities, reconcile, writes } = setup([chat(a, "复核")]);
  activities.set(a, { state: "unknown", turn_id: "old" });
  const receipt = { direct_chat_id: a, turn_id: "old", state: "failed" };
  reconcile.mockResolvedValueOnce(Response.json({ error: { code: "conflict", message: "进程尚未退出" } }, { status: 409 }))
    .mockResolvedValueOnce(Response.json({ ...receipt, direct_chat_id: b }))
    .mockResolvedValueOnce(Response.json(receipt));
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 复核" }));
  type("继续核对");
  fireEvent.click(await screen.findByRole("button", { name: "核对私聊执行" }));
  const dialog = within(screen.getByRole("dialog", { name: "核对私聊执行" }));
  fireEvent.click(dialog.getByRole("button", { name: "确认标记为失败" }));
  expect(await dialog.findByRole("alert")).toHaveTextContent("暂时无法确认工作已停止");
  expect(writes).toHaveLength(1);
  expect(pendingWrites()).toEqual([]);
  fireEvent.click(dialog.getByRole("button", { name: "确认标记为失败" }));
  await waitFor(() => expect(dialog.getByRole("alert")).toHaveTextContent("无法确认这次处理结果"));
  expect(pendingWrites()).toHaveLength(1);
  fireEvent.click(dialog.getByRole("button", { name: "取消" }));
  expect(screen.queryByText("已将本轮标记为失败，未重发原消息。")).toBeNull();
  expect(input()).toHaveValue("继续核对");
  fireEvent.click(button("收件箱"));
  const journal = within(await screen.findByRole("dialog", { name: "收件箱" }));
  const row = within(journal.getByRole("article", { name: /复核.*核对私聊执行/ }));
  expect(row.getByText(/排队.*可能/)).toBeVisible();
  expect(row.queryByText(/原轮次|old/)).toBeNull();
  expect(pendingWrites()[0].body).toEqual({ turn_id: "old" });
  expect(writes).toHaveLength(2);
  activities.set(a, { state: "failed", turn_id: "old", reason: "已核对失败" });
  fireEvent.click(row.getByRole("button", { name: "重试原请求" }));
  await waitFor(() => expect(pendingWrites()).toEqual([]));
  expect(writes).toHaveLength(3);
  expect(writes[2]).toEqual(writes[1]);
  fireEvent.click(journal.getByRole("button", { name: "关闭收件箱" }));
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "收件箱" })).toBeNull());
  expect(await screen.findByText("已核对失败")).toBeVisible();
  expect(input()).toHaveValue("继续核对");
});

it("旧核对回执晚到时不改变新未知轮次，也不续用先前的确认", async () => {
  const { activities, reconcile, writes } = setup([chat(a, "复核")]);
  activities.set(a, { turn_id: "old", state: "unknown" });
  let finish!: (receipt: Response) => void;
  reconcile.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 复核" }));
  fireEvent.click(await screen.findByRole("button", { name: "核对私聊执行" }));
  fireEvent.click(button("确认标记为失败"));
  expect(button("正在核对…")).toBeDisabled();
  activities.set(a, { turn_id: "next", state: "unknown", reason: "下一轮待核对" });
  Events.change(a);
  await waitFor(() => expect(screen.queryByRole("button", { name: "正在核对…" })).toBeNull());
  await act(async () => finish(Response.json({ direct_chat_id: a, turn_id: "old", state: "failed" })));
  expect(screen.queryByText("已将本轮标记为失败，未重发原消息。")).toBeNull();
  expect(writes).toHaveLength(1);
  fireEvent.click(button("核对私聊执行"));
  expect(screen.getByRole("dialog", { name: "核对私聊执行" })).not.toHaveTextContent("next");
});

const retired = { ...chat(a, "复核"), project_name: project.name, read_only: true };
const bound = { ...chat(a, "复核"), project_name: project.name, project_id: project.id };
const privateFile = direct + "/" + a + "/attachments/sample/content";

it("已打开的关联私聊收到删除通知后，原地保留已答回执和撤回题目的草稿", async () => {
  const chats: DirectChat[] = [bound];
  const { feeds, questions, writes } = setup(chats, true);
  feeds.set(a, ["本月怎么汇总？", "下一步怎么做？"].map((text, index) => ({
    ...message(a, text, index + 1), project_id: project.id,
  })));
  questions.push(
    { ...question(a, "本月怎么汇总？"), project_id: project.id, status: "answered", answer_id: "answer",
      answer_message_id: "reply", answer_progress: "saved", answer_text: "按自然月", answered_at: "2026-12-26T10:01:00Z" },
    { ...question(a, "下一步怎么做？"), project_id: project.id, id: "dq_next", source_message_id: "m2" },
  );
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 复核" }));
  fireEvent.change(await screen.findByRole("textbox", { name: "回复全部问题" }), { target: { value: "先校对正文" } });
  expect(screen.getByText("答复已保存 按自然月")).toBeVisible();
  chats[0] = retired;
  questions[0].project_id = "";
  questions[1].project_id = "";
  questions[1].status = "withdrawn";
  act(() => Events.projectChanged());
  await screen.findByText(/关联项目已永久删除/);
  expect(await screen.findByText(/未发送.*先校对正文/)).toBeVisible();
  expect(screen.getByText("答复已保存 按自然月")).toBeVisible();
  expect(screen.queryByRole("button", { name: "确认答复" })).toBeNull();
  expect(writes).toHaveLength(0);
});

it("项目删除通知到达时先暂停操作，确认只读后保留草稿与附件名，跨聊和重载仍隔离", async () => {
  const chats: DirectChat[] = [bound, chat(b, "个人")];
  const { feeds, fetcher, writes, reads, activities } = setup(chats, true);
  feeds.set(a, [message(a, `历史资料 [报告.txt](${privateFile})`)]);
  activities.set(a, { turn_id: "turn", state: "unknown" });
  const view = render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 复核" }));
  const editor = input();
  type("保留的原稿");
  fireEvent.click(await screen.findByRole("button", { name: "报告.txt" }));
  await screen.findByText("私聊附件正文");
  let finish!: (result: Response) => void;
  vi.stubGlobal("fetch", (url: string, init: RequestInit) => url.startsWith(direct + "?")
    ? new Promise<Response>(resolve => { finish = resolve; }) : fetcher(url, init));
  Events.projectChanged();
  await screen.findByText(/正在核对关联项目/);
  expect(screen.queryByRole("dialog", { name: "报告.txt" })).toBeNull();
  expect(screen.queryByRole("button", { name: "核对私聊执行" })).toBeNull();
  expect(screen.queryByRole("button", { name: "报告.txt" })).toBeNull();
  expect(screen.queryByRole("button", { name: "发送" })).toBeNull();
  expect(screen.queryByRole("button", { name: "回复" })).toBeNull();
  expect(screen.queryByText(/关联项目已永久删除/)).toBeNull();
  fireEvent.keyDown(editor, { key: "Enter" });
  chats[0] = retired;
  vi.stubGlobal("fetch", fetcher);
  await act(async () => finish(page(chats)));
  expect(await screen.findByText(/关联项目已永久删除/)).toHaveTextContent("不再使用项目记忆和文件");
  expect(button("私聊 复核")).toHaveTextContent("只读");
  expect(button("私聊 复核")).toHaveAccessibleDescription(/周报.*只读/);
  expect(screen.getByRole("heading", { name: "复核" })).toHaveAccessibleDescription("林青 · 周报 · 只读");
  expect(screen.queryByRole("textbox", { name: "消息" })).toBeNull();
  expect(screen.queryByLabelText("选择附件文件")).toBeNull();
  expect(screen.queryByRole("button", { name: "添加附件" })).toBeNull();
  expect(screen.getByText("报告.txt")).toBeVisible();
  fireEvent.click(screen.getByText("查看未发送的草稿"));
  expect(screen.getByText("保留的原稿")).toBeVisible();
  fireEvent.click(button("私聊 个人"));
  expect(input()).toHaveValue("");
  type("我的独立草稿");
  fireEvent.click(button("私聊 复核"));
  view.unmount();
  render(<App />);
  await screen.findByText(/关联项目已永久删除/);
  expect(await screen.findByText("报告.txt")).toBeVisible();
  expect(screen.queryByRole("button", { name: "报告.txt" })).toBeNull();
  fireEvent.click(screen.getByText("查看未发送的草稿"));
  expect(screen.getByText("保留的原稿")).toBeVisible();
  fireEvent.click(button("私聊 个人"));
  expect(input()).toHaveValue("我的独立草稿");
  expect(reads.filter(url => url === privateFile)).toHaveLength(1);
  expect(writes).toEqual([]);
});

it("只读私聊允许更新实际读位，不读取运行或附件，不展示回复或核对操作", async () => {
  const { feeds, reads, writes, activities } = setup([{ ...retired, unread: 1, first_unread_message_id: "m1", last_message_id: "m1" }]);
  feeds.set(a, [message(a, `![截图.png](${privateFile})`)]);
  activities.set(a, { turn_id: "old", state: "unknown" });
  vi.spyOn(document, "hasFocus").mockReturnValue(true);
  vi.stubGlobal("IntersectionObserver", class {
    constructor(private callback: (entries: unknown[]) => void) {}
    observe(target: Element) { this.callback([{ target, isIntersecting: true, intersectionRect: { height: 18 } }]); }
    disconnect() {}
  });
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 复核" }));
  expect(await screen.findByText("截图.png")).toBeVisible();
  await waitFor(() => expect(button("私聊 复核")).not.toHaveTextContent("未读"));
  expect(screen.queryByRole("button", { name: "回复" })).toBeNull();
  expect(screen.queryByRole("button", { name: "核对私聊执行" })).toBeNull();
  expect(screen.queryByRole("button", { name: "截图.png" })).toBeNull();
  expect(reads.filter(url => url.endsWith("/activity") || url.endsWith("/content"))).toEqual([]);
  expect(writes).toEqual([{ path: direct + "/" + a + "/read", body: { through_message_id: "m1" }, key: expect.any(String) }]);
});

it("关联项目核对失败时暂停发送，不把暂时失败当删除，恢复后仍可继续原稿", async () => {
  const { writes, options } = setup([bound], true);
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 复核" }));
  const editor = input();
  editor.focus();
  type("待补充");
  options.unavailable = true;
  Events.projectChanged();
  await screen.findByText(/暂时无法核对关联项目/);
  expect(screen.getByRole("region", { name: "消息时间线" })).toHaveFocus();
  expect(button("私聊 复核")).not.toHaveTextContent("只读");
  expect(screen.queryByText(/关联项目已永久删除/)).toBeNull();
  fireEvent.keyDown(editor, { key: "Enter" });
  expect(writes).toEqual([]);
  options.unavailable = false;
  fireEvent.click(button("重新核对关联项目"));
  expect(await screen.findByRole("textbox", { name: "消息" })).toHaveValue("待补充");
  expect(button("发送")).toBeEnabled();
});

it("只有服务端确认只读后才能清除待确认发送与核对，已读请求仍有效", async () => {
  const chats: DirectChat[] = [];
  const { options, writes, reads, fetcher } = setup(chats);
  const saved = [
    { path: direct + "/" + a + "/messages", body: { content: "原消息" } },
    { path: direct + "/" + a + "/reconcile", body: { turn_id: "old" } },
    { path: direct + "/" + a + "/read", body: { through_message_id: "m1" } },
  ].map((write, index) => ({ ...write, key: "key" + index, method: "POST" }));
  const lookup = { path: saved[2].path + "/receipt", key: saved[2].key, body: saved[2].body };
  const checks: typeof writes = [];
  let confirmedKey = "other";
  vi.stubGlobal("fetch", async (path: string, init?: RequestInit) => {
    if (path !== lookup.path || init?.method !== "POST") return fetcher(path, init);
    const key = new Headers(init.headers).get("Idempotency-Key");
    const body = JSON.parse(String(init.body));
    checks.push({ path, key, body });
    if (key !== confirmedKey || body.through_message_id !== "m1") return new Response(null, { status: 404 });
    return Response.json({ id: a, through_message_id: "m1" });
  });
  localStorage.setItem("aw:v1:writes", JSON.stringify(saved));
  options.unavailable = true;
  render(<App />);
  await screen.findByText(/私聊读取失败/);
  fireEvent.click(button("收件箱"));
  const journal = within(await screen.findByRole("dialog", { name: "收件箱" }));
  const verify = () => journal.getByRole("button", { name: "核对已读回执" });
  const retries = await journal.findAllByRole("button", { name: "重试原请求" });
  expect(retries).toHaveLength(2);
  for (const retry of retries) expect(retry).toBeDisabled();
  expect(verify()).toBeDisabled();
  expect(checks).toEqual([lookup]);
  expect(journal.queryByText("清除失效记录")).toBeNull();
  options.unavailable = false;
  Events.projectChanged();
  await waitFor(() => expect(reads.filter(path => path.startsWith(direct + "?"))).toHaveLength(2));
  expect(journal.queryByText("清除失效记录")).toBeNull();
  expect(verify()).toBeDisabled();
  expect(pendingWrites()).toEqual(saved);
  chats.push(retired);
  Events.projectChanged();
  await waitFor(() => expect(journal.getAllByText(/关联项目已永久删除，此私聊已只读/)).toHaveLength(2));
  expect(journal.queryByRole("button", { name: "重试原请求" })).toBeNull();
  expect(verify()).toBeEnabled();
  const clear = journal.getAllByRole("button", { name: "清除失效记录" });
  expect(clear).toHaveLength(2);
  clear.forEach(button => fireEvent.click(button));
  expect(pendingWrites()).toEqual([saved[2]]);
  expect(writes).toEqual([]);
  fireEvent.click(verify());
  await journal.findByText(/已读回执尚未确认，原记录已保留/);
  expect(checks).toEqual([lookup, lookup]);
  expect(pendingWrites()).toEqual([saved[2]]);
  expect(journal.queryByRole("button", { name: "重试原请求" })).toBeNull();
  expect(journal.queryByText("清除失效记录")).toBeNull();
  confirmedKey = saved[2].key;
  fireEvent.click(verify());
  await journal.findByText(/已核对私聊已读回执/);
  expect(checks).toEqual([lookup, lookup, lookup]);
  expect(pendingWrites()).toEqual([]);
  expect(writes).toEqual([]);
});

it("私聊和 Bot 列表更新失败后分别重读，保留原列表，不创建私聊", async () => {
  const { options, writes } = setup([chat(a, "旧会话")]);
  render(<App />);
  const previous = await screen.findByRole("button", { name: "私聊 旧会话" });
  options.unavailable = true;
  act(() => Events.change(a));
  const list = screen.getByRole("navigation", { name: "项目与频道" });
  expect(await within(list).findByRole("alert")).toHaveTextContent("私聊读取失败，暂不可用");
  expect(previous).toBeVisible();
  options.unavailable = false;
  fireEvent.click(button("重新读取私聊"));
  await waitFor(() => expect(within(list).queryByRole("alert")).toBeNull());
  expect(list).toHaveFocus();
  const row = await botRow();
  options.botFailure = true;
  const data = JSON.stringify({ type: "bot", entity_id: bot.id, id: crypto.randomUUID() });
  act(() => { Events.current.dispatchEvent(new MessageEvent("bot", { data })); });
  expect(await within(list).findByRole("alert")).toHaveTextContent("会话读取失败，目录不可用");
  expect(row).toBeVisible();
  options.botFailure = false;
  fireEvent.click(button("重新读取会话"));
  await waitFor(() => expect(within(list).queryByRole("alert")).toBeNull());
  expect(list).toHaveFocus();
  fireEvent.click(button(bot.name));
  await screen.findByRole("heading", { name: "旧会话" });
  expect(writes).toHaveLength(0);
});

it("交接记录的 Bot 侧栏仅供核对，不加载记忆、技能或定时计划", async () => {
  const { fetcher, reads } = setup([{ ...chat(a, "收件记录"), handoff: true }]);
  vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
    if (url === base + "/bots/bot") return Response.json({ ...bot, workspace_id: "ws" });
    return fetcher(url, init);
  });
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 收件记录" }));
  fireEvent.click(button("Bot 侧栏"));
  const panel = within(screen.getByRole("complementary", { name: "Bot 详情" }));
  expect(await panel.findByText("此交接会话仅供核对，请在原私聊继续。")).toBeVisible();
  expect(panel.queryByRole("tab")).toBeNull();
  expect(panel.queryByRole("button", { name: "新建计划" })).toBeNull();
  expect(reads.some(url => /\/bots\/bot\/(memory|skills|schedules)/.test(url))).toBe(false);
});

it("私聊侧栏按会话切换，旧 Bot 的迟到响应不会覆盖当前身份和只读保护", async () => {
  const retired = { ...chat(b, "旧项目"), bot_id: "old", bot_name: "小林", read_only: true };
  const { fetcher, reads } = setup([chat(a, "整理文档"), retired]);
  let release!: () => void;
  const pending = new Promise<void>(resolve => { release = resolve; });
  vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
    if (url === base + "/bots/bot") return pending.then(() => Response.json({ ...bot, workspace_id: "ws" }));
    if (url === base + "/bots/old") return Response.json({ ...bot, workspace_id: "ws", id: "old", name: "小林", role: "收集草稿" });
    return fetcher(url, init);
  });
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 整理文档" }));
  type("本地草稿");
  const trigger = button("Bot 侧栏");
  fireEvent.click(trigger);
  const panel = within(screen.getByRole("complementary", { name: "Bot 详情" }));
  expect(panel.getByRole("status")).toHaveTextContent("正在读取");
  fireEvent.click(button("私聊 旧项目"));
  await panel.findByText("收集草稿");
  await act(async () => release());
  expect(panel.queryByText(bot.role)).toBeNull();
  expect(panel.queryByRole("button", { name: "新建计划" })).toBeNull();
  expect(reads.some(url => url.includes("/bots/old/schedules"))).toBe(false);
  fireEvent.keyDown(panel.getByRole("button", { name: "关闭详情" }), { key: "Escape" });
  expect(screen.queryByRole("complementary", { name: "Bot 详情" })).toBeNull();
  fireEvent.click(button("私聊 整理文档"));
  expect(input()).toHaveValue("本地草稿");
  fireEvent.click(button("Bot 侧栏"));
  await panel.findByText("暂无定时工作");
  expect(screen.getByText(bot.role)).toBeVisible();
});

it("私聊侧栏在浏览器返回时保护计划草稿与待核对的提交，明确放弃后才切换私聊", async () => {
  const { fetcher } = setup([chat(a, "查收资料"), chat(b, "核对摘要")]);
  let submissions = 0;
  vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
    if (url === base + "/bots/bot") return Response.json({ ...bot, workspace_id: "ws" });
    if (url === base + "/schedules/preview") return Response.json({ times: ["2035-03-26T08:00:00Z"] });
    if (url === base + "/schedules" && init?.method === "POST") {
      submissions++;
      throw new Error("回执中断");
    }
    return fetcher(url, init);
  });
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 查收资料" }));
  const previous = location.hash;
  fireEvent.click(button("私聊 核对摘要"));
  const current = location.hash;
  expect(current).not.toBe(previous);
  fireEvent.click(button("Bot 侧栏"));
  await screen.findByText("暂无定时工作");
  fireEvent.click(button("新建计划"));
  const title = screen.getByLabelText("计划名称");
  fireEvent.change(title, { target: { value: "早间核对" } });
  fireEvent.change(screen.getByLabelText("私聊消息"), { target: { value: "检查摘要" } });
  history.back();
  const keep = await screen.findByRole("button", { name: "继续编辑" });
  expect(location.hash).toBe(current);
  fireEvent.click(keep);
  expect(title).toHaveValue("早间核对");
  fireEvent.click(button("创建计划"));
  await screen.findByRole("button", { name: "重新核对提交" });
  history.back();
  await screen.findByText("创建结果尚未确认");
  expect(location.hash).toBe(current);
  fireEvent.click(button("放弃草稿"));
  await waitFor(() => expect(location.hash).toBe(previous));
  await screen.findByRole("heading", { name: "查收资料" });
  expect(submissions).toBe(1);
});

it("私聊侧栏收到忘掉记忆的回执后立即移除旧内容", async () => {
  const { fetcher, writes } = setup([chat(a, "核对摘要")]);
  const item = { id: "m", content: "周报关注附录", source_revision: "rev", origin: "editor", updated_at: "2026-12-30T00:00:00Z" };
  const identity = { chat_id: a, bot_id: bot.id, preview_id: "preview", action: "remove" };
  let removed = false;
  vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
    if (url === base + "/bots/bot") return Response.json({ ...bot, workspace_id: "ws" });
    if (url === base + "/bots/bot/memory") return Response.json({ bot_id: bot.id, revision: removed ? "after" : "rev", items: removed ? [] : [item] });
    if (url === direct + "/" + a + "/memory/preview") return Response.json({ ...identity, base_revision: "rev", matches: [item] });
    if (url === direct + "/" + a + "/memory/actions") {
      removed = true;
      return Response.json({ ...identity, id: item.id, revision: "after" });
    }
    return fetcher(url, init);
  });
  render(<App />);
  fireEvent.click(await screen.findByRole("button", { name: "私聊 核对摘要" }));
  fireEvent.click(button("Bot 侧栏"));
  const panel = within(screen.getByRole("complementary", { name: "Bot 详情" }));
  fireEvent.click(await panel.findByRole("tab", { name: "资料库" }));
  fireEvent.click(panel.getByText("记忆"));
  await panel.findByText(item.content);
  type("忘掉周报关注附录");
  await waitFor(() => expect(button("发送")).toBeEnabled());
  fireEvent.click(button("发送"));
  fireEvent.click(await screen.findByRole("button", { name: "确认忘掉" }));
  await screen.findByText("已从当前记忆中移除");
  await panel.findByText("此私聊暂无可用记忆");
  expect(panel.queryByText(item.content)).toBeNull();
  expect(writes).toEqual([]);
});
