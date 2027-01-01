import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { stubDialogMethods } from "../../test/dialog";
import { setLocale } from "../../i18n";
import { formatDateTime } from "../../ui/format";
import { ExecutionInbox } from "./ExecutionRecovery";
import { WorkResult } from "./WorkResult";
import type { ApiRequest } from "./shared";

stubDialogMethods();

const created_at = "2026-12-02T00:00:00Z";
const scope = { project_id: "project", channel_id: "channel", task_id: "task" };
const target = { ...scope, id: "run-id", member: "member-id", name: "数据成员", target: "reconcile" } as const;
const process = { pid: 18, pgid: 18, started_at: created_at, boot_id: "sensitive-boot" };
const run = { ...scope, id: target.id, member_id: target.member, member_name: target.name, state: "unknown", created_at, process };
const path = "/api/v1/projects/project/attempts/run-id/reconcile";
const manual = { ...scope, id: "manual-attempt", actor_id: "user", turn_id: run.id, assignment_id: "assignment", state: "succeeded" };

afterEach(async () => {
  localStorage.clear();
  await setLocale("zh-CN", false);
});

it("从原任务打开工作结果只读，取消后核实真实终态并保留确认结果", async () => {
  const cancelling = { ...run, state: "cancel_requested", cancel_requested_at: created_at };
  const load = vi.fn(async (_url: string, options?: Parameters<ApiRequest>[1]) => options?.method === "POST" ?
    { audit_id: "sensitive-audit", mode: "one_click_no_write_ops", attempt: { ...scope, id: run.id, state: "aborted_after_crash" } } : cancelling);
  render(<WorkResult target={target} revision={0} load={load as ApiRequest} onClose={vi.fn()} />);
  const dialog = within(await screen.findByRole("dialog", { name: "工作结果" }));
  expect(await dialog.findByText(/取消请求时间/)).toHaveTextContent(formatDateTime(created_at));
  expect(dialog.getByText("尚未确认是否已停止")).toBeVisible();
  expect(load.mock.calls.map(([url]) => url)).toEqual(["/api/v1/me/agent-runs/run-id"]);
  expect(dialog.queryByText(/进程|执行锁|PID|PGID|sensitive|run-id|member-id/)).toBeNull();
  const check = dialog.getByRole("button", { name: "检查结果" });
  fireEvent.click(check);
  fireEvent.click(check);
  expect(await dialog.findByText("已确认停止，未重发原消息。")).toBeVisible();
  expect(load).toHaveBeenCalledWith(path, { method: "POST", body: { process, mode: "one_click_no_write_ops" } });
  expect(load.mock.calls.filter(([, options]) => options?.method === "POST")).toHaveLength(1);
  expect(dialog.queryByText("检查结果")).toBeNull();
  expect(dialog.queryByText(/sensitive|审计/)).toBeNull();
});

it.each([undefined, manual])("显示真实回复、耗时和同一任务的变更，不显示技术回执或其他人的文件 %#", async attempt => {
  const reply = { ...scope, id: "reply", sender_id: run.member_id, source_kind: "member", content: "整理完成" };
  const change = { ...scope, run_id: run.id, member_id: run.member_id, member_name: run.member_name, attempt_id: attempt?.id ?? "",
    source: attempt ? "worktree" : "native", files: [{ key: "file", path: "报告.csv", type: "add", additions: 2, deletions: 0 }] };
  const load = vi.fn(async (url: string) => url.includes("/changes?") ?
    { items: [{ ...change, task_id: "other", files: [...change.files, ...change.files] }, change] } :
    { ...run, attempt, state: "succeeded", elapsed_ms: 2500, reply_message_id: reply.id, reply, has_changes: true,
      receipt: { text: "sensitive-text", reason: "sensitive-reason", tools: [{ name: "sensitive-tool" }] } });
  render(<WorkResult target={target} revision={0} load={load as ApiRequest} onClose={vi.fn()} />);
  expect(await screen.findByText("整理完成")).toBeVisible();
  expect(screen.getByText("已完成")).toBeVisible();
  expect(screen.getByText(/耗时 2.5 秒/)).toBeVisible();
  expect(await screen.findByRole("button", { name: /1 个文件有变更/ })).toBeVisible();
  expect(screen.queryByText(/sensitive|进程|回执|run-id|查看追踪|运行日志/)).toBeNull();
  expect(load.mock.calls.map(([url]) => url)).toEqual([
    "/api/v1/me/agent-runs/run-id", "/api/v1/projects/project/changes?channel_id=channel&run_id=run-id",
  ]);
});

