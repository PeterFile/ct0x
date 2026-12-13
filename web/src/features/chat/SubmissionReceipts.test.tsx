import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Message } from "../../api/types";
import { Chat } from "./Chat";

const path = "/api/v1/projects/p/channels/c";
const source: Message = { id: "notice", sender_id: "platform", source_kind: "platform", project_id: "p", channel_id: "c",
  task_id: "task", sequence: 1, content: "样本已交付", created_at: "2026-12-12T09:00:00Z" };
const answer: Message = { ...source, id: "answer", sequence: 2, sender_id: "user", source_kind: "local_user_policy",
  reply_to_message_id: source.id, quote_excerpt: source.content, content: "提交终审决定" };
const receipt = { task_id: "task", task_revision: 1, source_message_id: source.id, submission_id: "first", pending: false, verifications: ["passed"] };
const onOpenTask = vi.fn();
function chat(revision = 0) {
  return <Chat path={path} members={[]} visible uploads={[]} onUpload={vi.fn()} onRemoveUpload={vi.fn()} onRetryUpload={vi.fn()}
    onDecision={vi.fn()} onOpenTask={onOpenTask} onSent={vi.fn()} messageRevision={0} receiptRevision={revision} />;
}

function serve(items: Message[], load: () => Response) {
  const batches: string[][] = [];
  vi.stubGlobal("fetch", vi.fn((url: string) => {
    const request = new URL(url, "http://localhost");
    if (request.pathname === path + "/messages") return Response.json({ items, next_cursor: "" });
    if (request.pathname === path + "/submission-receipts") {
      batches.push(request.searchParams.get("message_ids")!.split(","));
      return load();
    }
    throw new Error(request.pathname);
  }));
  return batches;
}

afterEach(() => {
  localStorage.clear();
  vi.unstubAllGlobals();
});

it("一批回执区分同版本重提和跨版提交，合并任务入口并保留每次答复与原话", async () => {
  const batches = serve([source, answer,
    { ...source, id: "second", sequence: 3, content: "第二次提交" },
    { ...answer, id: "second-answer", sequence: 4, reply_to_message_id: "second" },
    { ...source, id: "third", sequence: 5, content: "下一版" },
    { ...answer, id: "third-answer", sequence: 6, reply_to_message_id: "third", content: "内容已复核" },
    { ...answer, id: "other", sequence: 7, reply_to_message_id: "unrelated" },
  ], () => Response.json([
    { ...receipt, answer_message_id: "answer", answer_review: { outcome: "rejected", reason: "表头不符" } },
    { ...receipt, source_message_id: "second", submission_id: "next", answer_message_id: "second-answer", verifications: ["failed"],
      answer_review: { outcome: "rejected", reason: "列数不符" } },
    { ...receipt, task_revision: 2, source_message_id: "third", submission_id: "last", answer_message_id: "third-answer",
      answer_review: { outcome: "accepted" } },
  ]));
  await act(async () => render(chat()));
  expect(screen.getByText("用户已接纳")).toBeVisible();
  const rows = screen.getAllByRole("article");
  expect(rows[0]).toHaveTextContent("独立验证通过");
  expect(rows[1]).toHaveTextContent("用户已拒收");
  expect(rows[1]).toHaveTextContent("表头不符");
  expect(rows[1]).not.toHaveTextContent("修复");
  expect(rows[2]).toHaveTextContent("独立验证未通过");
  expect(rows[3]).toHaveTextContent("用户已拒收");
  expect(rows[3]).toHaveTextContent("列数不符");
  expect(rows[5]).toHaveTextContent("用户已接纳");
  expect(rows[5]).toHaveTextContent("内容已复核");
  expect(rows[6]).not.toHaveTextContent(/用户已接纳|用户已拒收/);
  expect(within(rows[1]).getByRole("button", { name: source.content })).toBeEnabled();
  fireEvent.click(screen.getByRole("button", { name: "查看关联任务" }));
  expect(onOpenTask).toHaveBeenCalledWith("task");
  expect(batches).toEqual([["notice", "answer", "second", "second-answer", "third", "third-answer", "other"]]);
});

it("任务栏直接验收或重连只更新既有通知，不用验证通过推断用户结论", async () => {
  let result: object = { ...receipt, pending: true, verifications: [] };
  serve([source], () => Response.json([result]));
  const view = await act(async () => render(chat()));
  expect(screen.getByText("任务已提交，等待验收")).toBeVisible();
  expect(screen.getByRole("article")).toHaveTextContent("独立验证结果未知");
  result = { ...receipt, pending: true };
  await act(async () => view.rerender(chat(1)));
  expect(screen.getByText("独立验证通过")).toBeVisible();
  expect(screen.getByRole("article")).toHaveTextContent("等待验收");
  expect(screen.queryByText("用户已接纳")).toBeNull();
  result = { ...receipt, answer_review: { outcome: "accepted" } };
  await act(async () => view.rerender(chat(2)));
  expect(screen.getByText("用户已接纳")).toBeVisible();
  expect(screen.queryByText(/等待验收/)).toBeNull();
  expect(screen.getAllByRole("article")).toHaveLength(1);
});

it("单独加载答复，缺少正式评审或独立验证相互冲突时不推测结论", async () => {
  serve([answer], () => Response.json([{ ...receipt, answer_message_id: "answer", verifications: ["passed", "failed"] }]));
  await act(async () => render(chat()));
  expect(screen.getByText("验收结果未知")).toBeVisible();
  expect(screen.getByRole("article")).toHaveTextContent("独立验证结论不一致");
  expect(screen.queryByText("用户已接纳")).toBeNull();
});

it("读取失败可重试，回执恢复后不抢输入焦点", async () => {
  let failed = true;
  serve([source], () => failed ? Response.error() : Response.json([{ ...receipt, answer_review: { outcome: "rejected" } }]));
  await act(async () => render(chat()));
  const retry = await screen.findByRole("button", { name: "重试读取回执" });
  failed = false;
  fireEvent.click(retry);
  const input = screen.getByRole("textbox", { name: "消息" });
  input.focus();
  await screen.findByText("用户已拒收");
  expect(input).toHaveFocus();
});

it("每次最多批查 50 条，仅同任务合并，普通聊天不触发回执读取", async () => {
  const notices = Array.from({ length: 51 }, (_, n) => ({
    ...source, id: "m" + n, sequence: n + 1, task_id: n ? "b" : "a",
  }));
  const batches = serve([...notices,
    { ...source, id: "plain", sequence: 52, source_kind: "member" },
    { ...source, id: "general", sequence: 53, task_id: undefined },
  ], () => Response.json(batches.length === 2 ? [{ ...receipt, source_message_id: "m50", task_id: "b", pending: true }] : []));
  await act(async () => render(chat()));
  expect(screen.getByText("任务已提交，等待验收")).toBeVisible();
  expect(batches.map(batch => batch.length)).toEqual([50, 1]);
  expect(batches.flat()).toEqual(notices.map(notice => notice.id));
  expect(screen.getAllByRole("button", { name: "查看关联任务" })).toHaveLength(3);
});
