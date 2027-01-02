import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { flushSync } from "react-dom";
import { renderToStaticMarkup } from "react-dom/server";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "./App";
import { restoreLocale } from "./i18n";
import type { BotConversation, Decision, Member, Message, RunTarget } from "./api/types";
import { DecisionCard } from "./features/inbox/Inbox";
import { stubDialogMethods } from "./test/dialog";
import { traceResponse } from "./test/trace";

stubDialogMethods();

const base = "/api/v1";
const p = (id: string) => `${base}/projects/${id}`;
const c = (project: string, channel = "c1") => `${p(project)}/channels/${channel}`;
const now = "2026-12-02T00:00:00Z";
const stamp = { created_at: now };
const scope = { project_id: "p1", channel_id: "c1" };
const author: Member = { ...scope, ...stamp, id: "m1", name: "林青", role: "前端", lifecycle: "permanent", join_kind: "manual", status: "active" };
const duplicate: Member = { ...author, id: "m2", role: "后端" };
const message: Message = { ...scope, ...stamp, id: "m-original", sequence: 1, sender_id: author.id, source_kind: "member", content: "引用的原消息" };
const decision = (project_id: string, id: string): Decision => ({
  project_id, channel_id: "c1", id, project_name: project_id === "p1" ? "支付" : "结算", channel_name: "告警",
  task_id: "t1", task_revision: 2, kind: "decision", relay: "task_owner", status: "open", source_message_id: message.id,
  author_member_id: author.id, version: 4, question: { text: "是否纳入周末样本？", options: [{ label: "只看工作日", effect: "不读取周末样本" }], recommended: 0 }, ...stamp,
});

class FakeSource extends EventTarget {
  static instances: FakeSource[] = [];
  closed = false;
  onopen: (() => void) | null = null;
  onmessage: ((event: MessageEvent<string>) => void) | null = null;
  onerror: (() => void) | null = null;
  constructor(readonly url: string) {
    super();
    FakeSource.instances.push(this);
  }
  close() { this.closed = true; }
  send(type: string, id: string, properties = {}) {
    this.dispatchEvent(new MessageEvent(type, { lastEventId: id, data: JSON.stringify({ type, id, at: now, ...properties }) }));
  }
}

const page = (items: unknown[], next_cursor = "") => Response.json({ items, next_cursor });

function setup(providers: unknown[] = []) {
  const writes: { path: string; method: string; key: string | null; body: unknown }[] = [];
  const reads: string[] = [];
  const projects = [{ id: "p1", workspace_id: "ws", node_id: "local", name: "支付", ...stamp }, { id: "p2", workspace_id: "ws", node_id: "local", name: "结算", ...stamp }];
  const roster = [author, duplicate];
  const bots: BotConversation[] = [];
  const targets: RunTarget[] = [];
  const items = [decision("p1", "d1"), decision("p2", "d2")];
  const feed = [message];
  const channelDefaults = new Map<string, string>();
  const options = { dropNextWrite: false, historyPaged: false, taskStatus: "running" };
  const profiles: unknown[] = [];
  const fetcher = vi.fn(async (source: string, init?: RequestInit) => {
    const url = new URL(source, "http://localhost");
    const { pathname: path, search } = url;
    const method = init?.method ?? "GET";
    const response = (value: unknown) => Response.json(value);
    if (method !== "GET") {
      const body = init?.body ? JSON.parse(String(init.body)) : undefined;
      writes.push({ path, method, body, key: new Headers(init?.headers).get("Idempotency-Key") });
      if (options.dropNextWrite) {
        options.dropNextWrite = false;
        throw new TypeError("connection reset");
      }
      if (path.endsWith("/messages")) {
        const [, project_id, channel_id] = path.match(/\/projects\/([^/]+)\/channels\/([^/]+)\/messages$/)!;
        const result = { ...message, ...body, project_id, channel_id, id: "m-sent", sequence: feed.at(-1)!.sequence + 1, sender_id: "local-user", source_kind: "local_user_chat", quote_excerpt: body.reply_to_message_id ? message.content : undefined };
        feed.push(result);
        return response({ message: result, deliveries: [] });
      }
      if (path.endsWith("/answer")) {
        const item = items.find(decision => path.includes(`/${decision.id}/`))!;
        const answer = { ...message, id: item.id + "-answer", project_id: item.project_id, sequence: 3,
          sender_id: "user", source_kind: "local_user_policy" as const, content: body.text ?? item.question.options?.[body.option_index]?.label ?? "" };
        feed.push(answer);
        Object.assign(item, { status: "answered", answer_text: answer.content, answer_option_index: body.option_index,
          answered_at: now, answer_message_id: answer.id, answer_id: "receipt-" + item.id });
        return response(item);
      }
      if (path === `${base}/projects`) {
        const project = { ...body, ...stamp, workspace_id: "ws", node_id: "local", id: "3".repeat(32), default_channel_id: "4".repeat(32) };
        projects.push(project);
        return response(project);
      }
      if (path === `${base}/agent-profiles`) {
        const profile = { ...body, id: "pf1", workspace_id: "ws", created_at: now, updated_at: now };
        profiles.push(profile);
        return response(profile);
      }
      if (path === c("p1") + "/members/m1" && method === "PATCH") return response({ ...author, ...body });
      if (path.endsWith("/members/m3") && method === "DELETE") {
        const member = roster.find(item => item.id === "m3")!;
        member.status = "left";
        return response(member);
      }
      if (path === c("p1") && method === "PATCH") {
        channelDefaults.set(path, body.default_chat_member_id);
        return response({ ...scope, ...stamp, id: "c1", name: "告警", ...body });
      }
      if (path.endsWith("/reroute")) {
        const msg = feed.find(message => path.endsWith(`/${message.id}/reroute`))!;
        msg.route = { status: "resolved", queue_state: "queued", recipient_member_ids: body.recipient_member_ids };
        return response({ message: msg, deliveries: [] });
      }
      if (path.endsWith("/members")) {
        const member = { ...author, ...body, id: "m3" };
        roster.push(member);
        return response(member);
      }
      throw Error(`Unexpected ${method} ${path}`);
    }
    reads.push(path + search);
    if (path === `${base}/workspace`) return response({ id: "ws", name: "本机工作台" });
    if (path === `${base}/fs/directories`) {
      const directory = url.searchParams.get("path");
      return response(directory ? {
        node_id: "local", path: directory, parent_path: "/tmp", selectable: true, items: [], truncated: false,
      } : {
        node_id: "local", path: "/tmp", selectable: false, items: [{ name: "investigation", path: "/tmp/investigation" }], truncated: false,
      });
    }
    if (path === `${base}/me/bot-messaging`) return response({ enabled: true, version: 2 });
    if (path === `${base}/me/quotas`) return response({ monitoring: true, threshold: 80, items: [], alerts: [] });
    if (path === `${base}/me/inbox`) return response([]);
    if (path === `${base}/me/unknown-attempts`) return page([]);
    if (path === `${base}/direct-chats`) return page([]);
    if (path === `${base}/conversations`) return response({
      bots, items: projects.flatMap(project => ["告警", "规划"].map((name, i) => {
        const id = "c" + (i + 1);
        return { channel: { id, name, project_id: project.id, default_chat_member_id: channelDefaults.get(c(project.id, id)) }, pinned: false };
      })),
    });
    if (path === `${base}/me/run-targets`) return response({ items: targets });
    if (path === `${base}/projects`) return page(projects);
    if (path === `${base}/me/pending-decisions`) return page(items.filter(item => item.status === (url.searchParams.get("status") ?? "open") &&
      (!url.searchParams.get("project_id") || item.project_id === url.searchParams.get("project_id")) &&
      (!url.searchParams.get("channel_id") || item.channel_id === url.searchParams.get("channel_id"))));
    if (path === `${base}/agent-profiles`) return page(profiles);
    if (path === `${base}/providers`) return response(providers);
    if ([`${base}/schedules`, `${base}/schedule-failures`, `${base}/bots`].includes(path)) return page([]);
    if (path.endsWith("/channels")) {
      const project_id = path.split("/").at(-2);
      return page([{ id: "c1", name: "告警", project_id, default_chat_member_id: channelDefaults.get(path + "/c1") },
        { id: "c2", name: "规划", project_id }]);
    }
    if (path.endsWith("/members")) return page(path.startsWith(c("p1")) ? roster : []);
    if (path.endsWith("/policy")) return response({ ...scope, revision: 0, id: "default-policy" });
    if (path.endsWith("/changes")) return page([]);
    if (path.endsWith("/workspace-changes")) {
      const project_id = path.split("/").at(-2) ?? "p1";
      return response({ project_id, is_git: false, live: false, sequence: 1, files: [] });
    }
    if (path.endsWith("/messages")) {
      const after = Number(url.searchParams.get("after_sequence") ?? 0);
      if (path === `${c("p1")}/messages`) return page(feed.filter(item => item.sequence > after));
      return page([]);
    }
    if (path === `${c("p1")}/tasks` || path === `${c("p1")}/tasks/t1`) {
      const task = { ...scope, ...stamp, id: "t1", title: "修复旧版 CSV 导出列顺序", requirement: "兼容旧版 CSV", status: options.taskStatus, revision: 1, startable: false };
      return path.endsWith("/tasks") ? page([task]) : response(task);
    }
    if (path.endsWith("/history")) {
      if (url.searchParams.get("message_id")) return page(feed.filter(item => item.id === url.searchParams.get("message_id")));
      if (options.historyPaged && !url.searchParams.get("before")) return page([{ ...message, id: "history-hit", content: "第一组搜索结果" }], "older");
      if (options.historyPaged) return page([{ ...message, content: "第二组搜索结果" }]);
      return page(feed);
    }
    throw Error(`Unexpected GET ${path}`);
  });
  vi.stubGlobal("fetch", fetcher);
  return { writes, reads, feed, items, projects, options, roster, bots, targets };
}

async function openChannel(project = "支付", channel = "告警") {
  const tree = within(screen.getByRole("navigation", { name: "项目与频道" }));
  const entry = tree.queryByRole("button", { name: "项目" });
  if (entry) fireEvent.click(entry);
  const group = await tree.findByRole("region", { name: project });
  const toggle = within(group).getByRole("button", { name: project });
  if (toggle.getAttribute("aria-expanded") !== "true") fireEvent.click(toggle);
  fireEvent.click(await within(group).findByRole("button", { name: channel }));
  return screen.findByRole("textbox", { name: "消息" });
}

function openMembers() {
  fireEvent.click(screen.getByRole("button", { name: /^频道成员/ }));
  return within(screen.getByRole("dialog", { name: "频道成员" }));
}

function openSearch() {
  fireEvent.keyDown(screen.getByRole("textbox", { name: "消息" }), { key: "f", ctrlKey: true });
  return screen.getByRole<HTMLInputElement>("searchbox", { name: "搜索历史" });
}

function selectProject(name: string) {
  fireEvent.click(screen.getByRole("button", { name: "搜索" }));
  fireEvent.click(screen.getByRole("option", { name: name + " 项目" }));
}

async function channelInput(name: string) {
  const target = "发到 #" + name;
  const form = await screen.findByRole("form", { name: target });
  const input = within(form).getByRole("textbox", { name: "消息" });
  expect(input).toHaveAccessibleDescription(target);
  return input;
}

async function closeInbox() {
  fireEvent.click(screen.getByRole("button", { name: "关闭收件箱" }));
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "收件箱" })).toBeNull());
}

beforeEach(() => {
  history.replaceState(null, "", "/");
  localStorage.clear();
  FakeSource.instances = [];
  vi.stubGlobal("EventSource", FakeSource);
});

it.each([false, true])("用量深链首次订阅只读一次，返回工作区恢复频道，已有频道=%s", async remembered => {
  setup();
  const channel = remembered ? "c2" : "c1";
  const selection = { projectId: "p1", channels: { p1: channel } };
  if (remembered) localStorage.setItem("aw:v1:selection", JSON.stringify(selection));
  history.replaceState(null, "", "/#aw?page=usage&rank=agent&from=2026-12-01&to=2026-12-07");
  const fallback = globalThis.fetch;
  const reads: string[] = [];
  let openChannels!: () => void;
  const ready = new Promise<void>(resolve => { openChannels = resolve; });
  vi.stubGlobal("fetch", async (path: string, init?: RequestInit) => {
    if (path.split("?")[0] === p("p1") + "/channels") await ready;
    if (!path.startsWith(base + "/me/usage?")) return fallback(path, init);
    reads.push(path);
    const totals = { input: 10, output: 1, cache_read: 0, cache_write: 0 };
    return Response.json({ totals, rankings: { account: [], agent: [{ ...totals, id: "member:m1", name: "林青" }] }, days: [] });
  });
  render(<App />);
  const initial = FakeSource.instances[0];
  await act(async () => initial.onopen?.());
  await act(() => vi.dynamicImportSettled());
  expect(await screen.findByRole("listbox", { name: "Agent Token 占比" })).toBeVisible();
  expect(reads).toHaveLength(1);
  expect(Object.fromEntries(new URL(reads[0], "http://localhost").searchParams)).toMatchObject({
    summary: "agent", from: "2026-12-01", to: "2026-12-07",
  });
  await act(async () => openChannels());
  expect(FakeSource.instances).toHaveLength(1);
  expect(initial.closed).toBe(false);
  expect(initial.url.includes("activity_channel_id=c2")).toBe(remembered);
  expect(reads).toHaveLength(1);
  act(() => initial.send("turn", "usage-updated", scope));
  await waitFor(() => expect(reads).toHaveLength(2));
  fireEvent.click(screen.getByRole("button", { name: "返回工作区" }));
  await channelInput(remembered ? "规划" : "告警");
  expect(JSON.parse(localStorage.getItem("aw:v1:selection")!)).toEqual(selection);
  expect(FakeSource.instances.at(-1)?.url).toContain("activity_channel_id=" + channel);
});

it("失焦时保留未读，已读写入失败后恢复焦点重试同一边界", async () => {
  setup();
  const focus = vi.spyOn(document, "hasFocus").mockReturnValue(false);
  const fallback = globalThis.fetch;
  const calls: { key: string | null; body: unknown }[] = [];
  vi.stubGlobal("fetch", async (path: string, init?: RequestInit) => {
    if (path === base + "/me/inbox") return Response.json(calls.length < 2 ? [{
      ...scope, project_name: "支付", channel_name: "告警", through_message_id: message.id, unread: 1, mentions: 0,
    }] : []);
    if (path !== base + "/me/inbox/read") return fallback(path, init);
    calls.push({ key: new Headers(init?.headers).get("Idempotency-Key"), body: JSON.parse(String(init?.body)) });
    if (calls.length === 1) throw new TypeError("连接中断");
    return Response.json(1);
  });
  try {
    render(<App />);
    await openChannel();
    await screen.findByText(message.content);
    const unread = () => screen.queryByRole("status", { name: "未读消息：1" });
    expect(unread()).toBeVisible();
    expect(calls).toHaveLength(0);
    focus.mockReturnValue(true);
    fireEvent.focus(window);
    await waitFor(() => expect(JSON.parse(localStorage.getItem("aw:v1:writes") ?? "[]")).toHaveLength(1));
    expect(unread()).toBeVisible();
    expect(calls).toHaveLength(1);
    focus.mockReturnValue(false);
    fireEvent.blur(window);
    focus.mockReturnValue(true);
    fireEvent.focus(window);
    await waitFor(() => expect(unread()).toBeNull());
    expect(calls[0]).toEqual({ key: expect.any(String), body: { channels: [{ ...scope, through_message_id: message.id }] } });
    expect(calls).toEqual([calls[0], calls[0]]);
  } finally {
    focus.mockRestore();
  }
});

function memberWorkFixture() {
  const fixture = setup();
  const fallback = globalThis.fetch;
  const history = { ...stamp, id: "past", section: "history", kind: "turn", title: "昨天的讨论", state: "succeeded" };
  const chat = { ...scope, ...stamp, id: "chat", member_id: author.id, member_name: author.name, state: "running" as const, trust: "trusted_local",
    active_tools: [{ index: 1, kind: "read", state: "running", summary: "未计时.csv" }] };
  const job = { ...chat, id: "job", task_id: "t1",
    active_tools: [{ index: 1, kind: "read", state: "running", summary: "本轮.csv", started_at: now }] };
  const calls: string[] = [];
  vi.stubGlobal("fetch", async (source: string, init?: RequestInit) => {
    const url = new URL(source, "http://localhost");
    const path = url.pathname;
    if (!path.endsWith("/work") && path !== base + "/me/session-logs" && !path.startsWith(base + "/me/agent-runs")) return fallback(source, init);
    calls.push(source);
    if (path === c("p1") + "/members/m2/work") return page([]);
    if (path === c("p1") + "/members/m1/work") {
      if (url.searchParams.get("before") === "older") return page([history]);
      return page([
        { ...stamp, id: "chat", kind: "turn", section: "turns", state: "running", title: "对照导出结果" },
        { ...stamp, id: "job", kind: "turn", section: "turns", state: "running", title: "修正列名", task_id: "t1" },
        { ...stamp, id: "testing", kind: "delegation", section: "tasks", state: "waiting_dependencies", task_id: "t1", title: "验收测试" },
        { ...stamp, id: "part", kind: "delegation", section: "tasks", state: "active", task_id: "t1", title: "核查两个样本" },
      ], "older");
    }
    if (path === base + "/me/session-logs") return page([chat, job]);
    if (path === base + "/me/agent-runs/chat") return Response.json(chat);
    if (path === base + "/me/agent-runs/job") return Response.json(job);
    if (path === base + "/me/agent-runs/job/trace") return traceResponse(job, author.name!);
    if (path === base + "/me/agent-runs/past") return Response.json({
      ...scope, ...history, member_id: author.id, member_name: author.name, trust: "trusted_local",
      receipt: { state: history.state, usage: { input_tokens: 502, cache_read_tokens: 164, output_tokens: 103 } },
    });
    throw Error("意外读取 " + path);
  });
  return { ...fixture, calls };
}

function openMemberMore(item: "成员工作记录" | "用量分析") {
  fireEvent.click(screen.getByRole("menuitem", { name: "更多操作" }));
  const option = within(screen.getByRole("menu", { name: /林青.*的更多操作$/ })).getByRole("menuitem", { name: item });
  fireEvent.pointerDown(option);
  fireEvent.click(option);
}

it("直接从消息资料卡编辑对应 Agent，保留成员身份与频道草稿", async () => {
  const { roster, writes } = setup();
  roster[0] = { ...author, provider_id: "pi", profile_id: "preset", lifecycle: "temporary" };
  render(<App />);
  const draft = await openChannel();
  fireEvent.change(draft, { target: { value: "保留草稿" } });
  fireEvent.click(await screen.findByRole("button", { name: "成员头像 林青 前端" }));
  fireEvent.click(screen.getByRole("menuitem", { name: "Agent 设置" }));
  const dialog = within(screen.getByRole("dialog", { name: "编辑成员" }));
  expect(dialog.getByRole("button", { name: /选择 Agent 和模型/ })).toBeVisible();
  fireEvent.change(dialog.getByLabelText("角色"), { target: { value: "界面设计" } });
  fireEvent.click(dialog.getByRole("button", { name: "保存成员" }));
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "编辑成员" })).toBeNull());
  expect(writes).toContainEqual(expect.objectContaining({
    path: c("p1") + "/members/m1", method: "PATCH",
    body: expect.objectContaining({ provider_id: "pi", role: "界面设计", lifecycle: "temporary", profile_id: "preset" }),
  }));
  expect(draft).toHaveValue("保留草稿");
});

async function writerSpeaker(label: "查看成员 资料校对" | "查看 Bot 资料校对") {
  const timeline = within(await screen.findByRole("region", { name: "消息时间线" }));
  const speaker = await timeline.findByRole("button", { name: "成员头像 资料校对" });
  const row = speaker.closest("article")!;
  expect(row).toHaveAttribute("data-message", message.id);
  expect(speaker).toHaveAccessibleDescription("成员 " + message.sender_id);
  const name = within(row).getByRole("button", { name: label });
  expect(name).toBeVisible();
  expect(name).toHaveTextContent(/^资料校对$/);
  expect(name).toHaveAccessibleDescription("成员 " + message.sender_id);
  expect(row.querySelector(".message-heading")!.outerHTML).not.toContain("复核");
  return speaker;
}

function writerProfile(speaker: HTMLElement) {
  fireEvent.click(speaker);
  const profile = screen.getByRole("menu", { name: "资料校对" });
  expect(profile).toHaveAccessibleDescription("成员 " + message.sender_id);
  expect(profile.querySelector(".profile-name-row")).toHaveTextContent(/^资料校对$/);
  expect(profile.querySelector(".profile-header")!.outerHTML).not.toContain("复核");
  return profile;
}

it("Bot 的发言、资料、名册和搜索结果显示工作区头像，资料入口只编辑频道配置", async () => {
  const { roster } = setup();
  const bot = { id: "writer", avatar: { shape: "leaf", tint: "cyan" }, name: "资料校对", role: "复核", provider_id: "pi" };
  roster[0] = { ...author, ...bot, id: author.id, bot_id: bot.id, bot_overrides: {} };
  const fallback = globalThis.fetch;
  vi.stubGlobal("fetch", (path: string, init?: RequestInit) => path === base + "/bots/writer" ?
    Promise.resolve(Response.json(bot)) : fallback(path, init));
  const key = "aw:v1:avatar:" + author.id;
  localStorage.setItem(key, JSON.stringify({ shape: "star", tint: "red" }));
  const avatar = (node: Element) => expect(node.querySelector('svg[data-shape="leaf"][fill="#00BCA6"]')).not.toBeNull();
  render(<App />);
  await openChannel();
  const speaker = await writerSpeaker("查看成员 资料校对");
  avatar(speaker);
  const profile = writerProfile(speaker);
  avatar(profile);
  expect(within(profile).queryByRole("menuitem", { name: "更换头像" })).toBeNull();
  fireEvent.click(within(profile).getByRole("menuitem", { name: "Agent 设置" }));
  const editor = within(screen.getByRole("dialog", { name: "编辑频道配置" }));
  expect(await editor.findByRole("switch", { name: "覆盖角色" })).not.toBeChecked();
  expect(editor.queryByRole("button", { name: "选择头像" })).toBeNull();
  fireEvent.click(editor.getByRole("button", { name: "关闭" }));
  openMembers();
  const row = screen.getByRole("button", { name: "设置 资料校对 的 Agent" }).closest("article")!;
  avatar(row);
  fireEvent.contextMenu(row);
  expect(screen.queryByRole("menuitem", { name: /更换头像/ })).toBeNull();
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
  fireEvent.click(screen.getByRole("button", { name: "关闭成员列表" }));
  const search = openSearch();
  fireEvent.change(search, { target: { value: "原消息" } });
  const results = within(await screen.findByRole("region", { name: "搜索结果" }));
  avatar(await results.findByRole("button", { name: /引用的原消息/ }));
  expect(JSON.parse(localStorage.getItem(key)!)).toEqual({ shape: "star", tint: "red" });
});

function setupBotDocument() {
  const { roster, bots } = setup();
  const bot = { name: "资料校对", id: "writer", role: "复核", avatar: { shape: "leaf", tint: "cyan" } };
  bots.push(bot);
  roster[0] = { ...author, ...bot, id: author.id, bot_id: bot.id };
  const fallback = globalThis.fetch;
  vi.stubGlobal("fetch", async (path: string, init?: RequestInit) => {
    if (path === base + "/bots/writer/documents/user") return Response.json({
      kind: "user", path: "/工作区/USER.md", revision: "r1", origin: "initial", content: "偏好", updated_at: now,
    });
    if (path === base + "/bots/writer/documents/soul") return Response.json({
      kind: "soul", bot_id: bot.id, path: "/工作区/SOUL.md", revision: "r1", origin: "disk", content: "核对材料", updated_at: now,
    });
    if (path.startsWith(base + "/bots?")) return page([bot]);
    return fallback(path, init);
  });
}

async function openWriterDocuments() {
  fireEvent.click(await screen.findByRole("button", { name: "管理 资料校对" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: "Bot 文档" }));
  return within(await screen.findByRole("region", { name: "Bot 工作区" }));
}

