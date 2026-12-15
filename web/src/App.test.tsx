import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { renderToStaticMarkup } from "react-dom/server";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "./App";
import type { ArtifactReadGrant, Decision, Member, Message } from "./api/types";
import { DecisionCard } from "./features/inbox/Inbox";
import { stubDialogMethods } from "./test/dialog";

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

function setup() {
  const writes: { path: string; method: string; key: string | null; body: unknown }[] = [];
  const reads: string[] = [];
  const projects = [{ id: "p1", workspace_id: "ws", node_id: "local", name: "支付", ...stamp }, { id: "p2", workspace_id: "ws", node_id: "local", name: "结算", ...stamp }];
  const roster = [author, duplicate];
  const items = [decision("p1", "d1"), decision("p2", "d2")];
  const feed = [message];
  const artifactGrants: ArtifactReadGrant[] = [];
  const channelDefaults = new Map<string, string>();
  const options = { dropNextWrite: false, historyPaged: false, authorizationOnSend: false };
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
        const result = { ...message, ...body, id: "m-sent", sequence: feed.at(-1)!.sequence + 1, sender_id: "local-user", source_kind: "local_user_chat", quote_excerpt: body.reply_to_message_id ? message.content : undefined };
        feed.push(result);
        if (options.authorizationOnSend) {
          const preview: Decision = { ...decision("p1", "preview"), kind: "authorization", task_id: undefined,
            source_message_id: result.id, question: { text: "允许保存文件吗？", action: "authorize_work", options: [{ label: "授权本次", effect: "authorize" }] } };
          items.push(preview);
          return response({ message: result, deliveries: [], decision: preview });
        }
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
        const project = { ...body, ...stamp, workspace_id: "ws", node_id: "local", id: "p3" };
        projects.push(project);
        return response(project);
      }
      if (path === `${base}/agent-profiles`) {
        const profile = { ...body, id: "pf1", workspace_id: "ws", created_at: now, updated_at: now };
        profiles.push(profile);
        return response(profile);
      }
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
    if (path === `${base}/me/inbox`) return response([]);
    if (path === `${base}/projects`) return page(projects);
    if (path === `${base}/me/pending-decisions`) return page(items.filter(item => item.status === (url.searchParams.get("status") ?? "open") &&
      (!url.searchParams.get("project_id") || item.project_id === url.searchParams.get("project_id")) &&
      (!url.searchParams.get("channel_id") || item.channel_id === url.searchParams.get("channel_id"))));
    if (path === `${base}/agent-profiles`) return page(profiles);
    if (path === `${base}/providers`) return response([]);
    if (path.endsWith("/channels")) {
      const project_id = path.split("/").at(-2);
      return page([{ id: "c1", name: "告警", project_id, default_chat_member_id: channelDefaults.get(path + "/c1") },
        { id: "c2", name: "规划", project_id }]);
    }
    if (path.endsWith("/members")) return page(path.startsWith(c("p1")) ? roster : []);
    if (path.endsWith("/policy")) return response({ ...scope, tier: "chat_only", revision: 0, id: "default-policy" });
    if (path.endsWith("/changes")) return page([]);
    if (path === `${c("p1")}/artifacts`) return page([]);
    if (path === `${c("p1")}/artifact-read-grants`) return page(artifactGrants);
    if (path.endsWith("/messages")) {
      const after = Number(url.searchParams.get("after_sequence") ?? 0);
      if (path === `${c("p1")}/messages`) return page(feed.filter(item => item.sequence > after));
      return page([]);
    }
    if (path === `${c("p1")}/tasks` || path === `${c("p1")}/tasks/t1`) {
      const task = { ...scope, ...stamp, id: "t1", title: "修复旧版 CSV 导出列顺序", acceptance: "兼容旧版 CSV", status: "open", revision: 1 };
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
  return { writes, reads, feed, items, projects, options, artifactGrants, roster };
}

async function openChannel(project = "支付", channel = "告警") {
  fireEvent.click(await within(screen.getByRole("navigation", { name: "项目与频道" })).findByRole("button", { name: project }));
  fireEvent.click(await within(screen.getByRole("navigation", { name: "项目与频道" })).findByRole("button", { name: channel }));
  return screen.findByRole("textbox", { name: "消息" });
}

async function closeInbox() {
  fireEvent.click(screen.getByRole("button", { name: "关闭收件箱" }));
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "收件箱" })).toBeNull());
}

beforeEach(() => {
  localStorage.clear();
  FakeSource.instances = [];
  vi.stubGlobal("EventSource", FakeSource);
});

function memberWorkFixture() {
  const fixture = setup();
  const fallback = globalThis.fetch;
  const history = { ...stamp, id: "past", section: "history", kind: "turn", title: "昨天的讨论", state: "succeeded" };
  const chat = { ...scope, ...stamp, id: "chat", member_id: author.id, member_name: author.name, state: "running", trust: "trusted_local",
    active_tools: [{ index: 1, kind: "read", state: "running", summary: "未计时.csv" }] };
  const job = { ...chat, id: "job", task_id: "t1",
    active_tools: [{ index: 1, kind: "read", state: "running", summary: "本轮.csv", started_at: now }] };
  const calls: string[] = [];
  vi.stubGlobal("fetch", async (source: string, init?: RequestInit) => {
    const url = new URL(source, "http://localhost");
    const path = url.pathname;
    if (!path.endsWith("/work") && !path.startsWith(base + "/me/agent-runs")) return fallback(source, init);
    calls.push(source);
    if (path === c("p1") + "/members/m2/work") return page([]);
    if (path === c("p1") + "/members/m1/work") {
      if (url.searchParams.get("before") === "older") return page([history]);
      return page([
        { ...stamp, id: "chat", kind: "turn", section: "turns", state: "running", title: "对照导出结果" },
        { ...stamp, id: "job", kind: "turn", section: "turns", state: "running", title: "修正列名", task_id: "t1" },
        { ...stamp, id: "part", kind: "delegation", section: "tasks", state: "active", task_id: "t1", title: "核查两个样本" },
      ], "older");
    }
    if (path === base + "/me/agent-runs") return page([chat, job]);
    if (path === base + "/me/agent-runs/chat") return Response.json(chat);
    if (path === base + "/me/agent-runs/job") return Response.json(job);
    if (path === base + "/me/agent-runs/job/trace") {
      const stats = {
        usage: { input: 0, output: 0, cache_read: 0, cache_write: 0, calls: 0, aggregates: 0,
          actual_costs: 0, estimated_costs: 0, subscription_costs: 0, unknown_costs: 0,
          actual_usd: 0, estimated_usd: 0, subscription_usd: 0, unknown_cache_writes: 0 },
        incomplete_usage_runs: 1, tool_calls: 1, failed_tools: 0, failed_runs: 0, incomplete_tool_runs: 1,
      };
      const { id, member_id, member_name, task_id, created_at, state } = job;
      return Response.json({ ...scope, run_id: id, task_id, links: [], stats,
        runs: [{ id, member_id, member_name, task_id, created_at, state, stats }] });
    }
    if (path === base + "/me/agent-runs/past") return Response.json({
      ...scope, ...history, member_id: author.id, member_name: author.name, trust: "trusted_local",
      receipt: { state: history.state, usage: { input_tokens: 502, cache_read_tokens: 164, output_tokens: 103 } },
    });
    throw Error("意外读取 " + path);
  });
  return { ...fixture, calls };
}

