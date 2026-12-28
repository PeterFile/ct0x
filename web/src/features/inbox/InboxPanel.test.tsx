import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites } from "../../api/client";
import type { Decision, InboxChannel, InboxMessage } from "../../api/types";
import { AnswerWorkspace } from "./AnswerWorkspace";
import { holdDialogExit, stubDialogMethods } from "../../test/dialog";
import { ChannelReceipts, Inbox } from "./Inbox";
import { questionPreview, summarizeInbox } from "./inboxData";
import { InboxMessages } from "./InboxMessages";

stubDialogMethods();
afterEach(() => { vi.unstubAllGlobals(); localStorage.clear(); });

const first = { project_id: "p1", project_name: "支付", channel_id: "c1", channel_name: "日常", unread: 1, mentions: 0, through_message_id: "a" };
const other = { ...first, project_id: "p2", project_name: "结算", through_message_id: "b" };
const button = (name: string) => screen.getByRole("button", { name });

it("未读只摘录来源吻合的开放问题，另一位同文成员仍独立展示原话和时间", async () => {
  const source: InboxMessage = { ...first, id: "m", sequence: 3, sender_id: "a", sender_name: "小林", source_kind: "member",
    task_id: "t", created_at: "2026-12-01T04:01:00Z", content: "请确认以下问题\n\n第一天出发吗？\n- 是\n- 否\n\n集合地点\n- 车站\n- 广场" };
  const second = { ...source, id: "m2", sequence: 4, sender_id: "b", sender_name: "阿清", created_at: "2026-12-01T04:04:00Z" };
  const decision: Decision = { ...first, id: "d", task_id: "t", version: 2, kind: "decision", status: "open", relay: "task_owner",
    author_member_id: "a", source_message_id: source.id, created_at: source.created_at, question: { text: "请确认以下问题", action: "native_reply",
      items: [
        { id: "start", text: "第一天出发吗？", kind: "yes_no", options: [{ id: "y", label: "是" }, { id: "n", label: "否" }] },
        { id: "place", text: "集合地点", kind: "single", options: [{ id: "s", label: "车站" }, { id: "p", label: "广场" }] },
      ] } };
  const open = vi.fn();
  const jump = vi.fn();
  const read = vi.fn(async () => Response.json({ items: [source, second] }));
  vi.stubGlobal("fetch", read);
  render(<InboxMessages scope={first} mentions={false} revision={1} decisions={[decision]} onDecision={open} onJump={jump} />);
  const rows = await screen.findAllByRole("article");
  expect(rows).toHaveLength(2);
  expect(rows[0]).toHaveTextContent("第一天出发吗？ 共 2 题");
  expect(rows[0]).not.toHaveTextContent("广场");
  expect(rows[1]).toHaveTextContent("阿清");
  expect(rows[1]).toHaveTextContent("广场");
  expect(rows[1].querySelector("time")).toHaveAttribute("datetime", second.created_at);
  fireEvent.click(button("在收件箱查看问题"));
  expect(open).toHaveBeenCalledExactlyOnceWith(decision);
  fireEvent.click(screen.getAllByRole("button", { name: "到频道看原消息" })[1]);
  expect(jump).toHaveBeenCalledExactlyOnceWith(first, second.id);
  expect(read).toHaveBeenCalledOnce();
  for (const patch of [{ channel_id: "other" }, { subarea_id: "t" }, { task_id: "new" }, { sender_id: "b" },
    { project_id: "other" }, { content: source.content + "。" }, { source_kind: "platform" as const }]) {
    expect(questionPreview({ ...source, ...patch }, decision)).toBeUndefined();
  }
  expect(questionPreview(source, { ...decision, status: "answered" })).toBeUndefined();
  expect(questionPreview(source, { ...decision, expires_at: source.created_at })).toBeUndefined();
  expect(questionPreview(source, { ...decision, question: { ...decision.question, permission: true } })).toBeUndefined();
  for (const [text, summary] of [["请回答以下问题", "第一天出发吗？"], ["出行方式", "出行方式"]]) {
    const updated = { ...decision, question: { ...decision.question, text } };
    const content = source.content.replace(decision.question.text, text);
    expect(questionPreview({ ...source, content }, updated)).toBe(summary + " 共 2 题");
    expect(questionPreview(source, updated)).toBeUndefined();
  }
});

