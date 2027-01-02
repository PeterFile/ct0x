import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { setLocale } from "../../i18n";
import { stubDialogMethods } from "../../test/dialog";
import { readLocal, writeLocal } from "../../api/client";
import { draftStorageKey } from "../chat/draft";
import { useChatUploads } from "../chat/uploads";
import { RemoteComposer } from "./RemoteComposer";
import { RemoteClient } from "./RemoteClient";

stubDialogMethods();

const control = "/_client/control/";
const selected = { active: "primary", hosts: [{ id: "primary", name: "家里的主机" }, { id: "other", name: "书房" }] };
const channel = { project_id: "p", id: "c", name: "讨论" };
const pending = { id: "0123456789abcdef".repeat(4), name: "随身平板" };
const path = "/api/v1/direct-chats/b";
const original = { project_id: "", sender_id: "bot", source_kind: "agent_chat", created_at: "2026-12-25T15:25:00Z", id: "m", direct_chat_id: "b", sequence: 1, content: "原会话消息", inherited_author: "小林" };
const page = (items: unknown[]) => ({ items, next_cursor: "" });

type Team = { authorHost?: string; runHost?: string; authors?: boolean; groups?: boolean; id?: string; directory?: string; reference?: string; primary?: string };

function fixture(initial: object = selected, workspace = false, legacy = false, team?: Team) {
  const state = { status: initial, deny: false, archived: false, readOnly: false, pinned: true, lost: false, final: false };
  class Stream extends EventTarget {
    onopen?: () => void;
    onerror?: () => void;
    constructor() {
      super();
      streams.push(this);
    }
    close() {}
  }
  const streams: Stream[] = [];
  vi.stubGlobal("EventSource", Stream);
  const calls: string[] = [];
  const chats: { id: string; bot_id: string; title: string }[] = [];
  const fetch = vi.fn(async (url: string, options?: RequestInit): Promise<Response> => {
    calls.push(url);
    if (url === control + "status") return Response.json(state.status);
    if (url === control + "visibility" && options?.method === "POST") return new Response(null, { status: 204 });
    if (url === control + "scan" || url === control + "import") {
      state.status = { ...initial, pending };
      return new Response(null, { status: 202 });
    }
    if (url === control + "cancel" || url === control + "switch") {
      state.status = initial;
      return new Response(null, { status: 204 });
    }
    if (workspace && options?.method === "POST" && url === path + "/messages") {
      if (state.lost) throw new Error("断线");
      const { content } = JSON.parse(options.body as string);
      return Response.json({ message: { ...original, inherited_author: undefined, id: "new", sequence: 3, sender_id: "user", source_kind: "local_user_chat", content } });
    }
    if (workspace && options?.method === "POST" && url === "/api/v1/bots/bot/primary-chat") {
      const primary = { team_host_id: team?.id, id: "main", bot_id: "bot", title: "主会话", bot_name: "小林" };
      chats.push(primary);
      return Response.json(primary);
    }
    if (workspace && options?.method === "POST" && url === "/api/v1/direct-chats/branches") {
      const { source, bot_id, title } = JSON.parse(options.body as string);
      const created = { team_host_id: team?.id, id: "child", bot_id, title, bot_name: "小林", unread: 0, through_message_id: "copy", last_message_id: "copy",
        branch: { source, source_title: "校对", anchor_message_id: "copy", message_count: 2 } };
      chats.push(created);
      return Response.json(created);
    }
    if (workspace && options?.method === "PUT" && url === "/api/v1/conversations/pin") {
      const target = JSON.parse(options.body as string);
      state.pinned = target.pinned;
      return Response.json(target);
    }
    if (options?.method !== "GET") return new Response(null, { status: 405 });
    if (state.deny) return new Response(null, { status: 403 });
    if (team?.authors) {
      const base = "/api/v1/projects/p/channels/c";
      const scope = { project_id: "p", channel_id: "c" };
      const origin = { ...scope, team_host_id: team.authorHost ?? team.id };
      if (url === base + "/bot-group/members?limit=100") return Response.json(page([
        { ...origin, id: "old", bot_id: "bot-0", name: "成员0", status: "left" },
        { ...origin, id: "current", bot_id: "bot-0", name: "成员0", status: "active" },
        { ...origin, id: "peer", bot_id: "bot-1", name: "成员1", status: "active" },
      ]));
      if (url === "/api/v1/me/agent-runs?project_id=p&channel_id=c&limit=5") return Response.json(page([
        { id: "run", state: "succeeded", team_host_id: team.runHost ?? team.id, member_name: "成员1", member_id: "peer" },
      ]));
      if (url === base + "/messages?limit=50") {
        const message = { ...scope, source_kind: "member", created_at: original.created_at };
        return Response.json(page([
          { ...message, id: "joined", sender_id: "old", sequence: 1, source_kind: "platform", content: "成员0 加入了群聊" },
          { ...message, id: "first", sender_id: "old", sequence: 2, content: "退出前正文" },
          { ...message, id: "second", sender_id: "current", sequence: 3, content: "重入后正文", reply_to_message_id: "first" },
          { ...message, id: "send", sender_id: "user", sequence: 4, source_kind: "local_user_chat",
            content: "请成员1协助", recipient_member_ids: ["old"], route: { status: "resolved",
              delivery_outcomes: [{ status: "delivered", recipient_member_id: "old" }, { status: "failed", recipient_member_id: "peer" }] } },
        ]));
      }
    }
    switch (url) {
      case "/api/v1/remote-access": return legacy ? new Response(null, { status: 404 }) : Response.json({
        workspace, team_workspace: team ? true : undefined, team_host_id: workspace ? team?.id : undefined,
        team_groups: team?.groups, team_group_authors: team?.authors, team_name: team?.groups ? "协作组" : undefined,
      });
      case "/api/v1/me/inbox": return Response.json([]);
      case "/api/v1/projects/p/channels/c/members?limit=100": return Response.json(page([{ id: "a", name: "小林", status: "active" }]));
      case "/api/v1/conversations": return Response.json({
        team_host_id: team?.directory ?? team?.id,
        bots: team?.groups ? Array.from({ length: 7 }, (_, i) => ({
          id: "bot-" + i, name: "成员" + i, team_host_id: team.id, public_role: "核对资料",
        })) : [{ id: "bot", name: "小林", team_host_id: team?.reference ?? team?.id, primary_chat_id: team?.primary }],
        items: [...chats.map(chat => ({ direct_chat_id: chat.id })), { channel: team?.authors ? { ...channel, bot_group: true } : channel }, { direct_chat_id: "b", pinned: state.pinned }] });
      case "/api/v1/projects?limit=100": return Response.json(page([{ id: "p", name: "项目甲", archived_at: state.archived ? original.created_at : undefined }]));
      case "/api/v1/direct-chats?limit=100": return Response.json(page([...chats, {
        id: "b", title: "校对", read_only: state.readOnly, bot_id: "bot", bot_name: "小林", branch: { source_title: "原始讨论", anchor_message_id: "m" },
      }]));
      case "/api/v1/direct-chats/main/messages?limit=50":
      case "/api/v1/direct-chats/child/messages?limit=50": return Response.json(page([]));
      case "/api/v1/direct-chats/main/activity":
      case "/api/v1/direct-chats/child/activity": return Response.json({});
      case path + "/messages?limit=50": return Response.json({ items: [{ ...original, id: "n", sequence: 2, content: "分支消息" }], next_cursor: "next" });
      case path + "/messages?limit=50&before=next": return Response.json(page([original]));
      case path + "/messages?limit=50&after_sequence=2": return Response.json(page(state.final
        ? [{ ...original, id: "confirmed", sequence: 3, content: "正式结论" }] : []));
      case path + "/activity": return Response.json(state.final ? { state: "succeeded" } : { state: "running", text: "检查最后一页" });
      case "/api/v1/projects/p/channels/c/messages?limit=50": return Response.json(page([]));
      case "/api/v1/me/agent-runs?project_id=p&channel_id=c&limit=5": return Response.json(page([{ state: "failed", member_name: "小李" }]));
      default: return new Response(null, { status: 404 });
    }
  });
  vi.stubGlobal("fetch", fetch);
  render(<RemoteClient />);
  return { state, calls, fetch, streams };
}

