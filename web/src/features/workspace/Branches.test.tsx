import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { App } from "../../App";
import { pendingWrites } from "../../api/client";
import type { BranchInput, DirectChat, DirectDecision, Message } from "../../api/types";
import { holdDialogExit, stubDialogMethods } from "../../test/dialog";

stubDialogMethods();

const base = "/api/v1";
const direct = base + "/direct-chats";
const first = "a".repeat(32);
const next = "b".repeat(32);
const other = "d".repeat(32);
const scope = { project_id: "1".repeat(32), channel_id: "2".repeat(32) };
const area = "3".repeat(32);
const channel = base + "/projects/" + scope.project_id + "/channels/" + scope.channel_id;
const stamp = { created_at: "2026-12-26T10:00:00Z", updated_at: "2026-12-26T10:00:00Z" };
const bot = { id: "lin", name: "小林", role: "校对", provider_id: "local", model: "初稿", avatar: { shape: "cloud", tint: "blue" } };
const second = { ...bot, id: "gao", name: "小高" };
const chat = (id: string, title: string): DirectChat => ({
  ...stamp, id, title, project_id: scope.project_id, project_name: "出版", bot_id: bot.id, bot_name: bot.name, bot_avatar: bot.avatar, unread: 0,
});
const message = (id: string, content: string, sequence = 1): Message => ({
  ...scope, ...stamp, id, content, sequence, source_kind: "member", sender_id: "member",
});
const personal = (direct_chat_id: string, id: string, content: string, sequence = 1): Message =>
  ({ ...message(id, content, sequence), direct_chat_id, channel_id: undefined, sender_id: bot.id });
const entry: Message = { ...message("entry", "创建子区", 2), subarea_entry: true, source_kind: "platform", sender_id: "platform", task_id: area };
const task = { ...scope, ...stamp, id: area, title: "复核校样", requirement: "核对引用", status: "queued", revision: 1 };
const page = (items: unknown[], next_cursor = "") => Response.json({ items, next_cursor });
const button = (name: string) => screen.getByRole("button", { name });
const editor = () => screen.getByRole("textbox", { name: "消息" });
const type = (value: string) => fireEvent.change(editor(), { target: { value } });
const row = (id: string) => document.querySelector<HTMLElement>('[data-message="' + id + '"]')!;

