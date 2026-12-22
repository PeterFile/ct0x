import { act, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { applyLiveActivity, type LiveRunActivity } from "../../api/liveActivity";
import type { Decision } from "../../api/types";
import { MemberActivity } from "./MemberActivity";
import { ActiveAvatar } from "./MemberAvatar";

const actor = { project_id: "p", channel_id: "c", member_id: "m", turn_id: "turn" };

function display(runs: ReadonlyMap<string, LiveRunActivity>, decisions: Decision[] = []) {
  return <MemberActivity runs={runs} fresh offline={false} decisions={decisions}>
    <ActiveAvatar id="m" name="周一" />
  </MemberActivity>;
}

function receive(runs: ReadonlyMap<string, LiveRunActivity>, update: object) {
  return applyLiveActivity(runs, JSON.stringify({ ...actor, ...update }), "p", "c");
}

afterEach(() => vi.useRealTimers());

it("只在观察到的运行完成后短暂提示，重放旧回执不再次显示完成", () => {
  vi.useFakeTimers();
  const active = receive(new Map(), { sequence: 1, replace: true, phase: "thinking", state: "running" });
  const { rerender } = render(display(active));
  expect(screen.getByRole("img")).toHaveAccessibleName("周一 · 正在思考");
  const done = { sequence: 2, closed: true, state: "succeeded" };
  const completed = receive(active, done);
  rerender(display(completed));
  expect(screen.getByRole("img")).toHaveAccessibleName("周一 · 已完成");
  act(() => vi.advanceTimersByTime(3000));
  expect(screen.getByRole("img")).toHaveAccessibleName("周一 · 空闲");
  rerender(display(receive(new Map(), done)));
  expect(screen.getByRole("img")).toHaveAccessibleName("周一 · 空闲");
});

it("任务受阻和待答先于并行工作，按实际负责人显示，不挪用其他成员的待答状态", () => {
  const running = receive(new Map(), { sequence: 1, replace: true, state: "starting" });
  const decision: Decision = {
    ...actor, id: "d", author_member_id: "helper", owner_member_id: "m", task_id: "task", source_message_id: "msg",
    relay: "task_owner", status: "open", kind: "unblock", version: 1,
    question: { text: "缺少资料，如何继续？" }, created_at: "2026-12-13T08:15:00Z",
  };
  const { rerender } = render(display(running, [decision]));
  expect(screen.getByRole("img")).toHaveAccessibleName("周一 · 任务受阻 · 缺少资料，如何继续？");
  rerender(display(running, [decision, { ...decision, id: "other", kind: "decision", question: { text: "选择哪种格式？" } }]));
  expect(screen.getByRole("img")).toHaveAccessibleName("周一 · 等你回答 · 选择哪种格式？");
  rerender(display(running, [{ ...decision, kind: "decision", question: { action: "native_reply", text: "请回答以下问题",
    items: ["采用哪种格式？", "保留日期吗？"].map((text, index) => ({ id: String(index), text, kind: "single", options: [{ id: "keep", label: "保留" }] })) } }]));
  expect(screen.getByRole("img")).toHaveAccessibleName("周一 · 等你回答 · 采用哪种格式？ · 共 2 题");
  rerender(display(running, [{ ...decision, owner_member_id: "helper" }]));
  expect(screen.getByRole("img")).toHaveAccessibleName("周一 · 正在准备");
  const unknown = receive(running, { sequence: 2, closed: true, state: "unknown" });
  rerender(display(unknown));
  expect(screen.getByRole("img")).toHaveAccessibleName("周一 · 运行结果待核对");
});

it("失败只反馈 2.5 秒，待核对不超时，停止与断线均不显示完成", () => {
  vi.useFakeTimers();
  const active = receive(new Map(), { sequence: 1, replace: true, phase: "responding", state: "running" });
  const { rerender } = render(display(active));
  const shows = (label: string) => expect(screen.getByRole("img")).toHaveAccessibleName("周一 · " + label);
  shows("正在回复");
  rerender(display(receive(active, { sequence: 2, closed: true, state: "failed" })));
  act(() => vi.advanceTimersByTime(2499));
  shows("运行失败");
  act(() => vi.advanceTimersByTime(1));
  shows("空闲");
  const checking = receive(active, { sequence: 2, closed: true, state: "unknown" });
  rerender(display(checking));
  act(() => vi.advanceTimersByTime(5000));
  shows("运行结果待核对");
  rerender(<MemberActivity runs={checking} fresh={false} offline decisions={[]}>
    <ActiveAvatar id="m" name="周一" />
  </MemberActivity>);
  shows("连接中断，当前动作未知");
  rerender(display(checking));
  shows("运行结果待核对");
  rerender(display(receive(checking, { sequence: 3, closed: true, state: "aborted_after_crash" })));
  shows("空闲");
  const stopping = receive(active, { sequence: 2, base_sequence: 1, state: "cancel_requested" });
  rerender(display(stopping));
  shows("等待停止回执");
  rerender(display(receive(stopping, { sequence: 3, closed: true, state: "aborted" })));
  shows("空闲");
});