it("主动打开头像才按成员身份读取工作，并行运行、受托任务与问题分别定位", async () => {
  const { calls, writes } = memberWorkFixture();
  render(<App />);
  await openChannel();
  fireEvent.click(screen.getByRole("button", { name: "成员" }));
  const pane = within(screen.getByRole("complementary", { name: "频道详情" }));
  const source = FakeSource.instances.at(-1)!;
  act(() => {
    source.onopen?.();
    source.send("activity", "", { ...scope, turn_id: "chat", member_id: author.id, sequence: 1, replace: true, state: "running", phase: "responding" });
    source.send("activity", "", { ...scope, turn_id: "job", member_id: author.id, sequence: 1, replace: true, state: "running", phase: "thinking" });
  });
  const other = pane.getByRole("button", { name: "成员头像 林青 · 后端" });
  other.focus();
  expect(calls).toEqual([]);
  fireEvent.click(other);
  const empty = within(screen.getByRole("menu"));
  expect(await empty.findByText("暂无工作记录")).toBeVisible();
  expect(empty.queryByText("待答问题")).toBeNull();
  fireEvent.keyDown(empty.getByRole("menuitem", { name: "设为消息接收者" }), { key: "Escape" });
  expect(other).toHaveFocus();

  fireEvent.click(pane.getByRole("button", { name: "成员头像 林青 · 前端" }));
  const menu = within(screen.getByRole("menu"));
  expect(await menu.findByRole("menuitem", { name: /对照导出结果.*正在回复/ })).toBeVisible();
  expect(menu.getByRole("menuitem", { name: /修正列名.*正在思考/ })).toBeVisible();
  expect(menu.getAllByRole("menuitem", { name: "是否纳入周末样本？" })).toHaveLength(1);
  expect(calls).toEqual([c("p1") + "/members/m2/work?limit=12", c("p1") + "/members/m1/work?limit=12"]);
  fireEvent.click(menu.getByRole("menuitem", { name: "是否纳入周末样本？" }));
  expect(await pane.findByRole("radio", { name: /只看工作日/ })).toBeVisible();
  const history = within(screen.getByRole("region", { name: "消息时间线" }));
  fireEvent.click(history.getByRole("button", { name: "成员头像 林青 · 前端" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: /核查两个样本.*受托/ }));
  const task = within(await screen.findByRole("region", { name: "任务详情" }));
  expect(await task.findByText("修复旧版 CSV 导出列顺序")).toBeVisible();
  expect(writes).toEqual([]);
});

it("从头像直接查看选中轮次的瀑布图，关闭后继续使用同一份运行日志", async () => {
  const { calls } = memberWorkFixture();
  render(<App />);
  await openChannel();
  fireEvent.click(await screen.findByRole("button", { name: "成员头像 林青 · 前端" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: /修正列名.*追踪/ }));
  const detail = within(await screen.findByRole("region", { name: "运行详情" }));
  const trace = within(await detail.findByRole("dialog", { name: "追踪" }));
  expect(trace.getByRole("button", { name: /本轮.csv/ })).toBeVisible();
  expect(trace.queryByText(/未计时.csv/)).toBeNull();
  expect(calls).toContain(base + "/me/agent-runs/job");
  expect(calls.filter(path => path.endsWith("/trace"))).toEqual([base + "/me/agent-runs/job/trace"]);
  expect(calls).not.toContain(base + "/me/agent-runs/chat");
  fireEvent.click(trace.getByRole("button", { name: "关闭追踪" }));
  expect(screen.queryByRole("dialog", { name: "追踪" })).toBeNull();
  expect(screen.getByRole("heading", { name: "运行时间线" })).toBeVisible();
});

it("已观察到工具但没有时间记录时从头像定位日志，保留手动追踪和用量缺失提示", async () => {
  const { calls } = memberWorkFixture();
  render(<App />);
  await openChannel();
  fireEvent.click(await screen.findByRole("button", { name: "成员头像 林青 · 前端" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: /对照导出结果.*追踪/ }));
  expect(await screen.findByRole("heading", { name: "运行时间线" })).toHaveFocus();
  expect(calls).toContain(base + "/me/agent-runs/chat");
  expect(screen.getByText("回执未提供累计用量。")).toBeVisible();
  expect(screen.queryByRole("dialog", { name: "追踪" })).toBeNull();
  expect(screen.getByRole("button", { name: "查看追踪" })).toBeVisible();
});

it("从历史头像翻页后打开选中轮次的真实用量，并保留日志成员筛选", async () => {
  const { calls } = memberWorkFixture();
  render(<App />);
  await openChannel();
  const sender = await screen.findByRole("button", { name: "成员头像 林青 · 前端" });
  fireEvent.click(sender);
  const menu = within(screen.getByRole("menu"));
  fireEvent.click(await menu.findByRole("menuitem", { name: "查看更多" }));
  const usage = await menu.findByRole("menuitem", { name: "用量 · 昨天的讨论" });
  expect(calls).toHaveLength(2);
  expect(sender.querySelector("[data-mood]")).toBeNull();
  expect(menu.getByRole("menuitem", { name: "设为消息接收者" })).toHaveFocus();
  fireEvent.click(usage);
  expect(await screen.findByRole("heading", { name: "用量" })).toHaveFocus();
  expect(screen.getByRole("combobox", { name: /按成员筛选/ })).toHaveValue(author.id);
  expect(screen.getByText("502")).toBeVisible();
  expect(screen.getByText("164")).toBeVisible();
  expect(screen.getByText("103")).toBeVisible();
  expect(calls).toContain(base + "/me/agent-runs?member_id=m1");
  expect(calls).toContain(base + "/me/agent-runs/past");
});