beforeEach(() => {
  history.replaceState(null, "", "/");
  localStorage.clear();
  vi.stubGlobal("EventSource", class extends EventTarget { close() {} });
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

function setup() {
  const chats = [chat(first, "讨论")];
  const messages = [
    message("text", "第一版稿件"),
    entry,
    { ...message("delivery-gap:notice", "成员加入频道", 3), source_kind: "platform" as const },
    { ...message("task-note", "核对脚注", 4), subarea_id: area, task_id: area },
    personal(first, "original", "原始问题"),
  ];
  const writes: { path: string; body: BranchInput; key: string | null }[] = [];
  const reads: URL[] = [];
  const state = { wrongReceipt: false, unavailable: false, missingChannel: false };
  const lookup = vi.fn<(id: string) => Response | Promise<Response> | undefined>();
  const questions: DirectDecision[] = [];
  const fetcher = vi.fn(async (url: string, init?: RequestInit) => {
    const location = new URL(url, "http://localhost");
    const { pathname: path, searchParams: params } = location;
    if (init?.method === "POST") {
      const body: BranchInput = JSON.parse(String(init.body));
      writes.push({ path, body, key: new Headers(init.headers).get("Idempotency-Key") });
      if (path !== direct + "/branches") throw Error(path);
      const id = chats.length === 1 ? next : other;
      const anchor = id === next ? "copy" : "second-copy";
      const source_title = body.source.direct_chat_id ? chats.find(item => item.id === body.source.direct_chat_id)!.title :
        body.source.subarea_id ? task.title : "周报";
      const created: DirectChat = {
        ...chat(id, body.title!), bot_id: body.bot_id, bot_name: body.bot_id === bot.id ? bot.name : second.name,
        branch: { source: body.source, source_title, anchor_message_id: anchor, message_count: 1, model: body.model },
        through_message_id: anchor, last_message_id: anchor,
      };
      if (state.wrongReceipt) return Response.json({ ...created, bot_id: "wrong" });
      chats.unshift(created);
      messages.push({ ...personal(id, anchor, "原问题 [旧链接](https://example.org) ![资料.png](" + direct + "/" + first + "/attachments/a/content)"),
        inherited_author: "原作者" });
      return Response.json(created);
    }
    reads.push(location);
    if (path === base + "/workspace") return Response.json({ id: "ws", name: "工作区" });
    if (path === base + "/conversations") return Response.json({ bots: [], items: chats.map(chat => ({ direct_chat_id: chat.id, pinned: false })) });
    if (path === base + "/projects") return page([{ id: scope.project_id, name: "出版", ...stamp }]);
    if (path.endsWith("/channels")) return page([{ id: state.missingChannel ? other : scope.channel_id, project_id: scope.project_id, name: "周报", ...stamp }]);
    if (path === channel + "/tasks") return page([task]);
    if (path === base + "/bots") return page([bot, second]);
    if (path === base + "/providers") return Response.json([{ id: "local", display_name: "本机", models: [
      { id: "初稿" }, { id: "定稿", thinking_levels: ["high"] },
    ] }]);
    if (path === base + "/me/inbox") return Response.json([]);
    if (path === base + "/me/quotas") return Response.json({ items: [], alerts: [] });
    if (path === direct) return state.unavailable ? Response.json({}, { status: 503 }) : page(chats);
    if (path.endsWith("/decisions")) return page(questions.filter(item => item.direct_chat_id === path.split("/")[4]));
    if (path.endsWith("/activity")) return Response.json({});
    if (path.endsWith("/messages") || path.endsWith("/history")) {
      const id = params.get("message_id");
      const chatId = path.startsWith(direct) ? path.split("/")[4] : undefined;
      const items = messages.filter(item => item.direct_chat_id === chatId);
      if (id) return lookup(id) ?? page(items.filter(item => item.id === id));
      const after = Number(params.get("after_sequence"));
      const before = Number(params.get("before")) || Infinity;
      const limit = Number(params.get("limit")) || 50;
      const visible = items.filter(item => item.subarea_id === (params.get("subarea_id") ?? undefined) &&
        item.sequence > after && item.sequence < before).sort((a, b) => after ? a.sequence - b.sequence : b.sequence - a.sequence);
      return page(visible.slice(0, limit), visible.length > limit ? String(visible[limit - 1].sequence) : "");
    }
    return page([]);
  });
  vi.stubGlobal("fetch", fetcher);
  return { chats, messages, writes, reads, state, lookup, questions };
}

async function newBranch(id: string, keyboard = false) {
  await waitFor(() => expect(row(id)).toBeVisible());
  const trigger = within(row(id)).getByRole("button", { name: "消息操作" });
  if (keyboard) fireEvent.keyDown(trigger, { key: "F10", shiftKey: true });
  else fireEvent.click(trigger);
  fireEvent.click(screen.getByRole("menuitem", { name: "从此处分支" }));
  const dialog = screen.getByRole("dialog", { name: "新建分支" });
  expect(dialog).toHaveTextContent("包含这条消息");
  expect(dialog).toHaveTextContent("不会重发");
  return { trigger, dialog, form: within(dialog) };
}

it("普通消息、平台通知和子区入口都能用键盘分支，取消保留焦点和原稿", async () => {
  const { writes } = setup();
  render(<App />);
  await screen.findByText("第一版稿件");
  type("未发送的原稿");
  for (const id of ["text", "delivery-gap:notice", "entry"]) {
    const { trigger, dialog, form } = await newBranch(id, true);
    expect(await form.findByRole("button", { name: bot.name })).toBeVisible();
    expect(dialog).toHaveTextContent("周报");
    fireEvent(dialog, new Event("cancel", { cancelable: true }));
    expect(trigger).toHaveFocus();
    expect(editor()).toHaveValue("未发送的原稿");
  }
  expect(writes).toEqual([]);
});

it("取消分支先回焦到原消息，退场期间从其他消息打开的新分支独立填写", async () => {
  const { writes } = setup();
  render(<App />);
  await screen.findByText("第一版稿件");
  const first = await newBranch("text", true);
  fireEvent.click(await first.form.findByRole("button", { name: bot.name }));
  const field = first.form.getByRole("textbox", { name: "分支名称" });
  fireEvent.change(field, { target: { value: "旧稿" } });
  const finish = holdDialogExit(first.dialog);
  fireEvent(first.dialog, new Event("cancel", { cancelable: true }));
  expect(first.trigger).toHaveFocus();
  expect(field).toBeInTheDocument();
  const next = await newBranch("entry", true);
  await act(async () => finish());
  expect(next.form.getByRole("searchbox", { name: "搜索 Bot" })).toHaveFocus();
  fireEvent.click(await next.form.findByRole("button", { name: bot.name }));
  expect(next.form.getByRole("textbox", { name: "分支名称" })).toHaveValue("");
  fireEvent.click(next.form.getByRole("button", { name: "关闭新建分支" }));
  expect(next.trigger).toHaveFocus();
  expect(writes).toEqual([]);
});

it.each([false, true])("从主频道或子区分支只提交本区锚点和所选 Bot，子区=%s", async subarea => {
  const { writes } = setup();
  render(<App />);
  const open = await screen.findByRole("button", { name: /复核校样/ });
  if (subarea) fireEvent.click(open);
  const id = subarea ? "task-note" : "entry";
  const { form } = await newBranch(id);
  fireEvent.click(await form.findByRole("button", { name: second.name }));
  const title = (subarea ? task.title : "周报") + "的分支";
  expect(form.getByRole("textbox", { name: "分支名称" })).toHaveAttribute("placeholder", title);
  expect(form.queryByRole("combobox", { name: "关联项目" })).toBeNull();
  fireEvent.click(form.getByRole("button", { name: "创建分支" }));
  await screen.findByRole("heading", { name: title });
  expect(button("分支 " + title)).toHaveAttribute("aria-current", "page");
  expect(writes).toEqual([{ path: direct + "/branches", key: expect.any(String), body: {
    title, bot_id: second.id, source: { ...scope, ...(subarea ? { subarea_id: area } : {}), message_id: id },
  } }]);
});

it("私聊可以只换模型，错回执保留原稿和配置，二次分支只引用父分支的副本", async () => {
  const { writes, state, reads } = setup();
  history.replaceState(null, "", "#aw?direct=" + first);
  render(<App />);
  await screen.findByText("原始问题");
  type("原私聊草稿");
  const { form } = await newBranch("original");
  const title = await form.findByRole("textbox", { name: "分支名称" });
  fireEvent.change(title, { target: { value: "备用方案" } });
  fireEvent.click(form.getByRole("button", { name: /选择 Agent 和模型/ }));
  const picker = within(screen.getByRole("dialog", { name: "选择 Agent 和模型" }));
  fireEvent.click(picker.getByRole("button", { name: "定稿" }));
  fireEvent.click(picker.getByRole("button", { name: "高" }));
  fireEvent.click(picker.getByRole("button", { name: "应用选择" }));
  state.wrongReceipt = true;
  fireEvent.click(form.getByRole("button", { name: "创建分支" }));
  expect(await form.findByRole("alert")).toHaveTextContent("回执");
  expect(title).toHaveValue("备用方案");
  expect(pendingWrites()).toHaveLength(1);
  state.wrongReceipt = false;
  fireEvent.click(form.getByRole("button", { name: "创建分支" }));
  await screen.findByRole("heading", { name: "备用方案" });
  expect(editor()).toHaveValue("");
  expect(writes[0].body).toEqual({ title: "备用方案", bot_id: bot.id, source: { direct_chat_id: first, message_id: "original" },
    model: { provider_id: "local", model: "定稿", thinking_level: "high" } });
  expect(writes[1]).toEqual(writes[0]);
  expect(pendingWrites()).toEqual([]);
  await screen.findByText("原作者");
  expect(row("copy")).toHaveAttribute("data-inherited", "true");
  expect(row("copy")).toHaveTextContent("资料.png");
  expect(row("copy").querySelector("a, img, .chat-preview-link, .decision-card")).toBeNull();
  expect(screen.getByRole("separator", { name: "从这里开始分支" })).toBeVisible();
  type("第一分支草稿");
  const again = await newBranch("copy");
  fireEvent.click(await again.form.findByRole("button", { name: "更换 Bot" }));
  fireEvent.click(again.form.getByRole("button", { name: second.name }));
  fireEvent.click(again.form.getByRole("button", { name: "创建分支" }));
  await screen.findByRole("heading", { name: "备用方案的分支" });
  expect(writes).toHaveLength(3);
  expect(writes[2].body).toEqual({ title: "备用方案的分支", bot_id: second.id, source: { direct_chat_id: next, message_id: "copy" } });
  expect(reads.some(url => url.pathname.endsWith("/content"))).toBe(false);
  expect(button("私聊 讨论")).toHaveTextContent("草稿");
  expect(button("分支 备用方案")).toHaveTextContent("草稿");
  fireEvent.click(button("私聊 讨论"));
  expect(editor()).toHaveValue("原私聊草稿");
  fireEvent.click(button("分支 备用方案"));
  expect(editor()).toHaveValue("第一分支草稿");
});

it("项目删除后分支保留静态作者和附件名，禁止返回原消息、继续执行或再次分支", async () => {
  const { chats, messages, reads, writes } = setup();
  history.replaceState(null, "", "#aw?direct=" + next);
  chats.push({ ...chat(next, "归档记录"), project_id: undefined, read_only: true,
    branch: { source: { ...scope, message_id: "text" }, source_title: "周报", anchor_message_id: "copy", message_count: 1 } });
  messages.push({ ...personal(next, "copy", "复核 [稿件.txt](" + channel + "/attachments/a/content)"), project_id: "", inherited_author: "原校对" });
  render(<App />);
  await screen.findByText("原校对");
  expect(screen.getByText("稿件.txt")).toBeVisible();
  expect(screen.getByText(/关联项目已永久删除/)).toBeVisible();
  expect(screen.queryByRole("button", { name: "返回原消息" })).toBeNull();
  expect(screen.queryByRole("button", { name: "发送" })).toBeNull();
  expect(screen.queryByRole("button", { name: "稿件.txt" })).toBeNull();
  fireEvent.click(button("消息操作"));
  expect(screen.queryByRole("menuitem", { name: "从此处分支" })).toBeNull();
  expect(screen.queryByRole("menuitem", { name: "回复" })).toBeNull();
  expect(reads.some(url => url.pathname.endsWith("/content") || url.pathname.endsWith("/activity"))).toBe(false);
  expect(writes).toEqual([]);
});

async function travel(delta: number) {
  await act(async () => {
    const changed = new Promise<void>(resolve => window.addEventListener("popstate", () => resolve(), { once: true }));
    history.go(delta);
    await changed;
  });
}

async function highlighted(id: string) {
  await waitFor(() => expect(row(id)).toHaveAttribute("aria-current", "location"));
  expect(row(id)).toHaveAttribute("data-located", "true");
  expect(row(id)).toHaveFocus();
}

it.each([false, true])("返回原消息跨页高亮，前进后退和刷新保留原范围，子区=%s", async subarea => {
  const { messages, reads, writes } = setup();
  const view = await act(async () => render(<App />));
  const open = await screen.findByRole("button", { name: /复核校样/ });
  if (subarea) await act(async () => { fireEvent.click(open); });
  const id = subarea ? "task-note" : "entry";
  await waitFor(() => expect(row(id)).toBeVisible());
  type("原稿");
  const { form } = await newBranch(id);
  fireEvent.click(await form.findByRole("button", { name: bot.name }));
  fireEvent.click(form.getByRole("button", { name: "创建分支" }));
  const origin = await screen.findByRole("region", { name: "分支来源" });
  expect(origin).toHaveTextContent(subarea ? "复核校样" : "周报");
  expect(origin).toHaveTextContent("继承 1 条");
  type("分支原稿");
  for (let i = 0; i < 115; i++) messages.push({ ...message("new-" + i, "新消息 " + i, i + 10), subarea_id: subarea ? area : undefined });
  await act(async () => { fireEvent.click(within(origin).getByRole("button", { name: "返回原消息" })); });
  await highlighted(id);
  const params = new URLSearchParams(location.hash.slice(4));
  expect(Object.fromEntries(params)).toEqual({ project: scope.project_id, channel: scope.channel_id, message: id, ...(subarea ? { subarea: area } : {}) });
  expect(editor()).toHaveValue("原稿");
  expect(reads.some(url => url.pathname === channel + "/messages" && url.searchParams.has("before") && url.searchParams.has("after_sequence"))).toBe(true);
  expect(button("加载中间消息")).toBeVisible();
  await travel(-1);
  await screen.findByRole("region", { name: "分支来源" });
  expect(editor()).toHaveValue("分支原稿");
  await travel(1);
  await highlighted(id);
  expect(editor()).toHaveValue("原稿");
  view.unmount();
  localStorage.setItem("aw:v1:selection", JSON.stringify({ projectId: other, channels: { [other]: other } }));
  await act(async () => render(<App />));
  await highlighted(id);
  expect(editor()).toHaveValue("原稿");
  expect(writes).toHaveLength(1);
});

it("回跳前拒绝空页、重复记录和其他范围的同名消息，留在分支原地重试", async () => {
  const { chats, lookup, reads, writes } = setup();
  chats.push({ ...chat(next, "校对分支"), branch: { source: { ...scope, message_id: entry.id },
    source_title: "周报", anchor_message_id: "copy", message_count: 1 } });
  history.replaceState(null, "", "#aw?direct=" + next);
  render(<App />);
  await screen.findByRole("region", { name: "分支来源" });
  type("保留");
  const wrong = [page([]), page([entry, entry]), page([{ ...entry, subarea_id: area }]), page([{ ...entry, id: "other" }]),
    page([{ ...entry, channel_id: other }]), page([{ ...entry, project_id: other }]), page([{ ...entry, direct_chat_id: other }]),
    Response.json({}, { status: 503 })];
  for (const [index, response] of wrong.entries()) {
    lookup.mockReturnValueOnce(response);
    fireEvent.click(button(index ? "重新定位" : "返回原消息"));
    await screen.findByRole("button", { name: "重新定位" });
    expect(screen.getByRole("alert")).toHaveTextContent("原消息");
    expect(location.hash).toBe("#aw?direct=" + next);
    expect(editor()).toHaveValue("保留");
  }
  expect(reads.some(url => url.pathname.endsWith("/channels"))).toBe(false);
  fireEvent.click(button("重新定位"));
  await highlighted("entry");
  expect(writes).toEqual([]);
});

it("多层分支每次返回直接父级，私聊旧页、同名会话和各自未读彼此独立", async () => {
  const { chats, messages, writes, reads } = setup();
  const parent = { ...chat(next, "复核"), unread: 1, first_unread_message_id: "latest",
    branch: { source: { direct_chat_id: first, message_id: "original" }, source_title: "讨论", anchor_message_id: "copy", message_count: 1 } };
  chats.push(parent, { ...chat(other, "复核"), branch: { source: { direct_chat_id: next, message_id: "copy" },
    source_title: "复核", anchor_message_id: "copy-two", message_count: 1 } });
  messages.push({ ...personal(next, "copy", "第一层副本"), inherited_author: "原作者" });
  for (let i = 0; i < 95; i++) messages.push(personal(next, "later-" + i, "后续 " + i, i + 2));
  messages.push(personal(next, "latest", "最新一问", 120));
  history.replaceState(null, "", "#aw?direct=" + other);
  vi.spyOn(document, "hasFocus").mockReturnValue(true);
  const view = await act(async () => render(<App />));
  const returnToParent = async () => {
    const origin = await screen.findByRole("region", { name: "分支来源" });
    await act(async () => { fireEvent.click(within(origin).getByRole("button", { name: "返回原消息" })); });
  };
  await returnToParent();
  await highlighted("copy");
  expect(location.hash).toBe("#aw?direct=" + next + "&message=copy");
  const tree = within(screen.getByRole("navigation", { name: "项目与频道" }));
  const current = tree.getByRole("button", { name: "分支 复核" });
  expect(current).toHaveAttribute("aria-current", "page");
  expect(current).toHaveTextContent("未读 1");
  expect(tree.getByRole("button", { name: "分支 复核 2" })).not.toHaveAttribute("aria-current");
  expect(reads.some(url => url.pathname === direct + "/" + next + "/messages" && url.searchParams.has("before"))).toBe(true);
  view.unmount();
  await act(async () => render(<App />));
  await highlighted("copy");
  await returnToParent();
  await highlighted("original");
  expect(location.hash).toBe("#aw?direct=" + first + "&message=original");
  await travel(-1);
  await highlighted("copy");
  expect(writes).toEqual([]);
});

it("原私聊读取失败可重读，确认不可用后重新定位只读取私聊", async () => {
  const { state, chats, reads, writes } = setup();
  const original = chats.pop()!;
  state.unavailable = true;
  history.replaceState(null, "", "#aw?direct=" + first + "&message=original");
  render(<App />);
  const pane = within(within(screen.getByRole("main")).getByRole("region", { name: "私聊" }));
  expect(await pane.findByRole("alert")).toHaveTextContent("私聊读取失败");
  expect(pane.queryByRole("button", { name: "重新定位" })).toBeNull();
  const projectReads = () => reads.filter(url => url.pathname === base + "/projects").length;
  const before = projectReads();
  state.unavailable = false;
  fireEvent.click(pane.getByRole("button", { name: "重新读取" }));
  const locate = await pane.findByRole("button", { name: "重新定位" });
  expect(pane.getByRole("alert")).toHaveTextContent("原消息所在的私聊已不可用");
  chats.push(original);
  fireEvent.click(locate);
  await highlighted("original");
  expect(projectReads()).toBe(before);
  expect(writes).toEqual([]);
});

it("刷新后的原频道已失效时，不回退到同项目的其他频道", async () => {
  const { state, reads } = setup();
  state.missingChannel = true;
  history.replaceState(null, "", "#aw?project=" + scope.project_id + "&channel=" + scope.channel_id + "&message=delivery-gap%3Anotice");
  render(<App />);
  expect(await screen.findByRole("alert")).toHaveTextContent("原消息所在的频道");
  expect(reads.some(url => url.pathname.includes("/channels/" + other))).toBe(false);
  state.missingChannel = false;
  fireEvent.click(button("重新定位"));
  await highlighted("delivery-gap:notice");
});

it("从待答卡片创建分支不提交或清空原答复，继承消息不显示授权操作", async () => {
  const { questions, writes } = setup();
  const question: DirectDecision = {
    ...stamp, id: "dq_1", relay: "direct_chat", kind: "decision", direct_chat_id: first, direct_chat_title: "讨论",
    project_id: scope.project_id, source_message_id: "original", bot_id: bot.id, author_turn_id: "turn", author_member_id: "",
    author_name: bot.name, version: 1, status: "open", question: { text: "原始问题", action: "native_reply" },
  };
  questions.push(question, { ...question, direct_chat_id: next, source_message_id: "copy", question: {
    text: "旧授权", permission: true, action: "native_reply", facts: "写入目录",
    options: [{ label: "拒绝本次", effect: "deny_once" }, { label: "仅允许本次", effect: "allow_once" }],
  } });
  history.replaceState(null, "", "#aw?direct=" + first);
  render(<App />);
  const answer = () => screen.findByRole("textbox", { name: "回复全部问题" });
  fireEvent.change(await answer(), { target: { value: "答复原稿" } });
  const { form } = await newBranch("original");
  fireEvent.click(await form.findByRole("button", { name: "创建分支" }));
  await screen.findByText("原作者");
  expect(screen.queryByText("写入目录")).toBeNull();
  expect(screen.queryByRole("button", { name: /仅允许本次|拒绝本次|确认答复/ })).toBeNull();
  expect(writes.map(item => item.path)).toEqual([direct + "/branches"]);
  fireEvent.click(button("返回原消息"));
  await highlighted("original");
  expect(await answer()).toHaveValue("答复原稿");
});

it("回跳时核对私聊的项目，切换后迟到的读取结果不能再改当前会话", async () => {
  const { chats, lookup } = setup();
  chats.push(chat(other, "另一会话"), { ...chat(next, "分支记录"), branch: {
    source: { direct_chat_id: first, message_id: "original" }, source_title: "讨论", anchor_message_id: "copy", message_count: 1,
  } });
  history.replaceState(null, "", "#aw?direct=" + next);
  render(<App />);
  lookup.mockReturnValueOnce(page([{ ...personal(first, "original", "错项目"), project_id: "" }]));
  fireEvent.click(await screen.findByRole("button", { name: "返回原消息" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("原消息");
  expect(location.hash).toBe("#aw?direct=" + next);
  let finish!: (response: Response) => void;
  lookup.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
  fireEvent.click(button("重新定位"));
  expect(button("正在定位…")).toBeDisabled();
  fireEvent.click(button("私聊 另一会话"));
  type("继续这里的对话");
  await act(async () => finish(page([personal(first, "original", "迟到的结果")])));
  expect(location.hash).toBe("#aw?direct=" + other);
  expect(editor()).toHaveValue("继续这里的对话");
  expect(screen.queryByText("迟到的结果")).toBeNull();
});
