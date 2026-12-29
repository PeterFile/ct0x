import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Decision, Member, Message } from "../../api/types";
import { HistorySearch, type HistorySession } from "./HistorySearch";

afterEach(() => vi.unstubAllGlobals());

const wait = (ms: number) => act(() => new Promise<void>(resolve => setTimeout(resolve, ms)));

it("按题意检索只展示问题，匹配选项时保留命中上下文，跳转取原始消息", async () => {
  const scope = { project_id: "p", channel_id: "c", created_at: "2026-12-01T00:00:00Z" };
  const message: Message = { ...scope, id: "m", sequence: 2, source_kind: "member", sender_id: "a", content: "保留哪列？（可多选）\n- 金额，保留小数（推荐，便于对账）\n- 姓名" };
  const decision: Decision = { ...scope, id: "d", author_member_id: "a", source_message_id: "m", status: "open",
    version: 2, relay: "origin_channel", kind: "decision", question: { text: "保留哪列？", items: [
      { id: "fields", text: "保留哪列？", kind: "multiple", options: [
        { id: "amount", label: "金额", impact: "保留小数", recommended_reason: "便于对账" }, { id: "name", label: "姓名" },
      ] },
    ] } };
  const load = vi.fn(async () => Response.json({ items: [message] }));
  vi.stubGlobal("fetch", load);
  const locate = vi.fn();
  render(<HistorySearch path="/channel" decisions={[decision]} revision={1} onJump={vi.fn()} onLocate={locate} />);
  const input = screen.getByRole("searchbox");
  const search = (value: string) => {
    fireEvent.change(input, { target: { value } });
    fireEvent.submit(input.closest("form")!);
  };
  search("哪列");
  expect(await screen.findByText("哪列", { selector: "mark" })).toBeVisible();
  const hit = screen.getByRole("button", { name: /跳转到原消息/ });
  expect(hit).not.toHaveTextContent("金额");
  fireEvent.click(hit);
  expect(locate).toHaveBeenCalledExactlyOnceWith(message);
  search("对账");
  expect(await screen.findByText("对账", { selector: "mark" })).toBeVisible();
  expect(screen.getByRole("button", { name: /跳转到原消息/ })).toHaveTextContent("金额，保留小数");
  expect(load).toHaveBeenCalledTimes(2);
});

it("输入后经防抖自动模糊搜索，保留大小写、隐藏附件地址并跳到原消息", async () => {
  const scope = { project_id: "p1", channel_id: "c1", created_at: "2026-12-01T00:00:00Z" };
  const member: Member = { ...scope, id: "a", name: "林青", status: "active", join_kind: "manual" };
  const message: Message = {
    ...scope, id: "message", sequence: 1, source_kind: "member", sender_id: member.id,
    content: "旧记录".repeat(200) + "已核对 CSV[1] [报告](/api/v1/projects/p1/channels/c1/attachments/report/content)",
  };
  const fetcher = vi.fn(async (_url: string) => Response.json({ items: [message] }));
  vi.stubGlobal("fetch", fetcher);
  const onJump = vi.fn();
  render(<HistorySearch path="/channel" channelName="导出" members={[member]} revision={1} onJump={onJump} />);
  expect(screen.getByRole("heading", { name: "搜索 #导出" })).toBeVisible();
  expect(screen.getByText("含子区，输入自动模糊匹配。空词按 Enter 查看最近消息。")).toBeVisible();
  fireEvent.change(screen.getByRole("searchbox", { name: "搜索历史" }), { target: { value: "csv[1]" } });
  expect(fetcher).not.toHaveBeenCalled();
  expect(screen.getByRole("button", { name: "清除搜索" })).toBeVisible();
  expect(await screen.findByText("CSV[1]")).toBeVisible();
  expect(fetcher).toHaveBeenCalledTimes(1);
  const requestUrl = new URL(String(fetcher.mock.calls[0][0]), "http://localhost");
  expect(requestUrl.searchParams.get("q")).toBe("csv[1]");
  expect(requestUrl.searchParams.get("fuzzy")).toBe("1");
  const hit = screen.getByRole("button", { name: /林青.*跳转/ });
  expect(hit).toHaveTextContent("已核对 CSV[1] 报告");
  expect(hit).not.toHaveTextContent("/api");
  fireEvent.click(hit);
  expect(onJump).toHaveBeenCalledWith("message");
});

