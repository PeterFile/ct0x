import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { RemoteClient } from "./RemoteClient";

const control = "/_client/control/";
const selected = { active: "primary", hosts: [{ id: "primary", name: "家里的主机" }, { id: "other", name: "书房" }] };
const channel = { project_id: "p", id: "c", name: "讨论" };
const pending = { id: "0123456789abcdef".repeat(4), name: "随身平板" };
const path = "/api/v1/direct-chats/b";
const original = { id: "m", direct_chat_id: "b", sequence: 1, content: "原会话消息", inherited_author: "小林" };
const page = (items: unknown[]) => ({ items, next_cursor: "" });

function fixture(initial: object = selected) {
  const state = { status: initial, deny: false };
  const calls: string[] = [];
  const fetch = vi.fn(async (url: string, options?: RequestInit): Promise<Response> => {
    calls.push(url);
    if (url === control + "status") return Response.json(state.status);
    if (url === control + "scan" || url === control + "import") {
      state.status = { ...initial, pending };
      return new Response(null, { status: 202 });
    }
    if (url === control + "cancel" || url === control + "switch") {
      state.status = initial;
      return new Response(null, { status: 204 });
    }
    if (options?.method !== "GET") return new Response(null, { status: 405 });
    if (state.deny) return new Response(null, { status: 403 });
    switch (url) {
      case "/api/v1/conversations": return Response.json({ items: [{ channel }, { direct_chat_id: "b", pinned: true }] });
      case "/api/v1/projects?limit=100": return Response.json(page([{ id: "p", name: "项目甲" }]));
      case "/api/v1/direct-chats?limit=100": return Response.json(page([{
        id: "b", title: "校对", bot_name: "小林", branch: { source_title: "原始讨论", anchor_message_id: "m" },
      }]));
      case path + "/messages?limit=50": return Response.json({ items: [{ ...original, id: "n", sequence: 2, content: "分支消息" }], next_cursor: "next" });
      case path + "/messages?limit=50&before=next": return Response.json(page([original]));
      case path + "/activity": return Response.json({ state: "running", text: "检查最后一页" });
      case "/api/v1/projects/p/channels/c/messages?limit=50": return Response.json(page([]));
      case "/api/v1/me/agent-runs?project_id=p&channel_id=c&limit=5": return Response.json(page([{ state: "failed", member_name: "小李" }]));
      default: return new Response(null, { status: 404 });
    }
  });
  vi.stubGlobal("fetch", fetch);
  render(<RemoteClient />);
  return { state, calls, fetch };
}

function visibility(hidden: boolean) {
  Object.defineProperty(document, "hidden", { value: hidden, configurable: true });
  fireEvent(document, new Event("visibilitychange"));
}

afterEach(() => {
  Reflect.deleteProperty(document, "hidden");
  vi.useRealTimers();
  vi.unstubAllGlobals();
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
    control + "status", "/api/v1/conversations", "/api/v1/projects?limit=100", "/api/v1/direct-chats?limit=100",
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