it("另一窗口中的运行结束后，已打开的日志更新本轮执行回执", async () => {
  setup();
  const fallback = globalThis.fetch;
  const run = { ...scope, ...stamp, id: "execution", member_id: author.id, state: "running", trust: "trusted_local" };
  let finished = false;
  vi.stubGlobal("fetch", (source: string, init?: RequestInit) => {
    const path = new URL(source, "http://localhost").pathname;
    const detail = finished ? { ...run, state: "succeeded", receipt: { state: "succeeded", finished_at: now, text: "已核对频道记录" } } : run;
    if (path === base + "/me/agent-runs") return Promise.resolve(page([detail]));
    if (path === base + "/me/agent-runs/execution") return Promise.resolve(Response.json(detail));
    return fallback(source, init);
  });
  render(<App />);
  await openChannel();
  fireEvent.click(screen.getByRole("button", { name: "Agent 运行日志" }));
  fireEvent.click(await screen.findByRole("button", { name: /^运行中/ }));
  expect(await screen.findByText("取消运行")).toBeVisible();
  finished = true;
  act(() => FakeSource.instances.at(-1)!.send("turn", run.id, scope));
  expect(await screen.findByText("已核对频道记录")).toBeVisible();
  expect(screen.queryByText("取消运行")).toBeNull();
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
    await screen.findByText("发送结果未知。可重试原消息。");
    fireEvent.change(input, { target: { value: "另一条后续草稿" } });

    const tools = within(screen.getByRole("navigation", { name: "频道工具" }));
    expect(tools.getByRole("button", { name: "成员" })).toBeVisible();
    expect(tools.getByText("终端", { selector: "button" })).not.toBeVisible();
    expect(tools.getByRole("button", { name: "任务" })).toBeVisible();
    fireEvent.click(tools.getByRole("button", { name: "任务" }));
    await screen.findByText("操作详情");
    expect(input).toBeVisible();
    expect(input).toHaveValue("另一条后续草稿");
    fireEvent.click(screen.getByRole("button", { name: "关闭详情" }));
    expect(writes).toHaveLength(1);
    expect(tools.getByText("终端", { selector: "button" })).not.toBeVisible();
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
    await waitFor(() => expect(screen.queryByText("待确认的原消息")).not.toBeInTheDocument());
    expect(screen.getByRole("textbox", { name: "消息" })).toHaveValue("另一条后续草稿");
    fireEvent.click(screen.getByRole("button", { name: "规划" }));
    expect(await screen.findByRole("textbox", { name: "消息" })).toHaveValue("规划频道草稿");
  });

  it("待确认页面重试后移除聊天中的未知结果提示并保留后续草稿", async () => {
    const { writes, options } = setup();
    render(<App />);
    const input = await openChannel();
    options.dropNextWrite = true;
    fireEvent.change(input, { target: { value: "重试同一条消息" } });
    fireEvent.click(screen.getByRole("button", { name: "发送" }));
    const warning = "发送结果未知。可重试原消息。";
    await screen.findByText(warning);
    fireEvent.change(input, { target: { value: "这段暂不发送" } });
    fireEvent.click(screen.getByRole("button", { name: "写入待确认" }));
    fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
    await waitFor(() => expect(screen.queryByRole("button", { name: "重试原请求" })).toBeNull());
    fireEvent.click(screen.getByRole("button", { name: "聊天" }));
    const timeline = within(screen.getByRole("region", { name: "消息时间线" }));
    expect(await timeline.findAllByText("重试同一条消息")).toHaveLength(1);
    expect(screen.queryByText(warning)).toBeNull();
    expect(screen.queryByText("待确认的原消息")).toBeNull();
    expect(input).toHaveValue("这段暂不发送");
    expect(writes).toHaveLength(2);
    expect(writes[0].key).toBeTruthy();
    expect(writes[1]).toEqual(writes[0]);
  });

  it("折叠分区保留当前频道，切换项目后恢复独立草稿与上次频道", async () => {
    const { writes } = setup();
    render(<App />);
    const input = await openChannel("支付", "规划");
    fireEvent.change(input, { target: { value: "准备修订计划" } });
    fireEvent.click(screen.getByRole("button", { name: "文字频道" }));
    expect(screen.queryByRole("button", { name: "告警" })).toBeNull();
    expect(screen.getByRole("button", { name: "规划" })).toHaveAttribute("aria-current", "page");
    fireEvent.click(screen.getByRole("button", { name: "结算" }));
    const settlement = await screen.findByPlaceholderText("给 #告警 发消息");
    expect(settlement).toHaveValue("");
    fireEvent.change(settlement, { target: { value: "核对结算金额" } });
    fireEvent.click(screen.getByRole("button", { name: "支付" }));
    const restored = await screen.findByPlaceholderText("给 #规划 发消息");
    expect(restored).toHaveValue("准备修订计划");
    expect(screen.getByRole("button", { name: "规划" })).toHaveAttribute("aria-current", "page");
    fireEvent.keyDown(restored, { key: "Enter" });
    await waitFor(() => expect(restored).toHaveValue(""));
    expect(writes).toMatchObject([{ path: c("p1", "c2") + "/messages", body: { content: "准备修订计划" } }]);
    fireEvent.click(screen.getByRole("button", { name: "结算" }));
    expect(await screen.findByPlaceholderText("给 #告警 发消息")).toHaveValue("核对结算金额");
    fireEvent.click(screen.getByRole("button", { name: "支付" }));
    expect(await screen.findByPlaceholderText("给 #规划 发消息")).toHaveValue("");
  });

  it("新项目的默认频道一显示就切回，仍停在原项目的上次频道", async () => {
    setup();
    render(<App />);
    const input = await openChannel("支付", "规划");
    fireEvent.change(input, { target: { value: "准备修订计划" } });
    const payment = screen.getByRole("button", { name: "支付" });
    const switchBack = new MutationObserver(() => {
      if (!screen.queryByPlaceholderText("给 #告警 发消息")) return;
      switchBack.disconnect();
      fireEvent.click(payment);
    });
    switchBack.observe(document.body, { childList: true, subtree: true });
    try {
      const settlement = screen.getByRole("button", { name: "结算" });
      fireEvent.click(settlement);
      expect(settlement).toHaveAttribute("aria-current", "page");
      expect(await screen.findByPlaceholderText("给 #规划 发消息")).toHaveValue("准备修订计划");
      expect(payment).toHaveAttribute("aria-current", "page");
    } finally {
      switchBack.disconnect();
    }
  });

  it("从频道顶栏切换详情时可以继续输入并用 Escape 返回", async () => {
    setup();
    render(<App />);
    const input = await openChannel();
    fireEvent.click(screen.getByRole("button", { name: "成员" }));
    expect(screen.getByRole("complementary", { name: "频道详情" })).toBeVisible();
    fireEvent.change(input, { target: { value: "成员确认前保留" } });
    fireEvent.click(screen.getByRole("button", { name: "任务" }));
    expect(screen.getByRole("region", { name: "任务" })).toBeVisible();
    expect(input).toBeVisible();
    fireEvent.keyDown(screen.getByRole("button", { name: "关闭详情" }), { key: "Escape" });
    expect(screen.queryByRole("complementary", { name: "频道详情" })).toBeNull();
    expect(input).toHaveValue("成员确认前保留");
  });

  it("鼠标查看成员时继续写作，输入法取消候选字不会关闭详情", async () => {
    setup();
    render(<App />);
    const input = await openChannel();
    input.focus();
    const members = screen.getByRole("button", { name: "成员" });
    fireEvent.mouseDown(members);
    fireEvent.click(members);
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
      fireEvent.click(screen.getByRole("button", { name: "任务" }));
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
      fireEvent.click(screen.getByRole("button", { name: "关闭详情" }));
      expect(input).toBeVisible();
      expect(input).toHaveValue(content);
      expect(screen.getByRole("button", { name: "取消引用" })).toBeVisible();
      resize(896);
      fireEvent.click(screen.getByRole("button", { name: "成员" }));
      expect(input).toBeVisible();
      expect(projects).not.toBeVisible();
      fireEvent.click(screen.getByRole("button", { name: "项目" }));
      expect(projects).toBeVisible();
      expect(projects).toHaveFocus();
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
    await screen.findByText("暂无消息");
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
    fireEvent.click(screen.getByRole("button", { name: "提及成员" }));
    fireEvent.click(await screen.findByRole("button", { name: "林青 · 后端" }));
    fireEvent.click(screen.getByRole("button", { name: "发送" }));
    await waitFor(() => expect(writes[0]?.body).toEqual({ content: "保留的回复", reply_to_message_id: message.id, recipient_member_ids: ["m2"] }));
    fireEvent.click(await screen.findByRole("button", { name: message.content }));
    expect(original).toHaveAttribute("data-located", "true");
  });

  it("在全局和原频道作答时使用各事项的稳定身份与版本", async () => {
    const { writes } = setup();
    render(<App />);
    fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
    const cards = await within(screen.getByRole("dialog", { name: "收件箱" })).findAllByRole("article");
    const first = cards.find(card => card.textContent?.includes("支付"))!;
    const second = cards.find(card => card.textContent?.includes("结算"))!;
    fireEvent.click(within(first).getByRole("radio", { name: /只看工作日/ }));
    fireEvent.click(within(first).getByRole("button", { name: "提交答复" }));
    await waitFor(() => expect(within(screen.getByRole("dialog", { name: "收件箱" })).getAllByRole("article")).toHaveLength(1));
    expect(writes[0]).toMatchObject({ path: `${base}/me/decisions/d1/answer`, body: { version: 4, option_index: 0 } });
    fireEvent.click(within(second).getByRole("button", { name: "打开来源频道" }));
    const context = await screen.findByRole("complementary", { name: "频道详情" });
    fireEvent.change(within(context).getByRole("textbox", { name: "答复" }), { target: { value: "这次只看工作日" } });
    fireEvent.click(within(context).getByRole("button", { name: "提交答复" }));
    await within(context).findByText("本频道暂无待决事项");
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

  it("改选默认接话人时区分同名成员并保留一位管理员", async () => {
    const { writes, reads } = setup();
    render(<App />);
    await openChannel();
    const settings = () => screen.getByRole("button", { name: "管理频道 告警" });
    fireEvent.click(settings());
    const selector = await screen.findByLabelText("默认接话人");
    await waitFor(() => expect(selector).toBeEnabled());
    expect(within(selector).getByRole("option", { name: /林青 · 后端/ })).toHaveValue(duplicate.id);
    expect(within(selector).getByRole("option", { name: "选择可用的默认接话人" })).toBeDisabled();
    fireEvent.change(selector, { target: { value: duplicate.id } });
    fireEvent.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(screen.queryByLabelText("默认接话人")).not.toBeInTheDocument());
    await waitFor(() => expect(reads.filter(path => path.startsWith(p("p1") + "/channels?"))).toHaveLength(2));
    fireEvent.click(settings());
    expect(await screen.findByLabelText("默认接话人")).toHaveValue(duplicate.id);
    expect(screen.queryByRole("option", { name: "按需安排" })).toBeNull();
    fireEvent.change(screen.getByLabelText("默认接话人"), { target: { value: author.id } });
    fireEvent.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(writes).toMatchObject([
      { path: c("p1"), method: "PATCH", body: { default_chat_member_id: duplicate.id } },
      { path: c("p1"), method: "PATCH", body: { default_chat_member_id: author.id } },
    ]));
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
    await row.findByText("林青 · 后端 · 排队中");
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
    fireEvent.click(await screen.findByRole("button", { name: "补充到当前回复" }));
    await screen.findByRole("button", { name: "重试原消息" });
    expect(screen.queryByRole("button", { name: "补充到当前回复" })).not.toBeInTheDocument();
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
    feed[1] = { ...pending, route: { status: "resolved", steer_state } };
    act(() => FakeSource.instances.at(-1)!.send("message", "steer-receipt", { ...scope, entity_id: pending.id }));
    await row.findByText(text);
    expect(screen.getAllByText(pending.content)).toHaveLength(1);
  });

  it("在频道引用 CSV 任务提问时只发送一条关联消息", async () => {
    const { writes } = setup();
    render(<App />);
    const input = await openChannel();
    expect(screen.getByRole("button", { name: "任务" })).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "任务" }));
    fireEvent.click(await screen.findByRole("button", { name: "修复旧版 CSV 导出列顺序 · 进行中" }));
    fireEvent.click(await screen.findByRole("button", { name: "在频道引用任务" }));
    expect(screen.getByRole("button", { name: "任务 · 修复旧版 CSV 导出列顺序" })).toBeVisible();
    fireEvent.change(input, { target: { value: "修到哪了" } });
    fireEvent.click(screen.getByRole("button", { name: "发送" }));
    const timeline = within(screen.getByRole("region", { name: "消息时间线" }));
    const sent = within((await timeline.findByText("修到哪了")).closest("article")!);
    expect(writes).toMatchObject([{ path: `${c("p1")}/messages`, method: "POST", body: { content: "修到哪了", task_id: "t1" } }]);
    fireEvent.click(sent.getByRole("button", { name: "查看关联任务" }));
    expect(await screen.findByRole("heading", { name: "修复旧版 CSV 导出列顺序" })).toBeVisible();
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
      color: element.querySelector("strong")?.getAttribute("style"),
      shape: Array.from(element.querySelector("svg")!.querySelectorAll("path"), path => path.getAttribute("d")),
    });
    const avatar = (name: string) => within(screen.getByRole("region", { name: "消息时间线" }))
      .getByRole("button", { name: new RegExp("成员头像 " + name) });
    const appearance = (name: string) => {
      const button = avatar(name);
      return { ...identity(button), color: button.closest("article")!.querySelector("header strong")!.getAttribute("style") };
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
    fireEvent.click(screen.getByRole("button", { name: "成员" }));
    const directory = within(screen.getByRole("complementary", { name: "频道详情" }));
    expect(identity(directory.getByText("林间").closest("article")!)).toEqual(lin);
    fireEvent.click(screen.getByRole("button", { name: "搜索历史" }));
    fireEvent.change(screen.getByRole("searchbox"), { target: { value: "原消息" } });
    fireEvent.click(screen.getByRole("button", { name: "搜索" }));
    expect(identity(await screen.findByRole("button", { name: /林间.*跳转/ }))).toEqual(lin);
  });

  it("成员头像优先提示本频道的待答问题，历史发言始终静止", async () => {
    const { items } = setup();
    render(<App />);
    await openChannel();
    fireEvent.click(screen.getByRole("button", { name: "成员" }));
    const pane = within(screen.getByRole("complementary", { name: "频道详情" }));
    const button = () => pane.getByRole("button", { name: "成员头像 林青 · 前端" });
    const history = within(screen.getByRole("region", { name: "消息时间线" })).getByRole("button", { name: "成员头像 林青 · 前端" });
    const portrait = history.innerHTML;
    const source = FakeSource.instances.at(-1)!;
    act(() => {
      source.onopen?.();
      source.send("activity", "", { ...scope, turn_id: "reply", sequence: 1, replace: true,
        member_id: author.id, state: "running", phase: "responding" });
      source.send("activity", "", { ...scope, turn_id: "parallel", sequence: 1, replace: true,
        member_id: author.id, state: "running", phase: "working", attempt_id: "parallel-task" });
    });
    await waitFor(() => expect(button()).toHaveAccessibleDescription("等你回答 · 是否纳入周末样本？"));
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

  it("加人入口直接打开表单，名单仅在当前连接有运行证据时显示执行", async () => {
    const { writes, items } = setup();
    items.length = 0;
    render(<App />);
    await openChannel();
    fireEvent.click(screen.getByRole("button", { name: "添加频道成员" }));
    const pane = within(screen.getByRole("complementary", { name: "频道详情" }));
    expect(pane.getByRole("heading", { name: "添加成员" })).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "成员" }));
    expect(await pane.findByRole("heading", { name: "已加入 · 2" })).toBeVisible();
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

  it("从预设模板添加临时成员，并单独确认其退出", async () => {
    const { writes } = setup();
    render(<App />);
    fireEvent.click(screen.getByRole("button", { name: "预设模板" }));
    fireEvent.click(screen.getByRole("button", { name: "新建模板" }));
    fireEvent.change(screen.getByRole("textbox", { name: "名称" }), { target: { value: "复核员" } });
    fireEvent.change(screen.getByRole("textbox", { name: "角色" }), { target: { value: "验收复核" } });
    fireEvent.change(screen.getByRole("combobox", { name: "运行器" }), { target: { value: "pi" } });
    fireEvent.click(screen.getByRole("button", { name: "保存模板" }));
    expect(await screen.findByText("复核员")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "项目" }));
    await openChannel();
    fireEvent.click(screen.getByRole("button", { name: "成员" }));
    fireEvent.click(screen.getByRole("button", { name: "添加成员" }));
    const template = await screen.findByRole("combobox", { name: "预设模板" });
    await within(template).findByRole("option", { name: "复核员" });
    fireEvent.change(template, { target: { value: "pf1" } });
    fireEvent.change(screen.getByRole("combobox", { name: "成员类型" }), { target: { value: "temporary" } });
    fireEvent.click(screen.getByRole("button", { name: "保存" }));
    const person = (await screen.findByText("临时成员", { selector: "p" })).closest("article")!;
    expect(within(person).getByText("复核员")).toBeVisible();
    expect(writes[1]).toMatchObject({ path: `${c("p1")}/members`, body: { profile_id: "pf1", lifecycle: "temporary" } });
    fireEvent.click(within(person).getByRole("button", { name: /成员操作 复核员/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: /将复核员移出频道/ }));
    expect(within(person).getByText(/复核员.*未完结任务将暂停并进入待交接/)).toBeVisible();
    expect(writes).toHaveLength(2);
    fireEvent.click(within(person).getByRole("button", { name: "确认移出复核员" }));
    expect(await within(person).findByText("已退出")).toBeVisible();
    expect(writes[2]).toMatchObject({ path: `${c("p1")}/members/m3`, method: "DELETE" });
  });

  it("重复点搜索会聚焦当前输入，跳转后恢复当前频道的结果页、位置和选中项", async () => {
    const { options, reads } = setup();
    options.historyPaged = true;
    render(<App />);
    await openChannel();
    const open = () => fireEvent.click(screen.getByRole("button", { name: "搜索历史" }));
    open();
    const input = screen.getByRole("searchbox", { name: "搜索历史" });
    expect(input).toHaveFocus();
    fireEvent.change(input, { target: { value: "订单" } });
    fireEvent.click(screen.getByRole("button", { name: "搜索" }));
    fireEvent.click(await screen.findByRole("button", { name: "下一页" }));
    const hit = await screen.findByRole("button", { name: /第二组搜索结果/ });
    hit.focus();
    open();
    expect(input).toHaveFocus();
    expect(input).toHaveValue("订单");
    expect(screen.getAllByRole("searchbox")).toHaveLength(1);
    expect(hit).toBeVisible();
    const results = screen.getByRole("region", { name: "搜索结果" });
    results.scrollTop = 180;
    fireEvent.scroll(results);
    fireEvent.click(hit);
    expect(screen.queryByRole("searchbox")).toBeNull();
    expect((await screen.findByText(message.content)).closest("article")).toHaveAttribute("data-located", "true");
    open();
    expect(screen.getByRole("searchbox")).toHaveValue("订单");
    const restored = await screen.findByRole("button", { name: /第二组搜索结果/ });
    expect(restored).toHaveAttribute("aria-current", "true");
    expect(screen.getByRole("region", { name: "搜索结果" }).scrollTop).toBe(180);
    expect(reads.filter(path => path.includes("before=older"))).toHaveLength(2);
    fireEvent.click(screen.getByRole("button", { name: "上一页" }));
    expect(await screen.findByText("第一组搜索结果")).toBeVisible();
  });

  it("草拟的新搜索词和已查询的词分别恢复，跨项目与频道不串用", async () => {
    const { reads, options } = setup();
    options.historyPaged = true;
    render(<App />);
    await openChannel();
    const open = () => fireEvent.click(screen.getByRole("button", { name: "搜索历史" }));
    open();
    fireEvent.change(screen.getByRole("searchbox"), { target: { value: "订单" } });
    fireEvent.click(screen.getByRole("button", { name: "搜索" }));
    await screen.findByText("第一组搜索结果");
    fireEvent.change(screen.getByRole("searchbox"), { target: { value: "文件名" } });
    fireEvent.click(screen.getByRole("button", { name: "成员" }));
    open();
    expect(screen.getByRole("searchbox")).toHaveValue("文件名");
    await screen.findByText("第一组搜索结果");
    for (const [project, channel] of [["支付", "规划"], ["结算", "告警"]]) {
      await openChannel(project, channel);
      open();
      expect(screen.getByRole("searchbox")).toHaveValue("");
      expect(screen.queryByText("第一组搜索结果")).toBeNull();
    }
    await openChannel();
    open();
    expect(screen.getByRole("searchbox")).toHaveValue("文件名");
    await screen.findByText("第一组搜索结果");
    const searches = reads.filter(read => read.includes("/history?")).map(read => new URL(read, "http://localhost"));
    expect(searches.map(url => [url.pathname, url.searchParams.get("q")])).toEqual(Array(3).fill([`${c("p1")}/history`, "订单"]));
  });

  it("正文、引用与回复预览共享可读的文件名、链接文本与代码", async () => {
    const { feed } = setup();
    const content = "**十二月订单.csv** · [列名](https://example.test/columns) · `price * count`";
    feed[0] = { ...message, content };
    feed.push({ ...message, id: "answer", sequence: 2, content: "已核对", quote_excerpt: content, reply_to_message_id: message.id });
    render(<App />);
    await openChannel();
    const [source, reply] = await screen.findAllByRole("article");
    const text = "十二月订单.csv · 列名 · price * count";
    expect(source).toHaveTextContent(text);
    expect(within(reply).getByRole("button", { name: text })).toHaveTextContent(text);
    fireEvent.click(within(source).getByRole("button", { name: "回复" }));
    expect(screen.getByRole("button", { name: "回复 林青 · 前端 · " + text })).toBeVisible();
  });

  it("从本机目录新建仅聊天项目，并逐页读取历史搜索结果", async () => {
    const { writes, reads, options } = setup();
    options.historyPaged = true;
    render(<App />);
    fireEvent.click(screen.getByRole("button", { name: /打开(?:已有)?文件夹/ }));
    fireEvent.change(screen.getByRole("textbox", { name: "名称" }), { target: { value: "调查" } });
    fireEvent.click(screen.getByRole("button", { name: "浏览本机目录" }));
    const picker = screen.getByRole("dialog", { name: "选择本机目录" });
    expect(within(picker).getByText("本地节点")).toBeVisible();
    fireEvent.click(await within(picker).findByRole("button", { name: "investigation" }));
    const select = within(picker).getByRole("button", { name: "选择当前目录" });
    await waitFor(() => expect(select).toBeEnabled());
    fireEvent.click(select);
    await waitFor(() => expect(picker).not.toBeVisible());
    expect(writes).toHaveLength(0);
    fireEvent.click(screen.getByRole("button", { name: "创建" }));
    expect(await screen.findByRole("button", { name: "调查" })).toBeVisible();
    expect(writes[0]).toMatchObject({ path: `${base}/projects`, body: { name: "调查", root_path: "/tmp/investigation", default_policy_tier: "chat_only" } });
    await openChannel();
    fireEvent.click(screen.getByRole("button", { name: "搜索历史" }));
    fireEvent.change(screen.getByRole("searchbox", { name: "搜索历史" }), { target: { value: "测试" } });
    fireEvent.click(screen.getByRole("button", { name: "搜索" }));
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
  const first = (await within(screen.getByRole("dialog", { name: "收件箱" })).findAllByRole("article")).find(card => card.textContent?.includes("支付"))!;
  fireEvent.click(within(first).getByRole("radio", { name: /只看工作日/ }));
  fireEvent.click(within(first).getByRole("button", { name: "提交答复" }));
  await waitFor(() => expect(within(screen.getByRole("dialog", { name: "收件箱" })).getAllByRole("article")).toHaveLength(1));
  const receipts = screen.queryByRole("button", { name: "已答回执" });
  expect(receipts).not.toBeNull();
  fireEvent.click(receipts!);
  const receipt = await screen.findByText("答复已保存 · 只看工作日");
  expect(reads.some(path => path.includes("status=answered"))).toBe(true);
  fireEvent.click(within(receipt.closest("article")!).getByRole("button", { name: "查看原频道答复" }));
  await waitFor(() => expect(screen.getByText("只看工作日").closest("article")).toHaveAttribute("data-located", "true"));
});

