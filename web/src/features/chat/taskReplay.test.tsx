import { renderHook } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { applyLiveActivity } from "../../api/liveActivity";
import type { Task } from "../../api/types";
import { useReplies } from "./replies";

it("重连后只展示本次任务失败，保留待核对状态和无任务的回复", () => {
  const scope = { project_id: "p", channel_id: "c" };
  const frame = { ...scope, subarea_id: "task", sequence: 1, member_id: "member", closed: true, state: "failed" };
  const activity = [
    { turn_id: "old", attempt_id: "a" },
    { turn_id: "current", attempt_id: "b" },
    { turn_id: "uncertain", attempt_id: "c", state: "unknown" },
    { turn_id: "chat" },
  ].reduce<ReturnType<typeof applyLiveActivity>>((runs, item) =>
    applyLiveActivity(runs, JSON.stringify({ ...frame, ...item }), "p", "c"), new Map());
  const task: Task = { ...scope, id: "task", revision: 1, title: "列顺序", status: "failed", created_at: "", active_attempt_id: "b" };
  const { result, rerender } = renderHook((current: Task) =>
    useReplies("/api/v1/projects/p/channels/c", activity, [], vi.fn(), true, undefined, current), { initialProps: task });
  expect([...result.current.visible.keys()]).toEqual(["current", "uncertain", "chat"]);
  rerender({ ...task, active_attempt_id: undefined, status: "completed" });
  expect([...result.current.visible.keys()]).toEqual(["uncertain", "chat"]);
});
