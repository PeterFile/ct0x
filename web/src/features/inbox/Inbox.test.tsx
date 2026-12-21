import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Decision } from "../../api/types";
import { DecisionCard } from "./Inbox";

afterEach(() => { vi.unstubAllGlobals(); localStorage.clear(); });

it("答复未获确认时锁定原文，重试时复用同一答复和幂等键", async () => {
  const item: Decision = {
    project_id: "p", channel_id: "c", id: "question", author_member_id: "dev", source_message_id: "m",
    kind: "decision", relay: "task_owner", version: 3, status: "open", created_at: "2026-12-01T00:00:00Z",
    question: { text: "表格有哪里需要调整？" },
  };
  const writes: RequestInit[] = [];
  vi.stubGlobal("fetch", async (_path: string, init: RequestInit) => {
    writes.push(init);
    if (writes.length === 1) throw new TypeError("连接中断");
    return Response.json({ ...item, status: "answered", answer_text: "列数不符" });
  });
  render(<DecisionCard decision={item} onAnswer={vi.fn()} />);
  expect(screen.queryByRole("button", { name: /发起修复/ })).toBeNull();
  const opinion = screen.getByRole("textbox", { name: "答复" });
  fireEvent.change(opinion, { target: { value: "列数不符" } });
  fireEvent.click(screen.getByRole("button", { name: "提交答复" }));
  const retry = await screen.findByRole("button", { name: "重试原答复" });
  expect(screen.getByText(/上次答复尚未确认/)).toBeVisible();
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(screen.getByText("列数不符")).toBeVisible();
  expect(opinion).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "提交答复" })).toBeNull();
  fireEvent.click(retry);
  expect(await screen.findByText("答复已保存 · 列数不符")).toBeVisible();
  expect(writes).toHaveLength(2);
  const key = new Headers(writes[0].headers).get("Idempotency-Key");
  expect(key).toBeTruthy();
  expect(new Headers(writes[1].headers).get("Idempotency-Key")).toBe(key);
  expect(writes[1].body).toBe(writes[0].body);
  expect(JSON.parse(String(writes[1].body))).toEqual({
    version: 3, text: "列数不符",
  });
});

it.each([["platform", "平台"], ["user", "你"], ["member", "验证者"]])("按决定来源身份显示作者 %s", (id, name) => {
  const decision: Decision = {
    project_id: "p", channel_id: "c", id: "question", author_member_id: id, author_name: "验证者", source_message_id: "m",
    kind: "decision", relay: "task_owner", version: 3, status: "open", created_at: "2026-12-01T00:00:00Z",
    question: { text: "表格有哪里需要调整？" },
  };
  render(<DecisionCard decision={decision} onAnswer={vi.fn()} />);
  expect(screen.getByText(name)).toBeVisible();
  expect(screen.getByText("事项版本")).not.toBeVisible();
  fireEvent.click(screen.getByText("查看技术标识"));
  expect(screen.getByText("事项版本")).toBeVisible();
  expect(screen.getByText("3")).toBeVisible();
});

it("选中业务选项后问题过期，无法提交", () => {
  const item: Decision = {
    project_id: "p", channel_id: "c", id: "expired", author_member_id: "user", source_message_id: "m",
    kind: "decision", relay: "origin_channel", version: 3, status: "open", created_at: "2026-12-01T00:00:00Z",
    question: { text: "使用哪种格式？", options: [{ label: "CSV" }, { label: "JSON" }] },
    expires_at: new Date(Date.now() + 60000).toISOString(),
  };
  const request = vi.fn();
  vi.useFakeTimers();
  try {
    render(<DecisionCard decision={item} members={[]} onAnswer={vi.fn()} request={request} />);
    fireEvent.click(screen.getByRole("radio", { name: "CSV" }));
    expect(screen.getByRole("button", { name: "提交答复" })).toBeEnabled();
    act(() => vi.advanceTimersByTime(61000));
    expect(screen.getByText("问题已过期，无法作答。")).toBeVisible();
    expect(screen.queryByRole("button", { name: "提交答复" })).toBeNull();
    expect(request).not.toHaveBeenCalled();
  } finally { vi.useRealTimers(); }
});