it("本频道回执只在展开后读取，隔离其他频道和未答事项，两个来源各自定位", async () => {
  const item = { ...first, id: "receipt", kind: "decision", status: "answered", version: 2, relay: "origin_channel",
    author_member_id: "m", source_message_id: "source", answer_message_id: "reply", answer_text: "安排到周五",
    created_at: "2026-12-01T11:23:00Z", question: { text: "后续哪天执行？" } };
  const question = vi.fn();
  const reply = vi.fn();
  const load = vi.fn(async () => Response.json({ items: [
    item, { ...item, channel_id: "other", answer_text: "其他频道" },
    { ...item, project_id: "another", answer_text: "其他项目" },
    { ...item, status: "open", question: { text: "错误问题" } },
  ] }));
  vi.stubGlobal("fetch", load);
  render(<ChannelReceipts scope={first} revision={0} onOrigin={reply} onOriginal={question} onAnswer={vi.fn()} />);
  expect(load).not.toHaveBeenCalled();
  fireEvent.click(screen.getByText("本频道已答回执"));
  expect(await screen.findByRole("alert")).toHaveTextContent("与当前频道或答复状态不符");
  expect(screen.queryByText(/其他频道|其他项目|错误问题/)).toBeNull();
  expect(screen.queryByRole("button", { name: "确认答复" })).toBeNull();
  expect(button("查看原提问").closest("article")?.firstElementChild?.tagName).toBe("DETAILS");
  fireEvent.click(button("查看原提问"));
  fireEvent.click(button("查看原频道答复"));
  expect(question).toHaveBeenCalledExactlyOnceWith(item);
  expect(reply).toHaveBeenCalledExactlyOnceWith(item);
  expect(load).toHaveBeenCalledOnce();
});

it("展开回执才显示完整答复时间，收起技术标识或回执不关闭频道列表", async () => {
  const item = { ...first, id: "r", kind: "decision", status: "answered", version: 2, relay: "origin_channel",
    author_member_id: "m", source_message_id: "source", answer_text: "周五", answered_at: "2026-12-01T11:23:36Z",
    question: { text: "后续哪天执行？" } };
  const load = vi.fn(async () => Response.json({ items: [item] }));
  vi.stubGlobal("fetch", load);
  render(<ChannelReceipts scope={first} revision={0} onOrigin={vi.fn()} onOriginal={vi.fn()} onAnswer={vi.fn()} />);
  const heading = screen.getByText("本频道已答回执");
  fireEvent.click(heading);
  const receipt = await screen.findByText("答复已保存 周五");
  const time = screen.getByText(/^答复于/);
  expect(time).not.toHaveTextContent("2026");
  fireEvent.click(receipt);
  const identifiers = await screen.findByText("查看技术标识");
  expect(time).toHaveTextContent(/2026.*:36$/);
  fireEvent.click(identifiers);
  expect(screen.getByText("事项 ID")).toBeVisible();
  fireEvent.click(identifiers);
  expect(screen.getByText(item.question.text)).toBeVisible();
  fireEvent.click(receipt);
  await waitFor(() => expect(time).not.toHaveTextContent("2026"));
  expect(receipt).toBeVisible();
  expect(load).toHaveBeenCalledOnce();
  fireEvent.click(heading);
  await waitFor(() => expect(receipt).not.toBeInTheDocument());
});