it("成员资料卡直达首页 Bot 文档，往返设置保留草稿，放弃后焦点回到发言人", async () => {
  setupBotDocument();
  render(<App />);
  await openChannel();
  const speaker = await writerSpeaker("查看 Bot 资料校对");
  const profile = writerProfile(speaker);
  fireEvent.click(within(profile).getByRole("menuitem", { name: "Bot 文档" }));
  const home = within(screen.getByRole("region", { name: "Bot 工作区" }));
  const input = await home.findByLabelText("USER.md 内容");
  expect(screen.queryByRole("region", { name: "工作区设置" })).toBeNull();
  expect(location.hash).toContain("page=bots");
  const link = location.hash;
  fireEvent.change(input, { target: { value: "新的偏好" } });
  fireEvent.click(screen.getByRole("button", { name: "工作区设置" }));
  fireEvent.click(screen.getByRole("button", { name: "通用" }));
  await screen.findByText("外观");
  fireEvent.click(screen.getByRole("button", { name: "返回工作区" }));
  expect(input).toBeVisible();
  expect(input).toHaveValue("新的偏好");
  expect(location.hash).toBe(link);
  fireEvent.click(home.getByRole("button", { name: "返回 Bot 列表" }));
  const keep = home.getByRole("button", { name: "继续编辑" });
  expect(keep).toHaveFocus();
  fireEvent.click(keep);
  expect(input).toHaveValue("新的偏好");
  fireEvent.click(home.getByRole("button", { name: "返回 Bot 列表" }));
  fireEvent.click(home.getByRole("button", { name: "放弃修改" }));
  expect(screen.queryByLabelText("USER.md 内容")).toBeNull();
  expect(speaker).toHaveFocus();
});

it("取消后退和前进时保留私聊中的 Bot 文档链接、草稿和前后两条历史", async () => {
  setupBotDocument();
  const direct = "d".repeat(32);
  history.replaceState(null, "", "/#aw?page=bots&bot=writer&direct=" + direct);
  render(<App />);
  await screen.findByDisplayValue("资料校对");
  const previous = location.hash;
  const home = await openWriterDocuments();
  fireEvent.click(await home.findByRole("tab", { name: "角色设定" }));
  await home.findByDisplayValue("核对材料");
  const documentLink = location.hash;
  expect(Object.fromEntries(new URLSearchParams(documentLink.slice(4)))).toEqual({
    page: "bots", direct, bot: "writer", doc: "soul",
  });
  fireEvent.click(screen.getByRole("button", { name: "新建 Bot" }));
  await screen.findByRole("heading", { name: "新建 Bot" });
  const next = location.hash;
  const length = history.length;
  history.back();
  const input = await screen.findByDisplayValue("核对材料");
  fireEvent.change(input, { target: { value: "未保存的角色设定" } });
  for (const delta of [-1, 1]) {
    history.go(delta);
    const keep = await screen.findByRole("button", { name: "继续编辑" });
    expect(location.hash).toBe(documentLink);
    fireEvent.click(keep);
    expect(input).toHaveValue("未保存的角色设定");
    expect(location.hash).toBe(documentLink);
    expect(history.length).toBe(length);
  }
  history.back();
  fireEvent.click(await screen.findByRole("button", { name: "放弃修改" }));
  await waitFor(() => expect(location.hash).toBe(previous));
  expect(await screen.findByDisplayValue("资料校对")).toBeVisible();
  expect(screen.queryByLabelText("SOUL.md 内容")).toBeNull();
  history.forward();
  expect(await screen.findByDisplayValue("核对材料")).toBeVisible();
  expect(location.hash).toBe(documentLink);
  history.forward();
  await screen.findByRole("heading", { name: "新建 Bot" });
  expect(location.hash).toBe(next);
  expect(history.length).toBe(length);
});

it("跨两项返回同一私聊里的另一份 Bot 文档，确认后才切换文档", async () => {
  setupBotDocument();
  history.replaceState(null, "", "/#aw?page=bots&direct=" + "d".repeat(32) + "&bot=writer&doc=user");
  render(<App />);
  await screen.findByDisplayValue("偏好");
  const first = location.hash;
  fireEvent.click(screen.getByRole("button", { name: "新建 Bot" }));
  await screen.findByRole("heading", { name: "新建 Bot" });
  const middle = location.hash;
  const home = await openWriterDocuments();
  fireEvent.click(await home.findByRole("tab", { name: "角色设定" }));
  const input = await home.findByDisplayValue("核对材料");
  fireEvent.change(input, { target: { value: "角色草稿" } });
  const last = location.hash;
  const length = history.length;
  history.go(-2);
  fireEvent.click(await screen.findByRole("button", { name: "继续编辑" }));
  expect(input).toHaveValue("角色草稿");
  expect(location.hash).toBe(last);
  history.go(-2);
  fireEvent.click(await screen.findByRole("button", { name: "放弃修改" }));
  expect(await screen.findByDisplayValue("偏好")).toHaveAccessibleName("USER.md 内容");
  expect(location.hash).toBe(first);
  history.go(2);
  expect(await screen.findByDisplayValue("核对材料")).toHaveAccessibleName("SOUL.md 内容");
  expect(location.hash).toBe(last);
  history.back();
  await screen.findByRole("heading", { name: "新建 Bot" });
  expect(location.hash).toBe(middle);
  expect(history.length).toBe(length);
});

it("收件箱跳到频道作答后进入 Bot 文档，后退保留草稿", async () => {
  setupBotDocument();
  render(<App />);
  await openChannel();
  fireEvent.click(screen.getByRole("button", { name: "返回会话" }));
  fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
  const cards = await within(screen.getByRole("dialog", { name: "收件箱" })).findAllByRole("article");
  const second = cards.find(card => card.closest('[aria-label="结算"]'))!;
  fireEvent.click(within(second).getByRole("button", { name: "到频道作答" }));
  await screen.findByRole("complementary", { name: "频道详情" });
  await screen.findByRole("button", { name: "返回原频道" });
  fireEvent.click(screen.getByRole("button", { name: "Bot" }));
  const home = await openWriterDocuments();
  const input = await home.findByLabelText("USER.md 内容");
  fireEvent.change(input, { target: { value: "新的偏好" } });
  expect(input).toHaveValue("新的偏好");
  expect(location.hash).toContain("page=bots");
  async function back() {
    await act(async () => {
      const changed = new Promise<void>(resolve => window.addEventListener("popstate", () => resolve(), { once: true }));
      history.back();
      await changed;
    });
  }
  const documentLink = location.hash;
  await back();
  const keep = await home.findByRole("button", { name: "继续编辑" });
  expect(input).toHaveValue("新的偏好");
  expect(location.hash).toBe(documentLink);
  fireEvent.click(keep);
  expect(input).toBeInTheDocument();
  await back();
  fireEvent.click(await home.findByRole("button", { name: "放弃修改" }));
  await waitFor(() => expect(screen.queryByLabelText("USER.md 内容")).toBeNull());
  await screen.findByRole("button", { name: "返回原频道" });
  expect(JSON.parse(localStorage.getItem("aw:v1:selection")!).projectId).toBe("p2");
  await back();
  expect(JSON.parse(localStorage.getItem("aw:v1:selection")!).projectId).toBe("p1");
  expect(screen.queryByRole("button", { name: "返回原频道" })).toBeNull();
});

it("打开资料卡时不读取工作，通过更多菜单进入历史侧栏并定位问题与任务", async () => {
  const { calls, writes } = memberWorkFixture();
  render(<App />);
  await openChannel();
  const members = openMembers();
  const source = FakeSource.instances.at(-1)!;
  act(() => {
    source.onopen?.();
    source.send("activity", "", { ...scope, turn_id: "chat", member_id: author.id, sequence: 1, replace: true, state: "running", phase: "responding" });
    source.send("activity", "", { ...scope, turn_id: "job", member_id: author.id, sequence: 1, replace: true, state: "running", phase: "thinking" });
  });
  const other = members.getByRole("button", { name: "成员头像 林青 后端" });
  other.focus();
  expect(calls).toEqual([]);
  fireEvent.click(other);
  const empty = within(screen.getByRole("menu", { name: "林青 后端" }));
  expect(empty.queryByText("历史记录")).toBeNull();
  expect(empty.queryByText("待答问题")).toBeNull();
  expect(calls).toEqual([]);
  const moreButton = empty.getByRole("menuitem", { name: "更多操作" });
  fireEvent.click(moreButton);
  const historyItem = within(screen.getByRole("menu", { name: /林青.*的更多操作$/ })).getByRole("menuitem", { name: "成员工作记录" });
  expect(historyItem).toHaveFocus();
  fireEvent.keyDown(historyItem, { key: "Escape" });
  expect(screen.queryByRole("menu", { name: /林青.*的更多操作$/ })).toBeNull();
  expect(moreButton).toHaveFocus();
  expect(screen.getByRole("menu", { name: "林青 后端" })).toBeVisible();
  fireEvent.keyDown(empty.getByRole("menuitem", { name: "设为「告警」的收件人" }), { key: "Escape" });
  expect(other).toHaveFocus();

  fireEvent.click(other);
  openMemberMore("成员工作记录");
  const pane = within(screen.getByRole("complementary", { name: "频道详情" }));
  expect(pane.getByRole("heading", { name: "林青 后端 工作记录" })).toBeVisible();
  expect(pane.getAllByText("林青 后端")).toHaveLength(1);
  expect(await pane.findByText("暂无工作记录")).toBeVisible();
  expect(calls).toEqual([c("p1") + "/members/m2/work?limit=12"]);

  const rosterMember = openMembers().getByRole("button", { name: "查看成员 林青 前端" });
  expect(rosterMember).not.toHaveAttribute("title");
  fireEvent.click(rosterMember);
  expect(calls).toEqual([c("p1") + "/members/m2/work?limit=12"]);
  const menu = within(screen.getByRole("menu", { name: "林青 前端" }));
  expect(menu.queryByText("历史记录")).toBeNull();
  expect(menu.getAllByRole("menuitem", { name: "是否纳入周末样本？" })).toHaveLength(1);
  fireEvent.click(menu.getByRole("menuitem", { name: "是否纳入周末样本？" }));
  expect(await pane.findByRole("radio", { name: /只看工作日/ })).toBeVisible();

  const history = within(screen.getByRole("region", { name: "消息时间线" }));
  const authorName = history.getByRole("button", { name: "查看成员 林青 前端" });
  fireEvent.click(authorName);
  const authorMenu = screen.getByRole("menu", { name: "林青 前端" });
  expect(calls).toEqual([c("p1") + "/members/m2/work?limit=12"]);
  fireEvent.keyDown(authorMenu, { key: "Escape" });
  expect(authorName).toHaveFocus();
  fireEvent.click(history.getByRole("button", { name: "成员头像 林青 前端" }));
  expect(calls).toEqual([c("p1") + "/members/m2/work?limit=12"]);
  openMemberMore("成员工作记录");
  expect(await pane.findByRole("button", { name: /对照导出结果.*正在回复/ })).toBeVisible();
  expect(pane.getByRole("button", { name: /修正列名.*正在思考/ })).toBeVisible();
  expect(calls).toEqual([c("p1") + "/members/m2/work?limit=12", c("p1") + "/members/m1/work?limit=12"]);
  expect(pane.getByRole("button", { name: "验收测试 受托 等待依赖" })).toBeVisible();
  fireEvent.click(pane.getByRole("button", { name: /核查两个样本.*受托/ }));
  const task = within(await screen.findByRole("region", { name: "任务详情" }));
  expect(await task.findByText("修复旧版 CSV 导出列顺序")).toBeVisible();
  expect(writes).toEqual([]);
});

it("从成员历史直接查看所选工作和交付入口，关闭后保留原位置", async () => {
  const { calls, writes } = memberWorkFixture();
  render(<App />);
  await openChannel();
  fireEvent.click(await screen.findByRole("button", { name: "成员头像 林青 前端" }));
  openMemberMore("成员工作记录");
  const trigger = await screen.findByRole("button", { name: /修正列名/ });
  const historyLink = location.hash;
  fireEvent.click(trigger);
  const result = within(await screen.findByRole("dialog", { name: "工作结果" }));
  expect(await result.findByText("运行中")).toBeVisible();
  expect(result.getByRole("button", { name: "查看交付文件" })).toBeVisible();
  expect(result.queryByText(/本轮.csv|未计时.csv|查看追踪/)).toBeNull();
  expect(calls).toContain(base + "/me/agent-runs/job");
  expect(calls.some(path => path.endsWith("/trace") || path.endsWith("/chat"))).toBe(false);
  expect(screen.queryByRole("region", { name: "工作区设置" })).toBeNull();
  fireEvent.click(result.getByRole("button", { name: "关闭" }));
  expect(screen.queryByRole("dialog", { name: "工作结果" })).toBeNull();
  expect(trigger).toBeVisible();
  expect(location.hash).toBe(historyLink);
  expect(writes).toEqual([]);
});

it("成员历史不展示其他任务的结果和操作", async () => {
  const { writes } = memberWorkFixture();
  const fallback = globalThis.fetch;
  vi.stubGlobal("fetch", (path: string, init?: RequestInit) => path === base + "/me/agent-runs/job" ?
    Promise.resolve(Response.json({ ...scope, ...stamp, id: "job", task_id: "other", member_id: author.id,
      state: "running", member_name: "不应显示" })) : fallback(path, init));
  render(<App />);
  await openChannel();
  fireEvent.click(await screen.findByRole("button", { name: "成员头像 林青 前端" }));
  openMemberMore("成员工作记录");
  fireEvent.click(await screen.findByRole("button", { name: /修正列名/ }));
  const result = within(await screen.findByRole("dialog", { name: "工作结果" }));
  expect(await result.findByRole("alert")).toHaveTextContent("这次工作和原来的记录不符");
  expect(result.queryByText(/不应显示|取消运行/)).toBeNull();
  expect(writes).toEqual([]);
});

it("首次进入归档频道也可从头像查看只读工作结果", async () => {
  const { writes } = memberWorkFixture();
  const fallback = globalThis.fetch;
  vi.stubGlobal("fetch", (url: string, init?: RequestInit) => url.split("?")[0] === p("p1") + "/channels"
    ? page([{ id: "c1", name: "归档记录", project_id: "p1", archived_at: now }]) : fallback(url, init));
  render(<App />);
  await screen.findByText("此频道只读，恢复归档后可继续协作。");
  const avatar = await screen.findByRole("button", { name: "成员头像 林青 前端" });
  act(() => avatar.focus());
  fireEvent.click(avatar);
  openMemberMore("成员工作记录");
  fireEvent.click(await screen.findByRole("button", { name: /修正列名/ }));
  const result = within(await screen.findByRole("dialog", { name: "工作结果" }));
  expect(await result.findByText("运行中")).toBeVisible();
  expect(result.queryByText(/取消运行|检查结果/)).toBeNull();
  expect(writes).toEqual([]);
});

it("归档频道仍可查看成员工作结果，立即停止提供取消或恢复操作", async () => {
  const { writes } = memberWorkFixture();
  render(<App />);
  await openChannel();
  fireEvent.click(await screen.findByRole("button", { name: "成员头像 林青 前端" }));
  openMemberMore("成员工作记录");
  fireEvent.click(await screen.findByRole("button", { name: /修正列名/ }));
  const result = within(await screen.findByRole("dialog", { name: "工作结果" }));
  expect(await result.findByText("取消运行")).toBeVisible();
  const fallback = globalThis.fetch;
  vi.stubGlobal("fetch", (url: string, init?: RequestInit) => url.split("?")[0] === p("p1") + "/channels"
    ? page([{ id: "c1", name: "归档记录", project_id: "p1", archived_at: now }]) : fallback(url, init));
  act(() => FakeSource.instances.at(-1)!.send("channel", "archived", scope));
  await screen.findByText("此频道只读，恢复归档后可继续协作。");
  expect(await result.findByText("运行中")).toBeVisible();
  expect(result.queryByText(/取消运行|检查结果/)).toBeNull();
  expect(writes).toEqual([]);
});

it("成员历史翻页后查看结果，按成员查用量后回到同一页", async () => {
  const { calls } = memberWorkFixture();
  render(<App Operations={({ section }) => <p>{section}</p>} />);
  const input = await openChannel();
  fireEvent.change(input, { target: { value: "继续核对" } });
  const sender = await screen.findByRole("button", { name: "成员头像 林青 前端" });
  fireEvent.click(sender);
  expect(calls).toEqual([]);
  openMemberMore("成员工作记录");
  const pane = within(screen.getByRole("complementary", { name: "频道详情" }));
  fireEvent.click(await pane.findByRole("button", { name: "查看更早记录" }));
  const row = await pane.findByRole("button", { name: /昨天的讨论/ });
  expect(calls).toHaveLength(2);
  expect(sender.querySelector("[data-mood]")).toBeNull();
  expect(pane.getByRole("region", { name: "较早工作记录" })).toHaveFocus();
  expect(pane.getByRole("button", { name: "回到最新" })).toBeVisible();
  fireEvent.click(row);
  const result = within(await screen.findByRole("dialog", { name: "工作结果" }));
  expect(await result.findByText("已完成")).toBeVisible();
  expect(result.queryByText(/502|164|103/)).toBeNull();
  fireEvent.click(result.getByRole("button", { name: "关闭" }));
  expect(calls).toContain(base + "/me/agent-runs/past");
  expect(calls.some(path => path.includes("/session-logs"))).toBe(false);
  fireEvent.click(pane.getByRole("button", { name: "查看成员用量" }));
  expect(await screen.findByText("usage")).toBeVisible();
  expect(Object.fromEntries(new URLSearchParams(location.hash.slice(4)))).toMatchObject({ page: "usage", rank: "agent", member: author.id });
  history.back();
  await waitFor(() => expect(row).toBeVisible());
  expect(input).toHaveValue("继续核对");
});

it("资料卡更多菜单直达此成员用量，跳过日志列表与原始明细", async () => {
  const { calls } = memberWorkFixture();
  render(<App Operations={({ section }) => <p>{section}</p>} />);
  await openChannel();
  fireEvent.click(await screen.findByRole("button", { name: "成员头像 林青 前端" }));
  openMemberMore("用量分析");
  expect(await screen.findByText("usage")).toBeVisible();
  expect(Object.fromEntries(new URLSearchParams(location.hash.slice(4)))).toMatchObject({ page: "usage", rank: "agent", member: author.id });
  expect(screen.queryByRole("dialog", { name: "工作结果" })).toBeNull();
  expect(calls).toEqual([]);
});

it("另一窗口中工作结束后，已打开的工作结果显示真实回复并撤销取消按钮", async () => {
  memberWorkFixture();
  const fallback = globalThis.fetch;
  const run = { ...scope, ...stamp, id: "chat", member_id: author.id, state: "running", trust: "trusted_local" };
  const states: string[] = [];
  let finished = false;
  vi.stubGlobal("fetch", (source: string, init?: RequestInit) => {
    const path = new URL(source, "http://localhost").pathname;
    if (path === base + "/me/agent-runs/chat") {
      const detail = finished ? { ...run, state: "succeeded", reply_message_id: message.id,
        reply: { ...message, content: "已核对频道记录" }, receipt: { state: "succeeded", finished_at: now, text: "内部回执" } } : run;
      states.push(detail.state);
      return Promise.resolve(Response.json(detail));
    }
    return fallback(source, init);
  });
  render(<App />);
  await openChannel();
  fireEvent.click(await screen.findByRole("button", { name: "成员头像 林青 前端" }));
  openMemberMore("成员工作记录");
  fireEvent.click(await screen.findByRole("button", { name: /对照导出结果/ }));
  const result = within(await screen.findByRole("dialog", { name: "工作结果" }));
  expect(await result.findByText("取消运行")).toBeVisible();
  expect(states).toEqual(["running"]);
  finished = true;
  act(() => FakeSource.instances.at(-1)!.send("turn", run.id, scope));
  expect(await result.findByText("已核对频道记录")).toBeVisible();
  expect(result.queryByText(/取消运行|内部回执/)).toBeNull();
  expect(states).toEqual(["running", "succeeded"]);
});

