import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Member, Message, UnknownAttempt } from "../../api/types";
import { Chat } from "./Chat";

const scope = { project_id: "p", channel_id: "c", created_at: "2026-12-12T10:00:00Z" };
const member: Member = { ...scope, id: "a", name: "小林", lifecycle: "permanent", status: "active", join_kind: "manual" };
const source: Message = { ...scope, id: "m1", sequence: 1, sender_id: "user", source_kind: "local_user_chat", content: "请检查导出",
  task_id: "task", route: { status: "resolved", queue_state: "awaiting_reconciliation", recipient_member_ids: ["a"] } };
const queued: Message = { ...source, id: "m2", sequence: 2, content: "补充一个问题" };
const identity = { pid: 42, pgid: 42, started_at: "one", boot_id: "boot" };
const unknown = { ...scope, id: "attempt", turn_id: "run", actor_id: "a", task_id: "task", task_revision: 1,
  trigger_message_id: source.id, state: "unknown", process: identity, updated_at: scope.created_at } as const;

function chat(activityFresh = true, revision = 0, readOnly = false, members = [member]) {
  return <Chat path="/api/v1/projects/p/channels/c" members={members} visible uploads={[]} onUpload={vi.fn()} onRemoveUpload={vi.fn()}
    onRetryUpload={vi.fn()} onDecision={vi.fn()} onOpenTask={vi.fn()} onSent={vi.fn()} messageRevision={revision} activityFresh={activityFresh} readOnly={readOnly} />;
}

function serve(messages: Message[], attempts: () => UnknownAttempt[], submit?: (body: unknown) => Response) {
  const fetch = vi.fn(async (url: string, init: RequestInit) => {
    const { pathname, searchParams } = new URL(url, "http://localhost");
    if (pathname === "/api/v1/me/unknown-attempts" && searchParams.get("project_id") === "p" && searchParams.get("channel_id") === "c") {
      return Response.json({ items: attempts() });
    }
    if (pathname === "/api/v1/projects/p/attempts/attempt/reconcile" && submit) return submit(JSON.parse(String(init.body)));
    if (pathname.endsWith("/messages") || pathname.endsWith("/history")) return Response.json({ items: messages });
    throw new Error(pathname);
  });
  vi.stubGlobal("fetch", fetch);
}

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

it("只在异常原消息核对同一频道、任务和成员，核对原生执行变更后仅确认当前版本", async () => {
  const submit = vi.fn((body: unknown) => {
    if ((body as { mode: string }).mode === "one_click_no_write_ops") {
      return Response.json({ error: { code: "precondition_required", native_review: { revision: "seen", count: 1, paths: ["导出.csv"] } } }, { status: 428 });
    }
    return Response.json({ attempt: { ...unknown, state: "failed_reconciled" }, mode: "secondary_write_hash_confirmed", audit_id: "audit" });
  });
  serve([source, queued], () => [
    { ...unknown, id: "wrong-project", project_id: "p2" }, { ...unknown, id: "wrong-channel", channel_id: "c2" },
    { ...unknown, id: "wrong-task", task_id: "t2" }, { ...unknown, id: "wrong-member", actor_id: "b" },
    { ...unknown, id: "stale", state: "succeeded" }, { ...unknown, id: "unlinked", trigger_message_id: undefined }, unknown,
  ], submit);
  await act(async () => render(chat()));
  const [origin, next] = screen.getAllByRole("article");
  const open = await within(origin).findByText("小林 暂时无法确认是否完成");
  expect(within(next).queryByText("小林 暂时无法确认是否完成")).toBeNull();
  expect(next).toHaveTextContent("等待确认结果");
  expect(submit).not.toHaveBeenCalled();
  expect(open).toHaveTextContent("暂时无法确认是否完成");
  fireEvent.click(open);
  expect(screen.getByText(/不会重发原消息/)).toBeVisible();
  fireEvent.click(within(origin).getByRole("button", { name: "检查结果" }));
  expect(await screen.findByText("导出.csv")).toBeVisible();
  const check = screen.getByRole("checkbox", { name: /我已检查并接受当前文件修改/ });
  expect(submit).toHaveBeenCalledWith({ process: identity, mode: "one_click_no_write_ops" });
  const confirm = screen.getByRole("button", { name: "确认并结束" });
  fireEvent.click(confirm);
  expect(submit).toHaveBeenCalledTimes(1);
  fireEvent.click(check);
  fireEvent.click(confirm);
  await screen.findByText("小林 工作已中断，未重发原消息。");
  expect(within(origin).getAllByText(/工作已中断/)).toHaveLength(1);
  expect(within(origin).queryByText("audit")).toBeNull();
  expect(origin).not.toHaveTextContent(/执行锁|PID|PGID|进程诊断|Boot ID/);
  expect(within(next).queryByText("查看对账审计标识")).toBeNull();
  expect(submit).toHaveBeenLastCalledWith({ process: identity, mode: "secondary_write_hash_confirmed", native_revision: "seen" });
  expect(submit).toHaveBeenCalledTimes(2);
  expect(screen.queryByText("小林 暂时无法确认是否完成")).toBeNull();
});