function visibility(hidden: boolean) {
  Object.defineProperty(document, "hidden", { value: hidden, configurable: true });
  fireEvent(document, new Event("visibilitychange"));
}

afterEach(() => {
  localStorage.clear();
  Reflect.deleteProperty(document, "hidden");
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("配对前切换界面语言保留设备名称，不向主机或配置存储写入", async () => {
  const { calls } = fixture({ hosts: [], camera: true, error: "配对已过期，请在主机重新生成二维码" });
  fireEvent.change(await screen.findByLabelText("本机名称"), { target: { value: pending.name } });
  try {
    fireEvent.click(screen.getByRole("button", { name: "English" }));
    expect(await screen.findByRole("heading", { name: "Connect to a host" })).toBeVisible();
    expect(screen.getByLabelText("Device name")).toHaveValue(pending.name);
    expect(screen.getByRole("button", { name: "Scan to pair" })).toBeEnabled();
    expect(screen.getByRole("alert")).toHaveTextContent("Pairing expired. Generate a new QR code on the host.");
    expect(localStorage.getItem("aw:v1:locale")).toBeNull();
    expect(calls).toEqual([control + "status"]);
    fireEvent.click(screen.getByRole("button", { name: "简体中文" }));
    expect(await screen.findByLabelText("本机名称")).toHaveValue(pending.name);
  } finally {
    await act(async () => { await setLocale("zh-CN"); });
  }
});

it("扫码前不请求业务，等待时核对名称和完整指纹，取消后允许导入图片", async () => {
  const { fetch, calls } = fixture({ hosts: [], camera: true });
  fireEvent.change(await screen.findByLabelText("本机名称"), { target: { value: pending.name } });
  fireEvent.click(screen.getByText("扫码配对"));
  expect(await screen.findByText(pending.id)).toBeVisible();
  expect(screen.getByText(pending.name)).toBeVisible();
  expect(fetch).toHaveBeenCalledWith(control + "scan", expect.objectContaining({ method: "POST", body: JSON.stringify({ name: pending.name }) }));
  fireEvent.click(screen.getByText("取消配对"));
  const image = new File(["test"], "test.png", { type: "image/png" });
  fireEvent.change(await screen.findByLabelText("选择二维码图片"), { target: { files: [image] } });
  expect(await screen.findByText(pending.id)).toBeVisible();
  expect(fetch).toHaveBeenCalledWith(control + "import", expect.objectContaining({
    body: image, headers: { "Content-Type": "image/png", "X-Device-Name": encodeURIComponent(pending.name) },
  }));
  expect(calls.every(call => call.startsWith(control))).toBe(true);
});

it("按置顶显示统一会话，只读加载所选私聊分支、较早历史和频道运行状态", async () => {
  const { calls, fetch } = fixture();
  fireEvent.click(await screen.findByText("校对"));
  const list = screen.getByRole("navigation", { name: "会话" });
  expect(within(list).getAllByRole("button")[0]).toHaveTextContent("校对");
  expect(await screen.findByText("检查最后一页")).toBeVisible();
  expect(screen.getByText("分支消息")).toBeVisible();
  expect(screen.getByText(/分支来源/)).toHaveTextContent("原始讨论");
  fireEvent.click(screen.getByText("查看更早消息"));
  expect(await screen.findByText("原会话消息")).toBeVisible();
  expect(calls.some(call => call.includes("agent-runs"))).toBe(false);
  fireEvent.click(screen.getByLabelText("返回会话列表"));
  fireEvent.click(screen.getByText("讨论"));
  expect(await screen.findByText("小李 失败")).toBeVisible();
  expect(screen.getByText("暂无消息")).toBeVisible();
  expect(screen.queryByText("原会话消息")).toBeNull();
  expect(fetch.mock.calls.every(([, options]) => options?.method === "GET")).toBe(true);
  expect(new Set(calls)).toEqual(new Set([
    control + "status", "/api/v1/remote-access", "/api/v1/conversations", "/api/v1/projects?limit=100", "/api/v1/direct-chats?limit=100",
    path + "/messages?limit=50", path + "/messages?limit=50&before=next", path + "/activity",
    "/api/v1/projects/p/channels/c/messages?limit=50", "/api/v1/me/agent-runs?project_id=p&channel_id=c&limit=5",
  ]));
});

it("退后台停止刷新，回前台重验时主机拒绝访问会清空详情", async () => {
  const { calls, state } = fixture();
  fireEvent.click(await screen.findByText("校对"));
  await screen.findByText("分支消息");
  vi.useFakeTimers();
  visibility(true);
  const count = calls.length;
  await act(() => vi.advanceTimersByTimeAsync(30000));
  expect(calls).toHaveLength(count);
  state.deny = true;
  vi.useRealTimers();
  visibility(false);
  await waitFor(() => expect(screen.queryByText("分支消息")).toBeNull());
  expect((await screen.findAllByText(/主机拒绝访问/)).length).toBeGreaterThan(0);
});

it("只读设备切到后台停止路径刷新，回到前台重新确认路径，主机列表也显示当前路径", async () => {
  const { state, fetch, calls } = fixture({ ...selected, path: "direct" });
  fireEvent.click(await screen.findByText("校对"));
  await screen.findByText("分支消息");
  expect(screen.getByText("公网直连")).toBeVisible();
  expect(screen.queryByLabelText("发送")).toBeNull();
  visibility(true);
  await waitFor(() => expect(fetch).toHaveBeenCalledWith(control + "visibility", expect.objectContaining({
    method: "POST", mode: "same-origin", redirect: "error", body: JSON.stringify({ visible: false }),
  })));
  const count = calls.length;
  vi.useFakeTimers();
  await act(() => vi.advanceTimersByTimeAsync(30000));
  expect(calls).toHaveLength(count);
  vi.useRealTimers();
  state.status = { ...selected, path: "lan" };
  visibility(false);
  expect(await screen.findByText("局域网")).toBeVisible();
  expect(screen.queryByText("公网直连")).toBeNull();
  expect(screen.getByText("分支消息")).toBeVisible();
  expect(fetch.mock.calls.filter(([, init]) => init?.method === "POST").map(([url, init]) => [url, JSON.parse(String(init?.body))]))
    .toEqual([true, false, true].map(visible => [control + "visibility", { visible }]));
  fireEvent.click(screen.getByText("切换主机"));
  expect(screen.getByRole("button", { name: /家里的主机/ })).toHaveTextContent("局域网");
  expect(screen.getByRole("button", { name: "书房" })).not.toHaveTextContent("局域网");
  expect(localStorage.getItem("aw:v1:writes")).toBeNull();
});

it("只读页与主机列表仅在路径确认后显示自管中继，授权标记和错误状态不能代替实际路径", async () => {
  vi.useFakeTimers();
  let app!: ReturnType<typeof fixture>;
  await act(async () => { app = fixture({ ...selected, path: "direct", relay: true }); });
  await act(async () => { fireEvent.click(screen.getByText("校对")); });
  expect(screen.getByText("公网直连")).toBeVisible();
  expect(screen.queryByText("自管中继")).toBeNull();
  const reason = "公网配置不一致，请回到局域网更新配置。";
  app.state.status = { ...selected, path: "relay", path_error: reason };
  await act(() => vi.advanceTimersByTimeAsync(3000));
  expect(screen.getByText("路径待确认")).toBeVisible();
  expect(screen.getByText(reason)).toBeVisible();
  expect(screen.queryByText("自管中继")).toBeNull();
  app.state.status = { ...selected, path: "relay" };
  await act(() => vi.advanceTimersByTimeAsync(3000));
  expect(screen.getByText("自管中继")).toBeVisible();
  expect(screen.queryByText(reason)).toBeNull();
  expect(screen.getByText("分支消息")).toBeVisible();
  expect(screen.queryByLabelText("发送")).toBeNull();
  fireEvent.click(screen.getByText("切换主机"));
  expect(screen.getByRole("button", { name: /家里的主机/ })).toHaveTextContent("自管中继");
  expect(screen.getByRole("button", { name: "书房" })).not.toHaveTextContent("自管中继");
});

it("会话在中继、直连和局域网之间切换时保留草稿，断流后不沿用旧的中继状态", async () => {
  vi.useFakeTimers();
  let app!: ReturnType<typeof fixture>;
  await act(async () => { app = fixture({ ...selected, path: "relay" }, true); });
  await act(async () => { app.streams[0].onopen?.(); });
  await act(async () => { fireEvent.click(screen.getByText("校对")); });
  const input = screen.getByLabelText("消息内容");
  fireEvent.change(input, { target: { value: "未发送草稿" } });
  expect(screen.getByText("自管中继")).toBeVisible();
  for (const [route, label] of [["direct", "公网直连"], ["lan", "局域网"], ["relay", "自管中继"]]) {
    app.state.status = { ...selected, path: route };
    await act(() => vi.advanceTimersByTimeAsync(3000));
    expect(screen.getByText(label)).toBeVisible();
    expect(screen.getByLabelText("消息内容")).toBe(input);
    expect(input).toHaveValue("未发送草稿");
  }
  expect(app.streams).toHaveLength(1);
  act(() => app.streams[0].onerror?.());
  expect(screen.queryByText("自管中继")).toBeNull();
  expect(screen.getByText("正在重连")).toBeVisible();
  expect(screen.getByLabelText("发送")).toBeDisabled();
  expect(app.fetch.mock.calls.filter(([url, options]) => url.startsWith("/api/") && options?.method !== "GET")).toEqual([]);
});

it("只读设备回前台时主机尚未恢复，重连后停留在原来的历史页", async () => {
  vi.useFakeTimers();
  let app!: ReturnType<typeof fixture>;
  await act(async () => { app = fixture({ ...selected, path: "lan" }); });
  await act(async () => { fireEvent.click(screen.getByText("校对")); });
  await act(async () => { fireEvent.click(screen.getByText("查看更早消息")); });
  const timeline = screen.getByRole("region", { name: "消息时间线" });
  const upstream = app.fetch.getMockImplementation()!;
  app.fetch.mockImplementation(async (url, options) =>
    url.startsWith("/api/") ? new Response(null, { status: 502 }) : upstream(url, options));
  await act(async () => { visibility(true); visibility(false); });
  expect(screen.getByText("正在重连")).toBeVisible();
  expect(within(timeline).getByText("原会话消息")).toBeVisible();
  app.fetch.mockImplementation(upstream);
  app.state.status = { ...selected, path: "direct" };
  await act(() => vi.advanceTimersByTimeAsync(3000));
  expect(screen.getByText("公网直连")).toBeVisible();
  expect(screen.getByRole("region", { name: "消息时间线" })).toBe(timeline);
  expect(within(timeline).getByText("原会话消息")).toBeVisible();
  expect(screen.queryByText("分支消息")).toBeNull();
});

it("前台轮询只更新路径，重连失败显示原因，恢复后保留当前会话和草稿", async () => {
  vi.useFakeTimers();
  let app!: ReturnType<typeof fixture>;
  await act(async () => { app = fixture({ ...selected, path: "lan" }, true); });
  await act(async () => { app.streams[0].onopen?.(); });
  await act(async () => { fireEvent.click(screen.getByText("校对")); });
  const input = screen.getByLabelText("消息内容");
  fireEvent.change(input, { target: { value: "跨网草稿" } });
  expect(screen.getByText("局域网")).toBeVisible();
  const reason = "暂时无法直连，请回到局域网更新配置。";
  app.state.status = { ...selected, path: "unreachable", path_error: reason };
  await act(() => vi.advanceTimersByTimeAsync(3000));
  expect(screen.getByText("主机不可达")).toBeVisible();
  expect(screen.getByText(reason)).toBeVisible();
  expect(screen.queryByText("公网直连")).toBeNull();
  app.state.status = { ...selected, path: "direct" };
  await act(() => vi.advanceTimersByTimeAsync(3000));
  expect(screen.getByText("公网直连")).toBeVisible();
  expect(screen.queryByText(reason)).toBeNull();
  expect(screen.getByLabelText("消息内容")).toBe(input);
  expect(input).toHaveValue("跨网草稿");
  expect(app.streams).toHaveLength(1);
  expect(app.fetch.mock.calls.filter(([url, options]) => url.startsWith("/api/") && options?.method !== "GET")).toEqual([]);
  act(() => app.streams[0].onerror?.());
  expect(screen.queryByText("公网直连")).toBeNull();
  expect(screen.getByText("正在重连")).toBeVisible();
  expect(screen.getByLabelText("发送")).toBeDisabled();
});

it("初次连接失败时显示路径与恢复办法，未知路径不冒充公网直连", async () => {
  const reason = "无法验证主机身份，请先检查配对状态。";
  let status = { ...selected, path: "unreachable", path_error: reason };
  vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    if (url === control + "status") return Response.json(status);
    if (url === control + "visibility") return new Response(null, { status: 204 });
    return new Response(null, { status: 502 });
  }));
  render(<RemoteClient />);
  await waitFor(() => expect(screen.getByText("连接中断，正在重连")).toBeVisible());
  expect(screen.getByText("主机不可达")).toBeVisible();
  expect(screen.getByText(reason)).toBeVisible();
  status = { ...selected, path: "unknown", path_error: "" };
  visibility(false);
  await waitFor(() => expect(screen.queryByText(reason)).toBeNull());
  expect(screen.queryByText("公网直连")).toBeNull();
  expect(screen.getByRole("button", { name: "重试" })).toBeEnabled();
});