describe("原生工作台", () => {
  it("TestShellPreservesDraftPendingWritesAndNeverCancelsOnClose", async () => {
    const { writes, options } = setup();
    const mounted = render(<App Operations={({ onClose, closeLabel }) => <><p>操作详情</p><button onClick={onClose}>{closeLabel}</button></>} />);
    const input = await openChannel();
    await screen.findByText(message.content);
    fireEvent.change(input, { target: { value: "这条写入已送出" } });
    options.dropNextWrite = true;
    fireEvent.click(screen.getByRole("button", { name: "发送" }));
    const pending = await screen.findByRole("region", { name: "待确认的原消息" });
    expect(within(pending).getByRole("alert")).toHaveTextContent("原消息 发送结果未知");
    expect(screen.getByRole("button", { name: "重试原消息" })).toBeEnabled();
    fireEvent.change(input, { target: { value: "另一条后续草稿" } });

    const tools = within(screen.getByRole("navigation", { name: "频道工具" }));
    expect(tools.queryByRole("button", { name: "成员" })).toBeNull();
    expect(tools.queryByRole("button", { name: "终端" })).toBeNull();
    expect(tools.queryByRole("button", { name: "任务" })).toBeNull();
    fireEvent.click(tools.getByRole("button", { name: "频道侧栏" }));
    await screen.findByText("操作详情");
    expect(input).toBeVisible();
    expect(input).toHaveValue("另一条后续草稿");
    fireEvent.click(screen.getByRole("button", { name: "关闭详情" }));
    expect(writes).toHaveLength(1);
    expect(tools.queryByRole("button", { name: "终端" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "规划" }));
    const other = await screen.findByRole("textbox", { name: "消息" });
    expect(other).toHaveValue("");
    fireEvent.change(other, { target: { value: "规划频道草稿" } });
    fireEvent.click(screen.getByRole("button", { name: "告警" }));
    expect(await screen.findByRole("textbox", { name: "消息" })).toHaveValue("另一条后续草稿");
    mounted.unmount();

    render(<App />);
    expect(await screen.findByRole("textbox", { name: "消息" })).toHaveValue("另一条后续草稿");
    expect(screen.getByText("这条写入已送出")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "重试原消息" }));
    await waitFor(() => expect(writes).toHaveLength(2));
    expect(writes[0]).toEqual(writes[1]);
    expect(writes[0]).toMatchObject({ path: `${c("p1")}/messages`, method: "POST", body: { content: "这条写入已送出" } });
    expect(writes[0].key).toBeTruthy();
    await waitFor(() => expect(screen.queryByRole("region", { name: "待确认的原消息" })).not.toBeInTheDocument());
    expect(screen.getByRole("textbox", { name: "消息" })).toHaveValue("另一条后续草稿");
    await openChannel("支付", "规划");
    expect(await screen.findByRole("textbox", { name: "消息" })).toHaveValue("规划频道草稿");
  });

  it("收件箱重试后移除聊天中的未知结果提示并保留后续草稿", async () => {
    const { writes, options } = setup();
    const fallback = globalThis.fetch;
    let release!: () => void;
    const sending = new Promise<void>(resolve => { release = resolve; });
    vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
      if (url === c("p1") + "/messages" && init?.method === "POST") await sending;
      return fallback(url, init);
    });
    render(<App />);
    const input = await openChannel();
    const entry = screen.getByRole("button", { name: "收件箱" });
    options.dropNextWrite = true;
    fireEvent.change(input, { target: { value: "重试同一条消息" } });
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "发送" })); });
    expect(entry).toHaveAccessibleDescription(/待我处理 2 项/);
    await act(async () => release());
    const warning = "原消息 发送结果未知";
    await screen.findByText(warning);
    expect(screen.getByRole("button", { name: "重试原消息" })).toBeEnabled();
    fireEvent.change(input, { target: { value: "这段暂不发送" } });
    expect(entry).toHaveAccessibleDescription(/待我处理 3 项/);
    fireEvent.click(entry);
    const inbox = within(screen.getByRole("dialog", { name: "收件箱" }));
    fireEvent.click(await inbox.findByRole("button", { name: "重试原请求" }));
    await waitFor(() => expect(inbox.queryByRole("button", { name: "重试原请求" })).toBeNull());
    await closeInbox();
    const timeline = within(screen.getByRole("region", { name: "消息时间线" }));
    expect(await timeline.findAllByText("重试同一条消息")).toHaveLength(1);
    expect(screen.queryByText(warning)).toBeNull();
    expect(screen.queryByRole("region", { name: "待确认的原消息" })).toBeNull();
    expect(input).toHaveValue("这段暂不发送");
    expect(entry).toHaveAccessibleDescription(/待我处理 2 项/);
    expect(writes).toHaveLength(2);
    expect(writes[0].key).toBeTruthy();
    expect(writes[1]).toEqual(writes[0]);
  });

  it("折叠分区保留当前频道，切换项目后恢复独立草稿与上次频道", async () => {
    const { writes } = setup();
    render(<App />);
    const input = await openChannel("支付", "规划");
    fireEvent.change(input, { target: { value: "准备修订计划" } });
    expect(screen.queryByText("文字频道")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "支付" }));
    expect(screen.getByRole("button", { name: "支付" })).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByRole("button", { name: "告警" })).toBeNull();
    expect(screen.queryByRole("button", { name: "规划" })).toBeNull();
    expect(input).toBeVisible();
    selectProject("结算");
    const settlement = await channelInput("告警");
    expect(settlement).toHaveValue("");
    fireEvent.change(settlement, { target: { value: "核对结算金额" } });
    selectProject("支付");
    const restored = await channelInput("规划");
    expect(restored).toHaveValue("准备修订计划");
    expect(within(screen.getByRole("region", { name: "支付" })).getByRole("button", { name: "规划" })).toHaveAttribute("aria-current", "page");
    fireEvent.keyDown(restored, { key: "Enter" });
    await waitFor(() => expect(restored).toHaveValue(""));
    expect(writes).toMatchObject([{ path: c("p1", "c2") + "/messages", body: { content: "准备修订计划" } }]);
    selectProject("结算");
    expect(await channelInput("告警")).toHaveValue("核对结算金额");
    selectProject("支付");
    expect(await channelInput("规划")).toHaveValue("");
  });

  it("新项目的默认频道一显示就切回，仍停在原项目的上次频道", async () => {
    setup();
    render(<App />);
    const input = await openChannel("支付", "规划");
    fireEvent.change(input, { target: { value: "准备修订计划" } });
    const payment = screen.getByRole("button", { name: "支付" });
    const switchBack = new MutationObserver(() => {
      if (!screen.queryByRole("form", { name: "发到 #告警" })) return;
      switchBack.disconnect();
      selectProject("支付");
    });
    switchBack.observe(document.body, { childList: true, subtree: true });
    try {
      const settlement = screen.getByRole("button", { name: "结算" });
      selectProject("结算");
      expect(settlement).toHaveAttribute("aria-current", "page");
      expect(await channelInput("规划")).toHaveValue("准备修订计划");
      expect(payment).toHaveAttribute("aria-current", "page");
    } finally {
      switchBack.disconnect();
    }
  });

  it("从频道顶栏切换详情时可以继续输入并用 Escape 返回", async () => {
    setup();
    render(<App />);
    const input = await openChannel();
    fireEvent.click(screen.getByRole("button", { name: "频道侧栏" }));
    fireEvent.click(screen.getByRole("button", { name: "详情" }));
    expect(screen.getByRole("complementary", { name: "频道详情" })).toBeVisible();
    const tabs = within(screen.getByRole("navigation", { name: "频道侧栏" }));
    expect(tabs.getAllByRole("button").map(button => button.getAttribute("aria-label"))).toEqual(["详情", "资料库", "成员"]);
    expect(tabs.getByRole("button", { name: "详情", pressed: true })).toBeVisible();
    expect(screen.getByRole("region", { name: "任务" })).toBeVisible();
    expect(screen.queryByRole("button", { name: /^频道成员/ })).toBeNull();
    for (const name of ["会话", "终端", "项目变更", "项目技能", "项目经验"]) {
      expect(tabs.queryByRole("button", { name })).toBeNull();
    }
    const settings = within(screen.getByRole("complementary", { name: "频道详情" }));
    expect(settings.getByRole("textbox", { name: /名称/ })).toHaveValue("告警");
    expect(settings.getByRole("combobox", { name: "默认接话人" })).toBeVisible();
    expect(settings.queryByRole("button", { name: "添加 Bot" })).toBeNull();
    expect(settings.queryByText(/已加入/)).toBeNull();
    function more(name: string) {
      fireEvent.click(settings.getByRole("button", { name: "更多频道操作" }));
      fireEvent.click(screen.getByRole("menuitem", { name }));
    }
    more("归档与删除");
    const dialog = await screen.findByRole("dialog", { name: "频道设置" });
    fireEvent.click(within(dialog).getByRole("button", { name: "关闭弹窗" }));
    more("会话");
    expect(screen.getByRole("region", { name: "会话" })).toBeVisible();
    more("项目变更");
    expect(screen.getByRole("region", { name: "项目变更" })).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "资料库" }));
    expect(screen.getByRole("region", { name: "项目经验" })).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "项目技能" }));
    expect(screen.getByRole("region", { name: "项目技能" })).toBeVisible();
    fireEvent.change(input, { target: { value: "成员确认前保留" } });
    fireEvent.click(screen.getByRole("button", { name: "详情" }));
    expect(screen.getByRole("region", { name: "任务" })).toBeVisible();
    expect(input).toBeVisible();
    fireEvent.keyDown(screen.getByRole("button", { name: "关闭详情" }), { key: "Escape" });
    expect(screen.queryByRole("complementary", { name: "频道详情" })).toBeNull();
    expect(input).toHaveValue("成员确认前保留");
  });

  it("侧栏方向键只浏览，键盘切换后焦点跟随已选入口", async () => {
    const { reads } = setup();
    render(<App />);
    await openChannel();
    fireEvent.click(screen.getByRole("button", { name: "频道侧栏" }));
    const tasks = await screen.findByRole("button", { name: "详情", pressed: true });
    const members = screen.getByRole("button", { name: "成员" });
    tasks.focus();
    const before = reads.slice();
    fireEvent.keyDown(tasks, { key: "ArrowLeft" });
    expect(members).toHaveFocus();
    expect(tasks).toHaveAttribute("aria-pressed", "true");
    expect(reads).toEqual(before);
    fireEvent.click(members);
    expect(screen.getByRole("button", { name: "成员", pressed: true })).toHaveFocus();
    fireEvent.click(screen.getByRole("button", { name: "资料库" }));
    const experience = screen.getByRole("button", { name: "项目经验", pressed: true });
    experience.focus();
    fireEvent.keyDown(experience, { key: "ArrowRight" });
    const skills = screen.getByRole("button", { name: "项目技能", pressed: false });
    expect(skills).toHaveFocus();
    fireEvent.click(skills);
    expect(screen.getByRole("button", { name: "项目技能", pressed: true })).toHaveFocus();
  });

  it("鼠标查看设置时继续写作，输入法取消候选字不会关闭详情", async () => {
    setup();
    render(<App />);
    const input = await openChannel();
    input.focus();
    const sidebar = screen.getByRole("button", { name: "频道侧栏" });
    fireEvent.mouseDown(sidebar);
    fireEvent.click(sidebar);
    const management = screen.getByRole("button", { name: "详情" });
    fireEvent.mouseDown(management);
    fireEvent.click(management);
    expect(input).toHaveFocus();
    fireEvent.keyDown(input, { key: "Escape", isComposing: true });
    fireEvent.keyDown(input, { key: "Escape", keyCode: 229 });
    expect(screen.getByRole("complementary", { name: "频道详情" })).toBeVisible();
    fireEvent.keyDown(input, { key: "Escape" });
    expect(screen.queryByRole("complementary", { name: "频道详情" })).toBeNull();
    expect(input).toHaveFocus();
  });

  it("中等宽度用项目栏的空间查看详情，窄屏返回时恢复引用和草稿", async () => {
    const media = new EventTarget();
    let width = 1440;
    vi.stubGlobal("matchMedia", (query: string) => ({
      matches: width < Number(query.match(/[0-9]+/)?.[0]) * 16,
      addEventListener: media.addEventListener.bind(media),
      removeEventListener: media.removeEventListener.bind(media),
    }));
    try {
      const { writes } = setup();
      render(<App />);
      const input = await openChannel();
      fireEvent.click(await screen.findByRole("button", { name: "回复" }));
      const content = "核对中文文件名、字段顺序及空结果。";
      fireEvent.change(input, { target: { value: content } });
      fireEvent.click(screen.getByRole("button", { name: "频道侧栏" }));
      const resize = (next: number) => act(() => {
        width = next;
        media.dispatchEvent(new Event("change"));
      });
      const projects = screen.getByRole("complementary", { name: "项目列表" });
      expect(projects).toBeVisible();
      resize(900);
      expect(projects).not.toBeVisible();
      expect(input).toBeVisible();
      expect(screen.getByRole("region", { name: "任务" })).toBeVisible();
      resize(390);
      expect(input).not.toBeVisible();
      expect(screen.getByRole("textbox", { name: "名称" })).toHaveValue("告警");
      expect(screen.getByRole("button", { name: "详情" })).toHaveTextContent("详情");
      fireEvent.click(screen.getByRole("button", { name: "返回聊天" }));
      expect(input).toBeVisible();
      expect(input).toHaveValue(content);
      expect(screen.getByRole("button", { name: "取消引用" })).toBeVisible();
      resize(896);
      fireEvent.click(screen.getByRole("button", { name: "频道侧栏" }));
      fireEvent.click(screen.getByRole("button", { name: "详情" }));
      expect(input).toBeVisible();
      expect(projects).not.toBeVisible();
      fireEvent.click(screen.getByRole("button", { name: "展开侧栏" }));
      expect(projects).toBeVisible();
      expect(projects).toHaveFocus();
      fireEvent.keyDown(projects, { key: "Escape" });
      expect(projects).not.toBeVisible();
      expect(screen.getByRole("button", { name: "展开侧栏" })).toHaveFocus();
      expect(screen.getByRole("button", { name: "详情" })).toHaveAttribute("aria-pressed", "true");
      expect(input).toHaveValue(content);
      expect(writes).toHaveLength(0);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("切换频道和重新打开后回到原消息的阅读偏移", async () => {
    setup();
    const mounted = render(<App />);
    await openChannel();
    await screen.findByText(message.content);
    function scrollGeometry() {
      const list = screen.getByRole("region", { name: "消息时间线" });
      const original = screen.getByText(message.content).closest("article")!;
      Object.defineProperties(list, { scrollHeight: { value: 900 }, clientHeight: { value: 200 } });
      list.getBoundingClientRect = () => new DOMRect(0, 100, 400, 200);
      original.getBoundingClientRect = () => new DOMRect(0, 260 - list.scrollTop, 400, 100);
      return list;
    }
    const initial = scrollGeometry();
    initial.scrollTop = 185;
    fireEvent.scroll(initial);
    fireEvent.click(screen.getByRole("button", { name: "规划" }));
    await screen.findByText("暂无历史消息");
    fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
    expect(await screen.findByRole("heading", { name: "收件箱" })).toBeVisible();
    await closeInbox();
    fireEvent.click(screen.getByRole("button", { name: "告警" }));
    await screen.findByText(message.content);
    const timeline = scrollGeometry();
    timeline.scrollTop = 0;
    fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
    await closeInbox();
    expect(timeline.scrollTop).toBe(185);

    mounted.unmount();
    render(<App />);
    await screen.findByText(message.content);
    const reloaded = scrollGeometry();
    reloaded.scrollTop = 0;
    fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
    await closeInbox();
    expect(reloaded.scrollTop).toBe(185);
  });

  it("取消引用保留正文，使用结构化收件人区分同名成员，并可跳回引用", async () => {
    const { writes } = setup();
    render(<App />);
    const input = await openChannel();
    const original = (await screen.findByText(message.content)).closest("article")!;
    fireEvent.change(input, { target: { value: "保留的回复" } });
    fireEvent.click(within(original).getByRole("button", { name: "回复" }));
    fireEvent.click(screen.getByRole("button", { name: "取消引用" }));
    expect(input).toHaveValue("保留的回复");
    fireEvent.click(within(original).getByRole("button", { name: "回复" }));
    fireEvent.change(input, { target: { value: "保留的回复 @" } });
    fireEvent.click(await screen.findByRole("button", { name: "林青 后端" }));
    fireEvent.click(screen.getByRole("button", { name: "发送" }));
    await waitFor(() => expect(writes[0]?.body).toEqual({ content: "保留的回复 @林青", reply_to_message_id: message.id, recipient_member_ids: ["m2"] }));
    fireEvent.click(await screen.findByRole("button", { name: message.content }));
    expect(original).toHaveAttribute("data-located", "true");
  });

  it("在全局和原频道作答时使用各事项的稳定身份与版本", async () => {
    const { writes } = setup();
    render(<App />);
    fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
    const cards = await within(screen.getByRole("dialog", { name: "收件箱" })).findAllByRole("article");
    const first = cards.find(card => card.closest('[aria-label="支付"]'))!;
    const second = cards.find(card => card.closest('[aria-label="结算"]'))!;
    fireEvent.click(within(first).getByRole("radio", { name: /只看工作日/ }));
    fireEvent.click(within(first).getByRole("button", { name: "确认答复" }));
    await waitFor(() => expect(within(screen.getByRole("dialog", { name: "收件箱" })).getAllByRole("article")).toHaveLength(1));
    expect(writes[0]).toMatchObject({ path: `${base}/me/decisions/d1/answer`, body: { version: 4, option_index: 0 } });
    fireEvent.click(within(second).getByRole("button", { name: "到频道作答" }));
    const context = await screen.findByRole("complementary", { name: "频道详情" });
    fireEvent.change(within(context).getByRole("textbox", { name: "答复" }), { target: { value: "这次只看工作日" } });
    fireEvent.click(within(context).getByRole("button", { name: "确认答复" }));
    await waitFor(() => expect(within(context).queryByRole("button", { name: "待答问题" })).toBeNull());
    expect(within(context).queryByText("本频道暂无待决事项")).toBeNull();
    expect(writes[1]).toMatchObject({ path: `${base}/me/decisions/d2/answer`, body: { version: 4, text: "这次只看工作日" } });
  });

  it("用 SSE 游标重连并只增量更新事件所属的活跃频道", async () => {
    const { reads, feed } = setup();
    render(<App />);
    await openChannel();
    await screen.findByText(message.content);
    const source = FakeSource.instances.at(-1)!;
    const count = reads.filter(path => path.startsWith(`${c("p1")}/messages`)).length;
    act(() => source.send("message", "outside", { project_id: "p2", channel_id: "c1" }));
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 65)); });
    expect(reads.filter(path => path.startsWith(`${c("p1")}/messages`))).toHaveLength(count);
    feed.push({ ...message, id: "m-incoming", sequence: 2, content: "新到的消息" });
    act(() => source.send("message", "cursor/2", scope));
    expect(await screen.findByText("新到的消息")).toBeVisible();
    expect(reads.some(path => path === `${c("p1")}/messages?limit=50&after_sequence=1`)).toBe(true);
    act(() => source.onerror?.());
    expect(source.closed).toBe(true);
    await waitFor(() => expect(FakeSource.instances.at(-1)?.url).toBe(`${base}/events?after=cursor%2F2&activity_project_id=p1&activity_channel_id=c1`));
  });

  it("新建与搜索共用会话目录，按最新用户发言进入另一个项目的新频道", async () => {
    setup();
    const fallback = globalThis.fetch;
    const other = { ...stamp, project_id: "p2", id: "other", name: "复盘" };
    const created = { ...stamp, project_id: "p2", id: "new", name: "新频道" };
    const requests: unknown[] = [];
    let catalogs = 0;
    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (url === base + "/conversations") {
        catalogs++;
        return Response.json({ bots: [], items: [
          { channel: other, last_user_message_at: now, pinned: false },
          ...requests.map(() => ({ channel: created, pinned: false })),
        ] });
      }
      if (url === base + "/quick-channels" && init?.method === "POST") {
        requests.push(JSON.parse(String(init.body)));
        return Response.json(created, { status: 201 });
      }
      if (url.startsWith(p("p2") + "/channels?")) return page([other, created]);
      return fallback(url, init);
    });
    render(<App />);
    const shortcuts = within(screen.getByRole("navigation", { name: "工作区通知" }));
    const create = shortcuts.getByRole("button", { name: "新建" });
    const search = shortcuts.getByRole("button", { name: "搜索" });
    expect(create.compareDocumentPosition(search) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    await waitFor(() => expect(create).toBeEnabled());
    expect(create).toHaveAccessibleDescription("在「结算」中新建频道");
    expect(catalogs).toBe(1);
    fireEvent.click(create);
    expect(await screen.findByRole("heading", { name: "新频道" })).toBeVisible();
    expect(requests).toEqual([{ project_id: "p2" }]);
    expect(JSON.parse(localStorage.getItem("aw:v1:selection")!)).toMatchObject({ projectId: "p2", channels: { p2: "new" } });
  });

  it("其他项目新消息和置顶事件更新混排，不逐项目拉取频道或重置当前草稿", async () => {
    const { reads } = setup();
    const fallback = globalThis.fetch;
    const here = { channel: { ...stamp, project_id: "p1", id: "c1", name: "告警" }, pinned: false };
    const other = { channel: { ...stamp, project_id: "p2", id: "other", name: "复盘" }, pinned: false };
    const items = [here, other];
    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => url === base + "/conversations"
      ? Promise.resolve(Response.json({ items, bots: [] })) : fallback(url, init));
    render(<App />);
    const recent = await screen.findByRole("region", { name: "最近会话" });
    await within(recent).findByRole("button", { name: "告警" });
    expect(recent).toHaveTextContent(/告警.*复盘/);
    expect(screen.queryByRole("region", { name: "置顶" })).toBeNull();
    const field = await screen.findByRole("textbox", { name: "消息" });
    fireEvent.change(field, { target: { value: "还在编辑" } });
    const source = FakeSource.instances.at(-1)!;
    const target = { project_id: "p2", channel_id: "other" };
    items.reverse();
    act(() => source.send("message", "outside", target));
    await waitFor(() => expect(recent).toHaveTextContent(/复盘.*告警/));
    other.pinned = true;
    act(() => source.send("channel", "pinned", target));
    const pinned = await screen.findByRole("region", { name: "置顶" });
    expect(within(pinned).getByRole("button", { name: "复盘" })).toBeVisible();
    expect(within(recent).queryByRole("button", { name: "复盘" })).toBeNull();
    expect(field).toHaveValue("还在编辑");
    other.pinned = false;
    act(() => source.send("channel", "unpinned", target));
    await within(recent).findByRole("button", { name: "复盘" });
    expect(screen.queryByRole("region", { name: "置顶" })).toBeNull();
    expect(screen.getByRole("textbox", { name: "消息" })).toHaveValue("还在编辑");
    expect(reads.some(path => path.startsWith(p("p2") + "/channels"))).toBe(false);
  });

  it("改选默认接话人时区分同名成员并保留一位管理员", async () => {
    const { writes, reads } = setup();
    render(<App />);
    await openChannel();
    const settings = () => screen.getByRole("button", { name: "管理频道 告警" });
    fireEvent.click(settings());
    const selector = await screen.findByLabelText("默认接话人");
    await waitFor(() => expect(selector).toBeEnabled());
    expect(within(selector).getByRole("option", { name: /林青 后端/ })).toHaveValue(duplicate.id);
    expect(within(selector).getByRole("option", { name: "尚未指定" })).toBeDisabled();
    fireEvent.change(selector, { target: { value: duplicate.id } });
    fireEvent.click(screen.getByRole("button", { name: "保存频道" }));
    await waitFor(() => expect(screen.queryByLabelText("默认接话人")).not.toBeInTheDocument());
    await waitFor(() => expect(reads.filter(path => path.startsWith(p("p1") + "/channels?"))).toHaveLength(2));
    fireEvent.click(settings());
    const secondSelector = await screen.findByLabelText("默认接话人");
    expect(secondSelector).toHaveValue(duplicate.id);
    await waitFor(() => expect(secondSelector).toBeEnabled());
    expect(screen.queryByRole("option", { name: "按需安排" })).toBeNull();
    fireEvent.change(secondSelector, { target: { value: author.id } });
    fireEvent.click(screen.getByRole("button", { name: "保存频道" }));
    await waitFor(() => expect(writes).toMatchObject([
      { path: c("p1"), method: "PATCH", body: { default_chat_member_id: duplicate.id } },
      { path: c("p1"), method: "PATCH", body: { default_chat_member_id: author.id } },
    ]));
  });

  it("频道工具和失败原文打开同一死信中心，关闭后回到各自入口", async () => {
    const { feed } = setup();
    const original: Message = { ...message, id: "suppressed", sequence: 2, sender_id: "user", source_kind: "local_user_chat",
      content: "请复核退款流水", route: { status: "resolved", queue_state: "suppressed" } };
    feed.push(original, { ...original, id: "processed", sequence: 3, content: "已用于任务的补充",
      route: { ...original.route!, work_input_state: "processed" } });
    const fallback = globalThis.fetch;
    const queries: URLSearchParams[] = [];
    vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
      const { pathname, searchParams } = new URL(url, "http://localhost");
      if (pathname !== c("p1") + "/dead-letters") return fallback(url, init);
      queries.push(searchParams);
      return page([]);
    });
    render(<App />);
    await openChannel();
    const inline = await screen.findByRole("button", { name: "查看死信" });
    expect(inline.closest("article")).toHaveTextContent(original.content);
    expect(queries).toHaveLength(0);
    fireEvent.click(inline);
    const dialog = screen.getByRole("dialog", { name: "死信中心" });
    await within(dialog).findByText("没有匹配的死信");
    expect(queries.at(-1)?.get("message_id")).toBe(original.id);
    expect(queries.at(-1)?.get("state")).toBe("all");
    fireEvent(dialog, new Event("cancel", { cancelable: true }));
    expect(inline).toHaveFocus();
    const header = within(screen.getByRole("navigation", { name: "频道工具" })).getByRole("button", { name: "死信中心" });
    fireEvent.click(header);
    await screen.findByText("暂无待处理的死信");
    expect(queries.at(-1)?.has("message_id")).toBe(false);
    expect(queries.at(-1)?.get("state")).toBe("open");
    fireEvent.click(screen.getByRole("button", { name: "关闭死信中心" }));
    expect(header).toHaveFocus();
  });

  it("同一批消息事件可刷新多条原失败回执，不重复读取未变化的历史", async () => {
    const { feed, reads } = setup();
    const failed: Message = { ...message, sender_id: "user", source_kind: "local_user_chat",
      route: { status: "unavailable", detail: "找不到原收件人" } };
    for (const id of ["retry", "archive", "other"]) feed.push({ ...failed, id, content: id, sequence: feed.length + 1 });
    render(<App />);
    await openChannel();
    const rows = await screen.findAllByRole("button", { name: "重新安排" });
    expect(rows).toHaveLength(3);
    const source = FakeSource.instances.at(-1)!;
    feed[1] = { ...feed[1], route: { status: "resolved", queue_state: "settled", recipient_member_ids: [author.id] } };
    feed[2] = { ...feed[2], route: { ...failed.route!, archived: true } };
    act(() => {
      source.send("message", "retried", { ...scope, entity_id: "retry" });
      source.send("message", "archived", { ...scope, entity_id: "archive" });
      source.send("message", "foreign", { ...scope, channel_id: "c2", entity_id: "other" });
    });
    await waitFor(() => expect(screen.getAllByRole("button", { name: "重新安排" })).toHaveLength(1));
    expect(screen.getByRole("button", { name: "重新安排" }).closest("article")).toHaveTextContent("other");
    expect(reads.some(path => path.includes("message_id=other"))).toBe(false);
  });

  it("同一消息在 SSE 重连后更新路由，并按新选择重新安排", async () => {
    const { feed, writes } = setup();
    const original: Message = { ...message, id: "m-csv", sequence: 2, sender_id: "user", source_kind: "local_user_chat",
      content: "修到哪了", route: { status: "pending" } };
    feed.push(original);
    render(<App />);
    await openChannel();
    const row = within((await screen.findByText(original.content)).closest("article")!);
    expect(screen.getByText("安排中")).toBeVisible();
    expect(row.queryByLabelText("消息路由状态")).toBeNull();
    const source = FakeSource.instances.at(-1)!;
    act(() => source.onerror?.());
    feed[1] = { ...original, route: { status: "unavailable", detail: "没有可用接话成员" } };
    await waitFor(() => expect(FakeSource.instances.at(-1)).not.toBe(source));
    act(() => FakeSource.instances.at(-1)!.send("message", "routing-recovered", scope));
    await row.findByText(/没有可用接话成员/);
    fireEvent.click(row.getByRole("button", { name: "重新安排" }));
    fireEvent.change(row.getByLabelText("重新安排给"), { target: { value: duplicate.id } });
    fireEvent.click(row.getByRole("button", { name: "确认安排" }));
    const recipient = await row.findByRole("button", { name: "查看成员 林青 后端" });
    const route = row.getByLabelText("消息路由状态");
    expect(route).toBeVisible();
    expect(route).toHaveAttribute("data-status", "resolved");
    expect(route).toHaveAttribute("data-queue", "queued");
    expect(route).toHaveTextContent(/^林青 后端 排队中$/);
    expect(within(route).getByRole("button")).toBe(recipient);
    expect(recipient).toHaveTextContent(/^林青 后端$/);
    fireEvent.click(recipient);
    const profile = screen.getByRole("menu", { name: "林青 后端" });
    fireEvent.keyDown(profile, { key: "Escape" });
    expect(recipient).toHaveFocus();
    expect(screen.getAllByText(original.content)).toHaveLength(1);
    expect(writes[0]).toMatchObject({ path: `${c("p1")}/messages/${original.id}/reroute`, method: "POST", body: { recipient_member_ids: [duplicate.id] } });
  });

  it("显式追加发送中断时用原消息和目标轮次重试", async () => {
    const { writes, options } = setup();
    render(<App />);
    const input = await openChannel();
    const source = FakeSource.instances.at(-1)!;
    act(() => {
      source.onopen?.();
      source.send("activity", "", { ...scope, turn_id: "active-chat", sequence: 1, replace: true, member_id: author.id,
        state: "running", phase: "responding", text: "正在核查 CSV", steerable: true });
    });
    fireEvent.change(input, { target: { value: "空导出也保留旧版表头" } });
    options.dropNextWrite = true;
    fireEvent.click(await screen.findByRole("button", { name: "补充到林青 前端的当前回复" }));
    await screen.findByRole("button", { name: "重试原消息" });
    expect(screen.queryByRole("button", { name: /^补充到.*当前回复$/ })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "重试原消息" }));
    await waitFor(() => expect(writes).toHaveLength(2));
    expect(writes[0]).toEqual(writes[1]);
    expect(writes[0].body).toEqual({ content: "空导出也保留旧版表头", steer_turn_id: "active-chat" });
  });

  it.each([
    ["accepted", "已补充到当前轮"],
    ["rejected", "已排到下一轮"],
    ["unknown", "等待确认"],
  ] as const)("原消息从发送中收到 %s 回执时显示对应状态", async (steer_state, text) => {
    const { feed } = setup();
    const pending: Message = { ...message, id: "m-steer", sequence: 2, sender_id: "user", source_kind: "local_user_chat",
      content: "空导出也保留旧版表头", route: { status: "pending", steer_state: "sending" } };
    feed.push(pending);
    render(<App />);
    await openChannel();
    const row = within((await screen.findByText(pending.content)).closest("article")!);
    expect(row.getByLabelText("消息路由状态")).toHaveTextContent("正在补充到当前轮");
    feed[1] = { ...pending, route: { status: "resolved", steer_state, queue_state: steer_state === "rejected" ? "queued" : undefined } };
    act(() => FakeSource.instances.at(-1)!.send("message", "steer-receipt", { ...scope, entity_id: pending.id }));
    await row.findByText(text);
    expect(screen.getAllByText(pending.content)).toHaveLength(1);
  });

  it("连接建立不打断同频道任务目录，首批返回后再刷新，切换频道仍中止旧请求", async () => {
    setup();
    const fallback = globalThis.fetch;
    const pending: { release: (value: Response) => void; signal: AbortSignal }[] = [];
    vi.stubGlobal("fetch", (path: string, init: RequestInit) => {
      if (!path.startsWith(c("p1") + "/tasks?")) return fallback(path, init);
      return new Promise<Response>(release => pending.push({ release, signal: init.signal! }));
    });
    render(<App />);
    await screen.findByText(message.content);
    await waitFor(() => expect(pending).toHaveLength(1));
    act(() => FakeSource.instances.at(-1)!.onopen?.());
    expect(pending).toHaveLength(1);
    expect(pending[0].signal.aborted).toBe(false);
    const task = { ...scope, ...stamp, id: "task", title: "原稿", status: "running", revision: 1 };
    await act(async () => pending[0].release(page([task])));
    await waitFor(() => expect(pending).toHaveLength(2));
    const trigger = screen.getByRole("button", { name: "子区" });
    expect(trigger).toHaveAccessibleDescription("进行中");
    await act(async () => pending[1].release(page([{ ...task, status: "completed" }])));
    await waitFor(() => expect(trigger).toHaveAccessibleDescription("全部完成"));
    fireEvent.click(trigger);
    await waitFor(() => expect(pending).toHaveLength(3));
    fireEvent.click(screen.getByRole("button", { name: "关闭子区" }));
    await openChannel("支付", "规划");
    await waitFor(() => expect(pending[2].signal.aborted).toBe(true));
    await act(async () => pending[2].release(page([task])));
    expect(trigger).not.toHaveAccessibleDescription("进行中");
  });

  it("断线状态只在前景显示一次，恢复后未发草稿保留", async () => {
    const { writes } = setup();
    render(<App />);
    const input = await openChannel();
    const source = FakeSource.instances.at(-1)!;
    act(() => source.onerror?.());
    expect(await screen.findAllByText("连接中断，正在重连")).toHaveLength(1);
    expect(screen.queryByText("正在重连")).toBeNull();
    fireEvent.change(input, { target: { value: "离线保留" } });
    expect(source.closed).toBe(true);
    act(() => source.onopen?.());
    expect(screen.getByText("连接中断，正在重连")).toBeVisible();
    await waitFor(() => expect(FakeSource.instances.at(-1)).not.toBe(source));
    act(() => FakeSource.instances.at(-1)!.onopen?.());
    await waitFor(() => expect(screen.queryByText("连接中断，正在重连")).toBeNull());
    expect(input).toHaveValue("离线保留");
    expect(writes).toHaveLength(0);
  });

  it("在频道引用 CSV 任务时只传背景，不指定执行任务", async () => {
    const { writes } = setup();
    render(<App />);
    const input = await openChannel();
    expect(screen.getByRole("button", { name: "频道侧栏" })).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "频道侧栏" }));
    fireEvent.click(await screen.findByRole("button", { name: "修复旧版 CSV 导出列顺序 进行中" }));
    fireEvent.click(await screen.findByRole("button", { name: "更多任务操作" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "引用到“告警”草稿" }));
    expect(screen.getByRole("button", { name: "任务 修复旧版 CSV 导出列顺序" })).toBeVisible();
    fireEvent.change(input, { target: { value: "修到哪了" } });
    fireEvent.click(screen.getByRole("button", { name: "发送" }));
    const timeline = within(screen.getByRole("region", { name: "消息时间线" }));
    const sent = within((await timeline.findByText("修到哪了")).closest("article")!);
    expect(writes).toMatchObject([{ path: `${c("p1")}/messages`, method: "POST", body: { content: "修到哪了", references: [{ kind: "task", task_id: "t1" }] } }]);
    fireEvent.click(sent.getByRole("button", { name: "任务 修复旧版 CSV 导出列顺序" }));
    expect(await screen.findByRole("heading", { name: "修复旧版 CSV 导出列顺序" })).toBeVisible();
  });

  it("返回任务列表后可从同一聊天入口重新打开详情", async () => {
    const { feed } = setup();
    feed[0] = { ...message, task_id: "t1" };
    render(<App />);
    await openChannel();
    const open = async () => {
      fireEvent.click(await screen.findByRole("button", { name: "查看关联任务" }));
      return screen.findByRole("heading", { name: "修复旧版 CSV 导出列顺序" });
    };
    expect(await open()).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "返回任务列表" }));
    expect(screen.getByRole("region", { name: "任务列表" })).toBeVisible();
    expect(await open()).toBeVisible();
  });

  it("整页子区打开详情时只移动一个输入框，关闭后恢复草稿", async () => {
    setup();
    render(<App />);
    await openChannel();
    fireEvent.click(screen.getByRole("button", { name: "子区" }));
    const dialog = within(screen.getByRole("dialog", { name: "子区" }));
    fireEvent.click(await dialog.findByRole("button", { name: /修复旧版 CSV 导出列顺序.*进行中/ }));
    const area = within(await screen.findByRole("region", { name: "当前子区" }));
    const input = () => screen.getByRole("textbox", { name: "消息" });
    expect(input()).toHaveAccessibleDescription("发到 修复旧版 CSV 导出列顺序");
    expect(input()).toHaveAttribute("placeholder", "给「修复旧版 CSV 导出列顺序」负责人发消息");
    fireEvent.change(input(), { target: { value: "保留原话" } });
    (input() as HTMLTextAreaElement).setSelectionRange(1, 3);
    fireEvent.click(area.getByRole("button", { name: "详情" }));
    const footer = await screen.findByRole("group", { name: "子区讨论" });
    expect(footer).toContainElement(input());
    expect(input()).toHaveValue("保留原话");
    expect(input()).toMatchObject({ selectionStart: 1, selectionEnd: 3 });
    expect(within(footer).getByText("发到 修复旧版 CSV 导出列顺序")).toBeVisible();
    fireEvent.change(input(), { target: { value: "已修改" } });
    fireEvent.click(screen.getByRole("button", { name: "关闭详情" }));
    expect(input()).toHaveValue("已修改");
  });

  it("从任务详情发送到对应子区并保留主频道草稿", async () => {
    const { writes } = setup();
    render(<App />);
    const main = await openChannel();
    fireEvent.change(main, { target: { value: "频道草稿" } });
    fireEvent.click(screen.getByRole("button", { name: "频道侧栏" }));
    fireEvent.click(await screen.findByRole("button", { name: /修复旧版 CSV 导出列顺序 / }));
    const footer = within(await screen.findByRole("group", { name: "子区讨论" }));
    expect(footer.getByRole("form", { name: "发到 修复旧版 CSV 导出列顺序" })).toBeVisible();
    expect(main).toHaveAccessibleDescription("发到 #告警");
    expect(screen.getAllByRole("region", { name: "消息时间线" })).toHaveLength(1);
    fireEvent.change(footer.getByRole("textbox"), { target: { value: "补充移动端适配" } });
    fireEvent.click(footer.getByRole("button", { name: "发送" }));
    await waitFor(() => expect(writes).toMatchObject([{ path: c("p1") + "/messages", body: { subarea_id: "t1", content: "补充移动端适配" } }]));
    expect(main).toHaveValue("频道草稿");
  });

  it("同一频道的成员即使原头像散列相同，重新排序后仍能从消息、引用和名单辨认", async () => {
    const { roster, feed } = setup();
    roster.splice(0, 2, { ...author, id: "Aa", name: "林间" }, { ...duplicate, id: "BB", name: "阿澈" });
    feed[0] = { ...message, sender_id: "Aa" };
    feed.push({ ...message, id: "answer", sequence: 2, sender_id: "BB", content: "核对好了",
      reply_to_message_id: message.id, quote_excerpt: message.content });
    const mounted = render(<App />);
    await openChannel();
    const identity = (element: Element) => ({
      color: element.querySelector("svg")?.getAttribute("fill"),
      shape: element.querySelector("svg")?.getAttribute("data-shape"),
    });
    const avatar = (name: string) => within(screen.getByRole("region", { name: "消息时间线" }))
      .getByRole("button", { name: new RegExp("成员头像 " + name) });
    const appearance = (name: string) => {
      const button = avatar(name);
      return identity(button);
    };
    await screen.findByRole("button", { name: /成员头像 阿澈/ });
    const lin = appearance("林间");
    const che = appearance("阿澈");
    expect(che.shape).not.toEqual(lin.shape);
    expect(che.color).not.toEqual(lin.color);
    expect(identity(screen.getByRole("button", { name: message.content }))).toEqual(lin);
    mounted.unmount();
    roster.reverse();
    render(<App />);
    await screen.findByText("林间", { selector: "header strong" });
    expect(appearance("林间")).toEqual(lin);
    const directory = openMembers();
    const member = directory.getByText("林间").closest("article")!;
    await waitFor(() => expect(member.querySelector(".avatar-art > svg")).toBeInTheDocument());
    expect(identity(member)).toEqual(lin);
    fireEvent.click(directory.getByRole("button", { name: "关闭成员列表" }));
    const search = openSearch();
    fireEvent.change(search, { target: { value: "原消息" } });
    fireEvent.submit(search.closest("form")!);
    expect(identity(await screen.findByRole("button", { name: /林间.*跳转/ }))).toEqual(lin);
  });

  it("成员头像优先提示本频道的待答问题，历史发言始终静止", async () => {
    const { items } = setup();
    render(<App />);
    await openChannel();
    const pane = openMembers();
    const button = () => pane.getByRole("button", { name: "成员头像 林青 前端" });
    const history = within(screen.getByRole("region", { name: "消息时间线" })).getByRole("button", { name: "成员头像 林青 前端" });
    const portrait = history.innerHTML;
    const source = FakeSource.instances.at(-1)!;
    act(() => {
      source.onopen?.();
      source.send("activity", "", { ...scope, turn_id: "reply", sequence: 1, replace: true,
        member_id: author.id, state: "running", phase: "responding" });
      source.send("activity", "", { ...scope, turn_id: "parallel", sequence: 1, replace: true,
        member_id: author.id, state: "running", phase: "working", attempt_id: "parallel-task" });
    });
    await waitFor(() => expect(button()).toHaveAccessibleDescription("等你回答 是否纳入周末样本？"));
    expect(history.innerHTML).toBe(portrait);
    expect(history.querySelector("[data-mood]")).toBeNull();
    items[0].status = "answered";
    act(() => source.send("decision", "answered", scope));
    await waitFor(() => expect(button()).toHaveAccessibleDescription("正在回复"));
    act(() => source.send("activity", "", { ...scope, turn_id: "reply", member_id: author.id,
      state: "succeeded", sequence: 2, closed: true }));
    expect(button()).toHaveAccessibleDescription("正在执行");
    act(() => source.onerror?.());
    expect(button()).toHaveAccessibleDescription("连接中断，当前动作未知");
  });

  it("同名成员分别显示各轮实时步骤，待答提醒仍可见，打开后不切换到另一轮", async () => {
    setup();
    render(<App />);
    await openChannel();
    const pane = openMembers();
    const source = FakeSource.instances.at(-1)!;
    const frame = { ...scope, sequence: 1, replace: true, state: "running", phase: "working" };
    const tool = { index: 1, kind: "read", state: "running" };
    act(() => {
      source.onopen?.();
      source.send("activity", "", { ...frame, turn_id: "chat", member_id: author.id, tools: [{ ...tool, summary: "原文.md" }] });
      source.send("activity", "", { ...frame, turn_id: "job", member_id: author.id, attempt_id: "work", tools: [{ ...tool, summary: "方案.md" }] });
      source.send("activity", "", { ...frame, turn_id: "other", member_id: duplicate.id, tools: [{ ...tool, summary: "对照.md" }] });
    });
    expect(await pane.findByText("等你回答")).toBeVisible();
    expect(pane.getByRole("button", { name: /林青 后端的实时步骤/ })).toHaveTextContent("对照.md");
    const progress = within(screen.getByRole("region", { name: "回复进度" }));
    const selected = /林青 前端 任务 work的实时步骤/;
    expect(progress.getByRole("button", { name: selected })).toHaveTextContent("方案.md");
    fireEvent.click(pane.getByRole("button", { name: selected }));
    const dialog = screen.getByRole("dialog", { name: selected });
    expect(dialog).toHaveTextContent("方案.md");
    expect(dialog).not.toHaveTextContent(/原文|对照/);
    act(() => source.send("activity", "", { ...frame, sequence: 2, turn_id: "job", member_id: author.id,
      attempt_id: "work", tools: [{ ...tool, summary: "方案.md", state: "succeeded" }] }));
    expect(dialog).toHaveTextContent("已完成");
    act(() => source.onerror?.());
    expect(screen.queryByRole("dialog", { name: selected })).toBeNull();
    expect(pane.queryByRole("button", { name: /实时步骤/ })).toBeNull();
  });

  it("加人入口先选择创建方式，名单仅在当前连接有运行证据时显示执行", async () => {
    const { writes, items } = setup();
    items.length = 0;
    render(<App />);
    await openChannel();
    expect(screen.queryByRole("button", { name: "添加频道成员" })).toBeNull();
    const pane = openMembers();
    fireEvent.click(pane.getByRole("button", { name: "添加 Bot" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "从空白开始" }));
    const dialog = screen.getByRole("dialog", { name: "添加成员" });
    expect(within(dialog).queryByText("成员类型")).toBeNull();
    fireEvent.click(within(dialog).getByRole("button", { name: "关闭" }));
    expect(await pane.findByRole("heading", { name: "已加入 2" })).toBeVisible();
    expect(pane.queryByText("在线")).toBeNull();
    expect(pane.queryByText("正在执行")).toBeNull();
    const source = FakeSource.instances.at(-1)!;
    act(() => {
      source.onopen?.();
      source.send("activity", "", { ...scope, turn_id: "live", sequence: 1, replace: true,
        member_id: author.id, state: "running", phase: "working" });
    });
    expect(pane.getAllByText("正在执行")).toHaveLength(1);
    expect(pane.getByText("正在执行").closest("article")).toHaveTextContent("前端");
    act(() => source.send("activity", "", { ...scope, turn_id: "live", sequence: 2, base_sequence: 1,
      member_id: author.id, state: "cancel_requested" }));
    expect(pane.getByText("等待停止回执")).toBeVisible();
    act(() => source.onerror?.());
    expect(pane.queryByText("等待停止回执")).toBeNull();
    expect(pane.queryByText("正在执行")).toBeNull();
    expect(writes).toHaveLength(0);
  });

  it("只在编辑时读取完整 Bot，工作区更新刷新侧栏并保留编辑快照", async () => {
    const { reads, bots } = setup();
    const bot = { id: "b1", name: "审阅", role: "验收", provider_id: "pi", updated_at: now,
      avatar: { shape: "egg", tint: "green" } };
    bots.push(bot);
    const fallback = globalThis.fetch;
    let requests = 0;
    vi.stubGlobal("fetch", async (path: string, init?: RequestInit) => {
      if (!path.startsWith(base + "/bots?")) return fallback(path, init);
      requests++;
      return page([bot]);
    });
    render(<App />);
    fireEvent.click(screen.getByRole("button", { name: "Bot" }));
    const manage = await screen.findByRole("button", { name: "管理 审阅" });
    expect(requests).toBe(0);
    fireEvent.click(manage);
    fireEvent.click(await screen.findByRole("menuitem", { name: "编辑 Bot" }));
    const home = within(screen.getByRole("region", { name: "Bot 工作区" }));
    expect(await home.findByDisplayValue("审阅")).toBeVisible();
    expect(requests).toBe(1);
    expect(new URLSearchParams(location.hash.slice(4)).get("bot")).toBe("b1");
    expect(reads.some(path => path.includes("/agent-profiles"))).toBe(false);
    Object.assign(bot, { name: "复核", updated_at: "2026-12-03T00:00:00Z" });
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      await act(async () => {
        FakeSource.instances.at(-1)!.send("bot", "bot-updated");
        await vi.runOnlyPendingTimersAsync();
      });
    } finally { vi.useRealTimers(); }
    expect(await screen.findByRole("button", { name: "管理 复核" })).toBeVisible();
    expect(await home.findByText(/已变更或不可用/)).toBeVisible();
    expect(home.getByLabelText("名称")).toHaveValue("审阅");
    expect(home.getByRole("button", { name: "保存更改" })).toBeDisabled();
  });

  it("首页直接新建 Bot，打开设置再返回仍可继续编辑，离开前确认", async () => {
    const { reads } = setup();
    render(<App />);
    fireEvent.click(screen.getByRole("button", { name: "Bot" }));
    fireEvent.click(screen.getByRole("button", { name: "新建 Bot" }));
    const home = within(screen.getByRole("region", { name: "Bot 工作区" }));
    const name = home.getByLabelText("名称");
    expect(fireEvent.keyDown(name, { key: "f", ctrlKey: true })).toBe(true);
    expect(screen.queryByRole("searchbox", { name: "搜索历史" })).toBeNull();
    fireEvent.change(name, { target: { value: "资料校对" } });
    expect(new URLSearchParams(location.hash.slice(4)).get("bot")).toBe("new");
    fireEvent.click(screen.getByRole("button", { name: "工作区设置" }));
    const settings = within(screen.getByRole("region", { name: "工作区设置" }));
    expect(settings.queryByRole("searchbox", { name: "查找设置项" })).toBeNull();
    expect(settings.queryByRole("button", { name: /Bot/ })).toBeNull();
    fireEvent.click(settings.getByRole("button", { name: "通用" }));
    expect(settings.getByRole("group", { name: "界面语言" })).toBeVisible();
    fireEvent.click(settings.getByRole("button", { name: "返回工作区" }));
    expect(name).toBeVisible();
    expect(name).toHaveValue("资料校对");
    expect(screen.getByRole("button", { name: "Bot" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByRole("button", { name: "新建 Bot" })).toBeVisible();
    expect(reads.some(path => path.startsWith(base + "/bots"))).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: "会话" }));
    fireEvent.click(home.getByRole("button", { name: "继续编辑" }));
    expect(name).toHaveValue("资料校对");
    expect(screen.getByRole("button", { name: "Bot" })).toHaveAttribute("aria-pressed", "true");
    fireEvent.click(screen.getByRole("button", { name: "会话" }));
    fireEvent.click(home.getByRole("button", { name: "放弃修改" }));
    expect(screen.queryByRole("region", { name: "Bot 工作区" })).toBeNull();
    expect(screen.getByRole("button", { name: "会话" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByRole("button", { name: "新建" })).toBeVisible();
  });

  it("设置里的消息跳转也先显示 Bot 的离开确认，取消后保留草稿", async () => {
    setup();
    render(<App Operations={({ onMessageJump }) => <button onClick={() => onMessageJump?.({
      project_id: "p1", channel_id: "c1", message_id: message.id,
    })}>定位触发消息</button>} />);
    const click = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
    click("Bot");
    click("新建 Bot");
    const name = screen.getByRole("textbox", { name: "名称" });
    fireEvent.change(name, { target: { value: "暂存" } });
    click("工作区设置");
    click("用量分析");
    click("定位触发消息");
    click("继续编辑");
    expect(name).toBeVisible();
    expect(name).toHaveValue("暂存");
    expect(location.hash).toContain("bot=new");
    click("工作区设置");
    click("用量分析");
    click("定位触发消息");
    click("放弃修改");
    expect(screen.queryByRole("region", { name: "Bot 工作区" })).toBeNull();
    expect(await screen.findByText(message.content)).toBeVisible();
  });

  it.each([false, true])("手机侧栏展开后，后退到会话时显示草稿确认，跨设置页 %s", async covered => {
    vi.stubGlobal("matchMedia", () => ({ matches: true, addEventListener: vi.fn(), removeEventListener: vi.fn() }));
    try {
      setup();
      render(<App />);
      const click = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
      click("Bot");
      click("新建 Bot");
      const name = screen.getByRole("textbox", { name: "名称" });
      fireEvent.change(name, { target: { value: "待确认" } });
      const url = location.hash;
      click("展开侧栏");
      expect(name).not.toBeVisible();
      if (covered) {
        click("工作区设置");
        await screen.findByRole("region", { name: "模型与账号" });
      }
      await act(async () => {
        const changed = new Promise<void>(resolve => window.addEventListener("popstate", () => resolve(), { once: true }));
        history.go(covered ? -2 : -1);
        await changed;
      });
      fireEvent.click(await screen.findByRole("button", { name: "继续编辑" }));
      expect(name).toBeVisible();
      expect(name).toHaveValue("待确认");
      expect(location.hash).toBe(url);
      history.back();
      fireEvent.click(await screen.findByRole("button", { name: "放弃修改" }));
      await waitFor(() => expect(screen.queryByRole("region", { name: "Bot 工作区" })).toBeNull());
    } finally { vi.unstubAllGlobals(); }
  });

  it("在频道新建模板时，后退先确认并允许继续编辑，放弃后才返回设置", async () => {
    const { writes } = setup();
    render(<App />);
    await openChannel();
    fireEvent.click(screen.getByRole("button", { name: "工作区设置" }));
    const previous = location.hash;
    fireEvent.click(screen.getByRole("button", { name: "返回工作区" }));
    const current = location.hash;
    fireEvent.click(openMembers().getByRole("button", { name: "添加 Bot" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "浏览模板" }));
    fireEvent.click(screen.getByRole("button", { name: "管理模板" }));
    const manager = within(screen.getByRole("dialog", { name: "管理模板" }));
    fireEvent.click(await manager.findByRole("button", { name: "新建模板" }));
    const name = manager.getByRole("textbox", { name: "名称" });
    fireEvent.change(name, { target: { value: "模板草稿" } });
    history.back();
    fireEvent.click(await manager.findByRole("button", { name: "继续编辑" }));
    expect(location.hash).toBe(current);
    expect(name).toHaveValue("模板草稿");
    expect(name).toBeVisible();
    history.back();
    fireEvent.click(await manager.findByRole("button", { name: "放弃修改" }));
    expect(await screen.findByRole("region", { name: "工作区设置" })).toBeVisible();
    expect(location.hash).toBe(previous);
    expect(writes).toHaveLength(0);
  });

  it("从预设模板添加固定成员，并单独确认其退出", async () => {
    const { writes } = setup([{ id: "pi", display_name: "Pi", install: "installed" }]);
    render(<App />);
    await openChannel();
    fireEvent.click(openMembers().getByRole("button", { name: "添加 Bot" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "浏览模板" }));
    fireEvent.click(await screen.findByRole("button", { name: "管理模板" }));
    const dialog = within(screen.getByRole("dialog", { name: "管理模板" }));
    fireEvent.click(await screen.findByRole("button", { name: "新建模板" }));
    fireEvent.change(screen.getByRole("textbox", { name: "名称" }), { target: { value: "复核员" } });
    fireEvent.change(screen.getByRole("textbox", { name: "角色" }), { target: { value: "验收复核" } });
    fireEvent.click(screen.getByRole("button", { name: /^选择 Agent/ }));
    fireEvent.click(await screen.findByRole("button", { name: "Pi" }));
    fireEvent.click(screen.getByRole("button", { name: "应用选择" }));
    fireEvent.click(screen.getByRole("button", { name: "创建模板" }));
    expect(await dialog.findByText("复核员")).toBeVisible();
    fireEvent.click(dialog.getByRole("button", { name: "关闭" }));
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "管理模板" })).toBeNull());
    fireEvent.click(await screen.findByText("复核员"));
    fireEvent.click(screen.getByRole("button", { name: "保存成员" }));
    const person = (await screen.findByText("复核员")).closest("article")!;
    expect(within(person).getByText("复核员")).toBeVisible();
    expect(writes[1]).toMatchObject({ path: `${c("p1")}/members`, body: { profile_id: "pf1", lifecycle: "permanent" } });
    fireEvent.contextMenu(person);
    fireEvent.click(screen.getByRole("menuitem", { name: /将复核员移出频道/ }));
    expect(within(person).getByText("确认将复核员移出「告警」频道？")).toBeVisible();
    expect(writes).toHaveLength(2);
    fireEvent.click(within(person).getByRole("button", { name: "确认移出复核员" }));
    expect(await within(person).findByText("已退出")).toBeVisible();
    expect(writes[2]).toMatchObject({ path: `${c("p1")}/members/m3`, method: "DELETE" });
  });

  it("会话快捷键重新选中搜索词，退出时恢复草稿焦点，不接管弹窗和输入法快捷键", async () => {
    setup();
    render(<App />);
    const input = await openChannel();
    fireEvent.change(input, { target: { value: "未发送" } });
    input.focus();
    for (const modifiers of [{ isComposing: true }, { shiftKey: true }, { altKey: true }]) {
      expect(fireEvent.keyDown(input, { key: "f", ctrlKey: true, ...modifiers })).toBe(true);
    }
    expect(screen.queryByRole("searchbox", { name: "搜索历史" })).toBeNull();
    expect(fireEvent.keyDown(input, { key: "f", metaKey: true })).toBe(false);
    const search = screen.getByRole<HTMLInputElement>("searchbox", { name: "搜索历史" });
    fireEvent.change(search, { target: { value: "原消息" } });
    fireEvent.keyDown(search, { key: "f", ctrlKey: true });
    expect([search.selectionStart, search.selectionEnd]).toEqual([0, 3]);
    fireEvent.keyDown(search, { key: "Escape" });
    expect(screen.queryByRole("searchbox", { name: "搜索历史" })).toBeNull();
    expect(input).toHaveFocus();
    expect(input).toHaveValue("未发送");
    const roster = openMembers();
    expect(fireEvent.keyDown(roster.getByRole("button", { name: "添加 Bot" }), { key: "f", ctrlKey: true })).toBe(true);
    expect(screen.queryByRole("searchbox", { name: "搜索历史" })).toBeNull();
  });

  it("工作区设置保留会话搜索，返回时不抢焦点，退出搜索后回到消息草稿", async () => {
    setup();
    render(<App />);
    const draft = await openChannel();
    draft.focus();
    const search = openSearch();
    fireEvent.change(search, { target: { value: "核对" } });
    const settings = screen.getByRole("button", { name: "工作区设置" });
    fireEvent.click(settings);
    const page = screen.getByRole("region", { name: "工作区设置" });
    expect(search).not.toBeVisible();
    expect(fireEvent.keyDown(page, { key: "f", ctrlKey: true })).toBe(true);
    fireEvent.click(within(page).getByRole("button", { name: "返回工作区" }));
    expect(settings).toHaveFocus();
    expect(search).toBeVisible();
    expect(search).toHaveValue("核对");
    expect(fireEvent.keyDown(settings, { key: "f", ctrlKey: true })).toBe(true);
    draft.focus();
    fireEvent.keyDown(draft, { key: "f", ctrlKey: true });
    expect(search).toHaveFocus();
    fireEvent.keyDown(search, { key: "Escape" });
    expect(draft).toHaveFocus();
  });

  it("按需搜索本频道，支持实时模糊查询、跳转恢复与清除", async () => {
    const { options, reads } = setup();
    options.historyPaged = true;
    render(<App />);
    const draft = await openChannel();
    const nav = within(screen.getByRole("navigation", { name: "频道工具" }));
    expect(nav.getByRole("button", { name: /^频道成员/ })).toBeVisible();
    expect(screen.queryByRole("searchbox", { name: "搜索历史" })).toBeNull();
    draft.focus();
    fireEvent.keyDown(draft, { key: "f", ctrlKey: true });
    const input = screen.getByRole<HTMLInputElement>("searchbox", { name: "搜索历史" });
    expect(input).toHaveFocus();
    expect(screen.getByRole("button", { name: "最近消息" })).toBeVisible();
    fireEvent.change(input, { target: { value: "订单" } });
    expect(reads.some(path => path.includes("/history?"))).toBe(false);
    expect(screen.getAllByRole("searchbox")).toHaveLength(1);
    expect(nav.queryByRole("searchbox")).toBeNull();
    const nextPage = await screen.findByRole("button", { name: "下一页" });
    expect(input).toHaveFocus();
    const firstHistory = reads.find(path => path.includes("/history?"));
    expect(firstHistory).toBeDefined();
    const firstQuery = new URL(firstHistory!, "http://localhost");
    expect(firstQuery.searchParams.get("q")).toBe("订单");
    expect(firstQuery.searchParams.get("fuzzy")).toBe("1");
    fireEvent.click(nextPage);
    const hit = await screen.findByRole("button", { name: /第二组搜索结果/ });
    expect(input).toHaveValue("订单");
    expect(hit).toBeVisible();
    const results = screen.getByRole("region", { name: "搜索结果" });
    results.scrollTop = 180;
    fireEvent.scroll(results);
    act(() => { hit.focus(); });
    fireEvent.click(hit);
    expect(screen.queryByRole("region", { name: "搜索结果" })).toBeNull();
    expect(screen.queryByRole("searchbox", { name: "搜索历史" })).toBeNull();
    expect((await screen.findByText(message.content)).closest("article")).toHaveAttribute("data-located", "true");
    const reopened = openSearch();
    expect(reopened).toHaveValue("订单");
    const restored = await screen.findByRole("button", { name: /第二组搜索结果/ });
    expect(restored).toHaveAttribute("aria-current", "true");
    expect(screen.getByRole("region", { name: "搜索结果" }).scrollTop).toBe(180);
    expect(reads.filter(path => path.includes("before=older"))).toHaveLength(2);
    fireEvent.click(screen.getByRole("button", { name: "上一页" }));
    expect(await screen.findByText("第一组搜索结果")).toBeVisible();
    const clearButton = screen.getByRole("button", { name: "清除搜索" });
    act(() => { clearButton.focus(); });
    fireEvent.click(clearButton);
    expect(reopened).toHaveValue("");
    expect(reopened).toHaveFocus();
    expect(screen.queryByRole("button", { name: /第二组搜索结果/ })).toBeNull();
    fireEvent.change(reopened, { target: { value: "告警" } });
    fireEvent.submit(reopened.form!);
    expect(await screen.findByText("第一组搜索结果")).toBeVisible();
    fireEvent.change(reopened, { target: { value: "" } });
    expect(screen.queryByText("第一组搜索结果")).toBeNull();
    expect(reopened).toHaveFocus();
    expect(screen.getByRole("button", { name: "最近消息" })).toBeVisible();
  });

  it("草拟的新搜索词和已查询的词分别恢复，防抖期间切换面板或频道不抢占且不串用", async () => {
    const { reads, options } = setup();
    options.historyPaged = true;
    render(<App />);
    await openChannel();
    openSearch();
    const searchbox = () => screen.getByRole("searchbox", { name: "搜索历史" });
    async function leaveDuringDebounce(value: string, leave: () => void | Promise<unknown>) {
      const before = reads.filter(read => read.includes("/history?"));
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      try {
        fireEvent.change(searchbox(), { target: { value } });
        await act(async () => { await vi.advanceTimersByTimeAsync(199); });
        expect(searchbox()).toHaveValue(value);
        await leave();
        await act(async () => { await vi.advanceTimersByTimeAsync(260); });
        expect(reads.filter(read => read.includes("/history?"))).toEqual(before);
      } finally {
        vi.useRealTimers();
      }
    }
    fireEvent.change(searchbox(), { target: { value: "订单" } });
    fireEvent.submit(searchbox().closest("form")!);
    await screen.findByText("第一组搜索结果");
    await leaveDuringDebounce("文件名", () => {
      fireEvent.click(screen.getByRole("button", { name: "频道侧栏" }));
      fireEvent.click(screen.getByRole("button", { name: "详情" }));
    });
    expect(screen.queryByRole("region", { name: "搜索结果" })).toBeNull();
    expect(within(screen.getByRole("complementary", { name: "频道详情" })).getByRole("button", { name: "详情", pressed: true })).toBeVisible();
    openSearch();
    expect(searchbox()).toHaveValue("文件名");
    await screen.findByText("第一组搜索结果");
    expect(screen.getByRole("heading", { name: /告警.*订单/ })).toBeVisible();
    await openChannel("支付", "规划");
    expect(openSearch()).toHaveValue("");
    expect(screen.queryByText("第一组搜索结果")).toBeNull();
    await leaveDuringDebounce("跨频道词", async () => {
      const tree = within(screen.getByRole("navigation", { name: "项目与频道" }));
      await act(async () => { fireEvent.click(tree.getByRole("button", { name: "结算" })); });
      await act(async () => { fireEvent.click(within(tree.getByRole("region", { name: "结算" })).getByRole("button", { name: "告警" })); });
      expect(screen.getByRole("textbox", { name: "消息" })).toBeVisible();
    });
    expect(openSearch()).toHaveValue("");
    expect(screen.queryByRole("button", { name: /跳转到原消息/ })).toBeNull();
    await openChannel();
    expect(openSearch()).toHaveValue("文件名");
    await screen.findByText("第一组搜索结果");
    const searches = reads.filter(read => read.includes("/history?")).map(read => new URL(read, "http://localhost"));
    expect(searches.map(url => [url.pathname, url.searchParams.get("q"), url.searchParams.get("fuzzy")])).toEqual(Array(3).fill([`${c("p1")}/history`, "订单", "1"]));
  });

  it("频道搜索组字时保留焦点，确认后只提交一次并保留选区", async () => {
    const { reads, options } = setup();
    options.historyPaged = true;
    render(<App />);
    await openChannel();
    const input = openSearch();
    act(() => { input.focus(); });
    fireEvent.compositionStart(input);
    fireEvent.change(input, { target: { value: "ding" } });
    fireEvent.keyDown(input, { key: "Escape" });
    fireEvent.submit(input.form!);
    expect(input).toHaveFocus();
    expect(reads.some(path => path.includes("/history?"))).toBe(false);
    fireEvent.compositionEnd(input, { target: { value: "订单" } });
    input.setSelectionRange(1, 2);
    fireEvent.submit(input.form!);
    await screen.findByText("第一组搜索结果");
    expect(reads.filter(path => path.includes("/history?"))).toHaveLength(1);
    expect(new FormData(input.form!).get("q")).toBe("订单");
    expect(input).toHaveFocus();
    expect([input.selectionStart, input.selectionEnd]).toEqual([1, 2]);
  });

  it("未切换频道时，输入满 200 毫秒才按最新词搜索一次", async () => {
    const { reads, options } = setup();
    options.historyPaged = true;
    render(<App />);
    await openChannel();
    const input = openSearch();
    const searches = () => reads.filter(path => path.includes("/history?")).map(path => new URL(path, "http://localhost"));
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      fireEvent.change(input, { target: { value: "订" } });
      await act(async () => { await vi.advanceTimersByTimeAsync(199); });
      fireEvent.change(input, { target: { value: "订单" } });
      await act(async () => { await vi.advanceTimersByTimeAsync(199); });
      expect(searches()).toEqual([]);
      await act(async () => { await vi.advanceTimersByTimeAsync(1); });
      expect(screen.getByText("第一组搜索结果")).toBeVisible();
      await act(async () => { await vi.advanceTimersByTimeAsync(260); });
      expect(searches().map(url => [url.pathname, url.searchParams.get("q"), url.searchParams.get("fuzzy")])).toEqual([[`${c("p1")}/history`, "订单", "1"]]);
    } finally {
      vi.useRealTimers();
    }
  });

  it("正文、引用与回复预览共享可读的文件名、链接文本与代码", async () => {
    const { feed } = setup();
    const content = "**十二月订单.csv** [列名](https://example.test/columns) `price * count`";
    feed[0] = { ...message, content };
    feed.push({ ...message, id: "answer", sequence: 2, content: "已核对", quote_excerpt: content, reply_to_message_id: message.id });
    render(<App />);
    await openChannel();
    const [source, reply] = await screen.findAllByRole("article");
    const text = "十二月订单.csv 列名 price * count";
    expect(source).toHaveTextContent(text);
    expect(within(reply).getByRole("button", { name: text })).toHaveTextContent(text);
    fireEvent.click(within(source).getByRole("button", { name: "回复" }));
    expect(screen.getByRole("button", { name: "回复 林青 前端 " + text })).toBeVisible();
  });

  it("从本机目录新建项目，并逐页读取历史搜索结果", async () => {
    const { writes, reads, options } = setup();
    options.historyPaged = true;
    render(<App />);
    fireEvent.click(screen.getByRole("button", { name: "项目" }));
    fireEvent.click(screen.getByRole("button", { name: /打开(?:已有)?文件夹/ }));
    fireEvent.change(screen.getByRole("textbox", { name: "项目名称" }), { target: { value: "调查" } });
    const browse = screen.getByRole("button", { name: "浏览本机目录" });
    fireEvent.click(browse);
    const picker = screen.getByRole("dialog", { name: "选择本机目录" });
    expect(document.querySelectorAll("dialog[open]")).toHaveLength(1);
    expect(within(picker).getByRole("heading", { name: "选择本机目录" })).toBeVisible();
    fireEvent.click(await within(picker).findByRole("button", { name: "investigation" }));
    const select = within(picker).getByRole("button", { name: "选择当前目录" });
    await waitFor(() => expect(select).toBeEnabled());
    fireEvent.click(select);
    await waitFor(() => expect(picker).not.toBeVisible());
    expect(browse).toHaveFocus();
    expect(screen.getByRole("textbox", { name: "项目名称" })).toHaveValue("调查");
    expect(writes).toHaveLength(0);
    fireEvent.click(screen.getByRole("button", { name: "创建" }));
    expect(await screen.findByRole("button", { name: "调查" })).toBeVisible();
    expect(writes[0]).toMatchObject({ path: `${base}/projects`, body: { name: "调查", root_path: "/tmp/investigation" } });
    expect(writes[0].body).not.toHaveProperty("default_policy_tier");
    await openChannel();
    const search = openSearch();
    fireEvent.change(search, { target: { value: "测试" } });
    fireEvent.submit(search.closest("form")!);
    expect(await screen.findByText("第一组搜索结果")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "下一页" }));
    expect(await screen.findByText("第二组搜索结果")).toBeVisible();
    expect(reads.some(path => path.includes("before=older"))).toBe(true);
  });
});