it("回执翻页失败保留原记录，重试后空页也能回首页，缺少答复消息只定位提问", async () => {
  const item = { id: "r", project_id: first.project_id, channel_id: first.channel_id, kind: "decision",
    status: "answered", version: 1, source_message_id: "source", answer_text: "明天", question: { text: "何时？" } };
  const load = vi.fn().mockResolvedValueOnce(Response.json({ items: [item], next_cursor: "back+a" }))
    .mockResolvedValueOnce(Response.json({ error: { code: "unavailable", message: "读取中断" } }, { status: 503 }))
    .mockResolvedValueOnce(Response.json({ items: [] }))
    .mockResolvedValueOnce(Response.json({ items: [item] }));
  vi.stubGlobal("fetch", load);
  render(<ChannelReceipts scope={first} revision={0} onOrigin={vi.fn()} onOriginal={vi.fn()} onAnswer={vi.fn()} />);
  const heading = screen.getByText("本频道已答回执");
  fireEvent.click(heading);
  fireEvent.click(await screen.findByRole("button", { name: "下一页回执" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("读取中断");
  expect(button("查看原提问")).toBeVisible();
  expect(screen.queryByRole("button", { name: "查看原频道答复" })).toBeNull();
  fireEvent.click(button("重试翻页"));
  expect(await screen.findByText("本页没有已答回执")).toBeVisible();
  expect(heading).toHaveFocus();
  fireEvent.click(button("回到回执首页"));
  expect(await screen.findByRole("button", { name: "查看原提问" })).toBeVisible();
  expect(heading).toHaveFocus();
  expect(load.mock.calls.map(([url]) => Object.fromEntries(new URL(url, "http://localhost").searchParams))).toEqual(
    [undefined, "back+a", "back+a", undefined].map(before => ({
      project_id: first.project_id, channel_id: first.channel_id, status: "answered", ...(before ? { before } : {}),
    })));
});

function panel(channels: InboxChannel[], revision = 1, onJump = vi.fn(), onRead = vi.fn()) {
  return <Inbox summary={summarizeInbox(channels)} count={0} items={[]} waiting={new Set()} loading={false}
    revision={0} messageRevision={revision} onClose={vi.fn()} onJump={onJump} onAnswer={vi.fn()} onOrigin={vi.fn()} onRead={onRead} />;
}

it("收件箱在组合输入时忽略取消，入口更换后返回当前按钮", () => {
  const close = vi.fn();
  const route = render(<button data-route="inbox">打开收件箱</button>);
  button("打开收件箱").focus();
  const modal = render(<Inbox summary={summarizeInbox([])} count={0} items={[]} waiting={new Set()} loading={false}
    revision={0} messageRevision={1} onClose={close} onJump={vi.fn()} onAnswer={vi.fn()} onOrigin={vi.fn()} onRead={vi.fn()} />);
  const dialog = screen.getByRole("dialog", { name: "收件箱" });
  const tab = screen.getByRole("tab", { selected: true });
  expect(tab).toHaveFocus();
  fireEvent.compositionStart(tab);
  fireEvent(dialog, new Event("cancel", { cancelable: true }));
  expect(close).not.toHaveBeenCalled();
  fireEvent.compositionEnd(tab);
  fireEvent(dialog, new Event("cancel", { cancelable: true }));
  expect(close).toHaveBeenCalledOnce();
  route.rerender(<button key="current" data-route="inbox">查看收件箱</button>);
  modal.unmount();
  expect(button("查看收件箱")).toHaveFocus();
});

it("分类键盘浏览不改变当前列表，确认后才读取一次已答回执", async () => {
  const read = vi.fn(async () => Response.json({ items: [] }));
  vi.stubGlobal("fetch", read);
  render(panel([first, other]));
  const unread = screen.getByRole("tab", { name: "未读消息", selected: true });
  const receipts = screen.getByRole("tab", { name: "已答回执" });
  expect(unread).toHaveFocus();
  expect(unread).toHaveAccessibleDescription("2 项");
  const list = screen.getByRole("tabpanel", { name: "未读消息" });
  expect(unread).toHaveAttribute("aria-controls", list.id);
  fireEvent.keyDown(unread, { key: "ArrowLeft" });
  expect(receipts).toHaveFocus();
  fireEvent.keyDown(receipts, { key: "ArrowRight" });
  expect(unread).toHaveFocus();
  fireEvent.keyDown(unread, { key: "End" });
  expect(receipts).toHaveFocus();
  fireEvent.keyDown(receipts, { key: "Home" });
  expect(unread).toHaveFocus();
  fireEvent.keyDown(unread, { key: "End", isComposing: true });
  expect(unread).toHaveFocus();
  expect(unread).toHaveAttribute("aria-selected", "true");
  expect(list).toBeVisible();
  expect(read).not.toHaveBeenCalled();
  fireEvent.click(receipts);
  expect(receipts).toHaveAttribute("aria-selected", "true");
  expect(list).not.toBeVisible();
  expect(screen.getByRole("tabpanel", { name: "已答回执" })).toHaveAttribute("aria-labelledby", receipts.id);
  await waitFor(() => expect(read).toHaveBeenCalledTimes(1));
  expect(read).toHaveBeenCalledWith(expect.stringContaining("status=answered"), expect.anything());
});

it("按真实项目筛选未读，不提前取消息或提供批量确认，来源消失后回到全部", () => {
  const read = vi.fn();
  vi.stubGlobal("fetch", read);
  const area = { ...first, subarea_id: "export", subarea_name: "导出", unread: 3, through_message_id: "d" };
  const view = render(panel([first, area, other]));
  const all = screen.getByRole("tab", { name: /全部.*5/ });
  expect(all).toHaveAttribute("aria-selected", "true");
  fireEvent.keyDown(all, { key: "ArrowRight", isComposing: true });
  expect(all).toHaveAttribute("aria-selected", "true");
  fireEvent.keyDown(all, { key: "ArrowRight" });
  expect(screen.getByRole("tab", { name: /支付.*4/ })).toHaveFocus();
  expect(button("支付 / 日常 / 导出")).toBeVisible();
  expect(screen.queryByRole("button", { name: "结算 / 日常" })).toBeNull();
  expect(screen.queryByRole("button", { name: "全部标为已读" })).toBeNull();
  expect(screen.queryByRole("button", { name: /确认此项|确认 .* 项/ })).toBeNull();
  expect(screen.queryByRole("progressbar")).toBeNull();
  expect(screen.queryByRole("menu")).toBeNull();
  expect(read).not.toHaveBeenCalled();
  view.rerender(panel([other, { ...other, project_id: "p3", project_name: "账本" }], 2));
  expect(screen.getByRole("tab", { name: /全部.*2/ })).toHaveAttribute("aria-selected", "true");
  expect(button("全部标为已读")).toBeEnabled();
  expect(button("账本 / 日常")).toBeVisible();
  expect(read).not.toHaveBeenCalled();
});

it.each(["private", "other"])("私聊筛选沿用原消息边界，只接受当前私聊回执 %s", async id => {
  const chat = { id: "private", title: "草稿", bot_id: "bot", bot_name: "助手", bot_avatar: { shape: "circle", tint: "blue" },
    created_at: "", updated_at: "", unread: 2, first_unread_message_id: "start", last_message_id: "end" };
  const onDirect = vi.fn();
  const read = vi.fn(async () => Response.json({ ...chat, id, unread: 0, through_message_id: "end" }));
  vi.stubGlobal("fetch", read);
  render(<Inbox summary={summarizeInbox([first, other], [chat])} count={0} items={[]} waiting={new Set()} loading={false}
    revision={0} messageRevision={1} onClose={vi.fn()} onJump={vi.fn()} onDirect={onDirect} onAnswer={vi.fn()} onOrigin={vi.fn()} onRead={vi.fn()} />);
  expect(screen.getByRole("tab", { name: /全部.*4/ })).toBeVisible();
  fireEvent.click(screen.getByRole("tab", { name: /私聊.*2/ }));
  expect(screen.queryByRole("button", { name: "支付 / 日常" })).toBeNull();
  fireEvent.click(button("私聊 草稿"));
  expect(onDirect).toHaveBeenCalledExactlyOnceWith("private", "start");
  expect(read).not.toHaveBeenCalled();
  fireEvent.click(button("标为已读 私聊 草稿"));
  if (id === chat.id) {
    expect(await screen.findByText("私聊 草稿 已标为已读")).toBeVisible();
    expect(pendingWrites()).toEqual([]);
  } else {
    expect(await screen.findByRole("alert")).toHaveTextContent("私聊回执与原请求不符");
    expect(screen.queryByText("私聊 草稿 已标为已读")).toBeNull();
    expect(pendingWrites()).toMatchObject([{ path: "/api/v1/direct-chats/private/read", body: { through_message_id: "end" } }]);
  }
  expect(read).toHaveBeenCalledExactlyOnceWith("/api/v1/direct-chats/private/read", expect.objectContaining({
    method: "POST", body: JSON.stringify({ through_message_id: "end" }),
  }));
});

it("同来源多题先列摘要，题名切换共享原稿，待确认单独标明", () => {
  const decision: Decision = { ...first, id: "d", kind: "decision", status: "open", version: 1, relay: "origin_channel",
    author_member_id: "m", source_message_id: "msg", created_at: "2026-12-01T00:00:00Z", question: { text: "是否纳入周末？" } };
  const second: Decision = { ...decision, id: "d2", question: { text: "图表放哪里？" } };
  const answer = vi.fn();
  const open = vi.fn();
  const jump = vi.fn();
  const view = (items: Decision[], pending: Set<string>) => <AnswerWorkspace locate={vi.fn()}>
    <Inbox summary={summarizeInbox([first])} count={items.length - pending.size} items={items} waiting={pending} loading={false}
      revision={0} messageRevision={1} onClose={vi.fn()} onJump={jump} onAnswer={answer} onOrigin={open} onRead={vi.fn()} />
  </AnswerWorkspace>;
  const app = render(view([decision, second], new Set()));
  expect(screen.queryByRole("textbox")).toBeNull();
  fireEvent.click(button(decision.question.text));
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "留原稿" } });
  fireEvent.click(button(second.question.text));
  expect(screen.getByRole("textbox")).toHaveValue("");
  fireEvent.click(button(decision.question.text));
  expect(screen.getByRole("textbox")).toHaveValue("留原稿");
  expect(screen.getAllByRole("button", { name: "确认答复" })).toHaveLength(1);
  localStorage.setItem("aw:v1:writes", JSON.stringify([{ path: "/api/v1/me/decisions/d/answer", method: "POST", key: "same",
    body: { version: 1, text: "旧答复" } }]));
  app.rerender(view([decision], new Set(["d"])));
  expect(screen.getByText("可答 0 答复待确认 1")).toBeVisible();
  expect(button("支付 / 日常")).toHaveTextContent("写入待确认");
  expect(screen.queryByRole("textbox")).toBeNull();
  fireEvent.click(button("查看原提问"));
  expect(jump).toHaveBeenCalledExactlyOnceWith(decision, "msg");
  expect(open).not.toHaveBeenCalled();
  fireEvent.click(button("到频道核对"));
  expect(open).toHaveBeenCalledExactlyOnceWith(decision);
  expect(answer).not.toHaveBeenCalled();
});

