import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { checkRemoteWrite, pendingWrites, request, sendTerminalControl } from "../../api/client";
import { restoreClientState, writeLocal } from "../../api/clientState";

vi.hoisted(() => document.head.insertAdjacentHTML("beforeend", '<meta name="ct0x-client" content="1">'));

const channel = "/api/v1/projects/p/channels/c";
const path = channel + "/terminal-runs";
const run = { id: "run", provider_id: "pty", state: "starting", project_id: "p", channel_id: "c",
  created_at: "2026-12-28T16:00:00Z", updated_at: "2026-12-28T16:00:00Z" };
const terminal = { window_id: "first-window", stream_id: "first-stream", generation: 42 };
const host = vi.fn<(url: string, options?: RequestInit) => Promise<Response>>();
const saved: string[] = [];

beforeEach(async () => {
  host.mockReset();
  saved.length = 0;
  vi.stubGlobal("fetch", (url: string, options?: RequestInit) => {
    if (url !== "/_client/state") return host(url, options);
    if (!options?.body) return Promise.resolve(Response.json({}));
    saved.push(String(options.body));
    return Promise.resolve(new Response(null, { status: 204 }));
  });
  await restoreClientState();
  await writeLocal("aw:v1:writes", []);
});

afterEach(() => vi.unstubAllGlobals());

it.each([
  { target: path, body: { provider_id: run.provider_id, rows: 24, cols: 80 }, receipt: run },
  { target: path + "/run/cancel", body: {}, receipt: { ...run, state: "cancel_requested" } },
])("丢响应后保留原键，核对 $target 只查同一会话的业务回执，不保存控制许可", async ({ target, body, receipt }) => {
  host.mockResolvedValueOnce(new Response(null, { status: 502 }));
  const original = { path: target, key: "one", method: "POST", body } as const;
  await expect(request(target, { ...original, terminal })).rejects.toThrow(/待确认/);
  expect(pendingWrites()).toEqual([original]);
  expect(host.mock.calls[0][1]?.headers).toMatchObject({
    "Idempotency-Key": original.key, "X-CT0X-Terminal-Window": terminal.window_id,
    "X-CT0X-Terminal-Stream": terminal.stream_id, "X-CT0X-Terminal-Generation": String(terminal.generation),
  });
  await expect(request(target, { ...original, terminal })).rejects.toThrow(/待确认/);
  const signal = new AbortController().signal;
  const [pending] = pendingWrites();
  host.mockResolvedValueOnce(Response.json({ ...receipt, channel_id: "other" }));
  await expect(checkRemoteWrite(pending, signal)).rejects.toThrow(/终端回执/);
  expect(pendingWrites()).toEqual([original]);
  host.mockResolvedValueOnce(Response.json(receipt));
  expect(await checkRemoteWrite(pending, signal)).toEqual(receipt);
  expect(pendingWrites()).toEqual([]);
  expect(host.mock.calls.map(([p]) => p)).toEqual([target, target + "/receipt", target + "/receipt"]);
  expect(host.mock.calls[1][1]?.headers).toEqual({ Accept: "application/json", "Content-Type": "application/json", "Idempotency-Key": original.key });
  expect(saved.join("")).not.toContain(terminal.stream_id);
  expect(saved.join("")).not.toContain(terminal.window_id);
});

it("接管动作、输入和尺寸均不登记或重发，不从远端核对退出", async () => {
  const signal = new AbortController().signal;
  const start = saved.length;
  host.mockRejectedValue(new TypeError("未收到响应"));
  for (const action of ["control", "input", "size"]) {
    await expect(sendTerminalControl(path + "/run/" + action, action === "size" ? "PUT" : "POST",
      { ...terminal, data: "未确认" }, signal, terminal)).rejects.toThrow();
  }
  expect(saved).toHaveLength(start);
  const item = { path: path + "/run/reconcile", method: "POST", body: {}, key: "local" } as const;
  await writeLocal("aw:v1:writes", [item]);
  expect(await checkRemoteWrite(item, signal)).toBeUndefined();
  expect(host).toHaveBeenCalledTimes(3);
  expect(pendingWrites()).toEqual([item]);
});

it.each(["input", "size"])("收到非 204 响应时不能将 %s 视为已确认", async action => {
  host.mockResolvedValueOnce(Response.json({}));
  const url = path + "/run/" + action;
  await expect(sendTerminalControl(url, action === "size" ? "PUT" : "POST", {}, new AbortController().signal, terminal))
    .rejects.toThrow(/未确认/);
  expect(host).toHaveBeenCalledTimes(1);
  expect(pendingWrites()).toEqual([]);
});

it("写入登记完成前失去控制，取消操作不得发出", async () => {
  const lease = new AbortController();
  const target = path + "/run/cancel";
  const issued = request(target, { method: "POST", key: "deferred", body: {}, terminal, signal: lease.signal });
  lease.abort();
  await expect(issued).rejects.toThrow();
  expect(host).not.toHaveBeenCalled();
});

it("取消请求送达后先收到终态，仍读取同一请求的回执", async () => {
  const lease = new AbortController();
  const target = path + "/run/cancel";
  const receipt = { ...run, state: "cancel_requested" };
  host.mockImplementationOnce(async (_, init) => {
    const response = Response.json(receipt);
    const decode = response.json.bind(response);
    response.json = async () => {
      lease.abort();
      init?.signal?.throwIfAborted();
      return decode();
    };
    return response;
  });
  await expect(request(target, { method: "POST", key: "sent", body: {}, terminal, signal: lease.signal })).resolves.toEqual(receipt);
  expect(host).toHaveBeenCalledTimes(1);
  expect(pendingWrites()).toEqual([]);
});
