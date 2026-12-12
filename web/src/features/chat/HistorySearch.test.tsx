import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Member, Message } from "../../api/types";
import { HistorySearch } from "./HistorySearch";

afterEach(() => vi.unstubAllGlobals());

it("在匹配片段中保留大小写、隐藏附件地址并跳到原消息", async () => {
  const scope = { project_id: "p1", channel_id: "c1", created_at: "2026-12-01T00:00:00Z" };
  const member: Member = { ...scope, id: "a", name: "林青", status: "active", join_kind: "manual" };
  const message: Message = {
    ...scope, id: "message", sequence: 1, source_kind: "member", sender_id: member.id,
    content: "旧记录".repeat(200) + "已核对 CSV[1] [报告](/api/v1/projects/p1/artifacts/report/versions/1/content)",
  };
  vi.stubGlobal("fetch", async () => Response.json({ items: [message] }));
  const onJump = vi.fn();
  render(<HistorySearch path="/channel" channelName="导出" members={[member]} revision={1} onJump={onJump} />);
  fireEvent.change(screen.getByRole("searchbox", { name: "搜索历史" }), { target: { value: "csv[1]" } });
  fireEvent.click(screen.getByRole("button", { name: "搜索" }));
  expect(await screen.findByText("CSV[1]")).toBeVisible();
  const hit = screen.getByRole("button", { name: /林青.*跳转/ });
  expect(hit).toHaveTextContent("已核对 CSV[1] 报告");
  expect(hit).not.toHaveTextContent("/api");
  fireEvent.click(hit);
  expect(onJump).toHaveBeenCalledWith("message");
});