it("输入法组合期间不发起搜索，组合结束后防抖查询", async () => {
  const fetcher = vi.fn(async (_url: string) => Response.json({
    items: [{ id: "m1", sender_id: "u", created_at: "2026-12-01", source_kind: "local_user_chat", content: "订单已同步" }],
  }));
  vi.stubGlobal("fetch", fetcher);
  render(<HistorySearch path="/channel" revision={1} onJump={vi.fn()} />);
  const input = screen.getByRole("searchbox", { name: "搜索历史" });
  fireEvent.compositionStart(input);
  fireEvent.change(input, { target: { value: "dingdan" } });
  await wait(260);
  expect(fetcher).not.toHaveBeenCalled();
  fireEvent.compositionEnd(input, { target: { value: "订单" } });
  expect(fetcher).not.toHaveBeenCalled();
  expect(await screen.findByText("订单")).toBeVisible();
  expect(fetcher).toHaveBeenCalledTimes(1);
  expect(new URL(String(fetcher.mock.calls[0][0]), "http://localhost").searchParams.get("fuzzy")).toBe("1");
});

it("清空输入立即清掉结果，空词提交查看最近消息且不带 fuzzy", async () => {
  const fetcher = vi.fn(async (_url: string) => Response.json({
    items: [{ id: "m1", sender_id: "u", created_at: "2026-12-01", source_kind: "local_user_chat", content: "最近一条消息" }],
  }));
  vi.stubGlobal("fetch", fetcher);
  render(<HistorySearch path="/channel" revision={1} onJump={vi.fn()} />);
  const input = screen.getByRole("searchbox", { name: "搜索历史" });
  fireEvent.change(input, { target: { value: "最近" } });
  fireEvent.submit(input.closest("form")!);
  expect(await screen.findByText("最近")).toBeVisible();
  fireEvent.change(input, { target: { value: "" } });
  expect(screen.queryByRole("button", { name: /跳转/ })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "最近消息" }));
  expect(await screen.findByText("最近一条消息")).toBeVisible();
  const second = new URL(String(fetcher.mock.calls[1][0]), "http://localhost");
  expect(second.searchParams.has("q")).toBe(false);
  expect(second.searchParams.has("fuzzy")).toBe(false);
  fireEvent.change(input, { target: { value: "消息" } });
  fireEvent.submit(input.closest("form")!);
  expect(await screen.findByText("消息")).toBeVisible();
  const clear = screen.getByRole("button", { name: "清除搜索" });
  clear.focus();
  fireEvent.click(clear);
  expect(input).toHaveFocus();
  expect(input).toHaveValue("");
  expect(screen.queryByRole("button", { name: /跳转/ })).toBeNull();
});

it("先提取正文再高亮，支持乱序多词、紧凑子序列与代理对安全", async () => {
  const messages: Message[] = [
    {
      id: "m1", project_id: "p1", channel_id: "c1", sequence: 1, sender_id: "platform", created_at: "2026-12-01", source_kind: "platform",
      content: "- **十二月订单.csv**\n- `count * 2` [说明](https://example.test/guide) [附件](/api/v1/projects/p1/channels/c1/attachments/a/content)",
    },
    {
      id: "m2", project_id: "p1", channel_id: "c1", sequence: 2, sender_id: "platform", created_at: "2026-12-01", source_kind: "platform",
      content: "已完成数据同步与管道校验",
    },
    {
      id: "m3", project_id: "p1", channel_id: "c1", sequence: 3, sender_id: "platform", created_at: "2026-12-01", source_kind: "platform",
      content: "王五创建了临时成员「数据工程师」",
    },
    {
      id: "m4", project_id: "p1", channel_id: "c1", sequence: 4, sender_id: "platform", created_at: "2026-12-01", source_kind: "platform",
      content: "发布🚀中间🎉完成" + "甲".repeat(235) + "🚀尾",
    },
  ];
  vi.stubGlobal("fetch", async (url: string) => {
    const q = new URL(url, "http://localhost").searchParams.get("q");
    if (q === "订单.csv") return Response.json({ items: [messages[0]] });
    if (q === "管道 数据") return Response.json({ items: [messages[1]] });
    if (q === "创建成员") return Response.json({ items: [messages[2]] });
    return Response.json({ items: [messages[3]] });
  });
  render(<HistorySearch path="/channel" revision={1} onJump={vi.fn()} />);
  const input = screen.getByRole("searchbox");
  const submit = (value: string) => {
    fireEvent.change(input, { target: { value } });
    fireEvent.submit(input.closest("form")!);
  };
  submit("订单.csv");
  const markdownHit = await screen.findByRole("button", { name: /十二月订单/ });
  expect(markdownHit.querySelector("mark")).toHaveTextContent("订单.csv");
  expect(markdownHit).toHaveTextContent("十二月订单.csv count * 2 说明 附件");
  expect(markdownHit).not.toHaveTextContent(/\*\*|\/api|https:|- /);
  submit("管道 数据");
  const multiHit = await screen.findByRole("button", { name: /数据同步/ });
  expect(Array.from(multiHit.querySelectorAll("mark")).map(node => node.textContent)).toEqual(["数据", "管道"]);
  submit("创建成员");
  const subseqHit = await screen.findByRole("button", { name: /临时成员/ });
  expect(Array.from(subseqHit.querySelectorAll("mark")).map(node => node.textContent)).toEqual(["创建", "成员"]);
  submit("🚀🎉");
  const emojiHit = await screen.findByRole("button", { name: /发布/ });
  expect(Array.from(emojiHit.querySelectorAll("mark")).map(node => node.textContent)).toEqual(["🚀", "🎉"]);
  expect(emojiHit.textContent).not.toMatch(/[\uD800-\uDBFF](?![\uDC00-\uDFFF])|(?<![\uD800-\uDBFF])[\uDC00-\uDFFF]/);
});

