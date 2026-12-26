import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites, request } from "./client";
import { readMemory, validCandidates, writeMemory } from "./botMemory";

const path = "/api/v1/bots/proof%2Freader/memory/actions";
const body = { base_revision: "r1", action: "save", content: "个人写作习惯" };

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  localStorage.clear();
});

it("记忆操作断线后不进入持久写入日志，旧记录也不会被展示或重放", async () => {
  const write = { path, method: "POST" as const, key: "save-memory", body };
  const storage = vi.spyOn(Storage.prototype, "setItem");
  vi.stubGlobal("fetch", async () => { throw new TypeError(); });
  await expect(request(path, write)).rejects.toThrow(/写入结果未知/);
  expect(storage).not.toHaveBeenCalled();
  localStorage.setItem("aw:v1:writes", JSON.stringify([write]));
  expect(pendingWrites()).toEqual([]);
});

const item = { id: "a", content: body.content, origin: "editor", source_revision: "r2", updated_at: "2026-12-26T01:00:00Z" };
const receipt = { bot_id: "proof/reader", revision: "r2", items: [item] };
const source = { candidate_id: "proposal", project_id: "p", channel_id: "c", member_id: "writer",
  turn_id: "turn", source: "网页第 3 页", created_at: item.updated_at };
const proposal = { ...source, bot_id: receipt.bot_id, content: "提议原文", status: "pending" as const };

it("候选只显示所选 Bot 和审核状态的完整记录，保留触发消息缺失与分页信息", () => {
  const page = { items: [proposal], pending_count: 5, next_cursor: "next" };
  expect(validCandidates(page, receipt.bot_id, "pending")).toBe(true);
  expect(validCandidates(page, "other", "pending")).toBe(false);
  expect(validCandidates(page, receipt.bot_id, "rejected")).toBe(false);
  expect(validCandidates({ ...page, pending_count: -1 }, receipt.bot_id, "pending")).toBe(false);
  expect(validCandidates({ ...page, items: [proposal, proposal] }, receipt.bot_id, "pending")).toBe(false);
  for (const field of ["candidate_id", "project_id", "channel_id", "turn_id", "source", "member_id", "created_at", "content"]) {
    expect(validCandidates({ ...page, items: [{ ...proposal, [field]: "" }] }, receipt.bot_id, "pending")).toBe(false);
  }
  const approved = { ...proposal, status: "approved" as const, memory_id: "a", reviewed_at: item.updated_at };
  expect(validCandidates({ ...page, items: [approved] }, receipt.bot_id, "approved")).toBe(true);
  expect(validCandidates({ ...page, items: [{ ...approved, memory_id: "" }] }, receipt.bot_id, "approved")).toBe(false);
  expect(validCandidates({ ...page, items: [{ ...approved, reviewed_at: "bad" }] }, receipt.bot_id, "approved")).toBe(false);
});

it("已批准条目的来源必须可追溯，不能将损坏的来源降级成手写记忆", async () => {
  const replies = [{ ...source, candidate_id: "" }, { ...source, message_id: 2 }, source];
  vi.stubGlobal("fetch", async () => Response.json({ ...receipt, items: [{ ...item, source: replies.shift() }] }));
  const read = () => readMemory(receipt.bot_id, new AbortController().signal);
  await expect(read()).rejects.toThrow(/内容不完整/);
  await expect(read()).rejects.toThrow(/内容不完整/);
  await expect(read()).resolves.toMatchObject({ items: [{ source }] });
});

it("拒绝错配的 Bot、未知状态、残缺范围与重复条目，不把它们视作可用记忆", async () => {
  const replies = [{ ...receipt, bot_id: "other" }, { ...receipt, items: [{ ...item, issue: "unknown" }] },
    { ...receipt, items: [{ ...item, channel_id: "c" }] }, { ...receipt, items: [item, item] }, receipt];
  vi.stubGlobal("fetch", async () => Response.json(replies.shift()));
  const read = () => readMemory(receipt.bot_id, new AbortController().signal);
  for (let i = 0; i < 4; i++) await expect(read()).rejects.toThrow(/记忆与所选 Bot 不符/);
  await expect(read()).resolves.toEqual(receipt);
});

it("写入回执核对版本、操作、范围、时间和正文，允许重分配条目 ID", async () => {
  const edit = { ...body, action: "resolve" as const, id: "old", project_id: "p", channel_id: "c", expires_at: item.updated_at };
  const saved = { ...item, project_id: "p", channel_id: "c", expires_at: "2026-12-26T09:00:00+08:00" };
  const result = { ...receipt, items: [saved] };
  const replies = [{ ...result, revision: "r1" }, { ...result, conflict: true }, receipt,
    ...[{ channel_id: "another" }, { expires_at: undefined }, { content: "别的内容" }, { source_revision: "r1" }].map(change =>
      ({ ...result, items: [{ ...saved, ...change }] })), result, result];
  const fetch = vi.fn(async (_url: string, _init: RequestInit) => Response.json(replies.shift()));
  vi.stubGlobal("fetch", fetch);
  const save = () => writeMemory(receipt.bot_id, { key: "k", body: edit });
  for (let i = 0; i < 7; i++) await expect(save()).rejects.toThrow(/记忆回执/);
  await expect(save()).resolves.toEqual(result);
  expect(fetch.mock.calls[0][0]).toBe(path);
  await expect(writeMemory(receipt.bot_id, { key: "d", body: { base_revision: "r1", action: "remove", id: "a" } }))
    .rejects.toThrow(/记忆回执/);
});