it("待决作答后从已答回执回到频道中的同一条答复", async () => {
  const { reads } = setup();
  render(<App />);
  fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
  const first = (await within(screen.getByRole("dialog", { name: "收件箱" })).findAllByRole("article")).find(card => card.closest('[aria-label="支付"]'))!;
  fireEvent.click(within(first).getByRole("radio", { name: /只看工作日/ }));
  fireEvent.click(within(first).getByRole("button", { name: "确认答复" }));
  await waitFor(() => expect(within(screen.getByRole("dialog", { name: "收件箱" })).getAllByRole("article")).toHaveLength(1));
  const receipts = screen.queryByRole("tab", { name: "已答回执" });
  expect(receipts).not.toBeNull();
  fireEvent.click(receipts!);
  const receipt = await screen.findByText("答复已保存 只看工作日");
  expect(reads.some(path => path.includes("status=answered"))).toBe(true);
  fireEvent.click(within(receipt.closest("article")!).getByRole("button", { name: "查看原频道答复" }));
  await waitFor(() => expect(screen.getByText("只看工作日").closest("article")).toHaveAttribute("data-located", "true"));
});

it("待答列表先显示含同版待确认的总数，点选后再接续原题，收起重开不自动接管", async () => {
  const { items, writes } = setup();
  items.push({ ...decision("p1", "other"), subarea_id: "t1", question: { text: "按日期排序？" } });
  localStorage.setItem("aw:v1:writes", JSON.stringify([
    { path: base + "/me/decisions/d1/answer", method: "POST", key: "same", body: { version: 4, text: "待确认" } },
    { path: base + "/me/decisions/other/answer", method: "POST", key: "old", body: { version: 3, text: "旧版" } },
  ]));
  render(<App />);
  await openChannel();
  const toggle = screen.getByRole("button", { name: "频道侧栏" });
  await waitFor(() => expect(toggle).toHaveTextContent("可答 1"));
  fireEvent.click(toggle);
  const row = await screen.findByRole("button", { name: "待答问题" });
  expect(row).toHaveAccessibleDescription("共 2 项 可答 1 待确认 1");
  fireEvent.click(row);
  const panel = within(screen.getByRole("complementary", { name: "频道详情" }));
  expect(panel.getByRole("button", { name: "详情" })).toHaveAccessibleDescription("1 项可答");
  expect(panel.getByRole("button", { name: "核对原答复" })).toBeVisible();
  expect(panel.queryByRole("textbox", { name: "答复" })).toBeNull();
  fireEvent.click(panel.getByRole("button", { name: "按日期排序？" }));
  fireEvent.change(panel.getByRole("textbox", { name: "答复" }), { target: { value: "保留此稿" } });
  fireEvent.click(row);
  fireEvent.click(row);
  expect(panel.queryByRole("textbox", { name: "答复" })).toBeNull();
  expect(panel.getByText("未发送")).toBeVisible();
  fireEvent.click(panel.getByRole("button", { name: "按日期排序？" }));
  expect(panel.getByRole("textbox", { name: "答复" })).toHaveValue("保留此稿");
  expect(writes).toEqual([]);
});