it("切换主机先清空旧会话，等待新窗口，旧页面不能显示新身份", async () => {
  const { state, fetch } = fixture();
  fireEvent.click(await screen.findByText("校对"));
  await screen.findByText("分支消息");
  fireEvent.click(screen.getByText("切换主机"));
  expect(screen.queryByText("分支消息")).toBeNull();
  expect(screen.queryByText("扫码配对")).toBeNull();
  fireEvent.click(screen.getByText("书房"));
  await screen.findByText("正在切换主机…");
  expect(fetch).toHaveBeenCalledWith(control + "switch", expect.objectContaining({ method: "POST", body: '{"id":"other"}' }));
  state.status = { ...selected, active: "other" };
  visibility(false);
  expect(await screen.findByText(/已切换主机/)).toBeVisible();
  expect(screen.queryByText("只读会话")).toBeNull();
});

async function connected(team?: Team) {
  const app = fixture(selected, true, false, team);
  await waitFor(() => expect(app.streams).toHaveLength(1));
  expect(app.calls).toEqual([control + "status", "/api/v1/remote-access"]);
  act(() => app.streams[0].onopen?.());
  await screen.findByText("校对");
  return app;
}

it("团队目录按主机绑定旧主会话与分支，断线清空选择并保留写入来源", async () => {
  const { fetch, streams } = await connected({ id: "team-a", primary: "main" });
  expect(screen.getByText("团队专用主机")).toBeVisible();
  expect(screen.queryByRole("button", { name: "新建团队群聊" })).toBeNull();
  expect(screen.getByText(/获准设备共享整个工作区/)).toHaveTextContent("私聊记录");
  fireEvent.click(screen.getByText("校对"));
  fireEvent.click(await screen.findByLabelText("从此消息创建分支"));
  const dialog = await screen.findByRole("dialog");
  fireEvent.change(within(dialog).getByLabelText("分支名称（可选）"), { target: { value: "核对清单" } });
  fireEvent.click(within(dialog).getByRole("button", { name: "创建分支" }));
  await screen.findByRole("heading", { name: "核对清单" });
  expect(fetch).toHaveBeenCalledWith("/api/v1/direct-chats/branches", expect.objectContaining({
    method: "POST", body: JSON.stringify({ source: { direct_chat_id: "b", message_id: "n" }, bot_id: "bot", team_host_id: "team-a", title: "核对清单" }),
  }));
  fireEvent.click(screen.getByRole("button", { name: "选择团队 Bot" }));
  fireEvent.click(within(await screen.findByRole("dialog", { name: "选择团队 Bot" })).getByRole("button", { name: "小林" }));
  expect(await screen.findByRole("heading", { name: "主会话" })).toBeVisible();
  expect(fetch).toHaveBeenCalledWith("/api/v1/bots/bot/primary-chat", expect.objectContaining({
    method: "POST", body: JSON.stringify({ team_host_id: "team-a" }),
  }));
  fireEvent.click(screen.getByRole("button", { name: "选择团队 Bot" }));
  await screen.findByRole("dialog", { name: "选择团队 Bot" });
  act(() => streams[0].onerror?.());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(screen.queryByRole("heading", { name: "主会话" })).toBeNull();
  expect(screen.getByRole("button", { name: "选择团队 Bot" })).toBeDisabled();
});