it("批准回执要匹配原建议，拒绝保留原版本且不允许把同一建议加入记忆", async () => {
  const approve = { action: "approve" as const, base_revision: "r1", candidate_id: "proposal", content: item.content,
    project_id: "p", channel_id: "c" };
  const reject = { action: "reject" as const, base_revision: "r1", candidate_id: "proposal" };
  const memory = { ...receipt, items: [{ ...item, source, project_id: "p", channel_id: "c" }] };
  const unchanged = { ...receipt, revision: "r1", items: [], conflict: true };
  const replies = [{ ...memory, items: [{ ...memory.items[0], source: { ...source, candidate_id: "other" } }] },
    { ...memory, items: [{ ...memory.items[0], revoked: true }] }, memory, memory, { ...memory, revision: "r1" }, unchanged];
  vi.stubGlobal("fetch", async () => Response.json(replies.shift()));
  const apply = (body: typeof approve | typeof reject) => writeMemory(receipt.bot_id, { key: "k", body });
  await expect(apply(approve)).rejects.toThrow(/记忆回执/);
  await expect(apply(approve)).rejects.toThrow(/记忆回执/);
  await expect(apply(approve)).resolves.toEqual(memory);
  await expect(apply(reject)).rejects.toThrow(/记忆回执/);
  await expect(apply(reject)).rejects.toThrow(/记忆回执/);
  await expect(apply(reject)).resolves.toEqual(unchanged);
});

it("审批断线后只允许从本次编辑重试，不在浏览器日志记录、展示或重放正文与出处", async () => {
  const writes = [
    { key: "approve", body: { action: "approve" as const, base_revision: "r1", candidate_id: "proposal",
      content: "私密参考", confirm_global: true as const } },
    { key: "reject", body: { action: "reject" as const, base_revision: "r1", candidate_id: "proposal" } },
  ];
  const storage = vi.spyOn(Storage.prototype, "setItem");
  vi.stubGlobal("fetch", async () => { throw new TypeError(); });
  for (const write of writes) await expect(writeMemory(receipt.bot_id, write)).rejects.toThrow(/写入结果未知/);
  expect(storage).not.toHaveBeenCalled();
  localStorage.setItem("aw:v1:writes", JSON.stringify(writes.map(write => ({ ...write, path, method: "POST", source }))));
  expect(pendingWrites()).toEqual([]);
});

it("整理建议必须按原文顺序指向可用条目，只能合并同内容、范围和精确期限的有效副本", async () => {
  const first = { ...item, project_id: "p", channel_id: "c", expires_at: "2032-03-01T00:00:00.123456789Z" };
  const second = { ...first, id: "b", expires_at: "2032-03-01T08:00:00.123456789+08:00" };
  const past = { ...item, id: "c", issue: "expired", expires_at: item.updated_at };
  const duplicate = { reason: "duplicate", id: "b", keep_id: "a" };
  const expired = { reason: "expired", id: "c" };
  const valid = { ...receipt, items: [first, second, past], organization: [duplicate, expired] };
  const invalid = [
    ...[{}, [null], [duplicate, duplicate], [expired, duplicate], [{ ...duplicate, reason: "similar" }],
      [{ ...duplicate, keep_id: "b" }], [{ ...duplicate, keep_id: "c" }], [{ ...duplicate, keep_id: "" }],
      [{ ...duplicate, id: "missing" }], [{ ...expired, keep_id: "a" }], [{ ...expired, id: "a" }], [{ ...duplicate, source }]]
      .map(organization => ({ ...valid, organization })),
    ...[{ content: first.content + " " }, { channel_id: "other" }, { project_id: "other" },
      { expires_at: "2032-03-01T00:00:00.123456780Z" }, { issue: "conflict" }, { issue: "expired" }, { revoked: true }]
      .map(change => ({ ...valid, items: [first, { ...second, ...change }, past] })),
    { ...valid, items: [{ ...first, issue: "conflict" }, second, past] },
    { ...valid, items: [first, second, { ...second, id: "c" }], organization: [duplicate, { ...duplicate, id: "c", keep_id: "b" }] },
  ];
  const replies = [...invalid, valid];
  vi.stubGlobal("fetch", async () => Response.json(replies.shift()));
  const read = () => readMemory(receipt.bot_id, new AbortController().signal);
  for (const _ of invalid) await expect(read()).rejects.toThrow(/内容不完整/);
  await expect(read()).resolves.toEqual(valid);
});

it("整理回执必须换版并可撤销，核对已移出项与保留项", async () => {
  const body = { base_revision: "r1", action: "organize" as const, selections: [
    { reason: "duplicate" as const, id: "b", keep_id: "a" }, { reason: "expired" as const, id: "c" },
  ] };
  const saved = { ...receipt, can_undo: true };
  const invalid = [receipt, { ...saved, revision: "r1" }, { ...saved, items: [] }, { ...saved, items: [{ ...item, revoked: true }] },
    ...["b", "c"].map(id => ({ ...saved, items: [item, { ...item, id }] }))];
  const replies = [...invalid, saved];
  vi.stubGlobal("fetch", async () => Response.json(replies.shift()));
  const save = () => writeMemory(receipt.bot_id, { key: "arrange", body });
  for (const _ of invalid) await expect(save()).rejects.toThrow(/记忆回执/);
  await expect(save()).resolves.toEqual(saved);
});