it("同页收件箱与原频道对同一版决定共享选项和答复草稿", async () => {
  const { items, writes } = setup();
  items[0].question.options = [{ label: "方案甲" }, { label: "方案乙" }];
  render(<App />);
  await openChannel();
  fireEvent.click(screen.getByRole("button", { name: "频道侧栏" }));
  fireEvent.click(screen.getByRole("button", { name: "待答问题" }));
  const channel = within(screen.getByRole("complementary", { name: "频道详情" }));
  const title = await channel.findByRole("button", { name: items[0].question.text });
  expect(channel.queryByRole("button", { name: "确认答复" })).toBeNull();
  fireEvent.click(title);
  expect(channel.getByRole("article", { name: "支付 / 告警" })).toHaveTextContent("主频道");
  fireEvent.click(await channel.findByRole("radio", { name: /方案甲/ }));
  fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
  const inbox = within(screen.getByRole("dialog", { name: "收件箱" }));
  const card = within(await inbox.findByRole("article", { name: "支付 / 告警" }));
  expect(card.getByRole("radio", { name: /方案甲/ })).toBeChecked();
  fireEvent.click(card.getByRole("radio", { name: /方案乙/ }));
  fireEvent.change(card.getByRole("textbox", { name: "答复" }), { target: { value: "改选乙" } });
  await closeInbox();
  expect(channel.getByRole("radio", { name: /方案乙/ })).toBeChecked();
  expect(channel.getByRole("textbox", { name: "答复" })).toHaveValue("改选乙");
  fireEvent.click(channel.getByRole("button", { name: "确认答复" }));
  await waitFor(() => expect(writes[0]).toMatchObject({ body: { version: 4, option_index: 1, text: "改选乙" } }));
});

it("另一入口先答复后，过期答复被拒绝，即使原卡片已移除也能看到提示并查到回执", async () => {
  const { items } = setup();
  const current = items[0];
  const service = globalThis.fetch;
  vi.stubGlobal("fetch", async (path: string, init: RequestInit) => {
    if (path.endsWith("/decisions/d1/answer")) {
      Object.assign(current, { status: "answered", answer_text: "排除周末", answer_id: "answer-from-channel", answered_at: now });
      return Response.json({ error: { message: "决定已变化" } }, { status: 412 });
    }
    return service(path, init);
  });
  render(<App />);
  await openChannel();
  fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
  const inbox = within(screen.getByRole("dialog", { name: "收件箱" }));
  const original = await inbox.findByRole("article", { name: "支付 / 告警" });
  fireEvent.change(within(original).getByRole("textbox", { name: "答复" }), { target: { value: "包含周末" } });
  fireEvent.click(within(original).getByRole("button", { name: "确认答复" }));
  await waitFor(() => expect(original).not.toBeInTheDocument());
  expect(inbox.getByRole("alert")).toHaveTextContent("本次答复未生效");
  expect(inbox.getByRole("article", { name: "结算 / 告警" })).toBeVisible();
  fireEvent.click(inbox.getByRole("tab", { name: "已答回执" }));
  expect(await inbox.findByText("答复已保存 排除周末")).toBeVisible();
  await closeInbox();
  expect(screen.getByRole("alert")).toHaveTextContent("本次答复未生效");
  fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
  const reopened = within(screen.getByRole("dialog", { name: "收件箱" }));
  expect(reopened.getByRole("alert")).toHaveTextContent("本次答复未生效");
  fireEvent.click(reopened.getByRole("button", { name: "关闭答复提示" }));
  expect(reopened.queryByRole("alert")).toBeNull();
  await closeInbox();
  expect(screen.queryByRole("alert")).toBeNull();
});

it("业务决定的已答回执重新加载后仍显示所选方案和相同备注", async () => {
  const { items } = setup();
  const answers = [
    { origin: "支付 / 告警", label: "使用方案甲" },
    { origin: "结算 / 告警", label: "使用方案乙" },
  ];
  const question = { text: "这次使用哪套方案？", options: answers.map(({ label }) => ({ label })) };
  for (const item of items) item.question = question;
  const note = "周五前";
  const expected = answers.map(({ label }) => `答复已保存 ${label} ${note}`);

  async function readReceipts() {
    fireEvent.click(screen.getByRole("tab", { name: "已答回执" }));
    return Promise.all(answers.map(async ({ origin }) => {
      const card = within(await screen.findByRole("article", { name: origin }));
      return card.getByText(/^答复已保存/).textContent;
    }));
  }

  const { unmount } = render(<App />);
  fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
  for (const { origin, label } of answers) {
    const card = within(await screen.findByRole("article", { name: origin }));
    fireEvent.click(card.getByRole("radio", { name: label }));
    fireEvent.change(card.getByRole("textbox", { name: "答复" }), { target: { value: note } });
    fireEvent.click(card.getByRole("button", { name: "确认答复" }));
    await waitFor(() => expect(screen.queryByRole("article", { name: origin })).not.toBeInTheDocument());
  }
  expect.soft(await readReceipts()).toEqual(expected);

  unmount();
  render(<App />);
  fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
  expect(await readReceipts()).toEqual(expected);
});

it("服务端渲染待决卡片时只提供有效选项，并兼容没有选项状态的旧列表", () => {
  const original: Decision = {
    ...decision("p1", "server-rendered-question"),
    question: { text: "选择方案", options: [{ label: "方案甲" }, { label: "方案乙" }] },
  };
  const refreshed = { ...original, unavailable_option_indices: [0] };
  vi.stubGlobal("localStorage", undefined);
  try {
    const markup = (item: Decision) => renderToStaticMarkup(<DecisionCard decision={item} onAnswer={vi.fn()} />);
    const current = markup(refreshed);
    expect(current).not.toContain("方案甲");
    expect(current).toContain("方案乙");
    expect(markup(original)).toContain("方案甲");
  } finally {
    vi.unstubAllGlobals();
  }
});