it.each([{ directory: "team-b" }, { reference: "team-b" }])("拒绝来自其他主机的目录或 Bot 引用 %o", async patch => {
  const app = fixture(selected, true, false, { id: "team-a", ...patch });
  await waitFor(() => expect(app.streams).toHaveLength(1));
  act(() => app.streams[0].onopen?.());
  expect(await screen.findByText(/Bot 目录与当前主机不符/)).toBeVisible();
  expect(screen.getByRole("button", { name: "选择团队 Bot" })).toBeDisabled();
  expect(screen.queryByText("小林")).toBeNull();
  expect(screen.queryByText("校对")).toBeNull();
  expect(app.fetch.mock.calls.every(([, options]) => options?.method === "GET")).toBe(true);
});

it("团队授权缺失主机身份时不降级为个人目录", async () => {
  const app = fixture(selected, true, false, {});
  expect(await screen.findByText(/无法确认团队主机身份/)).toBeVisible();
  expect(screen.queryByLabelText("打开 Bot 私聊")).toBeNull();
  expect(app.calls).toEqual([control + "status", "/api/v1/remote-access"]);
});

it("团队只读设备明确标出共享范围且不显示 Bot 选择入口", async () => {
  const app = fixture(selected, false, false, { id: "team-a" });
  expect(await screen.findByText(/本设备仅可查看/)).toHaveTextContent("私聊记录");
  await screen.findByText("校对");
  expect(screen.queryByRole("button", { name: "选择团队 Bot" })).toBeNull();
  expect(screen.queryByLabelText("打开 Bot 私聊")).toBeNull();
  expect(app.fetch.mock.calls.every(([, options]) => options?.method === "GET")).toBe(true);
});

