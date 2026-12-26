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