it("已答回执按保存的业务选项区分同样的答复文字", async () => {
  const { items } = setup();
  const answered = {
    ...decision("p1", "saved"), status: "answered" as const, answered_at: now, answer_message_id: "internal-answer-id",
    task_id: "internal-task-id",
  };
  const options = [{ label: "仅工作日" }, { label: "包含周末" }];
  const answeredItems = options.map((option, index) => ({
    ...answered, id: `answer-${index}`, answer_option_index: index, answer_text: "同意",
    question: { text: option.label + "？", options },
  }));
  items.splice(0, items.length, ...answeredItems);
  render(<App />);
  fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
  fireEvent.click(screen.getByRole("tab", { name: "已答回执" }));
  const cards = await within(screen.getByRole("dialog", { name: "收件箱" })).findAllByRole("article");
  const summaries = ["仅工作日 同意", "包含周末 同意"];
  expect(cards).toHaveLength(summaries.length);
  for (const [i, summary] of summaries.entries()) {
    expect.soft(cards[i]).toHaveTextContent(`答复已保存 ${summary}`);
    expect.soft(cards[i]).not.toHaveTextContent(/internal-(task|answer)-id/);
  }
});

it("同前缀项目在单列项目树中完整显示名称，重排后仍可清晰区分", async () => {
  const { projects } = setup();
  projects[0].name = "北辰工作室";
  projects[1].name = "北辰创作室";
  const app = render(<App />);
  fireEvent.click(screen.getByRole("button", { name: "项目" }));
  for (const name of ["北辰工作室", "北辰创作室"]) {
    expect(await screen.findByRole("button", { name })).toHaveTextContent(name);
  }
  const trigger = screen.getByRole("button", { name: "管理项目 北辰工作室" });
  fireEvent.click(trigger);
  const dialog = await screen.findByRole("dialog", { name: "项目设置" });
  expect(dialog).toBeVisible();
  fireEvent.click(within(dialog).getByRole("button", { name: "关闭弹窗" }));
  expect(trigger).toHaveFocus();
  app.unmount();
  projects.reverse();
  render(<App />);
  fireEvent.click(screen.getByRole("button", { name: "项目" }));
  expect(await screen.findByRole("button", { name: "北辰工作室" })).toHaveTextContent("北辰工作室");
  expect(screen.getByRole("button", { name: "北辰创作室" })).toHaveTextContent("北辰创作室");
});

it.each([
  ["项目", base + "/projects", "暂无项目"],
  ["频道", p("p1") + "/channels", "此项目暂无频道"],
])("读取%s时先显示加载状态，完成后才显示空结果", async (label, path, empty) => {
  const { writes } = setup();
  const fallback = globalThis.fetch;
  let resolve!: (value: Response) => void;
  const pending = new Promise<Response>(done => { resolve = done; });
  vi.stubGlobal("fetch", (url: string, init?: RequestInit) => url.split("?")[0] === path ? pending : fallback(url, init));
  render(<App />);
  const chat = within(screen.getByRole("region", { name: "频道聊天" }));
  expect(await chat.findByText(`正在读取${label}…`)).toHaveAttribute("role", "status");
  expect(chat.queryByText(empty)).toBeNull();
  await act(async () => resolve(page([])));
  expect(chat.getByRole("status")).toHaveTextContent(empty);
  expect(chat.queryByRole("alert")).toBeNull();
  expect(writes).toHaveLength(0);
});

it("连接提示随事件流连接消失，归档频道仍显示名称和只读状态", async () => {
  const { writes } = setup();
  const fallback = globalThis.fetch;
  vi.stubGlobal("fetch", (url: string, init?: RequestInit) => url.split("?")[0] === p("p1") + "/channels"
    ? page([{ id: "c1", name: "归档记录", project_id: "p1", archived_at: now }]) : fallback(url, init));
  render(<App />);
  const tools = within(screen.getByRole("navigation", { name: "工作区工具" }));
  expect(tools.getByText("正在连接")).toHaveAttribute("role", "status");
  expect(await screen.findByRole("heading", { name: "归档记录" })).toBeVisible();
  expect(screen.getByText("已归档")).toBeVisible();
  expect(screen.getByText("此频道只读，恢复归档后可继续协作。")).toBeVisible();
  act(() => FakeSource.instances.at(-1)!.onopen?.());
  await waitFor(() => expect(tools.queryByText("正在连接")).toBeNull());
  expect(screen.queryByRole("textbox", { name: "消息" })).toBeNull();
  expect(writes).toHaveLength(0);
});

it("工作区名称和频道同时读取失败时各显示一次，分别重试不重置项目或发送内容", async () => {
  const { reads, writes } = setup();
  const fallback = globalThis.fetch;
  const failed = new Set<string>();
  vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
    const path = url.split("?")[0];
    if ((path === base + "/workspace" || path === base + "/projects/p1/channels") && !failed.has(path)) {
      failed.add(path);
      return Response.json({ error: { code: "unavailable", message: "暂时不可用" } }, { status: 503 });
    }
    return fallback(url, init);
  });
  render(<App />);
  const retry = await screen.findByRole("button", { name: "重新读取频道" });
  expect(screen.getAllByRole("alert")).toHaveLength(2);
  expect(screen.queryByText("此项目暂无频道")).toBeNull();
  const total = () => reads.filter(url => url.split("?")[0] === base + "/projects").length;
  const count = total();
  fireEvent.click(screen.getByRole("button", { name: "重新读取工作区名称" }));
  await screen.findByRole("heading", { name: "本机工作台" });
  expect(screen.getAllByRole("alert")).toHaveLength(1);
  expect(retry).toBeVisible();
  fireEvent.click(retry);
  await screen.findByText(message.content);
  expect(screen.queryByRole("alert")).toBeNull();
  expect(total()).toBe(count);
  expect(writes).toHaveLength(0);
});

it("频道读取失败时从单栏拉宽保留重试焦点，重读仅发往原项目", async () => {
  const { writes } = setup();
  const media = new EventTarget();
  let width = 390;
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: width < Number(query.match(/[0-9]+/)?.[0]) * 16,
    addEventListener: media.addEventListener.bind(media),
    removeEventListener: media.removeEventListener.bind(media),
  }));
  localStorage.setItem("aw:v1:selection", JSON.stringify({ projectId: "p1", channels: { p1: "c1" } }));
  const fallback = globalThis.fetch;
  const channels: string[] = [];
  vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
    const path = url.split("?")[0];
    if (path.endsWith("/channels")) {
      channels.push(path);
      if (channels.length === 1) {
        return Promise.resolve(Response.json({ error: { code: "unavailable", message: "暂时不可用" } }, { status: 503 }));
      }
    }
    return fallback(url, init);
  });
  try {
    render(<App />);
    const retry = await screen.findByRole("button", { name: "重新读取频道" });
    retry.focus();
    act(() => { width = 1440; media.dispatchEvent(new Event("change")); });
    expect(retry).toHaveFocus();
    fireEvent.click(retry);
    expect(await screen.findByText(message.content)).toBeVisible();
    expect(channels).toEqual([base + "/projects/p1/channels", base + "/projects/p1/channels"]);
    expect(writes).toHaveLength(0);
  } finally { vi.unstubAllGlobals(); }
});

it("窄屏隐藏项目树且打开频道详情面板时仍展示项目与频道错误并可独立重试", async () => {
  const { writes } = setup();
  const media = new EventTarget();
  let width = 1440;
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: width < Number(query.match(/[0-9]+/)?.[0]) * 16,
    addEventListener: media.addEventListener.bind(media),
    removeEventListener: media.removeEventListener.bind(media),
  }));
  const fallback = globalThis.fetch;
  let rejectProjects = false;
  let rejectChannels = false;
  let projectReads = 0;
  let channelReads = 0;
  vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
    const path = url.split("?")[0];
    if (path === base + "/projects") {
      projectReads += 1;
      if (rejectProjects) {
        return Promise.resolve(Response.json({ error: { code: "unavailable", message: "项目目录暂时不可用。" } }, { status: 503 }));
      }
    }
    if (path === base + "/projects/p1/channels") {
      channelReads += 1;
      if (rejectChannels) {
        return Promise.resolve(Response.json({ error: { code: "unavailable", message: "频道目录暂时不可用。" } }, { status: 503 }));
      }
    }
    return fallback(url, init);
  });
  try {
    const { container } = render(<App />);
    const input = await openChannel();
    await screen.findByText(message.content);
    fireEvent.change(input, { target: { value: "窄屏切换保留草稿" } });
    fireEvent.click(screen.getByRole("button", { name: "频道侧栏" }));
    const context = container.querySelector<HTMLElement>("#channel-context")!;
    await within(context).findByRole("button", { name: "新建任务" });

    rejectProjects = true;
    rejectChannels = true;
    const events = FakeSource.instances.at(-1)!;
    act(() => {
      events.send("project", "p-fail", { project_id: "p1" });
      events.send("channel", "c-fail", { project_id: "p1" });
    });
    await screen.findByRole("button", { name: "重新读取项目" });
    await screen.findByRole("button", { name: "重新读取频道" });
    expect(container.querySelectorAll(".tree-alerts")).toHaveLength(1);
    expect(container.querySelector("#project-list .tree-alerts")).not.toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "折叠侧栏" }));
    expect(container.querySelectorAll(".tree-alerts")).toHaveLength(1);
    expect(within(screen.getByRole("region", { name: "频道聊天" })).getAllByRole("alert")).toHaveLength(2);
    fireEvent.click(screen.getByRole("button", { name: "展开侧栏" }));
    expect(container.querySelector("#project-list .tree-alerts")).not.toBeNull();

    act(() => { width = 900; media.dispatchEvent(new Event("change")); });
    expect(container.querySelectorAll(".tree-alerts")).toHaveLength(1);
    expect(container.querySelector("#channel-chat .tree-alerts")).not.toBeNull();

    act(() => { width = 390; media.dispatchEvent(new Event("change")); });
    expect(container.querySelectorAll(".tree-alerts")).toHaveLength(1);
    const contextAlerts = container.querySelector<HTMLElement>("#channel-context .tree-alerts")!;
    expect(contextAlerts).not.toBeNull();
    expect(within(contextAlerts).getAllByRole("alert")).toHaveLength(2);
    expect(within(contextAlerts).getByRole("button", { name: "重新读取项目" })).toBeVisible();
    expect(within(contextAlerts).getByRole("button", { name: "重新读取频道" })).toBeVisible();

    rejectProjects = false;
    const beforeProjects = projectReads;
    fireEvent.click(within(contextAlerts).getByRole("button", { name: "重新读取项目" }));
    await waitFor(() => expect(within(contextAlerts).queryByRole("button", { name: "重新读取项目" })).toBeNull());
    expect(projectReads - beforeProjects).toBe(1);
    expect(within(contextAlerts).getAllByRole("alert")).toHaveLength(1);
    expect(within(contextAlerts).getByRole("button", { name: "重新读取频道" })).toBeVisible();

    rejectChannels = false;
    const beforeChannels = channelReads;
    fireEvent.click(within(contextAlerts).getByRole("button", { name: "重新读取频道" }));
    await waitFor(() => expect(container.querySelector(".tree-alerts")).toBeNull());
    expect(channelReads - beforeChannels).toBe(1);

    fireEvent.click(within(context).getByRole("button", { name: "返回聊天" }));
    expect(screen.getByRole("textbox", { name: "消息" })).toHaveValue("窄屏切换保留草稿");
    expect(writes).toHaveLength(0);
  } finally { vi.unstubAllGlobals(); }
});

it("按项目和频道标记待决及本地草稿，清空后及时移除", async () => {
  const { items } = setup();
  items.push({ ...decision("p1", "d3"), status: "withdrawn" }, decision("p1", "d4"));
  render(<App />);
  const input = await openChannel();
  const row = (name: string) => screen.getByRole("button", { name });
  await screen.findByText(message.content);
  expect(row("告警")).toHaveAccessibleDescription("2 项待决");
  expect(row("规划")).toHaveAccessibleName("规划");
  expect(row("规划")).not.toHaveAccessibleDescription();
  expect(row("规划")).not.toHaveAttribute("data-tip");
  fireEvent.change(input, { target: { value: "核对草稿" } });
  expect(row("告警")).toHaveAccessibleDescription("2 项待决，聊天草稿");
  fireEvent.click(row("规划"));
  expect(row("告警")).toHaveAccessibleDescription("2 项待决，聊天草稿");
  expect(row("规划")).toHaveAttribute("aria-current", "page");
  fireEvent.click(row("结算"));
  expect(within(screen.getByRole("region", { name: "结算" })).getByRole("button", { name: "告警" })).toHaveAccessibleDescription("1 项待决");
  fireEvent.click(row("结算"));
  const restored = await openChannel();
  expect(restored).toHaveValue("核对草稿");
  fireEvent.change(restored, { target: { value: "   " } });
  expect(row("告警")).toHaveAccessibleDescription("2 项待决");
  fireEvent.click(await screen.findByRole("button", { name: "回复" }));
  expect(row("告警")).toHaveAccessibleDescription("2 项待决，聊天草稿");
  fireEvent.click(row("取消引用"));
  expect(row("告警")).toHaveAccessibleDescription("2 项待决");
});

it("待答和待确认操作共用收件箱，本频道待决只展示当前范围", async () => {
  setup();
  localStorage.setItem("aw:v1:writes", JSON.stringify([{ method: "POST", path: c("p1") + "/messages", key: "unconfirmed", body: { content: "等待回执" } }]));
  render(<App />);
  await openChannel();
  const notifications = within(screen.getByRole("navigation", { name: "工作区通知" }));
  expect(notifications.getAllByRole("button", { name: "收件箱" })).toHaveLength(1);
  expect(notifications.getByRole("button", { name: "收件箱" })).toHaveAccessibleDescription(/待我处理 3 项/);
  expect(notifications.getByRole("status", { name: "待我处理：3" })).toHaveTextContent("待办 3");
  expect(screen.queryByRole("button", { name: "写入待确认" })).toBeNull();
  expect(screen.queryByRole("button", { name: /^工作区(收件箱)?$/ })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "频道侧栏" }));
  fireEvent.click(screen.getByRole("button", { name: "待答问题" }));
  const panel = within(screen.getByRole("complementary", { name: "频道详情" }));
  expect(await panel.findAllByRole("article")).toHaveLength(1);
  expect(panel.getByRole("article", { name: "支付 / 告警" })).toHaveTextContent("主频道");
  fireEvent.click(notifications.getByRole("button", { name: "收件箱" }));
  const box = within(screen.getByRole("dialog", { name: "收件箱" }));
  expect(await box.findByRole("heading", { name: "等待确认的操作" })).toBeVisible();
  expect(box.getByRole("button", { name: "查看结果" })).toBeVisible();
  expect(box.getAllByRole("article")).toHaveLength(3);
  expect(box.getByRole("tab", { name: "待我处理" })).toHaveAccessibleDescription("3 项");
  await closeInbox();
  expect(panel.getByRole("article", { name: "支付 / 告警" })).toHaveTextContent("主频道");
  screen.getByRole("button", { name: "收件箱" }).focus();
  fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
  await closeInbox();
  expect(screen.getByRole("button", { name: "收件箱" })).toHaveFocus();
});

it("暂存损坏与没有记录分开显示，重读不改变待答", async () => {
  setup();
  const key = "aw:v1:writes";
  const drafts = ["1", "2"].map(id => ({
    method: "POST", path: c("p1") + "/messages", key: id, body: { content: "等待回执" + id },
  }));
  localStorage.setItem(key, JSON.stringify(drafts));
  render(<App />);
  await openChannel();
  const entry = screen.getByRole("button", { name: "收件箱" });
  expect(entry).toHaveAccessibleDescription(/待我处理 4 项/);
  fireEvent.click(entry);
  const view = within(screen.getByRole("dialog", { name: "收件箱" }));
  expect(view.getAllByRole("button", { name: "查看结果" })).toHaveLength(2);
  const pendingTab = view.getByRole("tab", { name: "待我处理" });
  expect(pendingTab).toHaveAccessibleDescription("4 项");
  for (const invalid of ["?", JSON.stringify([drafts[0], drafts[0]])]) {
    localStorage.setItem(key, invalid);
    fireEvent(window, new StorageEvent("storage", { key }));
    expect(await view.findByText("无法读取本浏览器的暂存记录")).toBeVisible();
    expect(view.queryByRole("button", { name: "重试原请求" })).toBeNull();
    expect(entry).toHaveAccessibleDescription(/待办读取不完整/);
    expect(entry).toHaveTextContent("待办未知");
    expect(pendingTab).not.toHaveAttribute("aria-description");
  }
  localStorage.setItem(key, JSON.stringify(drafts));
  fireEvent.click(view.getByRole("button", { name: "重新读取" }));
  const journal = view.getByRole("group", { name: "本浏览器的暂存记录" });
  expect(journal).toHaveFocus();
  expect(within(journal).getAllByRole("article")).toHaveLength(2);
  expect(entry).toHaveAccessibleDescription(/待我处理 4 项/);
  expect(pendingTab).toHaveAccessibleDescription("4 项");
  localStorage.setItem(key, "[]");
  fireEvent(window, new StorageEvent("storage", { key }));
  expect(view.getByText("本浏览器暂无待确认的写入")).toBeVisible();
  await closeInbox();
  expect(screen.queryByRole("button", { name: "写入待确认" })).toBeNull();
  expect(entry).toHaveAccessibleDescription(/待我处理 2 项/);
});

it("同一待决按 ID 仅主动提醒一次，查看本频道只消除本频道提醒", async () => {
  const { items, reads } = setup();
  items.splice(0);
  render(<App />);
  await openChannel();
  await screen.findByText(message.content);
  const source = FakeSource.instances.at(-1)!;
  const refresh = async (id: string) => {
    const count = () => reads.filter(path => path.startsWith(base + "/me/pending-decisions?")).length;
    const before = count();
    act(() => source.send("decision", id, scope));
    await waitFor(() => expect(count()).toBeGreaterThan(before));
  };
  items.push(decision("p1", "new-1"), decision("p2", "new-2"));
  await refresh("created");
  const reminder = await screen.findByRole("region", { name: "待决提醒" });
  expect(within(reminder).getByRole("status")).toHaveTextContent("查看 2 项新待决");
  expect(within(reminder).getByRole("button", { name: "查看 2 项新待决" })).toBeVisible();
  expect(within(reminder).getByRole("button", { name: "关闭待决提醒" })).toHaveAccessibleDescription("只收起本批提醒，事项仍可在收件箱处理");
  expect(screen.getByRole("status", { name: "待我处理：2" })).toHaveAttribute("aria-live", "off");
  fireEvent.click(screen.getByRole("button", { name: "频道侧栏" }));
  fireEvent.click(screen.getByRole("button", { name: "待答问题" }));
  expect(await screen.findByText("查看 1 项新待决")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "关闭待决提醒" }));
  fireEvent.click(screen.getByRole("button", { name: "关闭详情" }));
  items[1].version++;
  await refresh("changed");
  expect(screen.queryByRole("region", { name: "待决提醒" })).toBeNull();
  expect(screen.getByRole("status", { name: "待我处理：2" })).toBeVisible();
});

it("首次加载已有待决只显示数量，重新打开时仅提醒新增事项", async () => {
  const { items } = setup();
  const { unmount } = await act(async () => render(<App />));
  expect(screen.getByRole("status", { name: "待我处理：2" })).toBeVisible();
  expect(screen.queryByRole("region", { name: "待决提醒" })).toBeNull();

  unmount();
  const incoming = { ...decision("p2", "d3"), question: { text: "是否扩大采样？" } };
  items.push(incoming);
  render(<App />);
  expect(await screen.findByText("查看 1 项新待决")).toBeVisible();
  expect(screen.getByRole("status", { name: "待我处理：3" })).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: /^查看 \d+ 项新待决$/ }));
  const title = await screen.findByRole("heading", { name: incoming.question.text });
  expect(title).toHaveFocus();
  expect(title.closest("article")).toHaveTextContent("本次提醒");
});

it("同批跨项目新待决使用一条全局提醒，撤回后立即清理", async () => {
  const { items, reads } = setup();
  const initial = items.splice(0);
  render(<App />);
  fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
  expect(await screen.findByText("暂无待决事项")).toBeVisible();
  await closeInbox();
  await openChannel();
  const source = FakeSource.instances.at(-1)!;
  items.push(...initial);
  act(() => {
    source.send("decision", "decision-a", { project_id: "p1", channel_id: "c1", entity_id: "d1" });
    source.send("decision", "decision-b", { project_id: "p2", channel_id: "c1", entity_id: "d2" });
  });
  await waitFor(() => {
    expect(screen.getByRole("status", { name: /待我处理/ })).toHaveTextContent("2");
    expect(screen.getAllByRole("button", { name: /^查看 \d+ 项新待决$/ })).toHaveLength(1);
    expect(screen.getByText("查看 2 项新待决")).toBeVisible();
  });
  items[0].status = "withdrawn";
  act(() => source.send("decision", "withdraw-a", { project_id: "p1", channel_id: "c1", entity_id: "d1" }));
  expect(await screen.findByText("查看 1 项新待决")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: /^查看 \d+ 项新待决$/ }));
  const remaining = (await screen.findByText("是否纳入周末样本？")).closest("article");
  expect(within(remaining!).getByRole("heading", { name: "是否纳入周末样本？" })).toHaveFocus();
  expect(remaining).toContainElement(document.activeElement as HTMLElement);
  expect(remaining).toHaveAccessibleName("结算 / 告警");
  expect(remaining?.closest(".inbox-project")).toHaveTextContent("结算");
  expect(screen.queryByRole("button", { name: /^查看 \d+ 项新待决$/ })).toBeNull();
  await closeInbox();
  const decisionReads = () => reads.filter(path => path.startsWith(`${base}/me/pending-decisions?`));
  const count = decisionReads().length;
  vi.useFakeTimers();
  try {
    await act(async () => {
      source.send("decision", "no-change", { project_id: "p2", channel_id: "c1", entity_id: "d2" });
      await vi.runOnlyPendingTimersAsync();
    });
  } finally { vi.useRealTimers(); }
  expect(decisionReads()).toHaveLength(count + 1);
  expect(screen.getByRole("status", { name: /待我处理/ })).toHaveTextContent("1");
  expect(screen.queryByRole("button", { name: /^查看 \d+ 项新待决$/ })).toBeNull();
});

it("手动折叠与断点切换相互独立，展开后保留草稿和详情", async () => {
  const media = new EventTarget();
  let width = 1440;
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: width < Number(query.match(/[0-9]+/)?.[0]) * 16,
    addEventListener: media.addEventListener.bind(media),
    removeEventListener: media.removeEventListener.bind(media),
  }));
  const resize = (next: number) => act(() => { width = next; media.dispatchEvent(new Event("change")); });
  try {
    const { writes } = setup();
    render(<App />);
    const input = await openChannel();
    fireEvent.change(input, { target: { value: "继续上次的讨论" } });
    fireEvent.click(screen.getByRole("button", { name: "频道侧栏" }));
    const list = screen.getByRole("complementary", { name: "项目列表" });
    const collapse = screen.getByRole("button", { name: "折叠侧栏" });
    fireEvent.click(collapse);
    expect(list).not.toBeVisible();
    expect(screen.getByRole("button", { name: "展开侧栏" })).toHaveFocus();
    resize(900);
    fireEvent.click(screen.getByRole("button", { name: "展开侧栏" }));
    expect(list).toHaveFocus();
    fireEvent.click(collapse);
    resize(1440);
    expect(list).not.toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "展开侧栏" }));
    expect(list).toBeVisible();
    expect(list).toHaveFocus();
    expect(screen.getByRole("region", { name: "任务" })).toBeVisible();
    expect(input).toHaveValue("继续上次的讨论");
    expect(writes).toHaveLength(0);
  } finally { vi.unstubAllGlobals(); }
});

it("窄屏空工作区允许收起侧栏并返回新建入口", async () => {
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: 390 < Number(query.match(/[0-9]+/)?.[0]) * 16,
    addEventListener: vi.fn(), removeEventListener: vi.fn(),
  }));
  try {
    setup();
    const fallback = globalThis.fetch;
    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => url.split("?")[0] === base + "/projects" ? page([]) : fallback(url, init));
    render(<App />);
    fireEvent.click(screen.getByRole("button", { name: "项目" }));
    const create = await screen.findByRole("button", { name: "创建空白项目" });
    fireEvent.click(screen.getByRole("button", { name: "折叠侧栏" }));
    expect(create).not.toBeVisible();
    expect(screen.getByText("暂无项目")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "展开侧栏" }));
    expect(create).toBeVisible();
  } finally { vi.unstubAllGlobals(); }
});

