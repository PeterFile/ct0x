import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Member } from "../../api/types";
import { MemberWork, MemberWorkPanel } from "./MemberWork";

const member: Member = {
  project_id: "p", channel_id: "c", id: "m", name: "小林", status: "active",
  join_kind: "manual", created_at: "2026-01-02T08:00:00Z",
};

afterEach(() => vi.unstubAllGlobals());

it("旧页读取失败显示原因，原位重试和返回最新各只请求一次，焦点不落在日志动作上", async () => {
  const requests: string[] = [];
  const latest = { items: [{ id: "t", kind: "turn", title: "上轮讨论", section: "history", state: "failed",
    created_at: "2001-03-31T12:42:19Z" }], next_cursor: "page-2" };
  vi.stubGlobal("fetch", async (path: string) => {
    requests.push(path);
    if (requests.length === 2) return Response.json({ error: { message: "此页读取受限" } }, { status: 403 });
    return Response.json(requests.length === 3 ? { items: [], next_cursor: "page-2" } : latest);
  });
  const onRun = vi.fn();
  const onRuns = vi.fn();
  const close = vi.fn();
  render(<MemberWork value={{ revision: 0, readOnly: true, decisionError: "待答权限不足",
    onRun, onRuns, onMention: vi.fn(), onTask: vi.fn(), onQuestion: vi.fn(), onHistory: vi.fn() }}>
    <MemberWorkPanel member={member} onClose={close} />
  </MemberWork>);
  const more = () => screen.findByRole("button", { name: "查看更早记录" });
  expect(await more()).toBeVisible();
  expect(screen.getByRole("alert")).toHaveTextContent("待答权限不足");
  const stamp = screen.getByRole("button", { name: /记录于.*2001-03-31T12:42:19Z/ });
  expect(stamp).toHaveTextContent(/2001\//);
  fireEvent.click(stamp);
  fireEvent.click(await more());
  expect(await screen.findByText(/此页读取受限/)).toHaveAttribute("role", "alert");
  expect(screen.getByRole("region", { name: "较早工作记录" })).toHaveFocus();
  expect(screen.getByRole("button", { name: "回到最新" })).toBeEnabled();
  fireEvent.click(screen.getByRole("button", { name: "重试读取工作记录" }));
  expect(await screen.findByText("没有更早的记录")).toBeVisible();
  expect(screen.getByRole("region", { name: "较早工作记录" })).toHaveFocus();
  expect(screen.queryByRole("button", { name: "查看更早记录" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "回到最新" }));
  expect(await more()).toBeVisible();
  expect(screen.getByRole("region", { name: "最近工作记录" })).toHaveFocus();
  expect(screen.queryByRole("button", { name: "回到最新" })).toBeNull();
  const path = "/api/v1/projects/p/channels/c/members/m/work?";
  expect(requests).toEqual(["limit=12", "before=page-2&limit=12", "before=page-2&limit=12", "limit=12"].map(params => path + params));
  expect(onRun).not.toHaveBeenCalled();
  expect(onRuns).not.toHaveBeenCalled();
  expect(close).not.toHaveBeenCalled();
});