it.each(["JSON，使用中文表头", "使用中文表头"])("单选回执的选项和说明各显示一次，答复原文为 %s", text => {
  const item: Decision = {
    project_id: "p", channel_id: "c", id: "q", author_member_id: "dev", source_message_id: "m", kind: "decision", relay: "task_owner",
    version: 1, status: "answered", created_at: "2026-12-01T00:00:00Z", answer_option_index: 1, answer_text: text,
    question: { text: "选择导出格式", options: [{ label: "CSV" }, { label: "JSON" }] },
  };
  render(<DecisionCard decision={item} onAnswer={vi.fn()} />);
  expect(screen.getByRole("status")).toHaveTextContent(/^答复已保存 · JSON · 使用中文表头$/);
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

it("业务选项可清除，保留独立文字，重试前只读核对原选项和原答复", async () => {
  const decision: Decision = {
    project_id: "p", channel_id: "c", id: "q", author_member_id: "dev", source_message_id: "m",
    kind: "decision", relay: "task_owner", version: 1, status: "open", created_at: "2026-12-01T00:00:00Z",
    question: { text: "放在哪里？", facts: "两张图", options: [{ label: "正文", effect: "放在分析后" }, { label: "继续讨论", effect: "dismiss" }] },
  };
  const request = vi.fn().mockResolvedValue({ ...decision, status: "answered", answer_option_index: 0, answer_text: "正文，确认" });
  const view = render(<DecisionCard decision={decision} onAnswer={vi.fn()} request={request} />);
  expect(screen.getAllByText("继续讨论")).toHaveLength(1);
  const pick = screen.getByRole("radio", { name: /正文/ });
  fireEvent.click(pick);
  const note = screen.getByRole("textbox", { name: "答复" });
  fireEvent.change(note, { target: { value: "保留草稿" } });
  fireEvent.click(screen.getByRole("button", { name: "清除选择" }));
  expect(note).toHaveValue("保留草稿");
  expect(pick).not.toBeChecked();
  const body = { version: 1, option_index: 0, text: "确认" };
  const path = "/api/v1/me/decisions/q/answer";
  localStorage.setItem("aw:v1:writes", JSON.stringify([{ path, method: "POST", body, key: "same" }]));
  view.rerender(<DecisionCard decision={decision} onAnswer={vi.fn()} request={request} />);
  expect(screen.getByText("事项版本 1")).toBeVisible();
  expect(screen.getByText(/正文\s+确认/)).toBeVisible();
  expect(screen.queryByRole("radio")).toBeNull();
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(screen.getByText("继续讨论")).not.toBeVisible();
  fireEvent.click(screen.getByText("查看原选项"));
  expect(screen.getByText("继续讨论")).toBeVisible();
  expect(request).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "重试原答复" }));
  expect(await screen.findByText("答复已保存 · 正文 · 确认")).toBeVisible();
  expect(request).toHaveBeenCalledExactlyOnceWith(path, { method: "POST", key: "same", body });
});

it("待确认的原选择失效时只读保留原值", () => {
  const decision: Decision = {
    project_id: "p", channel_id: "c", id: "q", author_member_id: "dev", source_message_id: "m",
    kind: "decision", relay: "task_owner", version: 1, status: "open", created_at: "2026-12-01T00:00:00Z",
    question: { text: "放在哪里？", options: [{ label: "附录" }] }, unavailable_option_indices: [0],
  };
  localStorage.setItem("aw:v1:writes", JSON.stringify([{
    path: "/api/v1/me/decisions/q/answer", method: "POST", body: { version: 1, option_index: 0 }, key: "same",
  }]));
  render(<DecisionCard decision={decision} onAnswer={vi.fn()} />);
  expect(screen.getByText("原答复已无法核实，请查看最新事项和已答回执。")).toBeVisible();
  expect(screen.getAllByText("附录").filter(el => !el.closest("details"))).toHaveLength(1);
  expect(screen.queryByRole("button", { name: "重试原答复" })).toBeNull();
  expect(screen.queryByRole("button", { name: "提交答复" })).toBeNull();
});