it.each([
  { workspace: true, team: { id: "team-a" } },
  { workspace: true, team: undefined },
  { workspace: false, team: undefined },
])("远端工作区模式 %o 按发送人区分交接回报，不把只读交接误报成项目删除", async ({ workspace, team }) => {
  const app = fixture(selected, workspace, false, team);
  const chats = [
    { id: "b", title: "原聊", bot_id: "bot", bot_name: "小林" },
    { id: "peer-chat", title: "交接记录", bot_id: "peer", bot_name: "小圆", read_only: true, handoff: true },
  ];
  vi.stubGlobal("fetch", async (url: string, options?: RequestInit) => {
    if (url === "/api/v1/conversations") return Response.json({
      team_host_id: team?.id,
      bots: workspace ? chats.map(chat => ({ id: chat.bot_id, name: chat.bot_name, team_host_id: team?.id })) : [],
      items: chats.map(chat => ({ direct_chat_id: chat.id })),
    });
    if (url === "/api/v1/direct-chats?limit=100") return Response.json(page(chats));
    if (url === path + "/messages?limit=50") return Response.json(page(["peer", "unknown-peer", "bot"].map((sender_id, index) => ({
      ...original, id: "report" + index, inherited_author: undefined, source_kind: "member", sender_id,
      sequence: index + 1, content: ["同伴回报", "未知回报", "本聊回复"][index],
    }))));
    if (url === "/api/v1/direct-chats/peer-chat/messages?limit=50") return Response.json(page([
      { ...original, direct_chat_id: "peer-chat", sender_id: "peer", inherited_author: undefined, source_kind: "member", content: "收件会话" },
    ]));
    if (url === "/api/v1/direct-chats/peer-chat/activity") return Response.json({});
    return app.fetch(url, options);
  });
  if (workspace) {
    await waitFor(() => expect(app.streams).toHaveLength(1));
    act(() => app.streams[0].onopen?.());
  }
  fireEvent.click(await screen.findByText("原聊"));
  for (const [text, name] of [["同伴回报", "小圆"], ["未知回报", "unknown-peer"], ["本聊回复", "小林"]]) {
    const row = (await screen.findByText(text)).closest("article")!;
    expect(within(row).getByText(name)).toBeVisible();
  }
  fireEvent.click(screen.getByText("交接记录"));
  expect(await screen.findByText("收件会话")).toBeVisible();
  if (workspace) expect(screen.getByText("此交接会话仅供核对，请在原私聊继续。")).toBeVisible();
  expect(screen.queryByText(/关联项目已永久删除/)).toBeNull();
  expect(screen.queryByLabelText("消息内容")).toBeNull();
  expect(screen.queryByLabelText("从此消息创建分支")).toBeNull();
});

it("打开可用私聊后能输入消息和发起分支", async () => {
  await connected();
  fireEvent.click(await screen.findByText("校对"));
  await screen.findByText("分支消息");
  expect(screen.getByRole("textbox", { name: "消息内容" })).toBeEnabled();
  expect(screen.getByRole("button", { name: "从此消息创建分支" })).toBeEnabled();
});

it("保留每个会话的草稿，输入法确认不发送，已确认的原文只显示一次", async () => {
  const { fetch } = await connected();
  fireEvent.click(screen.getByText("校对"));
  const draft = screen.getByLabelText("消息内容");
  fireEvent.change(draft, { target: { value: "私聊内容" } });
  fireEvent.compositionStart(draft);
  fireEvent.keyDown(draft, { key: "Enter" });
  fireEvent.compositionEnd(draft);
  expect(fetch.mock.calls.some(([, opts]) => opts?.method === "POST")).toBe(false);
  fireEvent.click(screen.getByText("讨论"));
  expect(screen.getByLabelText("消息内容")).toHaveValue("");
  fireEvent.change(screen.getByLabelText("消息内容"), { target: { value: "频道草稿" } });
  fireEvent.click(screen.getByText("校对"));
  expect(screen.getByLabelText("消息内容")).toHaveValue("私聊内容");
  fireEvent.click(screen.getByRole("button", { name: "发送" }));
  await waitFor(() => expect(screen.getByLabelText("消息内容")).toHaveValue(""));
  expect(screen.getAllByText("私聊内容")).toHaveLength(1);
  expect(fetch.mock.calls.filter(([, opts]) => opts?.method === "POST")).toEqual([
    [path + "/messages", expect.objectContaining({ body: JSON.stringify({ content: "私聊内容" }) })],
  ]);
  fireEvent.click(screen.getByText("讨论"));
  expect(screen.getByLabelText("消息内容")).toHaveValue("频道草稿");
});

it("按主机排序，明确传置顶目标，另一端退役后不能再发送或建分支", async () => {
  const { state, fetch, streams } = await connected();
  fireEvent.click(screen.getByText("校对"));
  expect(within(screen.getByRole("navigation")).getAllByRole("button")[0]).toHaveTextContent("校对");
  fireEvent.click(screen.getByLabelText("取消置顶"));
  await screen.findByLabelText("置顶会话");
  expect(fetch).toHaveBeenCalledWith("/api/v1/conversations/pin", expect.objectContaining({
    method: "PUT", body: JSON.stringify({ direct_chat_id: "b", pinned: false }),
  }));
  expect(within(screen.getByRole("navigation")).getAllByRole("button")[0]).toHaveTextContent("讨论");
  state.readOnly = true;
  act(() => {
    streams[0].dispatchEvent(new MessageEvent("direct_chat", { data: JSON.stringify({ type: "direct_chat", entity_id: "b", id: "epoch.1" }) }));
  });
  expect(await screen.findByText(/关联项目已永久删除/)).toBeVisible();
  expect(screen.getByText("分支消息")).toBeVisible();
  expect(screen.queryByLabelText("消息内容")).toBeNull();
  expect(screen.queryByLabelText("从此消息创建分支")).toBeNull();
});

it("主机拒收消息后可关闭错误通知，保留草稿并能再次发送", async () => {
  const { fetch } = await connected();
  fireEvent.click(screen.getByText("校对"));
  await screen.findByText("分支消息");
  const draft = screen.getByLabelText("消息内容");
  fireEvent.change(draft, { target: { value: "留给主机" } });
  fetch.mockResolvedValueOnce(Response.json({ error: { message: "项目已归档" } }, { status: 403 }));
  fireEvent.click(screen.getByLabelText("发送"));
  const failure = await screen.findByRole("alert");
  expect(failure).toHaveTextContent("项目已归档");
  expect(draft.closest("form")).not.toContainElement(failure);
  fireEvent.click(within(failure).getByRole("button", { name: "关闭通知" }));
  expect(screen.queryByText("项目已归档")).toBeNull();
  expect(draft).toHaveValue("留给主机");
  expect(screen.getByLabelText("发送")).toBeEnabled();
});

