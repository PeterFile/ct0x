import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites, request } from "./client";
import { readMemory, writeMemory } from "./botMemory";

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
