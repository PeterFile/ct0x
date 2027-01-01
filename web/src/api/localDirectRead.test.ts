import { afterEach, expect, it, vi } from "vitest";
import { checkRemoteWrite, pendingWrites, request, restoreDirectReadReceipts, type Write } from "./client";

const path = "/api/v1/direct-chats/chat/read";
const read = { method: "POST", path, key: "original", body: { through_message_id: "last" } } as const;
const receipt = { id: "chat", through_message_id: "last" };
const unrelated = { method: "POST", path: "/api/v1/direct-chats/chat/messages", key: "other", body: { content: "待确认" } } as const;
const check = (signal = new AbortController().signal) => checkRemoteWrite(read, signal);
const save = (...entries: Write[]) => localStorage.setItem("aw:v1:writes", JSON.stringify(entries));

afterEach(() => {
  localStorage.clear();
  vi.unstubAllGlobals();
});

it("本机私聊已读响应中断后只按原标识和内容核对，不重新发送或清除其他请求", async () => {
  const send = vi.fn().mockRejectedValueOnce(new Error()).mockResolvedValueOnce(Response.json(receipt));
  vi.stubGlobal("fetch", send);
  save(unrelated);
  await expect(request(path, read)).rejects.toThrow(/待确认/);
  expect(pendingWrites()).toEqual([unrelated, read]);
  await expect(request(path, read)).rejects.toThrow(/待确认/);
  await expect(request(path, { method: "POST", body: read.body })).rejects.toThrow(/待确认/);
  await expect(request(path, { ...read, key: "new" })).rejects.toThrow(/待确认/);
  await expect(check()).resolves.toEqual(receipt);
  expect(send.mock.calls.map(([url]) => url)).toEqual([path, path + "/receipt"]);
  for (const [, init] of send.mock.calls) {
    expect(init.method).toBe("POST");
    expect(new Headers(init.headers).get("Idempotency-Key")).toBe(read.key);
    expect(JSON.parse(init.body)).toEqual(read.body);
  }
  expect(pendingWrites()).toEqual([unrelated]);
});

it("本机私聊已读回执缺失、权限变化、状态异常或目标不符都保留原记录", async () => {
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  save(read);
  for (const response of [
    new Response(null, { status: 404 }), new Response(null, { status: 403 }), new Response(null, { status: 409 }),
    Response.json(receipt, { status: 201 }), new Response(null, { status: 204 }), Response.json({ ...receipt, id: "other" }),
    Response.json({ ...receipt, through_message_id: "newer" }), Response.json({ id: "chat" }), Response.json({ ...receipt, unread: 0 }),
  ]) {
    send.mockResolvedValueOnce(response);
    await expect(check()).rejects.toThrow();
    expect(pendingWrites()).toEqual([read]);
  }
  expect(send.mock.calls.every(([url]) => url === path + "/receipt")).toBe(true);
});

it("本机私聊已读核对前后原记录变化、取消或标识重复时不能核销", async () => {
  const altered = { ...read, body: { through_message_id: "newer" } };
  const changedOrigin = { ...read, branchProject: "other" };
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  for (const entries of [[changedOrigin], [altered], [read, { ...unrelated, key: read.key }]]) {
    save(...entries);
    await expect(check()).resolves.toBeUndefined();
    expect(pendingWrites()).toEqual(entries);
  }
  expect(send).not.toHaveBeenCalled();
  for (const entries of [[altered], [unrelated], [read, { ...unrelated, key: read.key }]]) {
    save(read);
    send.mockImplementationOnce(async () => {
      save(...entries);
      return Response.json(receipt);
    });
    await expect(check()).resolves.toBeUndefined();
    expect(pendingWrites()).toEqual(entries);
  }
  save(read);
  const controller = new AbortController();
  send.mockImplementationOnce(async () => {
    controller.abort();
    return Response.json(receipt);
  });
  await expect(check(controller.signal)).resolves.toBeUndefined();
  expect(send).toHaveBeenCalledTimes(4);
  expect(pendingWrites()).toEqual([read]);
});

it("本机私聊已读恢复只核对初始已读项，跳过取消的挂载及其他写入", async () => {
  const other = { ...read, key: "other-read", path: "/api/v1/direct-chats/other/read" };
  const later = { ...read, key: "later", body: { through_message_id: "next" } };
  const terminal = { ...read, key: "run", path: "/api/v1/projects/p/channels/c/terminal-runs", body: { provider_id: "test" } };
  const invalid = { ...read, key: "invalid", body: { through_message_id: "last", actor: "other" } };
  const records = [unrelated, terminal, invalid, other, read];
  save(...records);
  const send = vi.fn().mockResolvedValueOnce(new Response(null, { status: 404 })).mockResolvedValueOnce(Response.json(receipt));
  vi.stubGlobal("fetch", send);
  const cancelled = new AbortController();
  const first = restoreDirectReadReceipts(cancelled.signal);
  cancelled.abort();
  await first;
  expect(send).not.toHaveBeenCalled();
  const recovery = restoreDirectReadReceipts(new AbortController().signal);
  save(...records, later);
  await recovery;
  expect(send.mock.calls.map(([url]) => url)).toEqual([other.path + "/receipt", path + "/receipt"]);
  expect(pendingWrites()).toEqual([unrelated, terminal, invalid, other, later]);
});

it("本机私聊已读不把损坏或会被浏览器改写的原标识发给服务", async () => {
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  for (const key of [" original", "original ", "\toriginal", "original\n", "in side", "a,b", "x".repeat(129), "同时".repeat(22)]) {
    const damaged = { ...read, key };
    save(damaged);
    await expect(checkRemoteWrite(damaged, new AbortController().signal)).resolves.toBeUndefined();
    expect(pendingWrites()).toEqual([damaged]);
  }
  expect(send).not.toHaveBeenCalled();
});