it("掉线保留当前草稿，恢复前不发送，结果未知时不重复提交", async () => {
  const { streams, fetch, state } = await connected();
  fireEvent.click(screen.getByText("校对"));
  const draft = screen.getByLabelText("消息内容");
  fireEvent.change(draft, { target: { value: "只发一条" } });
  act(() => streams[0].onerror?.());
  expect(screen.getByLabelText("发送")).toBeDisabled();
  expect(draft).toHaveValue("只发一条");
  fireEvent(window, new Event("online"));
  act(() => streams.at(-1)?.onopen?.());
  state.lost = true;
  fireEvent.click(screen.getByLabelText("发送"));
  await waitFor(() => expect(screen.getByLabelText("发送")).toBeDisabled());
  fireEvent.keyDown(draft, { key: "Enter" });
  expect(draft).toHaveValue("只发一条");
  expect(fetch.mock.calls.filter(([url]) => url === path + "/messages")).toHaveLength(1);
});

it("旧主机不识别操作权限时只展示原有读取入口", async () => {
  const { streams, calls } = fixture(selected, false, true);
  fireEvent.click(await screen.findByText("校对"));
  await screen.findByText("分支消息");
  expect(streams).toHaveLength(0);
  expect(calls).not.toContain("/api/v1/me/inbox");
  expect(screen.queryByLabelText("发送")).toBeNull();
});

it("按源消息创建纯历史分支，随后打开同一个 Bot 仍走主会话", async () => {
  const { fetch } = await connected();
  fireEvent.click(screen.getByText("校对"));
  fireEvent.click(await screen.findByLabelText("从此消息创建分支"));
  const dialog = await screen.findByRole("dialog");
  fireEvent.change(within(dialog).getByLabelText("分支名称（可选）"), { target: { value: "核对清单" } });
  fireEvent.click(within(dialog).getByRole("button", { name: "创建分支" }));
  expect(await screen.findByRole("heading", { name: "核对清单" })).toBeVisible();
  expect(fetch).toHaveBeenCalledWith("/api/v1/direct-chats/branches", expect.objectContaining({
    method: "POST", body: JSON.stringify({ source: { direct_chat_id: "b", message_id: "n" }, bot_id: "bot", title: "核对清单" }),
  }));
  fireEvent.click(screen.getByLabelText("打开 Bot 私聊"));
  fireEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "小林" }));
  expect(await screen.findByRole("heading", { name: "主会话" })).toBeVisible();
  expect(fetch).toHaveBeenCalledWith("/api/v1/bots/bot/primary-chat", expect.objectContaining({ method: "POST", body: "{}" }));
});

it("活动快照只显示临时文字，私聊事件只刷新当前会话与列表", async () => {
  const { calls, streams, state } = await connected();
  fireEvent.click(screen.getByText("校对"));
  await screen.findByText("检查最后一页");
  const timeline = screen.getByRole("region", { name: "消息时间线" });
  expect(within(timeline).queryByText("检查最后一页")).toBeNull();
  const before = calls.length;
  state.final = true;
  act(() => {
    streams[0].dispatchEvent(new MessageEvent("direct_chat", { data: JSON.stringify({ type: "direct_chat", entity_id: "b", id: "epoch.1" }) }));
  });
  expect(await within(timeline).findByText("正式结论")).toBeVisible();
  await waitFor(() => expect(screen.queryByText("检查最后一页")).toBeNull());
  expect(calls.slice(before)).toContain(path + "/messages?limit=50&after_sequence=2");
  expect(calls.slice(before)).not.toContain("/api/v1/projects?limit=100");
  expect(calls.slice(before)).not.toContain("/api/v1/me/inbox");
});

it("主机归档或恢复项目后，已打开的频道随项目切换只读状态", async () => {
  const { streams, state } = await connected();
  fireEvent.click(screen.getByText("讨论"));
  expect(await screen.findByLabelText("消息内容")).toBeEnabled();
  const stream = streams.at(-1)!;
  act(() => stream.onopen?.());
  const archive = (archived: boolean) => {
    state.archived = archived;
    act(() => stream.dispatchEvent(new MessageEvent("project", {
      data: JSON.stringify({ type: "project", project_id: "p", id: archived ? "epoch.2" : "epoch.3" }),
    })));
  };
  archive(true);
  await waitFor(() => expect(screen.getByLabelText("置顶会话")).toBeDisabled());
  expect(screen.queryByLabelText("消息内容")).toBeNull();
  archive(false);
  expect(await screen.findByLabelText("消息内容")).toBeEnabled();
  expect(screen.getByLabelText("置顶会话")).toBeEnabled();
});

it("待确认的置顶和分支仅阻止原会话及原消息锚点", async () => {
  const original = [
    { key: "pending-pin", path: "/api/v1/conversations/pin", method: "PUT", body: { project_id: "p", channel_id: "c", pinned: true } },
    { key: "pending-branch", path: "/api/v1/direct-chats/branches", method: "POST", body: { bot_id: "bot", source: { direct_chat_id: "b", message_id: "n" } } },
  ];
  localStorage.setItem("aw:v1:writes", JSON.stringify(original));
  const { fetch } = await connected();
  fireEvent.click(screen.getByText("讨论"));
  expect(screen.getByLabelText("置顶会话")).toBeDisabled();
  fireEvent.click(screen.getByText("校对"));
  fireEvent.click(screen.getByLabelText("取消置顶"));
  await screen.findByLabelText("置顶会话");
  expect(screen.getByLabelText("从此消息创建分支")).toBeDisabled();
  fireEvent.click(screen.getByText("查看更早消息"));
  await screen.findByText("原会话消息");
  fireEvent.click(within(document.querySelector<HTMLElement>('article[data-message="m"]')!).getByLabelText("从此消息创建分支"));
  const dialog = await screen.findByRole("dialog");
  fireEvent.change(within(dialog).getByLabelText("分支名称（可选）"), { target: { value: "另一处锚点" } });
  fireEvent.click(within(dialog).getByRole("button", { name: "创建分支" }));
  await screen.findByRole("heading", { name: "另一处锚点" });
  expect(fetch.mock.calls.filter(([, opts]) => opts?.method !== "GET").map(([url]) => url))
    .toEqual(["/api/v1/conversations/pin", "/api/v1/direct-chats/branches"]);
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual(original);
});