it("提醒只打开本次的同版题目，换版和目标消失时不会代选其他问题", async () => {
  const target: Decision = { ...first, id: "focus", version: 1, status: "open", kind: "decision", relay: "origin_channel",
    author_member_id: "a", source_message_id: "source", created_at: "2026-12-01T00:00:00Z", question: { text: "核对哪一周？" } };
  const next: Decision = { ...target, version: 2, question: { text: "改为核对整个季度？" } };
  const other: Decision = { ...target, id: "second", question: { text: "需要包含附录吗？" } };
  const answer = vi.fn();
  const view = (items: Decision[]) => <AnswerWorkspace locate={vi.fn()}>
    <Inbox summary={summarizeInbox([first])} count={items.length} items={items} waiting={new Set()} loading={false}
      revision={0} messageRevision={1} focused={target} onClose={vi.fn()} onJump={vi.fn()} onAnswer={answer} onOrigin={vi.fn()} onRead={vi.fn()} />
  </AnswerWorkspace>;
  const app = render(view([other, target]));
  expect(await screen.findByRole("heading", { name: target.question.text })).toHaveFocus();
  expect(button(other.question.text)).toBeVisible();
  expect(screen.getByText("本次提醒")).toBeVisible();
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "上周原稿" } });
  app.rerender(view([other, next]));
  expect(screen.getByText(/未找到原版本的问题/)).toBeVisible();
  expect(screen.queryByText("本次提醒")).toBeNull();
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(button(next.question.text)).toBeVisible();
  app.rerender(view([other]));
  expect(screen.getByText(/未找到原版本的问题/)).toBeVisible();
  expect(screen.queryByRole("textbox")).toBeNull();
  fireEvent.click(button(other.question.text));
  expect(screen.getByRole("textbox")).toHaveValue("");
  expect(screen.queryByText(/未找到原版本的问题/)).toBeNull();
  expect(answer).not.toHaveBeenCalled();
});

