import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { MemberHistoryLink } from "./MemberHistoryLink";

const member = "a".repeat(32);
const scope = { project_id: "b".repeat(32), channel_id: "c".repeat(32) };
const run = { ...scope, member_id: member };
const target = { ...scope, id: member, name: "林青", status: "left" };
const page = (...items: unknown[]) => Response.json({ items });
const refused = (status: number) => Response.json({ error: { message: "保密内容" + member } }, { status });

afterEach(() => vi.unstubAllGlobals());

it("缺少来源时说明如何进入成员工作记录，避免读取所有成员的工作", () => {
  const read = vi.fn();
  vi.stubGlobal("fetch", read);
  const onReturn = vi.fn();
  render(<MemberHistoryLink member="history" onOpen={vi.fn()} onReturn={onReturn} />);
  expect(screen.getByRole("status")).toHaveTextContent(/成员头像.*更多操作.*成员工作记录/);
  fireEvent.click(screen.getByRole("button", { name: "返回查找成员" }));
  expect(onReturn).toHaveBeenCalledOnce();
  expect(read).not.toHaveBeenCalled();
});

it("核实频道与成员，支持从旧链接查看已离开的原成员", async () => {
  const read = vi.fn().mockResolvedValueOnce(page(run)).mockResolvedValueOnce(page(target));
  vi.stubGlobal("fetch", read);
  const onOpen = vi.fn();
  render(<MemberHistoryLink member={member} onOpen={onOpen} onReturn={vi.fn()} />);
  fireEvent.click(await screen.findByRole("button", { name: "查看林青的工作记录" }));
  expect(onOpen).toHaveBeenCalledExactlyOnceWith(target);
  expect(read.mock.calls.map(([path]) => path)).toEqual([
    "/api/v1/me/agent-runs?member_id=" + member + "&limit=1",
    "/api/v1/projects/" + scope.project_id + "/channels/" + scope.channel_id + "/members?include_left=true&limit=100",
  ]);
});

it.each([
  ["没有权限", [refused(403)], "无权查看"],
  ["成员读取失去权限", [page(run), refused(401)], "无权查看"],
  ["原频道已删除", [page(run), refused(404)], "找不到"],
  ["没有记录", [page()], "找不到"],
  ["成员不存在", [page(run), page()], "找不到"],
  ["记录的成员不一致", [page({ ...run, member_id: "d".repeat(32) })], "不符"],
  ["成员不在原频道", [page(run), page({ ...target, channel_id: "d".repeat(32) })], "不符"],
] as const)("%s 时隐藏对象与服务原文并给出查找路径", async (_, responses, reason) => {
  const read = vi.fn();
  for (const response of responses) read.mockResolvedValueOnce(response);
  vi.stubGlobal("fetch", read);
  render(<MemberHistoryLink member={member} onOpen={vi.fn()} onReturn={vi.fn()} />);
  expect(await screen.findByText(new RegExp(reason))).toBeVisible();
  expect(screen.getByRole("button", { name: "返回查找成员" })).toBeEnabled();
  expect(document.body).not.toHaveTextContent(/林青|保密内容|[a-f0-9]{32}/);
  expect(read).toHaveBeenCalledTimes(responses.length);
});

it("断线后让用户重新核实原记录，恢复后才开放跳转", async () => {
  const read = vi.fn().mockResolvedValueOnce(page(run)).mockRejectedValueOnce(new TypeError("断线"))
    .mockResolvedValueOnce(page(run)).mockResolvedValueOnce(page(target));
  vi.stubGlobal("fetch", read);
  render(<MemberHistoryLink member={member} onOpen={vi.fn()} onReturn={vi.fn()} />);
  expect(await screen.findByRole("alert")).toHaveTextContent("检查连接");
  expect(document.body).not.toHaveTextContent("林青");
  fireEvent.click(screen.getByRole("button", { name: "重新读取" }));
  expect(await screen.findByRole("button", { name: "查看林青的工作记录" })).toBeEnabled();
  expect(read).toHaveBeenCalledTimes(4);
});
