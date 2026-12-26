import { expect, it } from "vitest";
import { applyLiveActivity, type LiveRunActivity } from "./liveActivity";

const frame = { project_id: "p", channel_id: "c", turn_id: "t1", attempt_id: "a1", member_id: "m1" };
const send = { kind: "connector", source: "platform", operation: "send_message", index: 1, state: "running", sequence: 1 };

function update(runs: ReadonlyMap<string, LiveRunActivity>, changes: object, prior?: ReadonlyMap<string, LiveRunActivity>) {
  return applyLiveActivity(runs, JSON.stringify({ ...frame, ...changes }), "p", "c", prior, 10);
}

it("快照按首次出现的序号还原并行工具和首字，不串成员或尝试", () => {
  const tools = [send, { ...send, index: 2, sequence: 3 }];
  const first = update(new Map(), { sequence: 3, replace: true, text_sequence: 2, text: "甲", tools });
  const other = update(first, { turn_id: "t2", attempt_id: "a2", member_id: "m2", sequence: 1, replace: true, tools: [send] });
  expect(other.get("t1")?.parts.map(part => part.kind)).toEqual(["tool", "text", "tool"]);
  const stale = { sequence: 5, closed: true, state: "succeeded", tools: [{ ...send, state: "failed" }] };
  expect(update(other, { ...stale, member_id: "m2" })).toBe(other);
  expect(update(other, { ...stale, attempt_id: "a2" })).toBe(other);
  expect(update(other, { ...stale, channel_id: "other" })).toBe(other);
  const result = update(other, { sequence: 4, base_sequence: 3, tools: [{ ...send, state: "failed" }, { ...tools[1], state: "succeeded" }] });
  const done = update(result, stale);
  expect(done.get("t2")?.parts).toEqual(other.get("t2")?.parts);
  expect(done.get("t1")?.parts.map(part => part.kind)).toEqual(["tool", "receipt"]);
  expect(update(done, stale)).toBe(done);
  expect(update(done, { sequence: 6, replace: true, text: "迟到" })).toBe(done);
  expect(update(new Map(), stale, done).get("t1")).toEqual(done.get("t1"));
});

it("关闭帧先到也呈现失败，旧版重放按身份去重并隐藏底层标识", () => {
  const failed = { ...send, state: "failed", key: "private", summary: "restricted" };
  const result = update(new Map(), { sequence: 4, closed: true, state: "succeeded", text: "答", tools: [failed] });
  const parts = result.get("t1")?.parts;
  expect(parts).toMatchObject([
    { kind: "tool", tool: { name: "发送消息", summary: "未能确认送达", state: "failed" } },
    { kind: "receipt" },
  ]);
  expect(JSON.stringify(parts)).not.toMatch(/private|restricted|答/);
  const legacy = update(new Map(), { sequence: 1, replace: true,
    tools: [{ kind: "tool", index: 1, state: "failed", name: "mcp__aw_member__send_message" }] });
  const closed = update(legacy, { sequence: 2, closed: true, state: "succeeded" });
  expect(closed.get("t1")?.parts).toMatchObject([{ kind: "tool", tool: { name: "发送消息" } }, { kind: "receipt" }]);
});

it("记忆提议只展示操作和状态，失败也不回显内容与出处", () => {
  const tools = [
    { ...send, operation: "propose_memory" },
    { kind: "tool", index: 2, name: "mcp__aw_member__propose_memory" },
  ].map(tool => ({ ...tool, state: "failed", summary: "private", detail: "未审核的内容", error: "资料第 9 页" }));
  const result = update(new Map(), { sequence: 1, replace: true, tools });
  const parts = result.get("t1")?.parts;
  expect(parts).toMatchObject(tools.map(() => ({ kind: "tool", tool: { name: "提交记忆建议", state: "failed" } })));
  expect(JSON.stringify(parts)).not.toMatch(/private|未审核的内容|资料第 9 页/);
});

it("刷新后每份回执留在所属工具的时间位置，后续失败不会被推到聊天末尾", () => {
  let runs: ReadonlyMap<string, LiveRunActivity> = new Map();
  for (const n of [1, 2]) {
    runs = update(runs, { turn_id: "turn-" + n, sequence: 3, closed: true, state: "succeeded",
      tools: [{ ...send, state: "failed", started_at: new Date(n).toISOString() }] });
  }
  expect([...runs.values()].flatMap(run => run.parts.map(part => part.at))).toEqual([1, 1, 2, 2]);
});

it("重连按首次观测排序，只有终态时不假定开始时间", () => {
  const pending = new Date(3).toISOString();
  const running = new Date(4).toISOString();
  const finished = new Date(5).toISOString();
  const result = update(new Map(), { sequence: 3, replace: true, tools: [
    { ...send, pending_at: pending, started_at: running, finished_at: finished, state: "succeeded" },
    { ...send, index: 2, finished_at: finished, state: "failed" },
  ] });
  expect(result.get("t1")?.parts.map(part => part.at)).toEqual([3, 5]);
  for (const stamp of [{ pending_at: "invalid" }, { finished_at: 5 }]) {
    expect(update(result, { sequence: 4, replace: true, tools: [{ ...send, ...stamp }] })).toBe(result);
  }
});
