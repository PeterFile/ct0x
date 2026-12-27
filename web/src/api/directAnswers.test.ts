import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites, request } from "./client";

const path = "/api/v1/me/decisions/dq_1/answer";
const source = { direct_chat_id: "a", message_id: "source" };
const write = { method: "POST" as const, key: "original", body: { version: 3, direct_source: source, text: "十二月" } };
const receipt = {
  id: "dq_1", version: 3, relay: "direct_chat", direct_chat_id: "a", direct_chat_title: "月报", project_id: "",
  kind: "decision", status: "answered", author_member_id: "", bot_id: "bot", source_message_id: "source", author_turn_id: "turn",
  question: { text: "按哪个月汇总？", action: "native_reply" }, answer_text: "十二月",
  answer_progress: "saved", answer_id: "answer", answer_message_id: "reply", answered_at: "2026-12-26T10:00:00Z",
};

afterEach(() => { vi.unstubAllGlobals(); localStorage.clear(); });

it("私聊答复只接受同一来源和版本的完整回执，错配时保留原请求和键", async () => {
  vi.stubGlobal("fetch", vi.fn());
  for (const invalid of [
    { id: "dq_2" }, { status: "open" }, { relay: "origin_channel" }, { channel_id: "other" }, { version: 1 },
    { direct_chat_id: "b" }, { bot_id: "" }, { source_message_id: "other" }, { answer_id: "" }, { answer_message_id: "" },
    { answer_message_id: "source" }, { answered_at: "" }, { answer_progress: "" }, { answer_text: "十一月" },
    { author_turn_id: "" }, { answer_progress: "resumed", native_reply_state: "sending" }, { answer_progress: "received" },
    { question: { ...receipt.question, permission: true } }, { answer_option_index: 1 },
  ]) {
    vi.mocked(fetch).mockResolvedValueOnce(Response.json({ ...receipt, ...invalid }));
    await expect(request(path, write)).rejects.toThrow(/回执/);
    expect(pendingWrites()).toEqual([{ ...write, path }]);
  }
  vi.mocked(fetch).mockResolvedValueOnce(Response.json(receipt));
  await expect(request(path, write)).resolves.toEqual(receipt);
  expect(pendingWrites()).toEqual([]);
  expect(new Set(vi.mocked(fetch).mock.calls.map(([, init]) => new Headers(init?.headers).get("Idempotency-Key")))).toEqual(new Set([write.key]));
});

it("逐题回执核对选项、补充和题目顺序，不能只看拼接文字", async () => {
  const question = { ...receipt.question, items: [
    { id: "q", text: "数据范围", kind: "multiple", options: [{ id: "a", label: "去年" }, { id: "b", label: "今年" }] },
  ] };
  const answers = [{ question_id: "q", option_ids: ["a", "b"], text: "含周末" }];
  const input = { ...write, body: { version: 3, direct_source: source, answers: [{ ...answers[0], option_ids: ["b", "a"], text: "  含周末 " }] } };
  const valid = { ...receipt, question, answers, answer_text: "数据范围 去年，今年，含周末" };
  vi.stubGlobal("fetch", vi.fn());
  for (const wrong of [{ ...answers[0], option_ids: ["a"] }, { ...answers[0], text: "不含周末" }, { ...answers[0], question_id: "else" }]) {
    vi.mocked(fetch).mockResolvedValueOnce(Response.json({ ...valid, answers: [wrong] }));
    await expect(request(path, input)).rejects.toThrow(/回执/);
    expect(pendingWrites()).toEqual([{ ...input, path }]);
  }
  vi.mocked(fetch).mockResolvedValueOnce(Response.json(valid));
  await expect(request(path, input)).resolves.toEqual(valid);
  expect(pendingWrites()).toEqual([]);
});

it.each([["allow_once", 1], ["deny_once", 0]] as const)("单次操作 %s 的相反选项不可作为回执", async (permission, index) => {
  const options = [{ label: "拒绝本次", effect: "deny_once" }, { label: "仅允许本次", effect: "allow_once" }];
  const question = { ...receipt.question, permission: true, options };
  const input = { ...write, body: { version: 3, direct_source: source, permission } };
  const valid = { ...receipt, question, answer_option_index: index, answer_text: options[index].label };
  vi.stubGlobal("fetch", vi.fn()
    .mockResolvedValueOnce(Response.json({ ...valid, answer_option_index: 1 - index }))
    .mockResolvedValueOnce(Response.json({ ...valid, question: { ...question, options: [options[0], { ...options[1], effect: "deny_once" }] } }))
    .mockResolvedValueOnce(Response.json(valid)));
  await expect(request(path, input)).rejects.toThrow(/回执/);
  await expect(request(path, input)).rejects.toThrow(/回执/);
  expect(pendingWrites()).toEqual([{ ...input, path }]);
  await expect(request(path, input)).resolves.toEqual(valid);
  expect(pendingWrites()).toEqual([]);
});

it("混入频道来源、成员或多种答案的私聊请求不得写入", async () => {
  vi.stubGlobal("fetch", vi.fn());
  for (const extra of [
    { chat_source: { project_id: "p", channel_id: "c", message_id: "m" } }, { direct_source: { ...source, message_id: "" } },
    { permanent: true }, { member_id: "agent" }, { option_index: 1 }, { permission: "deny_once" }, { answers: [] },
  ]) {
    await expect(request(path, { ...write, body: { ...write.body, ...extra } })).rejects.toThrow(/私聊/);
  }
  expect(fetch).not.toHaveBeenCalled();
  expect(pendingWrites()).toEqual([]);
});

it("丢失回执后重试遇到权限变更，保留原请求供核对", async () => {
  vi.stubGlobal("fetch", vi.fn().mockRejectedValueOnce(new Error("断线"))
    .mockResolvedValueOnce(Response.json({ error: { message: "此私聊仅保留只读历史" } }, { status: 403 })));
  await expect(request(path, write)).rejects.toThrow(/结果未知/);
  await expect(request(path, write)).rejects.toThrow(/只读历史/);
  expect(pendingWrites()).toEqual([{ ...write, path }]);
});

it("同键答复不能换 Bot、项目或运行轮次，不把核对用的身份送入正文", async () => {
  const origin = { project_id: "", bot_id: "bot", author_turn_id: "turn" };
  const original = { ...write, answerOrigin: origin };
  const send = vi.fn().mockRejectedValueOnce(new Error("断线"))
    .mockResolvedValueOnce(Response.json({ ...receipt, author_turn_id: "other" }))
    .mockResolvedValueOnce(Response.json({ ...receipt, native_reply_state: "sending" }));
  vi.stubGlobal("fetch", send);
  await expect(request(path, original)).rejects.toThrow(/结果未知/);
  for (const changed of [{ project_id: "p" }, { bot_id: "another" }, { author_turn_id: "next" }]) {
    await expect(request(path, { ...write, answerOrigin: { ...origin, ...changed } })).rejects.toThrow(/原写入不一致/);
  }
  expect(send).toHaveBeenCalledTimes(1);
  await expect(request(path, original)).rejects.toThrow(/回执/);
  expect(pendingWrites()).toEqual([{ ...original, path }]);
  await expect(request(path, original)).resolves.toEqual({ ...receipt, native_reply_state: "sending" });
  expect(pendingWrites()).toEqual([]);
  for (const [, init] of send.mock.calls) expect(JSON.parse(init.body)).toEqual(write.body);
});