it("同名频道独立展开，只在需要时读取预览，并在后台消息到达后保持展开", async () => {
  const reads: string[] = [];
  const jump = vi.fn();
  vi.stubGlobal("fetch", async (url: string) => {
    reads.push(url);
    return Response.json({ items: [{
      id: "b", sequence: 5, sender_name: "夏", sender_id: "agent", source_kind: "member", created_at: "2026-12-01T04:01:00Z",
      content: "**原文**", reply_to_message_id: "quoted", quote_excerpt: "**引用说明**",
    }] });
  });
  const mounted = render(panel([first, other], 1, jump));
  expect(reads).toEqual([]);
  fireEvent.click(screen.getByRole("tab", { name: "提及" }));
  expect(screen.getByText("暂无未读提及")).toBeVisible();
  fireEvent.click(screen.getByRole("tab", { name: "未读消息" }));
  fireEvent.click(button("结算 / 日常"));
  expect(await screen.findByText("原文")).toBeVisible();
  expect(screen.getByText("夏")).toBeVisible();
  expect(screen.getByText("原文").tagName).toBe("STRONG");
  expect(reads).toEqual(["/api/v1/projects/p2/channels/c1/inbox?limit=10&mentions=false"]);
  mounted.rerender(panel([{ ...other, unread: 2, through_message_id: "c" }, first], 2, jump));
  expect(button("结算 / 日常")).toHaveAttribute("aria-expanded", "true");
  expect(button("支付 / 日常")).toHaveAttribute("aria-expanded", "false");
  fireEvent.click(button("到频道看原消息"));
  expect(jump).toHaveBeenCalledWith(expect.objectContaining({ project_id: "p2", channel_id: "c1" }), "b");
  const quote = button("引用说明");
  expect(quote).toHaveAccessibleDescription("跳转到被引用的消息");
  fireEvent.click(quote);
  expect(jump).toHaveBeenCalledTimes(2);
  expect(jump).toHaveBeenCalledWith(expect.objectContaining({ project_id: "p2", channel_id: "c1" }), "quoted");
});