it("同页收件箱与原频道对同一版决定共享选项和答复草稿", async () => {
  const { items, writes } = setup();
  items[0].question.options = [{ label: "方案甲" }, { label: "方案乙" }];
  render(<App />);
  await openChannel();
  fireEvent.click(screen.getByRole("button", { name: "本频道待决" }));
  const channel = within(screen.getByRole("complementary", { name: "频道详情" }));
  fireEvent.click(await channel.findByRole("radio", { name: /方案甲/ }));
  fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
  const inbox = within(screen.getByRole("dialog", { name: "收件箱" }));
  const card = within((await inbox.findByText("支付 / 告警")).closest("article")!);
  expect(card.getByRole("radio", { name: /方案甲/ })).toBeChecked();
  fireEvent.click(card.getByRole("radio", { name: /方案乙/ }));
  fireEvent.change(card.getByRole("textbox", { name: "答复" }), { target: { value: "改选乙" } });
  await closeInbox();
  expect(channel.getByRole("radio", { name: /方案乙/ })).toBeChecked();
  expect(channel.getByRole("textbox", { name: "答复" })).toHaveValue("改选乙");
  fireEvent.click(channel.getByRole("button", { name: "提交答复" }));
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
  const original = (await inbox.findByText("支付 / 告警")).closest("article")!;
  fireEvent.change(within(original).getByRole("textbox", { name: "答复" }), { target: { value: "包含周末" } });
  fireEvent.click(within(original).getByRole("button", { name: "提交答复" }));
  await waitFor(() => expect(original).not.toBeInTheDocument());
  expect(inbox.getByRole("alert")).toHaveTextContent("本次答复未生效");
  expect(inbox.getByText("结算 / 告警")).toBeVisible();
  fireEvent.click(inbox.getByRole("button", { name: "已答回执" }));
  expect(await inbox.findByText("答复已保存 · 排除周末")).toBeVisible();
  fireEvent.click(inbox.getByRole("button", { name: "关闭答复提示" }));
  expect(inbox.queryByRole("alert")).toBeNull();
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
  const expected = answers.map(({ label }) => `答复已保存 · ${label} · ${note}`);

  async function readReceipts() {
    fireEvent.click(screen.getByRole("button", { name: "已答回执" }));
    return Promise.all(answers.map(async ({ origin }) => {
      const card = within((await screen.findByText(origin)).closest("article")!);
      return card.getByText(/^答复已保存/).textContent;
    }));
  }

  const { unmount } = render(<App />);
  fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
  for (const { origin, label } of answers) {
    const card = within((await screen.findByText(origin)).closest("article")!);
    fireEvent.click(card.getByRole("radio", { name: label }));
    fireEvent.change(card.getByRole("textbox", { name: "答复" }), { target: { value: note } });
    fireEvent.click(card.getByRole("button", { name: "提交答复" }));
    await waitFor(() => expect(screen.queryByText(origin)).not.toBeInTheDocument());
  }
  expect.soft(await readReceipts()).toEqual(expected);

  unmount();
  render(<App />);
  fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
  expect(await readReceipts()).toEqual(expected);
});

