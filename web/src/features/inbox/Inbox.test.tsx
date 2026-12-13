import { fireEvent, render, screen } from "@testing-library/react";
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
