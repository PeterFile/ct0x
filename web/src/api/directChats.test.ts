import { beforeEach, expect, it, vi } from "vitest";
import { pendingWrites, request, uploadAttachment } from "./client";

const path = "/api/v1/direct-chats";
const post = { method: "POST" } as const;
const message = { id: "m", direct_chat_id: "a", sender_id: "user", source_kind: "local_user_chat", sequence: 1, content: "记录会议" };

beforeEach(() => {
  localStorage.clear();
  vi.stubGlobal("fetch", vi.fn());
});

it("只接受原私聊的消息和引用回执，重试沿用原请求标识", async () => {
  const send = path + "/a/messages";
  const body = { content: message.content, reply_to_message_id: "earlier" };
  vi.mocked(fetch)
    .mockResolvedValueOnce(Response.json({ message: { ...message, direct_chat_id: "b" } }))
    .mockResolvedValueOnce(Response.json({ message }))
    .mockResolvedValueOnce(Response.json({ message: { ...message, reply_to_message_id: "earlier" } }));
  await expect(request(send, { ...post, body })).rejects.toThrow(/回执/);
  const [saved] = pendingWrites();
  await expect(request(send, saved)).rejects.toThrow(/回执/);
  expect(pendingWrites()).toEqual([saved]);
  await request(send, saved);
  expect(pendingWrites()).toEqual([]);
  expect(vi.mocked(fetch).mock.calls.map(([, init]) => new Headers(init?.headers).get("Idempotency-Key"))).toEqual(Array(3).fill(saved.key));
});

it("拒绝其它 Bot、项目、会话的创建、已读和附件回执", async () => {
  vi.mocked(fetch)
    .mockResolvedValueOnce(Response.json({ id: "a", bot_id: "other", title: "笔记" }))
    .mockResolvedValueOnce(Response.json({ id: "a", bot_id: "bot", title: "笔记" }))
    .mockResolvedValueOnce(Response.json({ id: "b", through_message_id: "m" }))
    .mockResolvedValueOnce(Response.json({ id: "att", direct_chat_id: "b" }));
  const body = { bot_id: "bot", title: "笔记" };
  await expect(request(path, { ...post, body })).rejects.toThrow(/回执/);
  await expect(request(path, { ...post, body: { ...body, project_id: "p" } })).rejects.toThrow(/回执/);
  await expect(request(path + "/a/read", { ...post, body: { through_message_id: "m" } })).rejects.toThrow(/回执/);
  await expect(uploadAttachment(path + "/a", new File(["内容"], "记录.txt"), "key")).rejects.toThrow(/回执/);
  expect(pendingWrites()).toHaveLength(3);
});

it.each([
  ["a/messages", { content: "正文", recipient_member_ids: ["member"] }],
  ["a/messages", { content: "正文", attachment_ids: [""] }],
  ["a/messages", { content: "正文", references: [{ kind: "task" }] }],
  ["a/read", { through_message_id: "" }],
  ["a/reconcile", { turn_id: " " }],
  ["a/reconcile", { turn_id: "turn", state: "failed" }],
  ["a/reconcile", { turn_id: "turn", direct_chat_id: "b" }],
  ["b/../a/messages", { content: "正文" }],
])("不重放范围或字段异常的私聊写入 %s", async (suffix, body) => {
  await expect(request(path + "/" + suffix, { ...post, key: "original", body })).rejects.toThrow(/私聊/);
  expect(fetch).not.toHaveBeenCalled();
});

it("核对回执只接受原私聊原轮次的失败记录，错配或缺失时保留原请求", async () => {
  const target = path + "/a/reconcile";
  const body = { turn_id: "turn" };
  const receipt = { direct_chat_id: "a", turn_id: "turn", state: "failed" };
  for (const invalid of [null, {}, { ...receipt, direct_chat_id: "b" }, { ...receipt, turn_id: "old" },
    { ...receipt, state: "succeeded" }, { ...receipt, state: "unknown" }]) {
    vi.mocked(fetch).mockResolvedValueOnce(Response.json(invalid));
    await expect(request(target, { ...post, body })).rejects.toThrow(/回执/);
    expect(pendingWrites()).toEqual([{ ...post, path: target, body, key: expect.any(String) }]);
  }
  const [pending] = pendingWrites();
  vi.mocked(fetch).mockResolvedValueOnce(Response.json(receipt));
  await expect(request(target, pending)).resolves.toEqual(receipt);
  expect(pendingWrites()).toEqual([]);
  expect(new Set(vi.mocked(fetch).mock.calls.map(([, init]) => new Headers(init?.headers).get("Idempotency-Key")))).toEqual(new Set([pending.key]));
});