it("全部已读锁定点击时的可见频道和消息 ID，失败保留待确认请求，与待决答复隔离", async () => {
  const posts: { path: string; body: unknown }[] = [];
  vi.stubGlobal("fetch", async (path: string, init: RequestInit) => {
    posts.push({ path, body: JSON.parse(String(init.body)) });
    throw new TypeError("网络中断");
  });
  const mounted = render(panel([first, other]));
  fireEvent.click(button("全部标为已读"));
  mounted.rerender(panel([{ ...first, unread: 2, through_message_id: "new" }, other], 2));
  expect(await screen.findByRole("alert")).toHaveTextContent("写入结果未知");
  expect(screen.getByText(/核对原已读范围/)).toBeVisible();
  const body = { channels: [
    { project_id: "p1", channel_id: "c1", through_message_id: "a" },
    { project_id: "p2", channel_id: "c1", through_message_id: "b" },
  ] };
  expect(posts).toEqual([{ path: "/api/v1/me/inbox/read", body }]);
  expect(pendingWrites()).toMatchObject([{ path: "/api/v1/me/inbox/read", method: "POST", body }]);
  fireEvent.click(screen.getByRole("tab", { name: "待我处理" }));
  expect(screen.getByText("暂无待决事项")).toBeVisible();
  expect(posts).toHaveLength(1);
});

it("只标指定项目并在边界失效时刷新，提及只查询存在相应目标记录的频道", async () => {
  const calls: string[] = [];
  const refresh = vi.fn();
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    calls.push(url);
    if (init.method === "POST") {
      expect(JSON.parse(String(init.body))).toEqual({ channels: [{ project_id: "p2", channel_id: "c1", through_message_id: "b" }] });
      return Response.json({ error: { message: "已失效" } }, { status: 412 });
    }
    return Response.json({ items: [] });
  });
  render(panel([first, { ...other, mentions: 1 }], 1, vi.fn(), refresh));
  fireEvent.click(button("标为已读 结算 / 日常"));
  expect(await screen.findByRole("alert")).toHaveTextContent("已失效");
  expect(refresh).toHaveBeenCalled();
  expect(pendingWrites()).toEqual([]);
  fireEvent.click(screen.getByRole("tab", { name: "提及" }));
  expect(screen.queryByRole("button", { name: "支付 / 日常" })).toBeNull();
  await waitFor(() => expect(calls).toEqual(["/api/v1/me/inbox/read", "/api/v1/projects/p2/channels/c1/inbox?limit=10&mentions=true"]));
});

