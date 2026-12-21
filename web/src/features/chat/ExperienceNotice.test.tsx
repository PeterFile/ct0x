import { act, fireEvent, render, renderHook, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { Message } from "../../api/types";
import { ExperienceNotice, useExperienceShares, verifiedShare } from "./ExperienceNotice";

const message: Message = { id: "notification", project_id: "p", channel_id: "c", sender_id: "user", sequence: 5,
  created_at: "2026-12-20T11:20:00Z", content: "请查看本次分享的项目经验，核对适用范围和出处。", source_kind: "local_user_policy" };
const item = { id: "experience", message, problem: "如何标注来源？", recipient: "林晨 · 核对 · worker-a", keyword: "来源" };

it("通知和原回执须逐项匹配，同文消息、答复、任务或其他频道不添加经验摘要", () => {
  expect(verifiedShare(message)).toBeUndefined();
  for (const change of [{ id: "another" }, { content: "不同的请求" }, { channel_id: "c2" }, { project_id: "p2" },
    { subarea_id: "topic" }, { task_id: "task" }, { reply_to_message_id: "question" }, { sender_id: "member" },
    { created_at: "later" }, { sequence: 7 }, { source_kind: "local_user_chat" as const }]) {
    expect(verifiedShare({ ...message, ...change }, item)).toBeUndefined();
  }
  expect(verifiedShare(message, item)).toBe(item);
});

it("在本次通知下查看经验与原请求，排队不能表示已送达或已读", () => {
  const open = vi.fn();
  render(<ExperienceNotice item={item} open={open} />);
  expect(screen.getByText("项目经验「如何标注来源？」已排队发给林晨 · 核对 · worker-a")).toBeVisible();
  expect(screen.queryByText(/已接收|已读|已送达/)).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "查看经验" }));
  expect(open).toHaveBeenCalledExactlyOnceWith(item);
  expect(screen.getByText(message.content)).not.toBeVisible();
  fireEvent.click(screen.getByText("查看原请求"));
  expect(screen.getByText(message.content)).toBeVisible();
});

it("切换频道或离开可写范围即清空关联，迟到的其他频道回执不能写入", () => {
  const { result, rerender } = renderHook((path: string) => useExperienceShares(path), { initialProps: "p/c" });
  const record = result.current.record;
  act(() => record(item));
  expect(result.current.items.get(message.id)).toBe(item);
  rerender("p/other");
  act(() => record(item));
  expect(result.current.items.size).toBe(0);
  rerender("p/c");
  expect(result.current.items.size).toBe(0);
  act(() => result.current.record(item));
  rerender("");
  expect(result.current.items.size).toBe(0);
});