it("授权目录撤回后刷新待办，保留附言并用原始索引提交另一个目录", async () => {
  const { items, writes } = setup();
  const authorization: Decision = {
    ...decision("p1", "directory-approval"), kind: "authorization",
    question: { text: "选择调查目录", action: "authorize_work", options: [
      { label: "授权本次调查目录甲", effect: "authorize" },
      { label: "持续允许调查目录甲", effect: "authorize_permanent" },
      { label: "授权本次调查目录乙", effect: "authorize" },
      { label: "持续允许调查目录乙", effect: "authorize_permanent" },
      { label: "继续讨论", effect: "dismiss" },
    ] },
  };
  items.splice(0, items.length, authorization);
  render(<App />);
  fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
  fireEvent.click(await screen.findByRole("radio", { name: "授权本次调查目录甲" }));
  fireEvent.change(screen.getByRole("textbox", { name: "答复" }), { target: { value: "先核对样本" } });

  const refreshed = { ...authorization, unavailable_option_indices: [0, 1] };
  items[0] = refreshed;
  FakeSource.instances.at(-1)!.send("decision", "grant-revoked", { ...scope, entity_id: "revoked-grant" });
  await waitFor(() => expect(screen.queryAllByRole("radio", { name: /目录甲/ })).toHaveLength(0));
  expect(screen.getByRole("textbox", { name: "答复" })).toHaveValue("先核对样本");
  expect(screen.getByRole("button", { name: "提交答复" })).toBeDisabled();
  expect(screen.getByRole("radio", { name: "继续讨论" })).toBeEnabled();
  fireEvent.click(screen.getByRole("radio", { name: "授权本次调查目录乙" }));
  fireEvent.click(screen.getByRole("button", { name: "提交答复" }));
  await waitFor(() => expect(writes).toEqual([expect.objectContaining({
    path: `${base}/me/decisions/${authorization.id}/answer`,
    body: { version: authorization.version, option_index: 2, text: "先核对样本" },
  })]));
});

