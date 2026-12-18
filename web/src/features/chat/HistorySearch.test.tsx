import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Member, Message } from "../../api/types";
import { HistorySearch, type HistorySession } from "./HistorySearch";

afterEach(() => vi.unstubAllGlobals());

it("在匹配片段中保留大小写、隐藏附件地址并跳到原消息", async () => {
  const scope = { project_id: "p1", channel_id: "c1", created_at: "2026-12-01T00:00:00Z" };
  const member: Member = { ...scope, id: "a", name: "林青", status: "active", join_kind: "manual" };
  const message: Message = {
    ...scope, id: "message", sequence: 1, source_kind: "member", sender_id: member.id,
    content: "旧记录".repeat(200) + "已核对 CSV[1] [报告](/api/v1/projects/p1/channels/c1/attachments/report/content)",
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

it("先提取正文再高亮，粗体、列表、内联代码与链接不会泄漏标记或地址", async () => {
  const content = "- **十二月订单.csv**\n- `count * 2` [说明](https://example.test/guide) [附件](/api/v1/projects/p1/channels/c1/attachments/a/content)";
  vi.stubGlobal("fetch", async () => Response.json({ items: [{ id: "m", sender_id: "platform", created_at: "2026-12-01", source_kind: "platform", content }] }));
  render(<HistorySearch path="/channel" revision={1} onJump={vi.fn()} />);
  fireEvent.change(screen.getByRole("searchbox"), { target: { value: "订单.csv" } });
  fireEvent.click(screen.getByRole("button", { name: "搜索" }));
  const hit = await screen.findByRole("button", { name: /跳转/ });
  expect(hit.querySelector("mark")).toHaveTextContent("订单.csv");
  expect(hit).toHaveTextContent("十二月订单.csv count * 2 说明 附件");
  expect(hit).not.toHaveTextContent(/\*\*|\/api|https:|- /);
});

it("搜索失败可重试同一页，加载完成不抢走焦点", async () => {
  const fetcher = vi.fn().mockRejectedValueOnce(new TypeError("network")).mockResolvedValueOnce(Response.json({ items: [] }));
  vi.stubGlobal("fetch", fetcher);
  render(<HistorySearch path="/channel" revision={1} onJump={vi.fn()} />);
  fireEvent.change(screen.getByRole("searchbox"), { target: { value: "订单" } });
  fireEvent.click(screen.getByRole("button", { name: "搜索" }));
  await screen.findByRole("alert");
  const submit = screen.getByRole("button", { name: "搜索" });
  submit.focus();
  fireEvent.click(screen.getByRole("button", { name: "重试搜索" }));
  await screen.findByText("没有匹配消息。");
  expect(submit).toHaveFocus();
  expect(fetcher.mock.calls[1][0]).toBe(fetcher.mock.calls[0][0]);
  expect(screen.queryByRole("alert")).toBeNull();
});

it("嵌入模式不重复渲染搜索框，重挂时不重放已处理的搜索请求", async () => {
  const fetcher = vi.fn(async (url: string) => {
    const cursor = new URL(url, "http://localhost").searchParams.get("before");
    return Response.json(cursor
      ? { items: [{ id: "m2", sender_id: "u", created_at: "2026-12-01", source_kind: "local_user_chat", content: "第二页" }] }
      : { items: [{ id: "m1", sender_id: "u", created_at: "2026-12-01", source_kind: "local_user_chat", content: "第一页" }], next_cursor: "c2" });
  });
  vi.stubGlobal("fetch", fetcher);
  const sessions = new Map<string, HistorySession>();
  const onClose = vi.fn();
  const request = { term: "订单", ticket: 7 };
  const first = render(<HistorySearch embedded path="/channel" revision={1} sessions={sessions} request={request} onClose={onClose} onJump={vi.fn()} />);
  expect(screen.queryByRole("searchbox")).toBeNull();
  expect(await screen.findByText("第一页")).toBeVisible();
  expect(screen.getAllByRole("status").map(node => node.textContent)).toEqual(["本页 1 条结果"]);
  fireEvent.click(screen.getByRole("button", { name: "下一页" }));
  expect(await screen.findByText("第二页")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "关闭详情" }));
  expect(onClose).toHaveBeenCalledTimes(1);
  first.unmount();
  render(<HistorySearch embedded path="/channel" revision={1} sessions={sessions} request={request} onClose={onClose} onJump={vi.fn()} />);
  expect(await screen.findByText("第二页")).toBeVisible();
  expect(fetcher.mock.calls.map(call => call[0])).toEqual([
    "/channel/history?q=%E8%AE%A2%E5%8D%95&limit=50",
    "/channel/history?q=%E8%AE%A2%E5%8D%95&before=c2&limit=50",
    "/channel/history?q=%E8%AE%A2%E5%8D%95&before=c2&limit=50",
  ]);
});