it("自动选中的频道在实际参与后缩窄回聊天，主动返回项目则保持列表", async () => {
  const media = new EventTarget();
  let width = 1440;
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: width < Number(query.match(/[0-9]+/)?.[0]) * 16,
    addEventListener: media.addEventListener.bind(media),
    removeEventListener: media.removeEventListener.bind(media),
  }));
  const resize = (next: number) => act(() => { width = next; media.dispatchEvent(new Event("change")); });
  try {
    const { writes } = setup();
    render(<App />);
    const input = await screen.findByRole("textbox", { name: "消息" });
    act(() => input.focus());
    fireEvent.change(input, { target: { value: "保留首条草稿" } });
    resize(390);
    expect(input).toBeVisible();
    expect(input).toHaveFocus();
    expect(input).toHaveValue("保留首条草稿");
    fireEvent.click(screen.getByRole("button", { name: "展开侧栏" }));
    resize(1440);
    resize(390);
    expect(screen.getByRole("complementary", { name: "项目列表" })).toBeVisible();
    expect(input).not.toBeVisible();
    resize(1440);
    fireEvent.click(await screen.findByText(message.content));
    resize(390);
    expect(input).toBeVisible();
    expect(input).toHaveValue("保留首条草稿");
    expect(writes).toHaveLength(0);
  } finally { vi.unstubAllGlobals(); }
});

it("频道搜索在宽度变化时，保留未提交的检索和聊天草稿", async () => {
  const media = new EventTarget();
  let width = 896;
  vi.stubGlobal("matchMedia", (query: string) => ({
    get matches() { return width < Number(query.match(/[0-9]+/)?.[0]) * 16; },
    addEventListener: media.addEventListener.bind(media),
    removeEventListener: media.removeEventListener.bind(media),
  }));
  try {
    const { writes } = setup();
    render(<App />);
    const draft = await openChannel();
    fireEvent.change(draft, { target: { value: "只保留草稿" } });
    const nav = within(screen.getByRole("navigation", { name: "频道工具" }));
    const search = openSearch();
    fireEvent.change(search, { target: { value: "待查清单" } });
    act(() => { width = 895; media.dispatchEvent(new Event("change")); });
    expect(nav.queryByRole("searchbox")).toBeNull();
    expect(nav.getByRole("button", { name: "搜索历史" })).toBeVisible();
    act(() => { width = 896; media.dispatchEvent(new Event("change")); });
    expect(search).toHaveValue("待查清单");
    expect(screen.getAllByRole("searchbox", { name: "搜索历史" })).toHaveLength(1);
    expect(draft).toHaveValue("只保留草稿");
    expect(writes).toHaveLength(0);
  } finally { vi.unstubAllGlobals(); }
});

it("频道标题为纯展示不含点击资料弹层，单栏侧栏可切换项目资料并返回聊天", async () => {
  const media = new EventTarget();
  let width = 1440;
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: width < Number(query.match(/[0-9]+/)?.[0]) * 16,
    addEventListener: media.addEventListener.bind(media),
    removeEventListener: media.removeEventListener.bind(media),
  }));
  try {
    const { writes } = setup();
    render(<App Operations={({ navigation, section, closeLabel, onClose }) => <div>
      {navigation}
      <span>资料面板 {section}</span>
      <button type="button" onClick={onClose}>{closeLabel}</button>
    </div>} />);
    const input = await openChannel();
    fireEvent.change(input, { target: { value: "跨栏草稿" } });
    const heading = screen.getByRole("heading", { name: "告警", level: 2 });
    expect(heading).toHaveClass("channel-name");
    expect(heading.querySelector("svg")).toBeNull();
    expect(within(heading).queryByRole("button")).toBeNull();
    expect(screen.queryByRole("button", { name: /查看频道资料/ })).toBeNull();
    fireEvent.click(heading);
    expect(screen.queryByRole("dialog", { name: "频道资料" })).toBeNull();
    const shellCss = readFileSync(resolve(import.meta.dirname, "shell/shell.css"), "utf8");
    expect(shellCss).not.toContain(".channel-name:hover");
    expect(shellCss).not.toContain(".channel-info");
    act(() => { width = 390; media.dispatchEvent(new Event("change")); });
    const tools = within(screen.getByRole("navigation", { name: "频道工具" }));
    expect(tools.queryByRole("button", { name: "项目资料" })).toBeNull();
    expect(tools.getByRole("button", { name: "搜索历史" })).toBeVisible();
    expect(tools.getByRole("button", { name: "子区" })).toBeVisible();
    act(() => { width = 360; media.dispatchEvent(new Event("change")); });
    const sidebarTrigger = tools.getByRole("button", { name: "频道侧栏" });
    expect(sidebarTrigger).toBeVisible();
    Object.defineProperty(sidebarTrigger, "getClientRects", { value: () => [new DOMRect(0, 0, 32, 34)] });
    fireEvent.click(sidebarTrigger);
    expect(tools.queryByRole("button", { name: "频道侧栏" })).toBeNull();
    const tabs = within(screen.getByRole("navigation", { name: "频道侧栏" }));
    expect(tabs.getByRole("button", { name: "成员" })).toBeVisible();
    expect(tabs.getByRole("button", { name: "资料库" })).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "更多频道操作" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "终端" }));
    expect(screen.getByText("资料面板 terminal")).toBeVisible();
    fireEvent.click(within(screen.getByRole("navigation", { name: "频道侧栏" })).getByRole("button", { name: "资料库" }));
    expect(screen.getByText("资料面板 experiences")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "返回聊天" }));
    expect(tools.getByRole("button", { name: "频道侧栏" })).toHaveFocus();
    expect(input).toHaveValue("跨栏草稿");
    expect(writes).toHaveLength(0);
  } finally {
    vi.unstubAllGlobals();
  }
});

it("频道保留默认接话人，不再提供目录授权或审批策略", async () => {
  const { reads } = setup();
  render(<App />);
  await openChannel();
  const tools = within(screen.getByRole("navigation", { name: "频道工具" }));
  expect(tools.queryByLabelText("更多")).toBeNull();
  expect(tools.queryByRole("region", { name: "项目资料" })).toBeNull();
  expect(screen.queryByRole("button", { name: /策略|目录授权|终端/ })).toBeNull();
  const members = tools.getByRole("button", { name: /^频道成员/ });
  expect(members.compareDocumentPosition(tools.getByRole("button", { name: "子区" })) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  const inboxButton = screen.getByRole("button", { name: "收件箱" });
  expect(inboxButton).not.toHaveAttribute("data-tip");
  expect(inboxButton).not.toHaveAttribute("title");
  expect(inboxButton).toHaveTextContent("收件箱");
  const sidebar = within(screen.getByRole("complementary", { name: "项目列表" }));
  expect(sidebar.queryByRole("region", { name: "项目资料" })).toBeNull();
  expect(sidebar.queryByText("本地用户")).toBeNull();
  expect(sidebar.queryByText("在线")).toBeNull();
  fireEvent.click(tools.getByRole("button", { name: "频道侧栏" }));
  const rightTabs = within(screen.getByRole("navigation", { name: "频道侧栏" }));
  for (const label of ["详情", "资料库", "成员"]) {
    const tool = rightTabs.getByRole("button", { name: label });
    expect(tool).not.toHaveAttribute("data-tip");
    expect(tool).toHaveTextContent(label);
  }
  fireEvent.click(screen.getByRole("button", { name: "关闭详情" }));
  fireEvent.click(screen.getByRole("button", { name: "管理频道 告警" }));
  await waitFor(() => expect(screen.getByLabelText("默认接话人")).toBeEnabled());
  expect(reads.filter(path => path.includes("/workspace-grants"))).toEqual([]);
  expect(screen.queryByText(/目录授权|越级授权预览|工作区访问|只读调查/)).toBeNull();
});

it("同版答复与待决只算一项，旧版写入和新的决定分别计入收件箱", async () => {
  setup();
  localStorage.setItem("aw:v1:writes", JSON.stringify(["d1", "d2"].map((id, i) => ({
    method: "POST", path: base + "/me/decisions/" + id + "/answer", key: id, body: { version: 4 - i, option_index: 0 },
  }))));
  render(<App />);
  await openChannel();
  expect(await screen.findByRole("status", { name: "待我处理：3" })).toBeVisible();
  expect(screen.queryByRole("button", { name: "写入待确认" })).toBeNull();
  expect(JSON.parse(localStorage.getItem("aw:v1:writes") ?? "[]")).toHaveLength(2);
  expect(screen.getByRole("button", { name: "频道侧栏" })).not.toHaveTextContent("1");
  expect(screen.queryByRole("button", { name: /查看待决事项/ })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
  const cards = await within(screen.getByRole("dialog", { name: "收件箱" })).findAllByRole("article");
  expect(within(cards.find(c => c.closest('[aria-label="支付"]'))!).getByRole("button", { name: "重试原答复" })).toBeEnabled();
  const current = within(cards.find(c => c.closest('[aria-label="结算"]'))!);
  expect(current.queryByRole("button", { name: "重试原答复" })).toBeNull();
  const title = current.getByRole("button", { name: "是否纳入周末样本？" });
  expect(title).toHaveAccessibleDescription("展开并在收件箱作答");
  expect(current.queryByRole("button", { name: "作答" })).toBeNull();
  fireEvent.click(title);
  expect(current.getByRole("button", { name: "确认答复" })).toBeVisible();
  expect(within(cards.find(c => c.closest('[aria-label="支付"]'))!).getByRole("button", { name: "核对原答复" })).toBeEnabled();
});

it("频道消息的完整时间只在操作菜单显示，按 Escape 收起后焦点回到菜单入口", async () => {
  const { feed } = setup();
  feed[0] = { ...message, created_at: "2026-12-02T10:14:25" };
  render(<App />);
  await openChannel();
  const row = (await screen.findByText(message.content)).closest("article")!;
  expect(row.querySelector("time")).toBeNull();
  const trigger = within(row).getByRole("button", { name: "消息操作" });
  trigger.focus();
  fireEvent.click(trigger);
  const menu = screen.getByRole("menu", { name: "消息操作" });
  expect(within(menu).getByText("发送于 2026/12/2 10:14:25")).toBeVisible();
  fireEvent.keyDown(menu, { key: "Escape" });
  expect(screen.queryByRole("menu", { name: "消息操作" })).toBeNull();
  expect(trigger).toHaveFocus();
});

it("切换设置页和退出时保留侧栏入口、Bot 选项、任务详情和消息草稿", async () => {
  const { writes } = setup();
  render(<App />);
  const input = await screen.findByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "核对草稿" } });
  fireEvent.click(screen.getByRole("button", { name: "频道侧栏" }));
  fireEvent.click(await screen.findByRole("button", { name: "修复旧版 CSV 导出列顺序 进行中" }));
  const detail = await screen.findByRole("region", { name: "任务详情" });
  const bots = screen.getByRole("button", { name: "Bot" });
  fireEvent.click(bots);
  const shortcuts = within(screen.getByRole("navigation", { name: "工作区通知" }));
  const create = shortcuts.getByRole("button", { name: /^新建/ });
  const inbox = shortcuts.getByRole("button", { name: "收件箱" });
  const settings = screen.getByRole("button", { name: "工作区设置" });
  fireEvent.click(settings);
  fireEvent.click(screen.getByRole("button", { name: "通用" }));
  for (const item of [create, inbox, detail]) {
    expect(item).toBeInTheDocument();
    expect(item).not.toBeVisible();
  }
  fireEvent.keyDown(screen.getByRole("region", { name: "工作区设置" }), { key: "Escape" });
  expect(settings).toHaveFocus();
  expect(bots).toHaveAttribute("aria-pressed", "true");
  expect(input).toHaveValue("核对草稿");
  for (const item of [create, inbox, detail]) expect(item).toBeVisible();
  expect(writes).toEqual([expect.objectContaining({ method: "POST", path: base + "/me/browser-device", body: { action: "status" } })]);
});

it("抽屉打开设置后按返回仍显示原抽屉及详情", async () => {
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: 900 < Number(query.match(/[0-9]+/)?.[0]) * 16,
    addEventListener: vi.fn(), removeEventListener: vi.fn(),
  }));
  try {
    setup();
    render(<App />);
    await openChannel();
    fireEvent.click(screen.getByRole("button", { name: "频道侧栏" }));
    fireEvent.click(screen.getByRole("button", { name: "详情" }));
    fireEvent.click(screen.getByRole("button", { name: "展开侧栏" }));
    const settings = screen.getByRole("button", { name: "工作区设置" });
    fireEvent.click(settings);
    fireEvent.click(screen.getByRole("button", { name: "返回工作区" }));
    expect(settings).toHaveFocus();
    fireEvent.keyDown(settings, { key: "Escape" });
    expect(settings).not.toBeVisible();
    expect(screen.getByRole("button", { name: "详情", pressed: true })).toBeVisible();
  } finally { vi.unstubAllGlobals(); }
});

it("从详情抽屉新建 Bot 时能折叠再展开侧栏，返回列表后可继续查看详情", async () => {
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: 900 < Number(query.match(/[0-9]+/)?.[0]) * 16,
    addEventListener: vi.fn(), removeEventListener: vi.fn(),
  }));
  try {
    setup();
    render(<App />);
    await openChannel();
    const click = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
    click("频道侧栏");
    click("详情");
    click("展开侧栏");
    click("返回会话");
    click("Bot");
    click("新建 Bot");
    click("折叠侧栏");
    click("展开侧栏");
    expect(screen.getByRole("heading", { name: "新建 Bot" })).toBeVisible();
    click("返回 Bot 列表");
    expect(screen.getByRole("button", { name: "Bot", pressed: true })).toBeVisible();
    click("折叠侧栏");
    expect(screen.getByRole("button", { name: "详情", pressed: true })).toBeVisible();
  } finally { vi.unstubAllGlobals(); }
});

it("浏览器在设置页间后退再回首页时仍保留 Bot 列表和当前详情", async () => {
  setup();
  render(<App />);
  await screen.findByRole("textbox", { name: "消息" });
  fireEvent.click(screen.getByRole("button", { name: "Bot" }));
  fireEvent.click(screen.getByRole("button", { name: "频道侧栏" }));
  fireEvent.click(await screen.findByRole("button", { name: "修复旧版 CSV 导出列顺序 进行中" }));
  const detail = await screen.findByRole("region", { name: "任务详情" });
  fireEvent.click(screen.getByRole("button", { name: "工作区设置" }));
  fireEvent.click(screen.getByRole("button", { name: "通用" }));
  history.back();
  await screen.findByRole("region", { name: "模型与账号" });
  history.back();
  await screen.findByRole("button", { name: "Bot", pressed: true });
  expect(detail).toBeVisible();
});

it("通过链接直达设置时聚焦正文，可直接按 Escape 返回工作区", async () => {
  setup();
  history.replaceState(null, "", "/#aw?page=providers");
  render(<App />);
  const settings = await screen.findByRole("region", { name: "工作区设置" });
  expect(within(settings).getByRole("region", { name: "模型与账号" })).toHaveFocus();
  fireEvent.keyDown(document.activeElement!, { key: "Escape" });
  expect(settings).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "工作区设置" })).toHaveFocus();
});

it("窄屏设置导航收起后焦点回到入口，点击返回工作区退出设置", async () => {
  const media = new EventTarget();
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: 390 < Number(query.match(/[0-9]+/)?.[0]) * 16,
    addEventListener: media.addEventListener.bind(media),
    removeEventListener: media.removeEventListener.bind(media),
  }));
  try {
    setup();
    render(<App />);
    const entry = await screen.findByRole("button", { name: "工作区设置" });
    fireEvent.click(entry);
    const region = screen.getByRole("region", { name: "工作区设置" });
    const settings = within(region);
    const toggle = settings.getByRole("button", { name: "模型与账号", expanded: false });
    fireEvent.click(toggle);
    const navigation = settings.getByRole("navigation", { name: "工作区导航" });
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    expect(toggle).toHaveAttribute("aria-controls", navigation.id);
    expect(within(navigation).getByRole("button", { name: "模型与账号" })).toHaveFocus();
    fireEvent.keyDown(region, { key: "Escape" });
    expect(navigation).not.toBeVisible();
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(toggle).toHaveFocus();
    fireEvent.click(settings.getByRole("button", { name: "返回工作区" }));
    expect(region).not.toBeInTheDocument();
    expect(entry).toBeVisible();
    expect(entry).toHaveFocus();
  } finally { vi.unstubAllGlobals(); }
});

it("无待确认写入时隐藏设置中的写入待确认入口，工作区仅一个返回操作并归还焦点", async () => {
  setup();
  render(<App />);
  await openChannel();
  expect(screen.queryByRole("button", { name: "写入待确认" })).toBeNull();
  const utility = within(screen.getByRole("navigation", { name: "工作区工具" }));
  const settings = utility.getByRole("button", { name: "工作区设置" });
  expect(settings).toHaveTextContent(/^$/);
  expect(settings).toHaveAttribute("data-tip", "设置");
  for (const name of ["工作区用量", "Agent 运行日志", "预设模板"]) {
    expect(utility.queryByRole("button", { name })).toBeNull();
  }
  fireEvent.click(settings);
  const modal = screen.getByRole("region", { name: "工作区设置" });
  expect(within(modal).getByRole("navigation", { name: "工作区导航" })).toBeVisible();
  const skip = within(modal).getByRole("link", { name: "跳到当前内容" });
  expect(skip).toHaveAttribute("href", "#workspace-page");
  skip.focus();
  fireEvent.click(skip);
  expect(modal.querySelector("#workspace-page")).toHaveFocus();
  expect(screen.queryByRole("button", { name: "写入待确认" })).toBeNull();
  expect(await screen.findByRole("heading", { name: "模型与账号" })).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "关闭服务商" })).toBeNull();
  expect(within(modal).getByRole("button", { name: "返回工作区" })).toBeVisible();
  expect(within(modal).queryByRole("button", { name: "账号与额度" })).toBeNull();
  const navigation = within(within(modal).getByRole("navigation", { name: "工作区导航" }));
  expect(navigation.queryByRole("searchbox")).toBeNull();
  expect(navigation.queryByRole("heading")).toBeNull();
  fireEvent.keyDown(modal, { key: "Escape", isComposing: true });
  fireEvent.keyDown(modal, { key: "Escape", keyCode: 229 });
  expect(modal).toBeInTheDocument();
  fireEvent.click(navigation.getByRole("button", { name: "技能" }));
  expect(modal.querySelector(":scope > header strong")).toHaveTextContent("技能");
  expect(screen.getByRole("button", { name: "技能" })).toHaveAttribute("aria-current", "page");
  fireEvent.keyDown(modal, { key: "Escape" });
  expect(modal).not.toBeInTheDocument();
  expect(settings).toHaveFocus();
  expect(screen.queryByRole("region", { name: "项目资料" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "频道侧栏" }));
  const rightTabs = within(screen.getByRole("navigation", { name: "频道侧栏" }));
  expect(rightTabs.getByRole("button", { name: "详情", pressed: true })).toBeVisible();
  expect(rightTabs.getByRole("button", { name: "资料库" })).toBeVisible();
  expect(rightTabs.getByRole("button", { name: "成员" })).toBeVisible();
  expect(await screen.findByRole("region", { name: "任务列表" })).toBeVisible();
  expect(screen.queryByRole("button", { name: "查看频道成果" })).toBeNull();
});

it("打开和关闭右侧详情面板时同步保持聊天底部或阅读锚点，无需等待缩放观察且不闪烁滚动条", async () => {
  setup();
  const { container } = render(<App />);
  await openChannel();
  const row = (await screen.findByText(message.content)).closest("article")!;
  const history = screen.getByRole("region", { name: "消息时间线" });
  const shell = container.querySelector(".ws-shell")!;
  const narrow = () => shell.hasAttribute("data-context");
  const width = () => narrow() ? 520 : 880;
  const content = () => narrow() ? 1360 : 920;
  const rowY = () => narrow() ? 460 : 280;
  const height = 240;
  let top = 680;
  Object.defineProperties(history, {
    clientWidth: { get: width },
    clientHeight: { get: () => height },
    scrollHeight: { get: content },
    scrollTop: { get: () => top, set: value => { top = Math.max(0, Math.min(value, content() - height)); } },
  });
  history.getBoundingClientRect = () => new DOMRect(0, 80, width(), height);
  row.getBoundingClientRect = () => new DOMRect(0, 80 + rowY() - top, width(), 120);

  fireEvent.click(screen.getByRole("button", { name: "频道侧栏" }));
  expect(history.scrollTop).toBe(1120);
  fireEvent.scroll(history);
  expect(history).not.toHaveAttribute("data-scrolling");

  fireEvent.click(screen.getByRole("button", { name: "关闭详情" }));
  expect(history.scrollTop).toBe(680);
  fireEvent.scroll(history);
  expect(history).not.toHaveAttribute("data-scrolling");

  vi.useFakeTimers();
  try {
    history.scrollTop = 310;
    fireEvent.scroll(history);
    expect(row.getBoundingClientRect().top - history.getBoundingClientRect().top).toBe(-30);
    act(() => { vi.advanceTimersByTime(900); });
    expect(history).not.toHaveAttribute("data-scrolling");

    fireEvent.click(screen.getByRole("button", { name: "频道侧栏" }));
    fireEvent.click(screen.getByRole("button", { name: "详情" }));
    expect(history.scrollTop).toBe(490);
    expect(row.getBoundingClientRect().top - history.getBoundingClientRect().top).toBe(-30);
    fireEvent.scroll(history);
    expect(history).not.toHaveAttribute("data-scrolling");

    fireEvent.click(screen.getByRole("button", { name: "关闭详情" }));
    expect(history.scrollTop).toBe(310);
    expect(row.getBoundingClientRect().top - history.getBoundingClientRect().top).toBe(-30);
    fireEvent.scroll(history);
    expect(history).not.toHaveAttribute("data-scrolling");
  } finally {
    vi.useRealTimers();
  }
});

it("支持子区右侧分栏浏览、偏好持久化、与任务和成员并排与窄屏回退整页", async () => {
  const media = new EventTarget();
  let width = 1440;
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: width < Number(query.match(/[0-9]+/)?.[0]) * 16,
    addEventListener: media.addEventListener.bind(media),
    removeEventListener: media.removeEventListener.bind(media),
  }));
  const resize = (next: number) => act(() => {
    width = next;
    media.dispatchEvent(new Event("change"));
  });
  try {
    const { feed } = setup();
    feed.push({ ...message, id: "m-sub", sequence: 2, task_id: "t1", subarea_id: "t1", content: "子区里的独立回复" });
    localStorage.setItem("aw:v1:subarea-view", JSON.stringify("invalid"));
    const { container } = render(<App Operations={({ section, onClose, navigation }) => <div data-ops={section}>
      {navigation}
      <span>任务面板 {section}</span>
      {onClose && <button type="button" onClick={onClose}>关闭详情</button>}
    </div>} />);
    await openChannel();
    const shell = container.querySelector(".ws-shell")!;
    expect(shell).not.toHaveAttribute("data-subarea-split");

    fireEvent.click(screen.getByRole("button", { name: "子区" }));
    const dialog = within(screen.getByRole("dialog", { name: "子区" }));
    const viewSwitch = dialog.getByRole("button", { name: /右侧分栏/ });
    expect(viewSwitch).toHaveAttribute("aria-pressed", "false");
    fireEvent.click(viewSwitch);
    expect(localStorage.getItem("aw:v1:subarea-view")).toBe(JSON.stringify("split"));
    expect(viewSwitch).toHaveAttribute("aria-pressed", "true");
    fireEvent.click(await dialog.findByRole("button", { name: /修复旧版 CSV 导出列顺序.*进行中/ }));

    const splitPane = await screen.findByRole("complementary", { name: "子区 修复旧版 CSV 导出列顺序" });
    expect(shell).toHaveAttribute("data-subarea-split", "true");
    expect(shell).toHaveAttribute("data-layout", "full");
    expect(within(container.querySelector("#channel-chat")!).getByText(message.content)).toBeVisible();
    expect(await within(splitPane).findByText("子区里的独立回复")).toBeVisible();
    expect(screen.queryByRole("region", { name: "当前子区" })).toBeNull();

    resize(900);
    expect(shell).toHaveAttribute("data-layout", "split");
    expect(shell).toHaveAttribute("data-subarea-split", "true");

    const draft = within(splitPane).getByRole("textbox", { name: "消息" });
    fireEvent.change(draft, { target: { value: "子区草稿" } });
    const tools = within(screen.getByRole("navigation", { name: "频道工具" }));
    fireEvent.click(tools.getByRole("button", { name: "频道侧栏" }));
    expect(shell).toHaveAttribute("data-context", "tasks");
    expect(splitPane).toBeVisible();
    resize(1280);
    expect(shell).toHaveAttribute("data-layout", "split");
    const route = location.href;
    fireEvent.click(screen.getByRole("button", { name: "展开侧栏" }));
    expect(screen.getByRole("complementary", { name: "项目列表" })).toHaveFocus();
    fireEvent.click(screen.getByRole("button", { name: "折叠侧栏" }));
    expect(screen.getByRole("button", { name: "展开侧栏" })).toHaveFocus();
    expect(location.href).toBe(route);
    expect(splitPane).toBeVisible();
    expect(draft).toHaveValue("子区草稿");
    expect(shell).toHaveAttribute("data-context", "tasks");
    fireEvent.click(screen.getByRole("button", { name: "成员" }));
    expect(shell).toHaveAttribute("data-context", "members");
    expect(draft).toHaveValue("子区草稿");
    expect(tools.queryByRole("button", { name: "频道侧栏" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "关闭详情" }));
    expect(shell).not.toHaveAttribute("data-context");
    expect(tools.getByRole("button", { name: "频道侧栏" })).toBeVisible();
    expect(splitPane).toBeVisible();

    resize(1440);
    fireEvent.click(within(splitPane).getByRole("button", { name: "更多子区操作" }));
    fireEvent.click(within(screen.getByRole("menu", { name: "子区操作" })).getByRole("menuitem", { name: "查看任务详情" }));
    expect(await screen.findByText("任务面板 tasks")).toBeVisible();
    expect(splitPane).toBeVisible();
    expect(draft).toHaveValue("子区草稿");
    expect(within(container.querySelector("#channel-chat")!).getByText(message.content)).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "关闭详情" }));
    expect(await screen.findByRole("complementary", { name: "子区 修复旧版 CSV 导出列顺序" })).toBeVisible();
    expect(shell).toHaveAttribute("data-subarea-split", "true");

    resize(500);
    expect(shell).toHaveAttribute("data-layout", "single");
    expect(shell).not.toHaveAttribute("data-subarea-split");
    expect(await screen.findByRole("region", { name: "当前子区" })).toBeVisible();
    expect(localStorage.getItem("aw:v1:subarea-view")).toBe(JSON.stringify("split"));

    resize(1440);
    const restored = await screen.findByRole("complementary", { name: "子区 修复旧版 CSV 导出列顺序" });
    fireEvent.click(within(restored).getByRole("button", { name: "切换为整页浏览" }));
    expect(localStorage.getItem("aw:v1:subarea-view")).toBe(JSON.stringify("full"));
    expect(shell).not.toHaveAttribute("data-subarea-split");
    const bar = await screen.findByRole("region", { name: "当前子区" });
    fireEvent.click(within(bar).getByRole("button", { name: "切换为右侧分栏" }));
    const reopened = await screen.findByRole("complementary", { name: "子区 修复旧版 CSV 导出列顺序" });
    expect(localStorage.getItem("aw:v1:subarea-view")).toBe(JSON.stringify("split"));
    fireEvent.click(within(reopened).getByRole("button", { name: "关闭子区" }));
    expect(screen.queryByRole("complementary", { name: /子区/ })).toBeNull();
    expect(shell).not.toHaveAttribute("data-subarea-split");
  } finally {
    vi.stubGlobal("matchMedia", undefined);
  }
});

