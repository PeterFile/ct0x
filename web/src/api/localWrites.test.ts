import { afterEach, expect, it, vi } from "vitest";
import { checkRemoteWrite, pendingWrites, readJournal, request, type Write } from "./client";

const path = "/api/v1/projects";
const original: Write = { method: "POST", path, key: "original", body: { name: "项目甲", create_default_channel: true } };
const project = { id: "p", name: "项目甲", default_channel_id: "c" };
const check = (write = original) => checkRemoteWrite(write, new AbortController().signal);
const save = (...writes: Write[]) => localStorage.setItem("aw:v1:writes", JSON.stringify(writes));

afterEach(() => {
  localStorage.clear();
  vi.unstubAllGlobals();
});

it("回执丢失后重开只查原内容，重复点击不能结清两次", async () => {
  const send = vi.fn().mockRejectedValueOnce(new TypeError("offline"))
    .mockImplementation(async () => Response.json(project));
  vi.stubGlobal("fetch", send);
  await expect(request(path, original)).rejects.toThrow(/未知/);
  const [restored] = readJournal()!;
  const result = await Promise.all([check(restored), check(restored)]);
  expect(result.filter(Boolean)).toEqual([project]);
  expect(pendingWrites()).toEqual([]);
  await expect(check(restored)).resolves.toBeUndefined();
  expect(send.mock.calls.filter(([url]) => url === path)).toHaveLength(1);
  for (const [url, init] of send.mock.calls.slice(1)) {
    expect(url).toBe(path + "/receipt");
    expect(init.headers["Idempotency-Key"]).toBe(original.key);
    expect(JSON.parse(init.body)).toEqual(original.body);
  }
});

it("请求未到、无权限、错回执、缺少原默认频道和窗口变化都保留记录", async () => {
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  save(original);
  for (const res of [new Response(null, { status: 404 }), new Response(null, { status: 403 }),
    Response.json({ ...project, name: "项目乙" }), Response.json({ ...project, default_channel_id: "" }),
    Response.json(project, { status: 201 })]) {
    send.mockResolvedValueOnce(res);
    await expect(check()).rejects.toThrow();
    expect(pendingWrites()).toEqual([original]);
  }
  const changed = { ...original, body: { name: "项目乙" } };
  send.mockImplementationOnce(async () => {
    save(changed);
    return Response.json(project);
  });
  await expect(check()).resolves.toBeUndefined();
  expect(pendingWrites()).toEqual([changed]);
  expect(send.mock.calls.every(([url]) => url === path + "/receipt")).toBe(true);
});

it("暂存损坏时保留原数据，不向服务发送无法去重的新写入", async () => {
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  localStorage.setItem("aw:v1:writes", "{");
  expect(readJournal()).toBeUndefined();
  await expect(request(path, original)).rejects.toThrow(/暂存/);
  expect(send).not.toHaveBeenCalled();
  expect(localStorage.getItem("aw:v1:writes")).toBe("{");
});

it("账号更改绑定服务、账号和版本，不将未登录误报为已登录", async () => {
  const update: Write = { method: "PATCH", path: "/api/v1/me/accounts/work", key: "update", accountProvider: "local",
    body: { label: "团队", paused: true, reauth: true, revision: 4 } };
  const saved = { id: "work", provider_id: "local", revision: 5, paused: true, label: "团队", auth_present: false };
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  for (const diff of [{ id: "other" }, { provider_id: "other" }, { revision: 4 }, { paused: false }, { label: "个人" }, { auth_present: undefined }]) {
    send.mockResolvedValueOnce(Response.json({ ...saved, ...diff }));
    await expect(request(update.path, update)).rejects.toThrow(/保存结果/);
    expect(pendingWrites()).toEqual([update]);
  }
  await expect(request(update.path, { ...update, accountProvider: "other" })).rejects.toThrow(/请求与原写入不一致/);
  send.mockResolvedValueOnce(Response.json(saved));
  await expect(request(update.path, update)).resolves.toMatchObject({ auth_present: false });
  expect(pendingWrites()).toEqual([]);
  for (const [, init] of send.mock.calls) expect(JSON.parse(init.body)).toEqual(update.body);
});

it("额度与策略只接受同一阈值、成员、模型、推理强度和备用账号顺序", async () => {
  const quota: Write = { method: "PUT", path: "/api/v1/me/quotas", key: "quota", body: { monitoring: true, threshold: 80 } };
  const fallback = { provider_id: "other", account_id: "spare", model: "base", thinking_level: "high" };
  const policy = { member_id: "member", revision: 4, auto_account: true, auto_provider: true, accounts: ["a", "b"], providers: [fallback] };
  const routing: Write = { method: "PUT", path: "/api/v1/me/routing", key: "policy", body: policy };
  const saved = { ...policy, revision: 5 };
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  for (const diff of [{ member_id: "other" }, { revision: 7 }, { auto_account: false }, { auto_provider: false }, { accounts: ["b", "a"] },
    { providers: [] }, { providers: [{ ...fallback, model: "extra" }] }, { providers: [{ ...fallback, thinking_level: "low" }] }]) {
    send.mockResolvedValueOnce(Response.json({ items: [{ ...saved, ...diff }] }));
    await expect(request(routing.path, routing)).rejects.toThrow(/保存结果/);
    expect(pendingWrites()).toEqual([routing]);
  }
  send.mockResolvedValueOnce(Response.json({ items: [saved] }));
  await request(routing.path, routing);
  for (const wrong of [{ threshold: 20, monitoring: true }, { threshold: 80, monitoring: false }]) {
    send.mockResolvedValueOnce(Response.json(wrong));
    await expect(request(quota.path, quota)).rejects.toThrow(/保存结果/);
    expect(pendingWrites()).toEqual([quota]);
  }
  send.mockResolvedValueOnce(Response.json(quota.body));
  await request(quota.path, quota);
  expect(pendingWrites()).toEqual([]);
});

it.each([200, 403])("等待原请求返回 %s 时另一窗口替换记录，不能按原键删除新操作", async status => {
  const changed = { ...original, body: { name: "第二个项目" } };
  save(original);
  vi.stubGlobal("fetch", async () => {
    save(changed);
    return Response.json(project, { status });
  });
  await expect(request(path, original)).rejects.toThrow();
  expect(pendingWrites()).toEqual([changed]);
});

it("同键多条暂存时拒绝覆盖原记录或再次发送", async () => {
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  save(original, original);
  await expect(request(path, original)).rejects.toThrow(/暂存/);
  expect(send).not.toHaveBeenCalled();
  expect(pendingWrites()).toEqual([original, original]);
});

it("错发件人或错引用不确认原消息，不清除草稿", async () => {
  const body = { content: "原文", reply_to_message_id: "first" };
  const item: Write = { method: "POST", path: "/api/v1/projects/p/channels/c/messages", key: "msg", body };
  const message = { ...body, id: "response", sender_id: "user", sequence: 1, project_id: "p", channel_id: "c" };
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  save(item);
  for (const patch of [{ sender_id: "agent" }, { reply_to_message_id: "other" }]) {
    send.mockResolvedValueOnce(Response.json({ message: { ...message, ...patch } }));
    await expect(check(item)).rejects.toThrow(/消息回执/);
    expect(pendingWrites()).toEqual([item]);
  }
  send.mockResolvedValueOnce(Response.json({ message }));
  await expect(check(item)).resolves.toEqual({ message });
  expect(pendingWrites()).toEqual([]);
  expect(send.mock.calls.every(([url]) => url === item.path + "/receipt")).toBe(true);
});