it("只用锚点和分支配置创建会话，来源、配置或继承读位不符时沿用原请求重试", async () => {
  const target = path + "/branches";
  const source = { project_id: "p", channel_id: "c", subarea_id: "a", message_id: "delivery-gap:turn" };
  const model = { provider_id: "local", model: "local-v2", thinking_level: "high" };
  const body = { source, bot_id: "bot", title: "讨论的分支", model };
  const branch = { source, source_title: "讨论", message_count: 2, anchor_message_id: "copy", model };
  const receipt = { id: "new", project_id: "p", title: body.title, bot_id: "bot", branch, unread: 0,
    through_message_id: "copy", last_message_id: "copy" };
  for (const invalid of [null, {}, { bot_id: "other" }, { project_id: "other" }, { read_only: true }, { title: "其他" },
    { unread: 1 }, { first_unread_message_id: "copy" }, { through_message_id: "other" }, { last_message_id: "other" },
    { branch: null }, ...[{ source_title: "" }, { message_count: 0 }, { anchor_message_id: "other" },
      { model: null }, { model: { ...model, model: "other" } }, { model: { ...model, thinking_level: "low" } },
      { model: { ...model, provider_id: "other" } }, ...[{ message_id: "other" }, { project_id: "other" },
        { channel_id: "other" }, { subarea_id: undefined }, { direct_chat_id: "d" }].map(change => ({ source: { ...source, ...change } })),
    ].map(change => ({ branch: { ...branch, ...change } }))]) {
    vi.mocked(fetch).mockResolvedValueOnce(Response.json(invalid && Object.keys(invalid).length ? { ...receipt, ...invalid } : invalid));
    await expect(request(target, { ...post, body })).rejects.toThrow(/回执/);
    expect(pendingWrites()).toEqual([{ ...post, path: target, body, key: expect.any(String) }]);
  }
  const [saved] = pendingWrites();
  vi.mocked(fetch).mockResolvedValueOnce(Response.json(receipt));
  await expect(request(target, saved)).resolves.toEqual(receipt);
  expect(pendingWrites()).toEqual([]);
  for (const [url, init] of vi.mocked(fetch).mock.calls) {
    expect(url).toBe(target);
    expect(new Headers(init?.headers).get("Idempotency-Key")).toBe(saved.key);
    expect(JSON.parse(String(init?.body))).toEqual(body);
  }
});

it("私聊分支回执须属于原项目，不能指向原私聊或把原消息当成副本", async () => {
  const target = path + "/branches";
  const source = { direct_chat_id: "d", message_id: "m" };
  const body = { source, bot_id: "bot", title: "分支" };
  const branch = { source, source_title: "原私聊", message_count: 1, anchor_message_id: "copy" };
  const receipt = { id: "new", project_id: "p", title: body.title, bot_id: "bot", branch, unread: 0,
    through_message_id: "copy", last_message_id: "copy" };
  for (const change of [{ id: "d" }, { project_id: undefined }, { project_id: "other" },
    { branch: { ...branch, model: { provider_id: "unexpected" } } },
    { branch: { ...branch, source: { ...source, direct_chat_id: "other" } } },
    { branch: { ...branch, anchor_message_id: "m" }, through_message_id: "m", last_message_id: "m" }]) {
    vi.mocked(fetch).mockResolvedValueOnce(Response.json({ ...receipt, ...change }));
    await expect(request(target, { ...post, body, branchProject: "p" })).rejects.toThrow(/回执/);
  }
  const [saved] = pendingWrites();
  await expect(request(target, { ...post, body, branchProject: "" })).rejects.toThrow(/原写入/);
  expect(pendingWrites()).toEqual([saved]);
  vi.mocked(fetch).mockResolvedValueOnce(Response.json(receipt));
  await expect(request(target, saved)).resolves.toEqual(receipt);
  expect(pendingWrites()).toEqual([]);
});

