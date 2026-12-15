import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Decision } from "../../api/types";
import { DecisionCard } from "./Inbox";

afterEach(() => { vi.unstubAllGlobals(); localStorage.clear(); });

it("验收答复未获确认时锁定原意见，重试原答复并显示拒收回执", async () => {
  const item: Decision = {
    project_id: "p", channel_id: "c", id: "review", author_member_id: "dev", source_message_id: "m",
    kind: "decision", relay: "task_owner", version: 3, status: "open", created_at: "2026-12-01T00:00:00Z",
    question: { action: "review_submission", submission_id: "s", text: "请验收交付" },
  };
  const writes: RequestInit[] = [];
  vi.stubGlobal("fetch", async (_path: string, init: RequestInit) => {
    writes.push(init);
    if (writes.length === 1) throw new TypeError("连接中断");
    return Response.json({ ...item, status: "answered", answer_review: { outcome: "rejected", reason: "列数不符" } });
  });
  render(<DecisionCard decision={item} onAnswer={vi.fn()} />);
  expect(screen.queryByRole("button", { name: /发起修复/ })).toBeNull();
  const opinion = screen.getByRole("textbox", { name: "验收意见" });
  fireEvent.change(opinion, { target: { value: "列数不符" } });
  fireEvent.click(screen.getByRole("button", { name: "拒收" }));
  const retry = await screen.findByRole("button", { name: "重试原答复" });
  expect(screen.getByText(/上次答复「拒收」尚未确认/)).toBeVisible();
  expect(opinion).toHaveAttribute("readonly");
  expect(screen.queryByRole("button", { name: "接纳提交" })).toBeNull();
  fireEvent.click(retry);
  expect(await screen.findByText("答复已保存 · 拒收 · 列数不符")).toBeVisible();
  expect(writes).toHaveLength(2);
  const key = new Headers(writes[0].headers).get("Idempotency-Key");
  expect(key).toBeTruthy();
  expect(new Headers(writes[1].headers).get("Idempotency-Key")).toBe(key);
  expect(writes[1].body).toBe(writes[0].body);
  expect(JSON.parse(String(writes[1].body))).toEqual({
    version: 3, review: { submission_id: "s", outcome: "rejected", reason: "列数不符" },
  });
});

it.each([["platform", "平台"], ["user", "你"], ["member", "验证者"]])("按决定来源身份显示作者 %s", (id, name) => {
  const decision: Decision = {
    project_id: "p", channel_id: "c", id: "review", author_member_id: id, author_name: "验证者", source_message_id: "m",
    kind: "decision", relay: "task_owner", version: 3, status: "open", created_at: "2026-12-01T00:00:00Z",
    question: { action: "review_submission", submission_id: "s", text: "请验收交付" },
  };
  render(<DecisionCard decision={decision} onAnswer={vi.fn()} />);
  expect(screen.getByText(name)).toBeVisible();
  expect(screen.getByText("事项版本 3")).toBeVisible();
});

it("权限申请不能仅凭文字同意，选中后过期也不能提交", () => {
  const item: Decision = {
    project_id: "p", channel_id: "c", id: "permission", author_member_id: "user", source_message_id: "m",
    kind: "authorization", relay: "origin_channel", version: 3, status: "open", created_at: "2026-12-01T00:00:00Z",
    question: {
      action: "authorize_work", text: "允许只读调查吗？", policy_operation: "read_only_investigation",
      requested_task: { title: "检查样本" }, options: [{ label: "获准目录", effect: "authorize", member_id: "a" }],
    },
    expires_at: new Date(Date.now() + 60000).toISOString(),
  };
  const request = vi.fn();
  vi.useFakeTimers();
  try {
    render(<DecisionCard decision={item} members={[]} onAnswer={vi.fn()} request={request} />);
    expect(screen.getByText("所选目录 · 只读调查")).toBeVisible();
    fireEvent.change(screen.getByLabelText("答复"), { target: { value: "同意" } });
    expect(screen.getByRole("button", { name: "提交答复" })).toBeDisabled();
    fireEvent.click(screen.getByRole("radio", { name: "获准目录" }));
    expect(screen.getByRole("button", { name: "提交答复" })).toBeEnabled();
    act(() => vi.advanceTimersByTime(61000));
    expect(screen.getByText("申请已过期，请重新发起。")).toBeVisible();
    expect(screen.queryByRole("button", { name: "提交答复" })).toBeNull();
    expect(request).not.toHaveBeenCalled();
  } finally { vi.useRealTimers(); }
});

it("回执默认收起，新的接收与续办凭据优先于本地保存结果", async () => {
  const item: Decision = {
    project_id: "p", channel_id: "c", id: "q", author_member_id: "dev", source_message_id: "m",
    kind: "decision", relay: "task_owner", version: 1, status: "open", created_at: "2026-12-01T00:00:00Z",
    question: { text: "导出范围？", facts: "周一到周五的数据已备齐。" },
  };
  const saved = { ...item, status: "answered" as const, answer_id: "a", answer_text: "仅工作日", answer_progress: "saved" as const };
  vi.stubGlobal("fetch", async () => Response.json(saved));
  const onAnswer = vi.fn();
  const view = render(<DecisionCard decision={item} onAnswer={onAnswer} />);
  fireEvent.change(screen.getByRole("textbox", { name: "答复" }), { target: { value: "仅工作日" } });
  fireEvent.click(screen.getByRole("button", { name: "提交答复" }));
  const summary = await screen.findByText("答复已保存 · 仅工作日");
  expect(screen.getByText(item.question.text)).not.toBeVisible();
  expect(screen.queryByRole("textbox")).toBeNull();
  fireEvent.click(summary);
  expect(screen.getByText(item.question.text)).toBeVisible();
  view.rerender(<DecisionCard decision={{ ...saved, answer_progress: "received" }} onAnswer={onAnswer} />);
  expect(screen.getByText("答复已接收 · 仅工作日")).toBeVisible();
  expect(screen.getByText(item.question.text)).toBeVisible();
  view.rerender(<DecisionCard decision={{ ...saved, answer_progress: "resumed" }} onAnswer={onAnswer} />);
  expect(screen.getByText("工作已恢复 · 仅工作日")).toBeVisible();
  expect(onAnswer).toHaveBeenCalledTimes(1);
});