it("提交立即搜索且不重复触发防抖，失败可重试同一页并保持焦点", async () => {
  const fetcher = vi.fn().mockRejectedValueOnce(new TypeError("network")).mockResolvedValueOnce(Response.json({ items: [] }));
  vi.stubGlobal("fetch", fetcher);
  render(<HistorySearch path="/channel" revision={1} onJump={vi.fn()} />);
  const input = screen.getByRole("searchbox");
  fireEvent.change(input, { target: { value: "订单" } });
  fireEvent.submit(input.closest("form")!);
  await screen.findByRole("alert");
  await wait(260);
  expect(fetcher).toHaveBeenCalledTimes(1);
  const clear = screen.getByRole("button", { name: "清除搜索" });
  clear.focus();
  fireEvent.click(screen.getByRole("button", { name: "重试搜索" }));
  const empty = await screen.findByText("没有匹配消息");
  expect(empty.closest('[role="status"]')).toBeVisible();
  expect(clear).toHaveFocus();
  expect(fetcher.mock.calls[1][0]).toBe(fetcher.mock.calls[0][0]);
  expect(screen.queryByRole("alert")).toBeNull();
});

it("刷新失败保留已有页和原词，过期页不能覆盖正在编辑的词", async () => {
  const hit = { id: "r1", created_at: "2026-12-01", source_kind: "member", sender_id: "a", content: "旧结果" };
  const fetcher = vi.fn().mockResolvedValueOnce(Response.json({ items: [hit] }))
    .mockRejectedValueOnce(new TypeError("network")).mockResolvedValueOnce(Response.json({ items: [] }));
  vi.stubGlobal("fetch", fetcher);
  const sessions = new Map<string, HistorySession>([["/channel", { input: "新词", page: { search: "旧词", cursors: ["older"] }, selected: "r1" }]]);
  const props = { path: "/channel", channelName: "讨论", sessions, onJump: vi.fn() };
  const view = render(<HistorySearch {...props} revision={1} />);
  const row = await screen.findByRole("button", { name: /主频道.*旧结果/ });
  expect(row).toHaveAttribute("aria-current", "true");
  expect(screen.getByRole("heading")).toHaveTextContent("讨论 旧词");
  view.rerender(<HistorySearch {...props} revision={2} />);
  expect(await screen.findByRole("alert")).toHaveTextContent("结果未刷新");
  expect(row).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "重试搜索" }));
  await screen.findByText("本页没有匹配消息");
  expect(screen.getByRole("button", { name: "上一页" })).toBeVisible();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(fetcher.mock.calls.map(call => call[0])).toEqual(Array(3).fill("/channel/history?q=%E6%97%A7%E8%AF%8D&fuzzy=1&before=older&limit=50"));
  expect(sessions.get("/channel")?.input).toBe("新词");
});