it.each([
  { source: { message_id: "m" } },
  { source: { channel_id: "c", message_id: "m" } },
  { source: { direct_chat_id: "d", project_id: "", message_id: "m" } },
  { source: { direct_chat_id: "d", subarea_id: "s", message_id: "m" } },
  { source: { direct_chat_id: "d", message_id: "m", sequence: 1 } },
  { source: { project_id: "p", channel_id: "c", message_id: "" } },
  { source: { project_id: "p", channel_id: "../c", message_id: "m" } },
  { model: { provider_id: "", model: "unknown" } },
  { model: { provider_id: "local", account_id: "x" } },
  { source: null }, { model: null }, { content: "伪造原文" }, { project_id: "p" },
])("拒绝重放夹带字段或来源不明的分支写入 %#", async change => {
  const body = { source: { direct_chat_id: "d", message_id: "m" }, bot_id: "bot", ...change };
  await expect(request(path + "/branches", { ...post, body })).rejects.toThrow(/私聊/);
  expect(fetch).not.toHaveBeenCalled();
  expect(pendingWrites()).toEqual([]);
});

const pin = { repository_id: "repo", base_commit: "a".repeat(40), source_revision: "1".repeat(64) };
const target = path + "/branches";
const source = { direct_chat_id: "original", message_id: "m" };

it("只允许用已关联项目的仓库标识、完整提交和来源校验值请求独立工作树", async () => {
  const body = { source, bot_id: "bot", worktree: pin };
  for (const worktree of [null, {}, { ...pin, repository_id: "../repo" }, { ...pin, base_commit: "HEAD" },
    { ...pin, base_commit: "a".repeat(41) }, { ...pin, base_commit: "A".repeat(40) }, { ...pin, source_revision: "1".repeat(40) },
    { ...pin, source_revision: "G".repeat(64) }, { ...pin, root_path: "/private" }, { ...pin, repository_name: "代码" }]) {
    await expect(request(target, { ...post, branchProject: "p", body: { ...body, worktree } })).rejects.toThrow(/私聊/);
  }
  for (const branchProject of [undefined, "", "../project"]) {
    await expect(request(target, { ...post, branchProject, body })).rejects.toThrow(/私聊/);
  }
  expect(fetch).not.toHaveBeenCalled();
  expect(pendingWrites()).toEqual([]);
});

it.each([40, 64])("独立工作树回执与原项目、仓库、%i 位提交或来源不符时只按原标识重试", async length => {
  const worktree = { ...pin, base_commit: "b".repeat(length) };
  const body = { source, bot_id: "bot", title: "试校", worktree };
  const original = { ...post, branchProject: "p", body };
  const branch = { source, source_title: "原文", message_count: 1, anchor_message_id: "copy" };
  const receipt = { id: "new", project_id: "p", bot_id: "bot", title: body.title, unread: 0, through_message_id: "copy", last_message_id: "copy" };
  const base = { ...worktree, repository_name: "排版" };
  const changes = [{ repository_id: "another" }, { base_commit: "c".repeat(length) }, { source_revision: "2".repeat(64) }];
  for (const invalid of [undefined, null, worktree, { ...base, repository_name: " " }, { ...base, path: "/private" },
    ...changes.map(change => ({ ...base, ...change }))]) {
    vi.mocked(fetch).mockResolvedValueOnce(Response.json({ ...receipt, branch: { ...branch, worktree: invalid } }));
    await expect(request(target, original)).rejects.toThrow(/回执/);
    expect(pendingWrites()).toEqual([{ ...original, path: target, key: expect.any(String) }]);
  }
  const [saved] = pendingWrites();
  for (const change of changes) {
    await expect(request(target, { ...saved, body: { ...body, worktree: { ...worktree, ...change } } })).rejects.toThrow(/原写入/);
  }
  await expect(request(target, { ...saved, branchProject: "other" })).rejects.toThrow(/原写入/);
  const result = { ...receipt, branch: { ...branch, worktree: base } };
  vi.mocked(fetch).mockResolvedValueOnce(Response.json({ ...result, project_id: "other" })).mockResolvedValueOnce(Response.json(result));
  await expect(request(target, saved)).rejects.toThrow(/回执/);
  await expect(request(target, saved)).resolves.toEqual(result);
  expect(pendingWrites()).toEqual([]);
  for (const [, init] of vi.mocked(fetch).mock.calls) {
    expect(new Headers(init?.headers).get("Idempotency-Key")).toBe(saved.key);
    expect(JSON.parse(String(init?.body))).toEqual(body);
  }
  vi.mocked(fetch).mockResolvedValueOnce(Response.json(result));
  await expect(request(target, { ...original, body: { source, bot_id: body.bot_id, title: body.title } })).rejects.toThrow(/回执/);
});