it.each([
  { turn_id: "other" }, { turn_id: undefined }, { task_id: "other" }, { task_id: "" },
  { channel_id: "other" }, { channel_id: "" }, { project_id: "other" }, { actor_id: "another-member" },
])("手动启动仍须匹配同一轮次、任务和作用范围 %#", async changed => {
  const load = vi.fn(async () => ({ ...run, attempt: { ...manual, state: "unknown", ...changed }, has_changes: true }));
  render(<WorkResult target={target} revision={0} load={load as ApiRequest} onClose={vi.fn()} />);
  expect(await screen.findByRole("alert")).toHaveTextContent("这次工作和原来的记录不符");
  expect(screen.queryByText(target.name)).toBeNull();
  expect(screen.queryByRole("button", { name: "检查结果" })).toBeNull();
  expect(load).toHaveBeenCalledTimes(1);
});

it("本机发起者不能替代目标成员或绕过只读权限", async () => {
  const load = vi.fn(async () => ({ ...run, attempt: { ...manual, state: "unknown" } }));
  const view = (member: string) => <WorkResult target={{ ...target, member, readOnly: true }} revision={0}
    load={load as ApiRequest} onClose={vi.fn()} />;
  const { rerender } = render(view("another-member"));
  expect(await screen.findByRole("alert")).toHaveTextContent("这次工作和原来的记录不符");
  rerender(view(target.member));
  expect(await screen.findByText(target.name)).toBeVisible();
  expect(screen.queryByText("检查结果")).toBeNull();
  expect(load).toHaveBeenCalledTimes(1);
});

it.each(["project_id", "channel_id", "task_id", "member_id", "id"])("跨范围的 %s 不得显示详情或发出请求", async field => {
  const load = vi.fn(async () => ({ ...run, [field]: "other", has_changes: true }));
  render(<WorkResult target={target} revision={0} load={load as ApiRequest} onClose={vi.fn()} />);
  expect(await screen.findByRole("alert")).toHaveTextContent("这次工作和原来的记录不符");
  expect(screen.queryByText(target.name)).toBeNull();
  expect(screen.queryByRole("button", { name: "检查结果" })).toBeNull();
  expect(load).toHaveBeenCalledTimes(1);
});

it("原消息已消失时收件箱能处理，失去权限后撤下名称与动作", async () => {
  const attempt = { ...run, actor_id: target.member, turn_id: target.id, updated_at: created_at };
  const load = vi.fn().mockResolvedValueOnce({ items: [attempt] }).mockRejectedValueOnce({ status: 403, problem: { message: "private-path" } });
  const panel = (revision: number) => <ExecutionInbox revision={revision} load={load}
    attemptSubject={() => ({ project: "设计", task: "导出数据", actor: target.name })} />;
  const { rerender } = render(panel(0));
  expect(await screen.findByRole("heading", { name: "设计 · 导出数据 · 数据成员" })).toBeVisible();
  fireEvent.click(screen.getByText("暂时无法确认是否完成"));
  expect(screen.getByRole("button", { name: "检查结果" })).toBeEnabled();
  rerender(panel(1));
  expect(screen.queryByText(/导出数据/)).toBeNull();
  expect(await screen.findByText("没有权限查看这次工作。")).toBeVisible();
  expect(screen.queryByText(/private-path|导出数据|检查结果/)).toBeNull();
  expect(load).toHaveBeenCalledTimes(2);
});

it.each([
  ["{", "无法读取此浏览器的待确认操作"],
  [JSON.stringify([{ key: "key", path, method: "POST" }]), "正在确认处理结果"],
])("浏览器暂存不可用或结果未明时禁止发出新请求 %#", async (saved, message) => {
  localStorage.setItem("aw:v1:writes", saved);
  const load = vi.fn(async () => run);
  render(<WorkResult target={target} revision={0} load={load as ApiRequest} onClose={vi.fn()} />);
  expect(await screen.findByText(new RegExp(message))).toBeVisible();
  const check = screen.getByRole("button", { name: "检查结果" });
  expect(check).toBeDisabled();
  fireEvent.click(check);
  expect(load).toHaveBeenCalledTimes(1);
});

it("未知结果在只读工作中不提供确认，切换语言仍保留原名称", async () => {
  const load = vi.fn(async () => run);
  const panel = () => <WorkResult target={{ ...target, readOnly: true }} revision={0} load={load as ApiRequest} onClose={vi.fn()} />;
  const { rerender } = render(panel());
  expect(await screen.findByText(target.name)).toBeVisible();
  expect(screen.queryByText("检查结果")).toBeNull();
  await act(() => setLocale("en-US", false));
  rerender(panel());
  await waitFor(() => expect(screen.getByRole("dialog", { name: "Work result" })).toHaveTextContent(target.name));
  expect(screen.queryByText("Check result")).toBeNull();
});