it("搜索的输入法先处理 Enter 和 Esc，退出不触发待查请求", async () => {
  const fetcher = vi.fn();
  vi.stubGlobal("fetch", fetcher);
  const sessions = new Map<string, HistorySession>();
  const onClose = vi.fn();
  render(<HistorySearch path="/channel" revision={1} sessions={sessions} onClose={onClose} onJump={vi.fn()} />);
  const input = screen.getByRole("searchbox");
  fireEvent.compositionStart(input);
  fireEvent.change(input, { target: { value: "拼" } });
  fireEvent.submit(input.closest("form")!);
  fireEvent.keyDown(input, { key: "Escape", isComposing: true });
  expect(onClose).not.toHaveBeenCalled();
  fireEvent.compositionEnd(input);
  fireEvent.keyDown(input, { key: "Escape" });
  await wait(240);
  expect(onClose).toHaveBeenCalledOnce();
  expect(sessions.get("/channel")?.input).toBe("拼");
  expect(fetcher).not.toHaveBeenCalled();
});

it("重新打开搜索恢复输入和当前页，不重复查询第一页", async () => {
  const fetcher = vi.fn(async (url: string) => {
    const cursor = new URL(url, "http://localhost").searchParams.get("before");
    return Response.json(cursor
      ? { items: [{ id: "m2", sender_id: "u", created_at: "2026-12-01", source_kind: "local_user_chat", content: "第二页" }] }
      : { items: [{ id: "m1", sender_id: "u", created_at: "2026-12-01", source_kind: "local_user_chat", content: "第一页" }], next_cursor: "c2" });
  });
  vi.stubGlobal("fetch", fetcher);
  const sessions = new Map<string, HistorySession>();
  const onClose = vi.fn();
  const props = { path: "/channel", revision: 1, sessions, onClose, onJump: vi.fn() };
  const first = render(<HistorySearch {...props} />);
  const input = screen.getByRole("searchbox");
  fireEvent.change(input, { target: { value: "订单" } });
  fireEvent.submit(input.closest("form")!);
  expect(await screen.findByText("第一页")).toBeVisible();
  expect(screen.getAllByRole("status").map(node => node.textContent)).toEqual(["本页 1 条结果"]);
  fireEvent.click(screen.getByRole("button", { name: "下一页" }));
  expect(await screen.findByText("第二页")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "关闭搜索，保留输入" }));
  expect(onClose).toHaveBeenCalledTimes(1);
  first.unmount();
  render(<HistorySearch {...props} />);
  expect(screen.getByRole("searchbox")).toHaveValue("订单");
  expect(await screen.findByText("第二页")).toBeVisible();
  expect(fetcher.mock.calls.map(call => call[0])).toEqual([
    "/channel/history?q=%E8%AE%A2%E5%8D%95&fuzzy=1&limit=50",
    "/channel/history?q=%E8%AE%A2%E5%8D%95&fuzzy=1&before=c2&limit=50",
    "/channel/history?q=%E8%AE%A2%E5%8D%95&fuzzy=1&before=c2&limit=50",
  ]);
});

it("搜索标记预览当前命中上下文，复用子区跳转及选中记录", async () => {
  const observers = new Set<() => void>();
  vi.stubGlobal("ResizeObserver", class {
    constructor(readonly update: () => void) {}
    observe() { observers.add(this.update); }
    disconnect() { observers.delete(this.update); }
  });
  vi.stubGlobal("matchMedia", () => ({ matches: true, addEventListener() {}, removeEventListener() {} }));
  const item: Message = { project_id: "p", channel_id: "c", created_at: "2026-12-01T00:00:00Z", id: "m", sequence: 2,
    source_kind: "member", sender_id: "a", content: "核对预算", subarea_id: "s" };
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ items: [item] })));
  const locate = vi.fn();
  const sessions = new Map<string, HistorySession>();
  render(<HistorySearch path="/channel" revision={1} onJump={vi.fn()} onLocate={locate}
    sessions={sessions} />);
  const input = screen.getByRole("searchbox", { name: "搜索历史" });
  fireEvent.change(input, { target: { value: "预算" } });
  fireEvent.submit(input.closest("form")!);
  await screen.findByText("预算", { selector: "mark" });
  const list = screen.getByRole("region", { name: "搜索结果" });
  Object.defineProperties(list, { clientHeight: { value: 200 }, scrollHeight: { value: 800 } });
  act(() => { observers.forEach(update => update()); });
  const mark = screen.getByRole("button", { name: "跳转到第 1 条搜索结果" });
  fireEvent.focus(mark);
  expect(screen.getByRole("tooltip")).toHaveTextContent("核对预算");
  fireEvent.click(mark);
  expect(locate).toHaveBeenCalledExactlyOnceWith(item);
  expect(sessions.get("/channel")?.selected).toBe(item.id);
});