it("消息结果未知时保留原键，允许继续发不同正文并拦截原消息的回车重发", async () => {
  const { fetch, state } = await connected();
  fireEvent.click(screen.getByText("校对"));
  const input = screen.getByLabelText("消息内容");
  state.lost = true;
  fireEvent.change(input, { target: { value: "待核" } });
  fireEvent.click(screen.getByLabelText("发送"));
  await screen.findByText(/笔写入待确认/);
  const saved = JSON.parse(localStorage.getItem("aw:v1:writes")!);
  state.lost = false;
  fireEvent.change(input, { target: { value: "另一笔消息" } });
  expect(screen.getByLabelText("发送")).toBeEnabled();
  fireEvent.keyDown(input, { key: "Enter" });
  await screen.findByText("另一笔消息");
  fireEvent.change(input, { target: { value: " 待核 " } });
  expect(screen.getByLabelText("发送")).toBeDisabled();
  fireEvent.keyDown(input, { key: "Enter" });
  const writes = fetch.mock.calls.filter(([url]) => url === path + "/messages");
  expect(writes.map(([, opts]) => JSON.parse(String(opts?.body)).content)).toEqual(["待核", "另一笔消息"]);
  expect(new Set(writes.map(([, opts]) => new Headers(opts?.headers).get("Idempotency-Key"))).size).toBe(2);
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual(saved);
});

it("频道发送回执迟到时不会覆盖事件已同步的处理结果，其他频道待核不挡当前读位", async () => {
  const read = "/api/v1/me/inbox/read";
  const pending = { key: "other-read", path: read, method: "POST",
    body: { channels: [{ project_id: "p", channel_id: "other", through_message_id: "other-message" }] } };
  localStorage.setItem("aw:v1:writes", JSON.stringify([pending]));
  const focused = vi.spyOn(document, "hasFocus").mockReturnValue(true);
  try {
    const { streams, fetch } = await connected();
    const upstream = fetch.getMockImplementation()!;
    const messages = "/api/v1/projects/p/channels/c/messages";
    const scope = { project_id: "p", channel_id: "c" };
    const sent = { ...scope, id: "order", sequence: 1, content: "请核对", source_kind: "local_user_chat", sender_id: "user" };
    let release!: (response: Response) => void;
    const delayed = new Promise<Response>(resolve => { release = resolve; });
    let complete = false;
    fetch.mockImplementation(async (url, options) => {
      if (url === messages && options?.method === "POST") return delayed;
      if (url === messages + "?limit=50" && complete) {
        return Response.json(page([{ ...sent, route: { status: "resolved", work_input_state: "processed" } }]));
      }
      if (url === messages + "?limit=50&after_sequence=1") return Response.json(page([]));
      if (url === "/api/v1/me/inbox" && complete) return Response.json([{ ...scope, unread: 1, through_message_id: "order" }]);
      if (url === read) return Response.json(1);
      return upstream(url, options);
    });
    fireEvent.click(screen.getByText("讨论"));
    await screen.findByText("暂无消息");
    fireEvent.change(screen.getByLabelText("消息内容"), { target: { value: sent.content } });
    fireEvent.click(screen.getByLabelText("发送"));
    await waitFor(() => expect(fetch.mock.calls.some(([url]) => url === messages)).toBe(true));
    complete = true;
    act(() => {
      streams.at(-1)!.dispatchEvent(new MessageEvent("message", {
        data: JSON.stringify({ type: "message", ...scope, entity_id: sent.id, id: "epoch.1" }),
      }));
    });
    await screen.findByText("负责人已处理");
    await waitFor(() => expect(fetch).toHaveBeenCalledWith(read, expect.objectContaining({
      method: "POST", body: JSON.stringify({ channels: [{ ...scope, through_message_id: sent.id }] }),
    })));
    await act(async () => release(Response.json({ message: { ...sent, route: { status: "pending" } } })));
    await waitFor(() => expect(screen.getByLabelText("消息内容")).toHaveValue(""));
    expect(screen.getByText("负责人已处理")).toBeVisible();
    expect(screen.queryByText("正在安排")).toBeNull();
    expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([pending]);
  } finally {
    focused.mockRestore();
  }
});

it("团队主机按 2 至 6 位选择建群，失联后清空群名和 Bot 选择", async () => {
  const { streams, calls } = await connected({ id: "team-a", groups: true });
  const create = screen.getByRole("button", { name: "新建团队群聊" });
  fireEvent.click(create);
  const picker = within(await screen.findByRole("dialog", { name: "新建团队群聊" }));
  expect(picker.getByText("协作组 · 家里的主机")).toBeVisible();
  fireEvent.change(picker.getByLabelText("群聊名称"), { target: { value: "选题会" } });
  const submit = picker.getByRole("button", { name: "创建群聊" });
  const choices = picker.getAllByRole("button", { name: /核对资料/ });
  fireEvent.click(choices[0]);
  expect(submit).toBeDisabled();
  for (const next of choices.slice(1, 6)) {
    fireEvent.click(next);
    expect(submit).toBeEnabled();
  }
  expect(choices[6]).toBeDisabled();
  act(() => streams[0].onerror?.());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(create).toBeDisabled();
  fireEvent(window, new Event("online"));
  expect(streams.at(-1)).not.toBe(streams[0]);
  act(() => streams.at(-1)?.onopen?.());
  await waitFor(() => expect(create).toBeEnabled());
  fireEvent.click(create);
  const reset = within(await screen.findByRole("dialog", { name: "新建团队群聊" }));
  expect(reset.getByLabelText("群聊名称")).toHaveValue("");
  expect(reset.queryAllByRole("button", { pressed: true })).toHaveLength(0);
  expect(calls).not.toContain("/api/v1/bot-groups");
});

it("远程频道补全提及后可直接输入，退格整块删除并解绑收件人", async () => {
  const path = "/api/v1/projects/p/channels/c";
  const names = new Map([["a", { shared: false, name: "林青", label: "林青", recipient: "林青", active: true }]]);
  function Chat() {
    return <RemoteComposer path={path} online writes={[]} names={names} uploads={useChatUploads()} sent={vi.fn()} preview={vi.fn()} />;
  }
  render(<Chat />);
  const input = screen.getByLabelText<HTMLTextAreaElement>("消息内容");
  fireEvent.change(input, { target: { value: "请 @林" } });
  fireEvent.keyDown(input, { key: "Enter" });
  expect(input).toHaveValue("请 @林青 ");
  expect(input.selectionStart).toBe(6);
  expect(screen.queryByRole("button", { name: /移除收件人/ })).toBeNull();
  expect(readLocal(draftStorageKey(path), null)).toMatchObject({ recipients: ["a"] });
  fireEvent.change(input, { target: { value: "请 @林青" } });
  fireEvent.keyDown(input, { key: "Backspace" });
  expect(input).toHaveValue("请 ");
  expect(readLocal(draftStorageKey(path), null)).toMatchObject({ recipients: [] });
});

