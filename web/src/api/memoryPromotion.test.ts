import { afterEach, expect, it, vi } from "vitest";
import { confirmPromotion, previewPromotion, type PromotionSource } from "./memoryPromotion";
import { pendingWrites, request } from "./client";

const path = "/api/v1/bots/proof%2Freader/memory/promotions";
const draft = { base_revision: "r5", id: "memo", project_id: "p", channel_id: "c", component: "周报",
  applicable_version: "v1", problem: "休息日怎么处理", decision: "周报保留周末" };

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  localStorage.clear();
});

it("提升预览与确认断线后都不进入写入日志，原有日志中的这类请求也不显示或重放", async () => {
  const writes = [path + "/preview", path].map((url, i) => ({
    path: url, method: "POST" as const, key: "promotion-" + i, body: draft,
  }));
  const storage = vi.spyOn(Storage.prototype, "setItem");
  vi.stubGlobal("fetch", async () => { throw new TypeError(); });
  await expect(request(writes[0].path, writes[0])).rejects.toThrow("无法连接服务");
  await expect(request(writes[1].path, writes[1])).rejects.toThrow("写入结果未知");
  expect(storage).not.toHaveBeenCalled();
  const other = { path: "/api/v1/projects/p/project-experiences", method: "POST", key: "manual" };
  localStorage.setItem("aw:v1:writes", JSON.stringify([...writes, other]));
  expect(pendingWrites()).toEqual([other]);
});

const source: PromotionSource = { bot: "proof/reader", revision: "r5", item: {
  id: "memo", source_revision: "r3", content: "原文", origin: "disk", updated_at: "2026-12-26T07:00:00Z",
} };
const preview = { ...draft, bot_id: source.bot, source_revision: "r3", project_name: "小组", channel_name: "编辑",
  preview_id: "preview", notice: "已确认一条来自 Bot 记忆的项目经验。" };
const memory = { bot_id: source.bot, source_memory_id: "memo", source_revision: "r3", system_receipt: true };
const receipt = { ...draft, id: "new", original_message_id: "receipt", memory_source: memory };

it("预览只接受同一个 Bot、条目、文档和来源版本、目标、公开字段及系统确认文案", async () => {
  const read = () => previewPromotion(source, draft, new AbortController().signal);
  for (const difference of [{ bot_id: "b" }, { id: "other" }, { base_revision: "r3" }, { source_revision: "r5" },
      { project_id: "q" }, { channel_id: "d" }, { project_name: "" }, { channel_name: "" }, { decision: "更改" },
      { conditions: "未选" }, { notice: "别的留言" }, { notice: undefined }, { original_message_id: "unrelated" }, { preview_id: "" }]) {
    vi.stubGlobal("fetch", async () => Response.json({ ...preview, ...difference }));
    await expect(read()).rejects.toThrow("预览与所选记忆");
  }
  vi.stubGlobal("fetch", async () => Response.json({ ...preview, other: "不回传的字段" }));
  expect(await read()).toEqual(preview);
});

it("跨频道不能把触发消息作为原始消息，外部出处不能代替消息 ID", async () => {
  const origin = { ...source.item, source: { project_id: "p", channel_id: "c", member_id: "member", turn_id: "turn",
    candidate_id: "proposal", message_id: "origin", source: "外部出处", created_at: source.item.updated_at } };
  let original = origin.source.source;
  vi.stubGlobal("fetch", async () => Response.json({ ...preview, notice: undefined, original_message_id: original }));
  const read = (channel_id: string) => previewPromotion({ ...source, item: { ...origin, source: { ...origin.source, channel_id } } },
    draft, new AbortController().signal);
  await expect(read("c")).rejects.toThrow("预览与所选记忆");
  original = "origin";
  await expect(read("d")).rejects.toThrow("预览与所选记忆");
  expect(await read("c")).toMatchObject({ original_message_id: original });
});

it("确认回执须对应同一来源、实际消息类型和公开内容，异常时保留重试机会", async () => {
  for (const difference of [{ id: "" }, { channel_id: "other" }, { original_message_id: "" }, { component: "别的组件" },
      { memory_source: undefined }, ...[{ bot_id: "other" }, { source_memory_id: "other" }, { source_revision: "r5" },
        { system_receipt: false }].map(value => ({ memory_source: { ...memory, ...value } }))]) {
    vi.stubGlobal("fetch", async () => Response.json({ ...receipt, ...difference }));
    await expect(confirmPromotion(preview, "key")).rejects.toThrow("项目经验回执与预览不符");
  }
  vi.stubGlobal("fetch", async () => Response.json({ ...receipt, memory_source: { ...memory, system_receipt: false } }));
  await expect(confirmPromotion({ ...preview, notice: undefined, original_message_id: "origin" }, "key")).rejects.toThrow("项目经验回执与预览不符");
});