it("主频道和子区分别预览与标记已读，频道徽标汇总两处未读", async () => {
  const calls: string[] = [];
  const area = { ...first, subarea_id: "export", subarea_name: "导出", unread: 2, through_message_id: "b" };
  const refresh = vi.fn();
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    calls.push(url);
    if (init.method === "POST") {
      expect(JSON.parse(String(init.body))).toEqual({ channels: [
        { project_id: "p1", channel_id: "c1", subarea_id: "export", through_message_id: "b" },
      ] });
    }
    return Response.json({ items: [] });
  });
  expect(summarizeInbox([first, area]).channelUnread.get("/api/v1/projects/p1/channels/c1")).toBe(3);
  render(panel([first, area], 1, vi.fn(), refresh));
  fireEvent.click(button("支付 / 日常 / 导出"));
  expect(button("支付 / 日常")).toHaveAttribute("aria-expanded", "false");
  await waitFor(() => expect(calls).toEqual(["/api/v1/projects/p1/channels/c1/inbox?limit=10&mentions=false&subarea_id=export"]));
  fireEvent.click(button("标为已读 支付 / 日常 / 导出"));
  await waitFor(() => expect(refresh).toHaveBeenCalled());
  expect(screen.getByText("支付 / 日常 / 导出 已标为已读")).toBeVisible();
  expect(calls.at(-1)).toBe("/api/v1/me/inbox/read");
});

it("回执先展示答复，再提供去向不同的原题与原答复", async () => {
  const item = { ...first, id: "r", kind: "decision", status: "answered", version: 1, relay: "origin_channel",
    author_member_id: "m", source_message_id: "msg", answer_message_id: "answer", answer_text: "工作日",
    created_at: "2026-12-01T00:00:00Z", answered_at: "2026-12-01T00:00:33Z", question: { text: "应当统计哪些天？" } };
  const jump = vi.fn();
  const open = vi.fn();
  vi.stubGlobal("fetch", async () => Response.json({ items: [item, { ...item, id: "r2", answer_message_id: undefined }] }));
  render(<Inbox summary={summarizeInbox([first])} count={0} items={[]} waiting={new Set()} loading={false}
    revision={0} messageRevision={1} onClose={vi.fn()} onJump={jump} onAnswer={vi.fn()} onOrigin={open} onRead={vi.fn()} />);
  fireEvent.click(screen.getByRole("tab", { name: "已答回执" }));
  const receipt = await screen.findByRole("button", { name: "查看原频道答复" });
  const questions = screen.getAllByRole("button", { name: "查看原提问" });
  expect(questions).toHaveLength(2);
  expect(receipt.closest("article")?.firstElementChild?.tagName).toBe("DETAILS");
  const card = receipt.closest("article")!;
  fireEvent.click(card.querySelector("summary")!);
  await waitFor(() => expect(card.querySelector("summary time")).toHaveTextContent(/答复于 .*:33$/));
  expect(card.textContent?.match(/答复于/g)).toHaveLength(1);
  fireEvent.click(receipt);
  expect(open).toHaveBeenCalledExactlyOnceWith(item);
  fireEvent.click(questions[0]);
  expect(jump).toHaveBeenCalledExactlyOnceWith(item, "msg");
});