it("展示确切的经验候选，只提交用户选择和待办版本", async () => {
  const { items, writes } = setup();
  const confirmation: Decision = {
    ...decision("p1", "experience-confirmation"),
    question: {
      text: "收录这条项目经验？", action: "confirm_experience",
      experience: { candidate: {
        channel_id: "c1", original_message_id: "original",
        problem: "旧客户端导出异常", decision: "保留旧版列顺序", component: "CSV",
        applicable_version: "v2", conditions: "用于旧客户端",
      } },
      options: [{ label: "采用该结论", effect: "confirm_experience" }, { label: "继续讨论", effect: "dismiss" }],
    },
  };
  items.splice(0, items.length, confirmation);
  render(<App />);
  fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
  expect(await screen.findByText("保留旧版列顺序")).toBeVisible();
  expect(screen.getByText("用于旧客户端")).toBeVisible();
  expect(screen.queryByRole("textbox", { name: "答复" })).toBeNull();
  expect(screen.getByRole("button", { name: "提交答复" })).toBeDisabled();
  const adopt = screen.getByRole("radio", { name: "采用该结论" });
  fireEvent.click(adopt);
  expect(adopt).toBeChecked();
  expect(screen.getByRole("button", { name: "提交答复" })).toBeEnabled();
  fireEvent.click(screen.getByRole("button", { name: "提交答复" }));
  await waitFor(() => expect(writes).toEqual([expect.objectContaining({
    path: `${base}/me/decisions/${confirmation.id}/answer`,
    body: { version: confirmation.version, option_index: 0 },
  })]));
});

it("服务端渲染待决卡片时只提供有效选项，并兼容没有选项状态的旧列表", () => {
  const original: Decision = {
    ...decision("p1", "server-rendered-authorization"), kind: "authorization",
    question: { text: "选择目录", action: "authorize_work", options: [{ label: "目录甲" }, { label: "目录乙" }] },
  };
  const refreshed = { ...original, unavailable_option_indices: [0] };
  vi.stubGlobal("localStorage", undefined);
  try {
    const markup = (item: Decision) => renderToStaticMarkup(<DecisionCard decision={item} onAnswer={vi.fn()} />);
    const current = markup(refreshed);
    expect(current).not.toContain("目录甲");
    expect(current).toContain("目录乙");
    expect(markup(original)).toContain("目录甲");
  } finally {
    vi.unstubAllGlobals();
  }
});

it("已答回执从保存的选项和终审结果区分同样的答复文字", async () => {
  const { items } = setup();
  const answered = {
    ...decision("p1", "saved"), status: "answered" as const, answered_at: now, answer_message_id: "internal-answer-id",
    task_id: "internal-task-id",
  };
  const options = [{ label: "授权本次", effect: "authorize" }, { label: "持续允许此类任务", effect: "authorize_permanent" }];
  const authorizations = options.map((option, index) => ({
    ...answered, id: `authorization-${index}`, answer_option_index: index, answer_text: "同意",
    question: { text: option.label + "的申请", action: "authorize_work" as const, options },
  }));
  const review = {
    ...answered, answer_text: "提交终审决定",
    question: { text: "请验收交付", action: "review_submission" as const, submission_id: "internal-submission-id" },
  };
  const reviews = ([
    { outcome: "accepted", reason: "相同的验收意见" },
    { outcome: "rejected", reason: "相同的验收意见" },
  ] as const).map((answer_review, index) => ({ ...review, id: `review-${index}`, answer_review }));
  items.splice(0, items.length, ...authorizations, ...reviews, { ...review, id: "legacy-review" });
  render(<App />);
  fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
  fireEvent.click(screen.getByRole("button", { name: "已答回执" }));
  const cards = await within(screen.getByRole("dialog", { name: "收件箱" })).findAllByRole("article");
  const summaries = [
    "授权本次 · 同意", "持续允许此类任务 · 同意", "接纳提交 · 相同的验收意见",
    "拒收 · 相同的验收意见", "提交终审决定",
  ];
  expect(cards).toHaveLength(summaries.length);
  for (const [i, summary] of summaries.entries()) {
    expect.soft(cards[i]).toHaveTextContent(`答复已保存 · ${summary}`);
    expect.soft(cards[i]).not.toHaveTextContent(/internal-(task|submission|answer)-id/);
  }
});

it("同前缀项目有不同的短名称，重排后可从原来的标记认出项目", async () => {
  const { projects } = setup();
  projects[0].name = "北辰工作室";
  projects[1].name = "北辰创作室";
  const app = render(<App />);
  for (const [name, mark] of [["北辰工作室", "北工"], ["北辰创作室", "北创"]]) {
    expect(await screen.findByRole("button", { name })).toHaveTextContent(mark);
  }
  fireEvent.click(screen.getByRole("button", { name: "管理项目 北辰工作室" }));
  expect(await screen.findByRole("dialog", { name: "项目设置" })).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "关闭" }));
  app.unmount();
  projects.reverse();
  render(<App />);
  expect(await screen.findByRole("button", { name: "北辰工作室" })).toHaveTextContent("北工");
  expect(screen.getByRole("button", { name: "北辰创作室" })).toHaveTextContent("北创");
});

it("按项目和频道标记待决及本地草稿，清空后及时移除", async () => {
  const { items } = setup();
  items.push({ ...decision("p1", "d3"), status: "withdrawn" }, decision("p1", "d4"));
  render(<App />);
  const input = await openChannel();
  const row = (name: string) => screen.getByRole("button", { name });
  await screen.findByText(message.content);
  expect(row("告警")).toHaveAccessibleDescription("2 项待决");
  expect(row("规划")).toHaveAccessibleDescription("规划");
  fireEvent.change(input, { target: { value: "核对草稿" } });
  expect(row("告警")).toHaveAccessibleDescription("2 项待决，聊天草稿");
  fireEvent.click(row("规划"));
  expect(row("告警")).toHaveAccessibleDescription("2 项待决，聊天草稿");
  expect(row("规划")).toHaveAttribute("aria-current", "page");
  fireEvent.click(row("结算"));
  await screen.findByRole("button", { name: "告警" });
  expect(row("告警")).toHaveAccessibleDescription("1 项待决");
  const restored = await openChannel();
  expect(restored).toHaveValue("核对草稿");
  fireEvent.change(restored, { target: { value: "   " } });
  expect(row("告警")).toHaveAccessibleDescription("2 项待决");
  fireEvent.click(await screen.findByRole("button", { name: "回复" }));
  expect(row("告警")).toHaveAccessibleDescription("2 项待决，聊天草稿");
  fireEvent.click(row("取消引用"));
  expect(row("告警")).toHaveAccessibleDescription("2 项待决");
});

