import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Member, Scope } from "../../api/types";
import OperationsPanel from ".";
import { ExecutionInbox } from "./ExecutionRecovery";
import type { ApiRequest } from "./shared";

const channelScope = { project_id: "project/A", channel_id: "channel" };
const scope: Scope = channelScope;
const project = "/api/v1/projects/project%2FA";
const channel = project + "/channels/channel";
const empty = { items: [], next_cursor: "" };
const created_at = "2026-12-02T00:00:00Z";
const member: Member = { ...channelScope, created_at, id: "worker", name: "研发成员", status: "active", join_kind: "manual" };

function stub(routes: Record<string, unknown | ((options?: Parameters<ApiRequest>[1]) => unknown)>) {
  return vi.fn(async (path: string, options?: Parameters<ApiRequest>[1]) => {
    const route = routes[(options?.method ?? "GET") + " " + path];
    if (!(Object.prototype.hasOwnProperty.call(routes, (options?.method ?? "GET") + " " + path))) throw new Error(path);
    return typeof route === "function" ? route(options) : route;
  });
}

describe("运维面板出站请求", () => {
  it("核对原生执行变更，版本更新时重新确认，进程失效时丢弃证据", async () => {
    const process = { pid: 8, pgid: 8, started_at: "2026-11-30", boot_id: "boot" };
    const attempt = { id: "attempt", project_id: scope.project_id, channel_id: scope.channel_id, state: "unknown", process };
    const missing = { ...attempt, id: "missing-identity", process: { pid: 0, pgid: 0, started_at: "", boot_id: "" } };
    const path = project + "/attempts/attempt/reconcile";
    let version = 0;
    const request = stub({
      "GET /api/v1/me/unknown-attempts": { ...empty, items: [attempt, missing] },
      ["POST " + path]: () => {
        if (++version < 3) throw { status: 428, problem: {
          native_review: { revision: "r" + version, paths: ["变更" + version + ".txt"], count: 3 },
        } };
        throw { status: 412 };
      },
    });
    render(<ExecutionInbox revision={0} load={request as ApiRequest} />);
    const held = await screen.findByText("暂时无法确认是否完成。请先检查已有结果，稍后在收件箱重试。");
    expect(within(held.closest("article") as HTMLElement).queryByText("暂时无法确认是否完成")).toBeNull();
    expect(screen.queryByText(/执行锁|进程号|PID|Boot ID/)).toBeNull();
    fireEvent.click(screen.getByText("暂时无法确认是否完成"));
    fireEvent.click(screen.getByRole("button", { name: "检查结果" }));
    expect(await screen.findByText("有 3 项文件修改需要你确认")).toBeVisible();
    expect(screen.getByText("变更1.txt")).toBeVisible();
    expect(screen.getByText(/以下仅列出前 1 项/)).toBeVisible();
    const check = () => screen.getByRole("checkbox", { name: /我已检查并接受当前文件修改/ });
    const confirm = () => fireEvent.click(screen.getByRole("button", { name: "确认并结束" }));
    confirm();
    expect(request.mock.calls.filter(([endpoint]) => endpoint === path)).toHaveLength(1);
    fireEvent.click(check());
    confirm();
    expect(await screen.findByText("变更2.txt")).toBeVisible();
    expect(check()).not.toBeChecked();
    expect(screen.getByText("文件在复核期间发生了变化，请重新检查。")).toBeVisible();
    expect(screen.queryByText("变更1.txt")).toBeNull();
    fireEvent.click(check());
    confirm();
    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("暂时无法确认工作已停止"));
    expect(request).toHaveBeenCalledWith(path, { method: "POST", body: {
      process, mode: "secondary_write_hash_confirmed", native_revision: "r2",
    } });
    expect(screen.queryByRole("button", { name: "确认并结束" })).toBeNull();
  });

  it("核对时验证目标和实际结算状态，处理后隐藏内部标识并保留业务结果", async () => {
    const process = { pid: 33, pgid: 33, started_at: created_at, boot_id: "boot" };
    const attempt = { ...scope, id: "attempt", task_id: "task", actor_id: "a", state: "unknown", updated_at: created_at, process };
    let stage = 0;
    const request = stub({
      "GET /api/v1/me/unknown-attempts": () => ({ ...empty, items: stage === 3 ? [] : [attempt] }),
      ["POST " + project + "/attempts/attempt/reconcile"]: () => {
        stage++;
        return { attempt: { ...attempt, id: stage === 1 ? "other" : "attempt", state: stage === 2 ? "unknown" : "failed_reconciled" }, mode: "one_click_no_write_ops", audit_id: "receipt" };
      },
    });
    render(<ExecutionInbox revision={0} load={request as ApiRequest}
      attemptSubject={() => ({ project: "设计", task: "导出", actor: "小林" })} />);
    expect(await screen.findByRole("heading", { name: "设计 · 导出 · 小林" })).toBeVisible();
    fireEvent.click(screen.getByText("暂时无法确认是否完成"));
    expect(screen.getByText(/确认中断后将结束本次工作/)).toBeVisible();
    expect(screen.queryByText(/进程诊断|启动时间|执行锁|boot/)).toBeNull();
    expect(screen.getByRole("article").querySelector("time")).toHaveAttribute("datetime", created_at);
    for (let i = 0; i < 2; i++) {
      fireEvent.click(screen.getByRole("button", { name: "检查结果" }));
      expect(await screen.findByRole("alert")).toHaveTextContent("无法确认这次处理结果");
      expect(screen.queryByText("receipt")).toBeNull();
    }
    fireEvent.click(screen.getByRole("button", { name: "检查结果" }));
    await waitFor(() => expect(screen.queryByRole("article")).toBeNull());
    expect(screen.getByText("工作已中断，未重发原消息。")).toBeVisible();
    expect(screen.getAllByRole("status").filter(item => item.textContent?.includes("工作已中断"))).toHaveLength(1);
    expect(screen.queryByText(/receipt|attempt|审计/)).toBeNull();
    expect(stage).toBe(3);
  });

  it("会话只显示服务端确认的压缩状态，并按 SSE 修订读取", async () => {
    const path = channel + "/sessions";
    const session = { id: "session", member_id: member.id, provider_id: "codex", compaction_state: "idle" };
    const request = stub({
      ["GET " + path]: { ...empty, items: [session] },
      ["GET " + path + "/session/context?limit=10"]: { ...empty, session_id: "session" },
      ["POST " + path + "/session/compact"]: { ...session, compaction_state: "requested" },
    });
    const props = { section: "sessions" as const, scope, members: [member], request: request as ApiRequest };
    const { rerender } = render(<OperationsPanel {...props} revision={0} />);
    fireEvent.click(await screen.findByRole("button", { name: "请求压缩会话" }));
    expect(await screen.findByText("压缩请求已送达。")).toBeVisible();
    expect(request).toHaveBeenCalledWith(path + "/session/compact", { method: "POST", body: null });
    rerender(<OperationsPanel {...props} revision={3} />);
    await waitFor(() => expect(request.mock.calls.filter(([endpoint]) => endpoint === path).length).toBeGreaterThanOrEqual(3));
  });
});