it("收件箱附件退场中立即点开下一份，旧动画不会清除新预览", async () => {
  const root = "/api/v1/projects/p1/channels/c1/attachments/";
  const content = `[甲文件](${root}a/content) [乙文件](${root}b/content)`;
  const message = { ...first, id: "m", sequence: 1, sender_id: "a", sender_name: "小林", source_kind: "member",
    created_at: "2026-12-01T04:01:00Z", content };
  const files: string[] = [];
  vi.stubGlobal("URL", { createObjectURL: () => "blob:preview", revokeObjectURL: vi.fn() });
  vi.stubGlobal("fetch", async (url: string) => {
    if (!url.startsWith(root)) return Response.json({ items: [message] });
    files.push(url);
    return Response.json({ encoding: "utf-8", content: url === root + "a/content" ? "第一份正文" : "第二份正文" });
  });
  render(<InboxMessages scope={first} mentions={false} revision={1} onDecision={vi.fn()} onJump={vi.fn()} />);
  fireEvent.click(await screen.findByRole("button", { name: "甲文件" }));
  await screen.findByText("第一份正文");
  const previous = screen.getByRole("dialog");
  const finish = holdDialogExit(previous);
  fireEvent.click(button("关闭预览"));
  expect(previous).toBeInTheDocument();
  fireEvent.click(button("乙文件"));
  finish();
  expect(await screen.findByText("第二份正文")).toBeVisible();
  expect(screen.getByRole("heading", { name: "乙文件" })).toHaveFocus();
  expect(screen.getAllByRole("dialog")).toHaveLength(1);
  expect(files).toEqual([root + "a/content", root + "b/content"]);
});

it("频道回执不符只重读当前频道，读取期间禁用重试，空结果不重复播报", async () => {
  let finish!: (response: Response) => void;
  const load = vi.fn().mockResolvedValueOnce(Response.json({ items: [{ ...other, id: "outside", status: "answered" }] }))
    .mockImplementationOnce(() => new Promise<Response>(resolve => { finish = resolve; }));
  vi.stubGlobal("fetch", load);
  render(<ChannelReceipts scope={first} revision={0} onOrigin={vi.fn()} onOriginal={vi.fn()} onAnswer={vi.fn()} />);
  fireEvent.click(screen.getByText("本频道已答回执"));
  expect(await screen.findByRole("alert")).toHaveTextContent("有回执与当前频道或答复状态不符，已隐藏。");
  expect(screen.queryByText("暂无已答回执")).toBeNull();
  const retry = button("重新读取频道答复回执");
  expect(retry).toHaveAttribute("type", "button");
  fireEvent.click(retry);
  expect(retry).toBeDisabled();
  fireEvent.click(retry);
  expect(load).toHaveBeenCalledTimes(2);
  expect(load.mock.calls[1][0]).toBe(load.mock.calls[0][0]);
  expect(load.mock.calls[1][1].method).toBe("GET");
  finish(Response.json({ items: [] }));
  const empty = await screen.findByText("暂无已答回执");
  expect(empty).toBeVisible();
  expect(empty.closest('[role="status"]')).toBeNull();
  expect(screen.queryByRole("alert")).toBeNull();
});

it("私聊读取失败按分类播报，仅待答等需要核对私聊的问题页提供读取重试", () => {
  const refresh = vi.fn();
  const request = vi.fn();
  vi.stubGlobal("fetch", request);
  const props = { summary: summarizeInbox([]), count: 0, items: [], waiting: new Set<string>(), loading: false,
    revision: 0, messageRevision: 0, onClose: vi.fn(), onJump: vi.fn(), onAnswer: vi.fn(), onOrigin: vi.fn(), onRead: vi.fn(),
    directError: "暂时不可用", onRefresh: refresh };
  const view = render(<Inbox {...props} activeTab="unread" />);
  expect(screen.getByRole("alert")).toHaveTextContent("私聊未读消息读取失败，暂时不可用");
  expect(screen.queryByText("暂无未读消息")).toBeNull();
  expect(screen.queryByRole("button", { name: "重新读取私聊" })).toBeNull();
  view.rerender(<Inbox {...props} activeTab="mentions" />);
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.getByText("暂无未读提及").closest('[role="status"]')).toBeNull();
  view.rerender(<Inbox {...props} activeTab="pending" />);
  expect(screen.getByRole("alert")).toHaveTextContent("私聊读取失败，暂时无法核对私聊问题。");
  expect(screen.queryByText("暂无待决事项")).toBeNull();
  const retry = button("重新读取私聊");
  expect(retry).toHaveAttribute("type", "button");
  fireEvent.click(retry);
  expect(refresh).toHaveBeenCalledOnce();
  expect(request).not.toHaveBeenCalled();
  view.rerender(<Inbox {...props} activeTab="pending" onRefresh={undefined} />);
  expect(screen.getByRole("alert")).toBeVisible();
  expect(screen.queryByRole("button", { name: "重新读取私聊" })).toBeNull();
});