it("回复时点名的收件人离开群聊，必须重新选择才能完成，不能静默改投引用人", async () => {
  const path = "/api/v1/projects/p/channels/c";
  const key = draftStorageKey(path, "team");
  const original = { team_host_id: "team", content: "核对", recipients: [], quote: { id: "m", sender_id: "B", content: "选题" } };
  writeLocal(key, original);
  function Chat({ ids }: { ids: string[] }) {
    const names = new Map(ids.map(id => [id, { shared: false, name: id, label: id, recipient: id, active: true }]));
    return <RemoteComposer path={path} teamHostID="team" online writes={[]} names={names} uploads={useChatUploads()} sent={vi.fn()} preview={vi.fn()} />;
  }
  const view = render(<Chat ids={["A", "B", "C"]} />);
  fireEvent.click(screen.getByRole("button", { name: "选择收件人" }));
  const picker = within(await screen.findByRole("dialog", { name: "选择收件人" }));
  fireEvent.click(picker.getByRole("button", { name: "A" }));
  view.rerender(<Chat ids={["B", "C"]} />);
  expect(picker.getByRole("alert")).toHaveTextContent("收件人已离开群聊");
  const done = picker.getByRole("button", { name: "完成选择" });
  expect(done).toBeDisabled();
  fireEvent.click(done);
  expect(readLocal(key, null)).toEqual(original);
  fireEvent.click(picker.getByRole("button", { name: "重新选择" }));
  fireEvent.click(picker.getByRole("button", { name: "C" }));
  fireEvent.click(done);
  expect(readLocal(key, null)).toMatchObject({ ...original, content: "@C 核对", recipients: ["C"] });
  expect(screen.queryByRole("button", { name: /移除收件人/ })).toBeNull();
  await waitFor(() => expect(screen.queryByRole("dialog", { name: "选择收件人" })).toBeNull());
  fireEvent.click(screen.getByRole("button", { name: "选择收件人" }));
  const next = within(await screen.findByRole("dialog", { name: "选择收件人" }));
  fireEvent.click(next.getByRole("button", { name: "C" }));
  fireEvent.click(next.getByRole("button", { name: "B" }));
  fireEvent.click(next.getByRole("button", { name: "完成选择" }));
  expect(readLocal(key, null)).toMatchObject({ ...original, content: "@B 核对", recipients: ["B"] });
});

it("团队群内同一 Bot 重新加入后仍区分两次身份，只能点名在群成员", async () => {
  await connected({ id: "team-a", groups: true, authors: true });
  fireEvent.click(screen.getByText("讨论"));
  const prior = (await screen.findByText("退出前正文")).closest("article")!;
  const current = (await screen.findByText("重入后正文")).closest("article")!;
  await waitFor(() => expect(prior.querySelector(".client-author")).toHaveTextContent("成员0（已退出）"));
  expect(current.querySelector(".client-author")?.textContent).toBe("成员0");
  expect(prior.querySelector("a")).toBeNull();
  expect(screen.getByRole("button", { name: "群成员" })).toHaveTextContent("2");
  fireEvent.click(screen.getByRole("button", { name: "选择收件人" }));
  const picker = within(await screen.findByRole("dialog", { name: "选择收件人" }));
  expect(picker.getByRole("button", { name: "成员0" })).toBeEnabled();
  expect(picker.queryByText(/已退出/)).toBeNull();
});

it("从已发点名、引用、进群通知、投递、正文和完成状态查看公开资料，失联立即关闭", async () => {
  const app = await connected({ id: "team-a", groups: true, authors: true });
  fireEvent.click(screen.getByText("讨论"));
  await screen.findByRole("button", { name: "回复 成员0（已退出）" });
  const link = (selector: string) => document.querySelector<HTMLButtonElement>(selector + " button.chat-bot-link");
  const areas = [
    [".client-group-date[data-message=joined]", "成员0"],
    ["[data-message=first] .client-author", "成员0（已退出）"],
    ["[data-message=second] .client-group-quote", "成员0（已退出）"],
    ["[data-message=send] .message-mentions", "@成员0（已退出）"],
    ["[data-message=send] .delivery-outcomes", "成员1"],
    ["[data-message=send] .chat-markdown p", "成员1"],
    [".client-progress", "成员1"],
  ];
  await waitFor(() => {
    for (const [selector, text] of areas) {
      expect(link(selector)?.textContent).toBe(text);
      expect(link(selector)?.querySelector("svg")).toBeTruthy();
    }
  });
  const sent = document.querySelector("[data-message=send]")!;
  expect(sent).not.toHaveTextContent("已投递");
  expect(sent).toHaveTextContent("投递失败");
  expect(sent.querySelector("time")).toBeNull();
  const before = app.calls.length;
  fireEvent.click(link("[data-message=second] .client-group-quote")!);
  const panel = within(await screen.findByRole("dialog", { name: "团队 Bot 公开资料" }));
  expect(panel.getByText("协作组 · 家里的主机")).toBeVisible();
  expect(panel.getByRole("heading", { name: "成员0" })).toBeVisible();
  expect(panel.getByText("核对资料")).toBeVisible();
  expect(app.calls).toHaveLength(before);
  act(() => app.streams.at(-1)?.onerror?.());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(app.calls.some(url => url.startsWith("/api/v1/bots/"))).toBe(false);
});

it("同名状态来自其他团队时保留文字，异机成员名册不能用于点名或打开资料", async () => {
  await connected({ id: "team-a", groups: true, authors: true, authorHost: "team-b" });
  fireEvent.click(screen.getByText("讨论"));
  expect(await screen.findByText(/成员目录与当前团队或群聊不符/)).toBeVisible();
  expect(screen.queryByRole("button", { name: /^查看 Bot / })).toBeNull();
  expect(screen.getByRole("button", { name: "选择收件人" })).toBeDisabled();
});

it("运行记录的主机不符不能单靠相同的成员编号或姓名打开资料", async () => {
  await connected({ id: "team-a", groups: true, authors: true, runHost: "team-b" });
  fireEvent.click(screen.getByText("讨论"));
  await screen.findByRole("button", { name: "回复 成员0（已退出）" });
  await waitFor(() => expect(document.querySelector(".client-progress")).toHaveTextContent("成员1"));
  expect(document.querySelector(".client-progress button")).toBeNull();
});
