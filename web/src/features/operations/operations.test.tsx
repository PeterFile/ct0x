import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Member, Scope } from "../../api/types";
import OperationsPanel from ".";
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
    render(<OperationsPanel section="reconcile" revision={0} members={[]} request={request as ApiRequest} />);
    const held = await screen.findByText("缺少可核验的进程身份，已有执行锁会保留。");
    expect(within(held.closest("article") as HTMLElement).queryByText("核对未知结果")).toBeNull();
    expect(await screen.findByText("先核验进程，可能直接结算并释放执行锁")).toBeVisible();
    fireEvent.click(screen.getByText("核对未知结果"));
    fireEvent.click(screen.getByRole("button", { name: "一级对账 · 核验进程" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("核对原生执行变更");
    expect(screen.getByText("变更1.txt")).toBeVisible();
    expect(screen.getByText(/此处显示前 1 项/)).toBeVisible();
    const check = () => screen.getByRole("checkbox", { name: /已复核原生执行变更/ });
    const confirm = () => fireEvent.click(screen.getByRole("button", { name: "确认二级对账" }));
    confirm();
    expect(request.mock.calls.filter(([endpoint]) => endpoint === path)).toHaveLength(1);
    fireEvent.click(check());
    confirm();
    expect(await screen.findByText("变更2.txt")).toBeVisible();
    expect(check()).not.toBeChecked();
    expect(screen.queryByText("变更1.txt")).toBeNull();
    fireEvent.click(check());
    confirm();
    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("进程身份或写入证据已变化"));
    expect(request).toHaveBeenCalledWith(path, { method: "POST", body: {
      process, mode: "secondary_write_hash_confirmed", native_revision: "r2",
    } });
    expect(screen.queryByRole("button", { name: "确认二级对账" })).toBeNull();
  });

  it("核对时验证目标和实际结算状态，离开待核对列表仍保留审计回执", async () => {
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
    render(<OperationsPanel section="reconcile" revision={0} members={[]} request={request as ApiRequest}
      attemptSubject={() => ({ project: "设计", task: "导出", actor: "小林" })} />);
    expect(await screen.findByRole("heading", { name: "设计 · 导出 · 小林" })).toBeVisible();
    fireEvent.click(screen.getByText("核对未知结果"));
    expect(screen.getByText(/一级核验通过将结算本次运行并释放执行锁/)).toBeVisible();
    fireEvent.click(screen.getByText("进程诊断"));
    fireEvent.click(screen.getByText("进程启动时间").nextElementSibling!.querySelector("button")!);
    expect(screen.getByText(created_at)).toBeVisible();
    for (let i = 0; i < 2; i++) {
      fireEvent.click(screen.getByRole("button", { name: "一级对账 · 核验进程" }));
      expect(await screen.findByRole("alert")).toHaveTextContent("未收到对应执行的结算回执");
      expect(screen.queryByText("receipt")).toBeNull();
    }
    fireEvent.click(screen.getByRole("button", { name: "一级对账 · 核验进程" }));
    await screen.findByText("没有待对账的执行。");
    expect(screen.getByText("执行 attempt · 对账后确认失败")).toBeVisible();
    expect(screen.getAllByRole("status").filter(item => item.textContent?.includes("对账后确认失败"))).toHaveLength(1);
    fireEvent.click(screen.getByText("查看对账审计标识"));
    expect(screen.getByText("receipt")).toBeVisible();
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