it("全局待我处理和写入待确认各有一个入口，本频道待决只展示当前范围", async () => {
  setup();
  localStorage.setItem("aw:v1:writes", JSON.stringify([{ method: "POST", path: c("p1") + "/messages", key: "unconfirmed", body: { content: "等待回执" } }]));
  render(<App />);
  await openChannel();
  const notifications = within(screen.getByRole("navigation", { name: "工作区通知" }));
  for (const name of ["收件箱", "写入待确认"]) {
    expect(screen.getAllByRole("button", { name })).toHaveLength(1);
    expect(notifications.getByRole("button", { name })).toHaveTextContent(name);
  }
  expect(screen.queryByRole("button", { name: /^工作区(收件箱)?$/ })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "本频道待决" }));
  const panel = within(screen.getByRole("complementary", { name: "频道详情" }));
  expect(await panel.findAllByRole("article")).toHaveLength(1);
  expect(panel.getByRole("article")).toHaveTextContent("支付 / 告警");
  fireEvent.click(notifications.getByRole("button", { name: "收件箱" }));
  expect(await within(screen.getByRole("dialog", { name: "收件箱" })).findAllByRole("article")).toHaveLength(2);
  await closeInbox();
  expect(panel.getByRole("article")).toHaveTextContent("支付 / 告警");
  fireEvent.click(screen.getByRole("button", { name: "写入待确认" }));
  expect(screen.getByRole("heading", { name: "写入待确认" })).toBeVisible();
  expect(screen.getByText(/系统回执/)).toBeVisible();
  fireEvent.keyDown(screen.getByRole("button", { name: "聊天" }), { key: "Escape" });
  expect(screen.getByRole("button", { name: "写入待确认" })).toHaveFocus();
  screen.getByRole("button", { name: "收件箱" }).focus();
  fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
  await closeInbox();
  expect(screen.getByRole("button", { name: "收件箱" })).toHaveFocus();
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
  expect(await screen.findByText("有 2 项新的待决事项")).toBeVisible();
  expect(screen.getByRole("status", { name: "待我处理：2" })).toHaveAttribute("aria-live", "off");
  fireEvent.click(screen.getByRole("button", { name: "本频道待决" }));
  expect(await screen.findByText("有 1 项新的待决事项")).toBeVisible();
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
  expect(await screen.findByText("有 1 项新的待决事项")).toBeVisible();
  expect(screen.getByRole("status", { name: "待我处理：3" })).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "查看新待决" }));
  expect(screen.getByText(incoming.question.text).closest("article")).toHaveFocus();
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
    expect(screen.getAllByRole("button", { name: "查看新待决" })).toHaveLength(1);
    expect(screen.getByText("有 2 项新的待决事项")).toBeVisible();
  });
  items[0].status = "withdrawn";
  act(() => source.send("decision", "withdraw-a", { project_id: "p1", channel_id: "c1", entity_id: "d1" }));
  expect(await screen.findByText("有 1 项新的待决事项")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "查看新待决" }));
  const remaining = (await screen.findByText("是否纳入周末样本？")).closest("article");
  expect(remaining).toHaveFocus();
  expect(remaining).toHaveTextContent("结算");
  expect(screen.queryByRole("button", { name: "查看新待决" })).toBeNull();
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
  expect(screen.queryByRole("button", { name: "查看新待决" })).toBeNull();
});

it("其他窗口授予或撤回成果读取权限时刷新已打开的成果面板", async () => {
  const { artifactGrants, writes } = setup();
  render(<App />);
  await openChannel();
  fireEvent.click(within(screen.getByRole("navigation", { name: "频道工具" })).getByText("更多"));
  fireEvent.click(screen.getByRole("button", { name: "成果" }));
  const panel = within(screen.getByRole("region", { name: "成果" }));
  fireEvent.click(panel.getByText("本频道的成果读取授权"));
  await panel.findByText("此页没有显式读取授权。");
  const grant: ArtifactReadGrant = {
    ...scope, ...stamp, id: "read-grant", recipient_member_id: author.id,
    source_project_id: "p2", source_channel_id: "c2", artifact_id: "report", version_id: "v1", status: "active",
  };
  const source = FakeSource.instances.at(-1)!;
  const sendGrant = (id: string, channel_id: string) => act(async () => {
    source.send("grant", id, { ...scope, channel_id, entity_id: grant.id });
    await vi.runOnlyPendingTimersAsync();
  });

  vi.useFakeTimers();
  try {
    artifactGrants.push(grant);
    await sendGrant("other-channel-grant", "c2");
    expect(panel.getByText("此页没有显式读取授权。")).toBeVisible();
    await sendGrant("grant-created", scope.channel_id);
    const row = within(panel.getByText(grant.version_id).closest("article")!);
    expect(row.getByText("有效")).toBeVisible();
    expect(row.getByText(grant.version_id)).not.toBeVisible();
    fireEvent.click(row.getByText("查看技术标识"));
    expect(row.getByText(grant.version_id)).toBeVisible();
    expect(row.getByRole("button", { name: "撤回读取授权" })).toBeVisible();

    artifactGrants[0] = { ...grant, status: "revoked", revoked_at: now };
    await sendGrant("grant-revoked", scope.channel_id);
    expect(row.getByText("已撤回")).toBeVisible();
    expect(row.queryByRole("button", { name: "撤回读取授权" })).toBeNull();
  } finally { vi.useRealTimers(); }
  expect(writes).toHaveLength(0);
});

it("聊天请求可打开原频道的授权预览并保留后续草稿", async () => {
  const { items, options, writes } = setup();
  items.splice(0);
  options.authorizationOnSend = true;
  render(<App />);
  const input = await openChannel();
  fireEvent.change(input, { target: { value: "请修改目录中的文件" } });
  fireEvent.click(screen.getByRole("button", { name: "发送" }));
  await screen.findByText("请修改目录中的文件");
  fireEvent.change(input, { target: { value: "保留的后续说明" } });
  fireEvent.click(await screen.findByRole("button", { name: "查看授权预览" }));
  const context = screen.getByRole("region", { name: "策略" });
  fireEvent.click(await within(context).findByRole("radio", { name: "授权本次" }));
  fireEvent.click(within(context).getByRole("button", { name: "提交答复" }));
  await waitFor(() => expect(writes.at(-1)).toMatchObject({ path: `${base}/me/decisions/preview/answer`, body: { version: 4, option_index: 0 } }));
  fireEvent.click(within(context).getByRole("button", { name: "关闭详情" }));
  expect(input).toHaveValue("保留的后续说明");
});

it("已打开的策略面板跟随点击的授权来源，并按原事项作答", async () => {
  const { feed, items, reads, writes } = setup();
  const authorizationA: Decision = {
    ...decision("p1", "preview-a"), kind: "authorization", task_id: undefined, source_message_id: "source-a",
    question: { text: "允许调查导出吗？", action: "authorize_work", options: [{ label: "授权本次", effect: "authorize" }] },
  };
  const authorizationB: Decision = {
    ...authorizationA, id: "preview-b", version: 5, source_message_id: "source-b",
    question: { ...authorizationA.question, text: "允许调查告警吗？" },
  };
  feed.splice(0, feed.length,
    { ...message, id: authorizationA.source_message_id, content: "请调查导出" },
    { ...message, id: authorizationB.source_message_id, sequence: 2, content: "请调查告警" });
  items.splice(0, items.length, authorizationA, authorizationB);
  render(<App />);
  await openChannel();
  const sourceA = within((await screen.findByText("请调查导出")).closest("article")!);
  const sourceB = within((await screen.findByText("请调查告警")).closest("article")!);
  const openPreview = async (source: typeof sourceA) => fireEvent.click(await source.findByRole("button", { name: "查看授权预览" }));

  await openPreview(sourceA);
  const preview = within(screen.getByRole("region", { name: "策略" }));
  expect(await preview.findByRole("heading", { name: authorizationA.question.text })).toBeVisible();
  fireEvent.click(preview.getByRole("button", { name: "关闭详情" }));
  expect(screen.queryByRole("region", { name: "策略" })).toBeNull();
  await openPreview(sourceB);
  const panel = within(screen.getByRole("region", { name: "策略" }));
  expect(await panel.findByRole("heading", { name: authorizationB.question.text })).toBeVisible();
  const policyReads = () => reads.filter(path => path === `${c("p1")}/policy`).length;
  const beforeRefresh = policyReads();
  FakeSource.instances.at(-1)!.send("decision", "preview-refresh", { ...scope, entity_id: authorizationB.id });
  await waitFor(() => expect(policyReads()).toBeGreaterThan(beforeRefresh));
  const selected = within(panel.getByRole("heading", { name: authorizationB.question.text }).closest("article")!);
  fireEvent.click(selected.getByRole("radio", { name: "授权本次" }));
  fireEvent.click(selected.getByRole("button", { name: "提交答复" }));
  expect(await panel.findByText("答复已保存 · 授权本次")).toBeVisible();
  expect(writes).toEqual([expect.objectContaining({
    path: `${base}/me/decisions/${authorizationB.id}/answer`, body: { version: authorizationB.version, option_index: 0 },
  })]);
});

