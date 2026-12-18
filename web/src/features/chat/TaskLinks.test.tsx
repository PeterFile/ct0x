import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Message } from "../../api/types";
import { Chat } from "./Chat";

afterEach(() => {
  localStorage.clear();
  vi.unstubAllGlobals();
});

it("只在同一任务最后一条消息显示入口，重连时保留焦点、草稿和引用", async () => {
  const path = "/api/v1/projects/p/channels/c";
  const first: Message = { id: "first", sender_id: "platform", source_kind: "platform", project_id: "p", channel_id: "c",
    task_id: "task", sequence: 1, content: "已安排核对样本", created_at: "2026-12-12T09:00:00Z" };
  const items = [
    first,
    { ...first, id: "parallel", sequence: 2, task_id: "another", content: "已安排核对日期" },
    { ...first, id: "answer", sequence: 3, sender_id: "user", source_kind: "local_user_policy",
      reply_to_message_id: first.id, quote_excerpt: first.content, content: "只需要保留前两列" },
    { ...first, id: "plain", sequence: 4, task_id: undefined, content: "其他消息" },
  ];
  const requests: string[] = [];
  vi.stubGlobal("fetch", async (url: string) => {
    const { pathname } = new URL(url, "http://localhost");
    requests.push(pathname);
    return Response.json({ items: pathname === path + "/messages" ? items : [], next_cursor: "" });
  });
  const open = vi.fn();
  const chat = (revision: number) => <Chat path={path} tasksById={new Map([["task", {
    id: "task", project_id: "p", channel_id: "c", title: "核对样本", revision: 1, created_at: first.created_at,
    status: revision ? "completed" : "running",
  }]])} members={[]} visible uploads={[]} onUpload={vi.fn()}
    onRemoveUpload={vi.fn()} onRetryUpload={vi.fn()} onDecision={vi.fn()} onOpenTask={open}
    onSent={vi.fn()} messageRevision={revision} receiptRevision={revision} />;
  const view = await act(async () => render(chat(0)));
  const input = screen.getByRole("textbox", { name: "消息" });
  input.focus();
  fireEvent.change(input, { target: { value: "还在编辑" } });
  await act(async () => view.rerender(chat(1)));
  expect(input).toHaveFocus();
  expect(input).toHaveValue("还在编辑");
  const rows = screen.getAllByRole("article");
  expect(rows).toHaveLength(4);
  const link = { name: "查看关联任务" };
  expect(within(rows[0]).queryByRole("button", link)).toBeNull();
  expect(within(rows[3]).queryByRole("button", link)).toBeNull();
  expect(within(rows[2]).getByRole("button", { name: first.content })).toBeEnabled();
  expect(within(rows[2]).getByRole("button", link)).toHaveTextContent("核对样本已完成待分派");
  expect(within(rows[2]).getByRole("button", link).querySelector(".status-mark")).toHaveAttribute("data-state", "completed");
  fireEvent.click(within(rows[1]).getByRole("button", link));
  fireEvent.click(within(rows[2]).getByRole("button", link));
  expect(open.mock.calls).toEqual([["another"], ["task"]]);
  expect(requests.some(request => request.endsWith("/submission-receipts"))).toBe(false);
  expect(screen.queryByText(/等待验收|独立验证/)).toBeNull();
});
