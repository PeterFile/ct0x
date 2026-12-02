import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Member, Scope } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

stubDialogMethods();

const scope: Scope = { project_id: "project/A", channel_id: "channel", thread_id: "thread" };
const project = "/api/v1/projects/project%2FA";
const channel = project + "/channels/channel";
const empty = { items: [], next_cursor: "" };
const member = { id: "worker", name: "研发成员", status: "active" } as Member;

function stub(routes: Record<string, unknown | ((options?: Parameters<ApiRequest>[1]) => unknown)>) {
  return vi.fn(async (path: string, options?: Parameters<ApiRequest>[1]) => {
    const route = routes[(options?.method ?? "GET") + " " + path];
    if (!(Object.prototype.hasOwnProperty.call(routes, (options?.method ?? "GET") + " " + path))) throw new Error(path);
    return typeof route === "function" ? route(options) : route;
  });
}

describe("运维面板出站请求", () => {
  it("读取话题策略和频道版本，并以话题覆盖保存策略", async () => {
    const endpoint = channel + "/policy";
    const draft = {
      tier: "read_only_collab", enabled: true, allow_preparation: true, allow_auto_text: false,
      allow_workspace_changes: false, allow_zero_member_preset: true, allow_zero_member_create: false,
      max_admissions: 2, max_invite_hops: 1, max_members: 10, discussion_budget: 20,
    };
    const request = stub({
      ["GET " + endpoint]: { ...draft, id: "channel-policy", revision: 4 },
      ["GET " + endpoint + "?thread_id=thread"]: { ...draft, id: "thread-policy", thread_id: "thread", revision: 5 },
      "GET /api/v1/me/pending-decisions?project_id=project%2FA&channel_id=channel&thread_id=thread": empty,
      ["PUT " + endpoint + "?thread_id=thread"]: { ...draft, revision: 6 },
    });
    render(<OperationsPanel section="policy" scope={scope} revision={0} members={[member]} request={request as ApiRequest} />);
    fireEvent.change(await screen.findByLabelText("策略层级"), { target: { value: "chat_only" } });
    fireEvent.click(screen.getByRole("button", { name: "保存话题覆盖" }));
    expect(await screen.findByText("已保存策略版本 6。")).toBeVisible();
    expect(request).toHaveBeenCalledWith(endpoint, expect.objectContaining({ signal: expect.any(AbortSignal) }));
    expect(request).toHaveBeenCalledWith(endpoint + "?thread_id=thread", {
      method: "PUT", body: { ...draft, tier: "chat_only", allowed_worker_ids: [] },
    });
  });

  it("只调整成员上限时完整保留服务端的调查规则", async () => {
    const endpoint = channel + "/policy";
    const draft = {
      tier: "read_only_collab", enabled: true, allow_preparation: true, allow_auto_text: false,
      allow_workspace_changes: false, allow_zero_member_preset: true, allow_zero_member_create: false,
      max_admissions: 2, max_invite_hops: 1, max_members: 10, discussion_budget: 20,
      investigation: { keywords: ["只有表头", "导出异常"], member_id: member.id, read_grant_ids: ["grant-a", "grant-b"] },
    };
    const request = stub({
      ["GET " + endpoint]: { ...draft, id: "channel-policy", revision: 4 },
      "GET /api/v1/me/pending-decisions?project_id=project%2FA&channel_id=channel": empty,
      ["PUT " + endpoint]: { ...draft, max_members: 12, revision: 5 },
    });
    render(<OperationsPanel section="policy" scope={{ ...scope, thread_id: undefined }} revision={0} members={[member]} request={request as ApiRequest} />);
    fireEvent.click(await screen.findByText("默认配置与容量"));
    fireEvent.change(screen.getByLabelText("成员数上限"), { target: { value: "12" } });
    fireEvent.click(screen.getByRole("button", { name: "保存频道策略" }));
    expect(await screen.findByText("已保存策略版本 5。")).toBeVisible();
    expect(request).toHaveBeenCalledWith(endpoint, {
      method: "PUT", body: { ...draft, max_members: 12, allowed_worker_ids: [] },
    });
  });

  it("向所选成员添加一项目录授权，保留既有目录", async () => {
    const path = channel + "/workspace-grants";
    const existing = { id: "grant-one", member_id: member.id, root: "/existing", scope: "read_only", status: "active" };
    const added = { id: "grant-two", member_id: member.id, root: "/other", scope: "read_write", status: "active" };
    const request = stub({
      ["GET " + path]: { ...empty, items: [existing] },
      "GET /api/v1/fs/directories": {
        node_id: "local", path: "/home", selectable: false, truncated: false, items: [{ name: "other", path: "/other" }],
      },
      "GET /api/v1/fs/directories?path=%2Fother": {
        node_id: "local", path: "/other", selectable: true, truncated: false, items: [],
      },
      ["POST " + path]: added,
    });
    render(<OperationsPanel section="grants" scope={scope} revision={0} members={[member]} request={request as ApiRequest} />);
    await screen.findByRole("button", { name: /\/existing/ });
    fireEvent.click(screen.getByRole("button", { name: "浏览本机目录" }));
    const picker = within(screen.getByRole("dialog", { name: "选择本机目录" }));
    fireEvent.click(await picker.findByRole("button", { name: "other" }));
    const select = picker.getByRole("button", { name: "选择当前目录" });
    await waitFor(() => expect(select).toBeEnabled());
    fireEvent.click(select);
    fireEvent.change(screen.getByLabelText("访问范围"), { target: { value: "read_write" } });
    fireEvent.click(screen.getByRole("button", { name: "添加目录授权" }));
    await screen.findByText("目录授权已添加。");
    expect(request).toHaveBeenCalledWith(path, { method: "POST", body: { root: "/other", member_id: "worker", scope: "read_write" } });
    expect(screen.getByRole("button", { name: /\/existing/ })).toBeVisible();
  });

  it("上一轮终态后为编码任务提交新的工作树执行", async () => {
    const tasks = channel + "/tasks";
    const path = tasks + "/task";
    const task = { id: "task", title: "修复导出", kind: "coding", status: "open", revision: 3, thread_id: "thread", active_attempt_id: "previous" };
    const request = stub({
      ["GET " + tasks]: { ...empty, items: [task] },
      ["GET " + path]: task,
      ["GET " + path + "/attempts"]: { ...empty, items: [{ id: "previous", state: "succeeded" }] },
      ["GET " + path + "/work-inputs"]: empty,
      ["GET " + path + "/submissions"]: empty,
      ["GET " + path + "/verifications"]: empty,
      ["GET " + path + "/reviews"]: empty,
      ["POST " + path + "/attempts"]: { state: "starting" },
    });
    const onClose = vi.fn();
    render(<OperationsPanel section="tasks" scope={scope} revision={0} members={[member]} request={request as ApiRequest} onClose={onClose} />);
    fireEvent.click(await screen.findByRole("button", { name: "修复导出 · 进行中" }));
    fireEvent.click(await screen.findByText("执行记录与工作树"));
    fireEvent.click(await screen.findByLabelText("使用 Git 工作树"));
    fireEvent.change(screen.getByLabelText("基础提交"), { target: { value: "abcdef" } });
    fireEvent.click(screen.getByRole("button", { name: "启动任务执行" }));
    expect(await screen.findByText("执行状态：正在启动。")).toBeVisible();
    expect(request).toHaveBeenCalledWith(path + "/attempts", {
      method: "POST", body: { thread_id: "thread", use_worktree: true, base_commit: "abcdef" },
    });
    fireEvent.click(screen.getByRole("button", { name: "关闭任务" }));
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(request.mock.calls.some(([endpoint]) => endpoint.endsWith("/cancel"))).toBe(false);
  });

  it("按实际版本取成果差异并发送固定版本的读取授权", async () => {
    const path = channel + "/artifacts";
    const versions = path + "/artifact/versions";
    const share = channel + "/artifact-read-grants";
    const latest = { id: "v2", created_at: "今天", blob_hash: "sha", size: 4 };
    const request = stub({
      ["GET " + path]: { ...empty, items: [{ id: "artifact", name: "报告", current_version_id: "v2" }] },
      ["GET " + versions]: { ...empty, items: [latest, { id: "v1", created_at: "昨天" }] },
      ["GET " + versions + "/v2/content"]: { version: latest, content: "正文", encoding: "utf-8" },
      ["GET " + versions + "/v2/diff?against=v1"]: { diff: "+新增一行" },
      ["GET " + channel + "/threads"]: { ...empty, items: [{ id: "thread", title: "导出" }] },
      ["POST " + share]: { version_id: "v2" },
    });
    render(<OperationsPanel section="artifacts" scope={scope} revision={0} members={[member]} request={request as ApiRequest} />);
    fireEvent.click(await screen.findByRole("button", { name: "报告" }));
    await screen.findByText("正文");
    fireEvent.click(await screen.findByRole("button", { name: "查看版本差异" }));
    await screen.findByText("+新增一行");
    fireEvent.click(screen.getByText("授权读取此版本"));
    fireEvent.click(await screen.findByRole("button", { name: "确认只读分享" }));
    await screen.findByText("已授权读取版本 v2。");
    expect(request).toHaveBeenCalledWith(share, {
      method: "POST", body: { artifact_id: "artifact", version_id: "v2", thread_id: "thread", recipient_member_id: "worker" },
    });
  });

  it("先执行一级核验，再逐项确认服务端返回的磁盘哈希；412 后丢弃旧证据", async () => {
    const process = { pid: 8, pgid: 8, started_at: "2026-11-30", boot_id: "boot" };
    const attempt = { id: "attempt", project_id: scope.project_id, channel_id: scope.channel_id, state: "unknown", process };
    const missing = { ...attempt, id: "missing-identity", process: { pid: 0, pgid: 0, started_at: "", boot_id: "" } };
    const path = project + "/attempts/attempt/reconcile";
    const writes = [
      { operation_id: "op-1", path: "/one", preimage_hash: "before", preimage_exists: true, observed_hash: "on-disk", observed_exists: true },
      { operation_id: "op-2", path: "/two", preimage_hash: "removed", preimage_exists: true, observed_hash: "", observed_exists: false },
    ];
    const request = stub({
      "GET /api/v1/me/unknown-attempts": { ...empty, items: [attempt, missing] },
      ["POST " + path]: (options?: Parameters<ApiRequest>[1]) => {
        if ((options?.body as { mode: string }).mode === "one_click_no_write_ops") throw { status: 428, problem: { writes } };
        throw { status: 412 };
      },
    });
    render(<OperationsPanel section="reconcile" revision={0} members={[]} request={request as ApiRequest} />);
    const held = await screen.findByText("缺少可核验的进程身份，已有执行锁会保留。");
    expect(within(held.closest("article") as HTMLElement).queryByText("崩溃对账")).toBeNull();
    fireEvent.click(await screen.findByText("崩溃对账"));
    fireEvent.click(screen.getByRole("button", { name: "一级对账 · 核验进程" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("存在未决写入");
    const first = screen.getByRole("checkbox", { name: "已核对 /one 的存在状态及哈希" });
    const second = screen.getByRole("checkbox", { name: "已核对 /two 的存在状态及哈希" });
    const confirm = screen.getByRole("button", { name: "确认二级对账" });
    fireEvent.click(first);
    fireEvent.click(confirm);
    expect(request.mock.calls.filter(([endpoint]) => endpoint === path)).toHaveLength(1);
    expect(within(first.closest("article") as HTMLElement).getByText("on-disk")).toBeVisible();
    fireEvent.click(second);
    fireEvent.click(confirm);
    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("进程身份或写入证据已变化"));
    expect(request).toHaveBeenCalledWith(path, { method: "POST", body: {
      process, mode: "secondary_write_hash_confirmed",
      confirmations: [
        { operation_id: "op-1", preimage_hash: "before", preimage_exists: true, observed_hash: "on-disk", observed_exists: true },
        { operation_id: "op-2", preimage_hash: "removed", preimage_exists: true, observed_hash: "", observed_exists: false },
      ],
    } });
    expect(screen.queryByRole("button", { name: "确认二级对账" })).toBeNull();
  });

  it("会话只显示服务端确认的压缩状态，并按 SSE 修订读取", async () => {
    const path = channel + "/sessions";
    const session = { id: "session", member_id: member.id, provider_id: "codex", compaction_state: "idle" };
    const request = stub({
      ["GET " + path]: { ...empty, items: [session] },
      ["POST " + path + "/session/compact"]: { ...session, compaction_state: "requested" },
    });
    const props = { section: "sessions" as const, scope, members: [member], request: request as ApiRequest };
    const { rerender } = render(<OperationsPanel {...props} revision={0} />);
    fireEvent.click(await screen.findByRole("button", { name: "请求压缩会话" }));
    expect(await screen.findByText("会话压缩状态：已请求，等待回执。")).toBeVisible();
    expect(request).toHaveBeenCalledWith(path + "/session/compact", { method: "POST", body: null });
    rerender(<OperationsPanel {...props} revision={3} />);
    await waitFor(() => expect(request.mock.calls.filter(([endpoint]) => endpoint === path).length).toBeGreaterThanOrEqual(3));
  });
});