it("待你处理同时保留任务入口和独立问题，不重复显示等待你分组", async () => {
  const { options } = setup();
  options.taskStatus = "waiting_answer";
  render(<App />);
  await openChannel();
  fireEvent.click(screen.getByRole("button", { name: "频道侧栏" }));
  const list = within(screen.getByRole("region", { name: "任务列表" }));
  const group = within(list.getByRole("region", { name: "待你处理" }));
  const row = await group.findByRole("button", { name: /修复旧版 CSV.*等待你/ });
  expect(list.queryByText("等待你")).toBeNull();
  expect(row).toHaveTextContent("需答");
  fireEvent.click(group.getByRole("button", { name: "待答问题" }));
  expect(await group.findByRole("article", { name: "支付 / 告警" })).toHaveTextContent("主频道");
  expect(group.queryByRole("textbox", { name: "答复" })).toBeNull();
  fireEvent.click(group.getByRole("button", { name: "是否纳入周末样本？" }));
  expect(group.getByRole("textbox", { name: "答复" })).toBeVisible();
  fireEvent.click(row);
  expect(await screen.findByRole("region", { name: "任务详情" })).toBeVisible();
});

it("在聊天内联变更中点击具体文件时打开右侧项目变更并展开该文件预览", async () => {
  const { feed } = setup();
  const memberMsg = {
    ...scope,
    id: "m-change",
    sequence: 2,
    source_kind: "member" as const,
    sender_id: "u1",
    content: "已更新计费逻辑。",
    created_at: "2026-12-01T00:01:00Z",
  };
  feed.push(memberMsg);
  const origFetch = globalThis.fetch;
  vi.stubGlobal("fetch", async (source: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(typeof source === "string" ? source : source.toString(), "http://localhost");
    if (url.pathname.endsWith("/changes")) {
      return Response.json({
        items: [{
          ...scope,
          run_id: "turn-change",
          run_state: "succeeded",
          attempt_id: "",
          task_id: "",
          member_id: "u1",
          member_name: "林岚",
          trigger_message_id: "m1",
          reply_message_id: "m-change",
          created_at: memberMsg.created_at,
          source: "native",
          files: [
            { key: "k-total", path: "src/cart/total.ts", type: "modify", additions: 12, deletions: 3 },
            { key: "k-tax", path: "src/cart/tax.ts", type: "add", additions: 20, deletions: 0 },
          ],
        }],
        next_cursor: "",
      });
    }
    if (url.pathname.endsWith("/workspace-changes")) {
      return Response.json({
        project_id: "p1",
        is_git: true,
        branch: "feat/cart",
        live: false,
        sequence: 2,
        files: [
          {
            key: "k-total",
            path: "src/cart/total.ts",
            action: "edited",
            additions: 12,
            deletions: 3,
            preview: {
              start_line: 10,
              lines: [
                { kind: "context", old_line: 10, new_line: 10, text: "export function total() {" },
                { kind: "add", new_line: 11, text: "  return applyDiscount(sum);" },
              ],
            },
          },
          { key: "k-tax", path: "src/cart/tax.ts", action: "created", additions: 20, deletions: 0 },
        ],
      });
    }
    return origFetch(source, init);
  });

  render(<App />);
  await openChannel();
  const chatToggle = await screen.findByRole("button", { name: /变更文件.*2/ });
  fireEvent.click(chatToggle);
  fireEvent.click(screen.getByRole("button", { name: /src\/cart\/total\.ts/ }));

  const aside = await screen.findByRole("region", { name: "项目变更" });
  expect(await within(aside).findByText("feat/cart")).toBeVisible();
  await waitFor(() => {
    expect(within(aside).getByRole("button", { name: /total\.ts.*已编辑/ })).toHaveAttribute("aria-expanded", "true");
  });
  expect(within(aside).getByText("最近变更 · 第 10 行起")).toBeVisible();
  expect(within(aside).getByText("return applyDiscount(sum);")).toBeVisible();
});

describe("运行中消息", () => {
  const target: RunTarget = { task_id: "t1", turn_id: "work-a", member_id: author.id, state: "running", delegated: true, steerable: true };

  it("主频道指定唯一委派时 Enter 默认排队，重试仅重发原轮次", async () => {
    const { targets, writes, options } = setup();
    targets.push(target);
    render(<App />);
    const input = await openChannel();
    fireEvent.change(input, { target: { value: "请保留旧版列 @" } });
    fireEvent.click(await screen.findByRole("button", { name: "林青 前端" }));
    expect(await screen.findByRole("combobox", { name: "消息目标" })).toHaveValue("work-a");
    await waitFor(() => expect(screen.getByRole("button", { name: "排队发送" })).toBeEnabled());
    options.dropNextWrite = true;
    fireEvent.keyDown(input, { key: "Enter" });
    const retry = await screen.findByRole("button", { name: "重试原消息" });
    const original = screen.getByLabelText("待确认的原消息");
    expect(original).toHaveTextContent("排队发送");
    expect(original).toHaveTextContent("原收件人 林青 前端");
    expect(original).not.toHaveTextContent("work-a");
    fireEvent.change(input, { target: { value: "新的说明" } });
    fireEvent.click(retry);
    await waitFor(() => expect(writes).toHaveLength(2));
    expect(writes[0].body).toEqual({ content: "请保留旧版列 @林青", recipient_member_ids: [author.id], queue_turn_id: "work-a" });
    expect(writes[1]).toEqual(writes[0]);
    expect(input).toHaveValue("新的说明");
  });

  it("任务详情只对本任务的执行插话，保留主频道草稿", async () => {
    const { writes, targets } = setup();
    targets.push(target, { ...target, task_id: "other", turn_id: "elsewhere" });
    render(<App />);
    const main = await openChannel();
    fireEvent.change(main, { target: { value: "频道草稿" } });
    fireEvent.click(screen.getByRole("button", { name: "频道侧栏" }));
    fireEvent.click(await screen.findByRole("button", { name: /修复旧版 CSV 导出列顺序 / }));
    const footer = within(await screen.findByRole("group", { name: "子区讨论" }));
    const select = await footer.findByRole("combobox", { name: "消息目标" });
    expect(within(select).getAllByRole("option")).toHaveLength(2);
    fireEvent.change(select, { target: { value: target.turn_id } });
    fireEvent.change(footer.getByRole("textbox"), { target: { value: "仅导出摘要" } });
    fireEvent.click(footer.getByRole("button", { name: "立即插话" }));
    await waitFor(() => expect(writes[0]?.body).toEqual({ content: "仅导出摘要", subarea_id: "t1", steer_turn_id: "work-a" }));
    expect(main).toHaveValue("频道草稿");
  });

  it("不可插话时显示原因，允许改为普通聊天", async () => {
    const { targets, writes } = setup();
    targets.push({ ...target, steerable: false });
    render(<App />);
    const input = await openChannel();
    fireEvent.change(input, { target: { value: "另一个问题 @" } });
    fireEvent.click(await screen.findByRole("button", { name: "林青 前端" }));
    expect(await screen.findByText("本轮暂不支持插话")).toBeVisible();
    expect(screen.queryByRole("button", { name: "立即插话" })).toBeNull();
    fireEvent.change(screen.getByRole("combobox", { name: "消息目标" }), { target: { value: "" } });
    const send = screen.getByRole("button", { name: "发送" });
    await waitFor(() => expect(send).toBeEnabled());
    fireEvent.click(send);
    await waitFor(() => expect(writes[0]?.body).toEqual({ content: "另一个问题 @林青", recipient_member_ids: [author.id] }));
  });

  it("部分收件人停止投递时只显示异常收件人与原因", async () => {
    const { feed } = setup();
    feed.push({ ...message, id: "receipts", sender_id: "user", source_kind: "local_user_chat", sequence: 2, content: "分别核对",
      route: { status: "resolved", queue_state: "suppressed", delivery_outcomes: [
        { recipient_member_id: author.id, status: "delivered" },
        { recipient_member_id: duplicate.id, status: "suppressed", reason: "成员已退出任务" },
      ] } });
    render(<App />);
    await openChannel();
    const receipts = await screen.findByLabelText("逐人投递结果");
    expect(receipts).not.toHaveTextContent("林青 前端");
    expect(receipts).not.toHaveTextContent("已投递");
    expect(receipts).toHaveTextContent("林青 后端 已停止投递");
    expect(receipts).toHaveTextContent("成员已退出任务");
  });
});

it("运行交替时保留草稿并阻止 Enter 自动切换收件轮次", async () => {
  const { targets, writes } = setup();
  targets.push({ task_id: "t1", turn_id: "before", member_id: author.id, state: "running", delegated: true, steerable: true });
  render(<App />);
  const input = await openChannel();
  fireEvent.change(input, { target: { value: "追加一项 @" } });
  fireEvent.click(await screen.findByRole("button", { name: "林青 前端" }));
  const chooser = await screen.findByRole("combobox", { name: "消息目标" });
  expect(chooser).toHaveValue("before");
  targets[0] = { ...targets[0], turn_id: "after" };
  act(() => FakeSource.instances.at(-1)!.send("turn", "fresh-turn", { ...scope, entity_id: "after" }));
  await screen.findByRole("option", { name: "原运行已结束，请重新选择" });
  fireEvent.keyDown(input, { key: "Enter" });
  expect(writes).toHaveLength(0);
  expect(input).toHaveValue("追加一项 @林青 ");
  fireEvent.change(chooser, { target: { value: "after" } });
  fireEvent.keyDown(input, { key: "Enter" });
  await waitFor(() => expect(writes).toHaveLength(1));
  expect(writes[0].body).toMatchObject({ queue_turn_id: "after" });
});

it("多个委派不能凭成员名代选任务，明确选择后只投递给原成员", async () => {
  const { targets, writes } = setup();
  targets.push({ member_id: author.id, task_id: "t1", turn_id: "one", state: "running", delegated: true, steerable: true },
    { member_id: author.id, task_id: "t2", turn_id: "two", state: "running", delegated: true, steerable: false });
  render(<App />);
  const input = await openChannel();
  fireEvent.change(input, { target: { value: "请核对进度 @" } });
  fireEvent.click(await screen.findByRole("button", { name: "林青 前端" }));
  await screen.findByRole("option", { name: "请选择要跟进的任务" });
  fireEvent.keyDown(input, { key: "Enter" });
  expect(writes).toHaveLength(0);
  fireEvent.change(screen.getByRole("combobox", { name: "消息目标" }), { target: { value: "two" } });
  const send = screen.getByRole("button", { name: "排队发送" });
  await waitFor(() => expect(send).toBeEnabled());
  fireEvent.click(send);
  await waitFor(() => expect(writes[0]?.body).toEqual({ content: "请核对进度 @林青", recipient_member_ids: [author.id], queue_turn_id: "two" }));
});

it("打开项目技能时接收项目和工作区的技能变更", async () => {
  setup();
  render(<App Operations={({ section, navigation, revision, scope }) => <>
    {navigation}
    {section === "skills" && <output aria-label="当前技能">{scope?.project_id}/{scope?.channel_id}/{revision}</output>}
  </>} />);
  await openChannel();
  fireEvent.click(screen.getByRole("button", { name: "频道侧栏" }));
  fireEvent.click(screen.getByRole("button", { name: "资料库" }));
  fireEvent.click(screen.getByRole("button", { name: "项目技能" }));
  const indicator = await screen.findByLabelText("当前技能");
  expect(indicator).toHaveTextContent("p1/c1/");
  const initial = indicator.textContent;
  const source = FakeSource.instances.at(-1)!;
  act(() => source.send("skill", "project-watch", { project_id: "p1" }));
  await waitFor(() => expect(indicator.textContent).not.toBe(initial));
  const changed = indicator.textContent;
  act(() => source.send("skill", "workspace-watch"));
  await waitFor(() => expect(indicator.textContent).not.toBe(changed));
});

it("从首页 Bot 选择器管理模板，返回后保留筛选和焦点，不加载 Bot 名录", async () => {
  const { reads } = setup();
  render(<App />);
  fireEvent.click(screen.getByRole("button", { name: "Bot" }));
  fireEvent.click(screen.getByRole("button", { name: "从模板创建" }));
  const home = within(screen.getByRole("region", { name: "Bot 工作区" }));
  fireEvent.change(home.getByRole("searchbox", { name: "搜索模板" }), { target: { value: "复核" } });
  fireEvent.click(home.getByRole("button", { name: "管理模板" }));
  const settings = within(screen.getByRole("dialog", { name: "管理模板" }));
  expect(screen.queryByRole("region", { name: "工作区设置" })).toBeNull();
  fireEvent.click(await settings.findByRole("button", { name: "新建模板" }));
  expect(settings.getByRole("textbox", { name: "名称" })).toHaveFocus();
  fireEvent.click(settings.getByRole("button", { name: "关闭" }));
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "管理模板" })).toBeNull());
  expect(home.getByRole("searchbox", { name: "搜索模板" })).toHaveValue("复核");
  expect(home.getByRole("button", { name: "管理模板" })).toHaveFocus();
  expect(reads.some(url => url.includes("/bots?"))).toBe(false);
});

function visitHash(route: string) {
  act(() => {
    history.pushState(null, "", "/#aw?" + route);
    window.dispatchEvent(new PopStateEvent("popstate"));
  });
}

it("其他订阅先刷新当前页时，外部设备地址仍能切换正文", async () => {
  setup();
  history.replaceState(null, "", "/#aw?page=models");
  const refresh = () => flushSync(() => app.rerender(<App />));
  window.addEventListener("popstate", refresh, { once: true });
  const app = render(<App />);
  try {
    await screen.findByRole("heading", { name: "模型与账号" });
    visitHash("page=remote");
    expect(await screen.findByRole("heading", { name: "设备与访问" })).toBeVisible();
    expect(location.hash).toBe("#aw?page=devices");
  } finally {
    window.removeEventListener("popstate", refresh);
  }
});

it("同标签从模板旧地址进入服务商并能按原顺序后退和前进", async () => {
  setup();
  history.replaceState(null, "", "/#aw?page=profiles");
  render(<App />);
  await screen.findByRole("dialog", { name: "管理模板" });
  visitHash("page=providers");
  expect(await screen.findByRole("heading", { name: "模型与账号" })).toBeVisible();
  expect(location.hash).toBe("#aw?page=models");
  history.back();
  expect(await screen.findByRole("dialog", { name: "管理模板" })).toBeVisible();
  expect(location.hash).toBe("#aw?page=bots&tab=profiles");
  history.forward();
  expect(await screen.findByRole("heading", { name: "模型与账号" })).toBeVisible();
  expect(location.hash).toBe("#aw?page=models");
});

it("同标签从设置经待确认写入旧地址转到设备，返回时正文跟随地址", async () => {
  setup();
  history.replaceState(null, "", "/#aw?page=models");
  render(<App />);
  await screen.findByRole("heading", { name: "模型与账号" });
  visitHash("page=journal");
  expect(await screen.findByRole("dialog", { name: "收件箱" })).toBeVisible();
  expect(location.hash).toBe("#aw?inbox=pending");
  visitHash("page=remote");
  expect(await screen.findByRole("heading", { name: "设备与访问" })).toBeVisible();
  expect(location.hash).toBe("#aw?page=devices");
  history.back();
  expect(await screen.findByRole("dialog", { name: "收件箱" })).toBeVisible();
  history.back();
  expect(await screen.findByRole("heading", { name: "模型与账号" })).toBeVisible();
  expect(location.hash).toBe("#aw?page=models");
});

it.each(["page=profiles", "page=bots&tab=profiles"])("预设模板链接 %s 打开模板管理，不读取 Bot", async route => {
  const { reads } = setup();
  history.replaceState(null, "", "/#aw?" + route + "&q=review");
  render(<App />);
  const settings = within(screen.getByRole("dialog", { name: "管理模板" }));
  expect(screen.queryByRole("region", { name: "工作区设置" })).toBeNull();
  expect(settings.queryByRole("tab", { name: "Bot" })).toBeNull();
  await settings.findByText("暂无预设模板");
  expect(Object.fromEntries(new URLSearchParams(location.hash.slice(4)))).toEqual({ page: "bots", tab: "profiles", q: "review" });
  expect(reads.some(url => url.includes("/bots?"))).toBe(false);
  fireEvent.click(settings.getByRole("button", { name: "关闭" }));
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "管理模板" })).toBeNull());
  fireEvent.click(screen.getByRole("button", { name: "Bot" }));
  expect(screen.getByRole("button", { name: "新建 Bot" })).toBeVisible();
});

it("通用设置切换后导航同步翻译，切换界面语言时保留聊天草稿和原文", async () => {
  const { writes } = setup();
  const view = render(<App />);
  const composer = await openChannel();
  await screen.findByText(message.content);
  fireEvent.change(composer, { target: { value: "项目 Settings {0}" } });
  fireEvent.click(screen.getByRole("button", { name: "工作区设置" }));
  fireEvent.click(screen.getByRole("button", { name: "通用" }));
  expect(location.hash).toContain("page=general");
  const toggle = await screen.findByRole("switch", { name: "Bot 间互发消息", checked: true });
  expect(screen.getByRole("button", { name: "通用" })).toHaveAttribute("aria-current", "page");
  const group = screen.getByRole("group", { name: "界面语言" });
  expect(within(group).getByRole("button", { name: "简体中文", pressed: true })).toBeVisible();
  const english = within(group).getByRole("button", { name: "English" });
  try {
    english.focus();
    fireEvent.click(english);
    expect(english).toHaveFocus();
    expect(group).toHaveAccessibleName("Interface language");
    expect(english).toHaveAttribute("aria-pressed", "true");
    expect(document.documentElement.lang).toBe("en-US");
    expect(document.title).toBe("ct0x / Workspace");
    expect(localStorage.getItem("aw:v1:locale")).toBe('"en-US"');
    expect(screen.getByRole("heading", { name: "General" })).toBeVisible();
    expect(screen.getByRole("button", { name: "Models and accounts" })).toBeVisible();
    expect(toggle).toHaveAccessibleName("Messaging between Bots");
    expect(toggle).toHaveAttribute("aria-checked", "true");
    expect(screen.getByRole("button", { name: "General" })).toHaveAttribute("aria-current", "page");
    fireEvent.click(screen.getByRole("button", { name: "Back to workspace" }));
    expect(composer).toBeVisible();
    expect(composer).toHaveValue("项目 Settings {0}");
    expect(screen.getByText(message.content)).toBeVisible();
    expect(writes.filter(write => write.path.endsWith("/messages"))).toEqual([]);
    fireEvent.click(screen.getByRole("button", { name: "Workspace settings" }));
    fireEvent.click(screen.getByRole("button", { name: "General" }));
    fireEvent.click(screen.getByRole("button", { name: "简体中文" }));
    expect(screen.getByRole("heading", { name: "通用" })).toBeVisible();
    expect(document.documentElement.lang).toBe("zh-CN");
    expect(localStorage.getItem("aw:v1:locale")).toBe('"zh-CN"');
  } finally {
    view.unmount();
    localStorage.removeItem("aw:v1:locale");
    restoreLocale();
  }
});

it.each([
  ["workspace-default", "默认工作空间", "Default workspace"],
  ["workspace-default", "我的工作空间", "我的工作空间"],
  ["custom", "默认工作空间", "默认工作空间"],
])("英语界面只翻译系统默认工作空间名称 %s %s", async (id, name, expected) => {
  setup();
  const fallback = globalThis.fetch;
  vi.stubGlobal("fetch", async (url: string, init?: RequestInit) =>
    url.split("?")[0] === base + "/workspace" ? Response.json({ id, name }) : fallback(url, init));
  localStorage.setItem("aw:v1:locale", '"en-US"');
  restoreLocale();
  const view = render(<App />);
  try {
    expect(await screen.findByRole("heading", { name: expected })).toBeVisible();
  } finally {
    view.unmount();
    localStorage.removeItem("aw:v1:locale");
    restoreLocale();
  }
});

it("自动化从工作区单独打开，保留草稿并在返回时还原焦点", async () => {
  const { writes } = setup();
  render(<App />);
  const draft = await openChannel();
  fireEvent.change(draft, { target: { value: "保留这条草稿" } });
  const entry = screen.getByRole("button", { name: "自动化" });
  fireEvent.click(entry);
  const view = within(screen.getByRole("region", { name: "自动化" }));
  expect(await view.findByText("暂无定时工作")).toBeVisible();
  expect(view.getAllByRole("heading", { name: "自动化" })).toHaveLength(1);
  expect(screen.queryByRole("region", { name: "工作区设置" })).toBeNull();
  expect(location.hash).toBe("#aw?page=automation");
  fireEvent.click(view.getByRole("button", { name: "返回工作区" }));
  expect(entry).toHaveFocus();
  expect(draft).toHaveValue("保留这条草稿");
  fireEvent.click(screen.getByRole("button", { name: "工作区设置" }));
  const settings = within(screen.getByRole("region", { name: "工作区设置" }));
  expect(settings.queryByRole("button", { name: /自动化|定时工作/ })).toBeNull();
  expect(writes).toEqual([]);
});

it("定时工作历史链接原地迁到自动化，保留失败筛选与历史位置", async () => {
  const { writes } = setup();
  history.replaceState({ awIndex: 7 }, "", "/#aw?page=schedules&tab=failures&state=archived");
  const length = history.length;
  render(<App />);
  const view = within(await screen.findByRole("region", { name: "自动化" }));
  expect(await view.findByText("暂无已归档的失败记录")).toBeVisible();
  expect(location.hash).toBe("#aw?page=automation&tab=failures&state=archived");
  expect(history.state.awIndex).toBe(7);
  expect(history.length).toBe(length);
  fireEvent.keyDown(document.activeElement!, { key: "Escape" });
  expect(screen.getByRole("button", { name: "自动化" })).toHaveFocus();
  expect(writes).toEqual([]);
});