it("核对列表失败在首条匹配原文显示原因，重读不触发结算", async () => {
  let attempts = 0;
  const writes = vi.fn();
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit) => {
    if (init.method === "POST") writes();
    if (url.includes("unknown-attempts")) {
      if (!attempts++) return Response.json({ error: { message: "进程清单不可用" } }, { status: 503 });
      return Response.json({ items: [unknown] });
    }
    return Response.json({ items: [source, queued] });
  }));
  render(chat());
  const retry = await screen.findByRole("button", { name: "重新检查" });
  expect(retry.closest("article")).toHaveTextContent(source.content);
  expect(screen.getByRole("alert")).toHaveTextContent("暂时无法读取工作结果");
  expect(screen.queryByText(/进程清单/)).toBeNull();
  fireEvent.click(retry);
  await screen.findByText("小林 暂时无法确认是否完成");
  expect(attempts).toBe(2);
  expect(writes).not.toHaveBeenCalled();
});

it("断线时收起核对操作，重连复查后不显示其他入口已处理的异常", async () => {
  const attempts = vi.fn((): UnknownAttempt[] => [unknown]);
  serve([source], attempts);
  const view = await act(async () => render(chat()));
  await screen.findByText("小林 暂时无法确认是否完成");
  view.rerender(chat(false));
  expect(screen.queryByText("小林 暂时无法确认是否完成")).toBeNull();
  attempts.mockReturnValue([]);
  view.rerender(chat(true));
  await waitFor(() => expect(attempts).toHaveBeenCalledTimes(2));
  expect(screen.queryByText("小林 暂时无法确认是否完成")).toBeNull();
});

it("普通和只读消息不读取进程记录", async () => {
  const attempts = vi.fn(() => [unknown]);
  serve([source], attempts);
  const view = await act(async () => render(chat(true, 0, true)));
  view.unmount();
  serve([{ ...source, route: { status: "resolved", queue_state: "settled" } }], attempts);
  await act(async () => render(chat()));
  expect(screen.getByText(source.content)).toBeVisible();
  expect(attempts).not.toHaveBeenCalled();
  expect(screen.queryByText("小林 暂时无法确认是否完成")).toBeNull();
});

it("同名成员并行待核对时，重复回执只显示一次，确认其一保留另一项", async () => {
  const other = { ...member, id: "b" };
  const origin: Message = { ...source, route: { ...source.route!, recipient_member_ids: ["a", "b"] } };
  const second = { ...unknown, id: "other", turn_id: "parallel", actor_id: other.id, process: { ...identity, pid: 43, pgid: 43 } };
  const submit = vi.fn(() => Response.json({ attempt: { ...unknown, state: "failed_reconciled" }, mode: "one_click_no_write_ops", audit_id: "audit" }));
  serve([origin], () => [unknown, unknown, second], submit);
  await act(async () => render(chat(true, 0, false, [member, other])));
  const first = screen.getByRole("group", { name: "小林 1 的工作结果" });
  expect(screen.getByRole("group", { name: "小林 2 的工作结果" })).toBeVisible();
  fireEvent.click(within(first).getByText("小林 1 暂时无法确认是否完成"));
  fireEvent.click(within(first).getByRole("button", { name: "检查结果" }));
  await screen.findByText(/小林 1 工作已中断/);
  expect(submit).toHaveBeenCalledTimes(1);
  expect(submit).toHaveBeenCalledWith({ process: identity, mode: "one_click_no_write_ops" });
  expect(await screen.findByText("小林 2 暂时无法确认是否完成")).toBeVisible();
  expect(first).not.toBeInTheDocument();
});