it("频道只保留策略入口，访问变更会刷新撤销记录", async () => {
  const { reads } = setup();
  render(<App />);
  await openChannel();
  fireEvent.click(within(screen.getByRole("navigation", { name: "频道工具" })).getByText("更多"));
  fireEvent.click(screen.getByRole("button", { name: "策略" }));
  expect(screen.queryByText("目录授权")).toBeNull();
  const grantReads = () => reads.filter(path => path.startsWith(`${c("p1")}/workspace-grants`)).length;
  await waitFor(() => expect(grantReads()).toBeGreaterThan(0));
  const before = grantReads();
  FakeSource.instances.at(-1)!.send("grant", "grant-created", { project_id: "p1", channel_id: "c1", entity_id: "g-new" });
  await waitFor(() => expect(grantReads()).toBeGreaterThan(before));
});

it("同版答复等待回执时只计入写入待确认，旧版写入不遮挡新的决定", async () => {
  setup();
  localStorage.setItem("aw:v1:writes", JSON.stringify(["d1", "d2"].map((id, i) => ({
    method: "POST", path: base + "/me/decisions/" + id + "/answer", key: id, body: { version: 4 - i, option_index: 0 },
  }))));
  render(<App />);
  await openChannel();
  expect(await screen.findByRole("status", { name: "待我处理：1" })).toBeVisible();
  expect(screen.getByRole("status", { name: "写入待确认：2" })).toBeVisible();
  expect(screen.getByRole("button", { name: "本频道待决" })).not.toHaveTextContent("1");
  expect(screen.queryByRole("button", { name: "查看待决事项" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
  const cards = await within(screen.getByRole("dialog", { name: "收件箱" })).findAllByRole("article");
  expect(within(cards.find(c => c.textContent?.includes("支付"))!).getByRole("button", { name: "重试原答复" })).toBeEnabled();
  expect(within(cards.find(c => c.textContent?.includes("结算"))!).getByRole("button", { name: "提交答复" })).toBeVisible();
});

it("无待确认写入时只保留设置中的核对入口，工作区仅一个关闭操作并归还焦点", async () => {
  setup();
  render(<App />);
  await openChannel();
  expect(screen.queryByRole("button", { name: "写入待确认" })).toBeNull();
  const settings = screen.getByRole("button", { name: "工作区设置" });
  fireEvent.click(settings);
  expect(screen.getByRole("button", { name: "写入待确认" })).toBeVisible();
  expect(screen.getByRole("heading", { name: "运行器状态" })).toBeVisible();
  expect(screen.queryByRole("button", { name: "关闭运行器状态" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "技能库" }));
  expect(screen.getByRole("button", { name: "技能库" })).toHaveAttribute("aria-current", "page");
  fireEvent.keyDown(screen.getByRole("button", { name: "聊天" }), { key: "Escape" });
  expect(settings).toHaveFocus();
  const projects = within(screen.getByRole("region", { name: "项目资料" }));
  expect(projects.getByRole("button", { name: "查看项目经验" })).toBeVisible();
  expect(projects.getByRole("button", { name: "查看项目技能" })).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "任务" }));
  fireEvent.click(await screen.findByRole("button", { name: "查看频道成果" }));
  expect(screen.getByRole("region", { name: "成果" })).toBeVisible();
});

it("聊天权限卡与任务和收件箱共用范围，拒绝只处理当前事项", async () => {
  const { items, writes } = setup();
  const item: Decision = {
    ...decision("p1", "permission"), kind: "authorization", task_revision: 1,
    question: {
      text: "允许修改项目吗？", action: "authorize_work", policy_operation: "workspace_write",
      requested_task: { title: "修复导出", workspace_write: true, assignee_member_id: author.id },
      options: [
        { label: "旧目录", effect: "authorize", member_id: duplicate.id },
        { label: "确认写入", effect: "authorize_project", member_id: author.id },
        { label: "继续讨论", effect: "dismiss" },
      ],
    },
    unavailable_option_indices: [0],
  };
  items.splice(0, items.length, item, { ...item, id: "different-project", project_id: "p2", question: { ...item.question, text: "另一个项目" } });
  render(<App />);
  const input = await openChannel();
  const chat = within(screen.getByRole("region", { name: "消息时间线" }));
  const permit = within(await chat.findByRole("group", { name: "权限申请" }));
  expect(permit.getByText("林青 · 前端")).toBeVisible();
  expect(permit.getByText("支付 · p1")).toHaveAttribute("title", "p1");
  expect(permit.getByText("当前项目 · 修改并测试")).toBeVisible();
  expect(permit.getByText("仅本任务，可随时撤销")).toBeVisible();
  expect(permit.queryByText("旧目录")).toBeNull();
  fireEvent.change(input, { target: { value: "保留这条消息" } });
  fireEvent.click(screen.getByRole("button", { name: "任务" }));
  fireEvent.click(await screen.findByRole("button", { name: /修复旧版 CSV 导出列顺序 · / }));
  const task = within(await screen.findByRole("region", { name: "任务详情" }));
  expect(await task.findByText("当前项目 · 修改并测试")).toBeVisible();
  expect(task.queryByText("另一个项目")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "收件箱" }));
  const inbox = within(screen.getByRole("dialog", { name: "收件箱" }));
  expect((await inbox.findAllByText("仅本任务，可随时撤销")).length).toBeGreaterThan(0);
  await closeInbox();
  expect(writes).toHaveLength(0);
  fireEvent.click(permit.getByRole("button", { name: "拒绝并继续讨论" }));
  await waitFor(() => expect(task.queryByText("允许修改项目吗？")).toBeNull());
  expect(writes).toEqual([expect.objectContaining({ path: base + "/me/decisions/permission/answer", body: { version: 4, option_index: 2 } })]);
  expect(chat.queryByRole("group", { name: "权限申请" })).toBeNull();
  expect(items[1].status).toBe("open");
  expect(input).toHaveValue("保留这条消息");
});

it("同名成员的授权选项显示角色并保留撤销前的原索引", async () => {
  const item: Decision = {
    ...decision("p1", "member-permission"), kind: "authorization",
    question: {
      text: "允许调查？", action: "authorize_work", policy_operation: "read_only_investigation",
      requested_task: { title: "核对告警" },
      options: [
        { label: "旧目录", effect: "authorize", member_id: author.id },
        { label: "授权本次只读调查 · 林青 · /workspace/reports", effect: "authorize", member_id: author.id },
        { label: "授权本次只读调查 · 林青 · /workspace/reports", effect: "authorize", member_id: duplicate.id },
      ],
    },
    unavailable_option_indices: [0],
  };
  const send = vi.fn().mockResolvedValue({ ...item, status: "answered", answer_option_index: 2 });
  render(<DecisionCard decision={item} inline members={[author, duplicate]} onAnswer={vi.fn()} request={send} />);
  expect(screen.queryByText("旧目录")).toBeNull();
  expect(screen.getByRole("button", { name: /林青 · \/workspace\/reports · 前端/ })).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: /林青 · \/workspace\/reports · 后端/ }));
  expect(await screen.findByText("答复已保存 · 授权本次只读调查 · 林青 · /workspace/reports")).toBeVisible();
  expect(send).toHaveBeenCalledWith(base + "/me/decisions/member-permission/answer", expect.objectContaining({
    method: "POST", body: { version: 4, option_index: 2 },
  }));
});
