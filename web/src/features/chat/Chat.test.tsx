import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Member, Message } from "../../api/types";
import { Chat } from "./Chat";

const scope = { project_id: "p1", channel_id: "c1", created_at: "2026-12-02T10:00:00" };
const member: Member = { ...scope, id: "a", name: "林青", lifecycle: "permanent", status: "active", join_kind: "manual" };
const message: Message = { ...scope, id: "m1", sender_id: "a", source_kind: "member", sequence: 1, content: "请确认版本" };

function openChat() {
  return render(<Chat channelName="导出" path="/api/v1/projects/p1/channels/c1" messageRevision={0} visible
    members={[member, { ...member, id: "b", name: "李彤" }]} uploads={[]} onUpload={vi.fn()} onRemoveUpload={vi.fn()}
    onRetryUpload={vi.fn()} onDecision={vi.fn()} onOpenTask={vi.fn()} onSent={vi.fn()} />);
}

function page(...items: Message[]) {
  return Response.json({ items, next_cursor: "" });
}

afterEach(() => {
  localStorage.clear();
  vi.unstubAllGlobals();
});

it("同一成员连续发言时合并头像，跨日和引用消息重新展示身份，每条消息可以独立复制", async () => {
  const nextDay = "2026-12-03T10:00:00";
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(page(message,
    { ...message, id: "m2", sequence: 2, content: "补充一行\n原样保留" },
    { ...message, id: "m3", sequence: 3, content: "次日核对", created_at: nextDay },
    { ...message, id: "m4", sequence: 4, content: "已确认", created_at: nextDay, reply_to_message_id: "m1", quote_excerpt: message.content },
  )));
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  openChat();
  const rows = await screen.findAllByRole("article");
  expect(screen.getAllByRole("separator")).toHaveLength(2);
  expect(screen.getAllByRole("button", { name: "成员头像 林青" })).toHaveLength(3);
  expect(within(rows[1]).getByRole("button", { name: "回复" })).toBeEnabled();
  fireEvent.click(within(rows[1]).getByRole("button", { name: "复制消息" }));
  await within(rows[1]).findByText("消息已复制");
  expect(writeText).toHaveBeenCalledWith("补充一行\n原样保留");
  expect(within(rows[3]).getByRole("button", { name: message.content })).toHaveTextContent("@林青");
});

it("方向键切换提及对象，输入法确认和选择成员不触发发送，并按选定快捷键提交", async () => {
  const send = vi.fn().mockResolvedValueOnce(page(message)).mockResolvedValueOnce(Response.json({
    message: { ...message, id: "m2", sequence: 2, sender_id: "me", source_kind: "local_user_chat", content: "继续核查", recipient_member_ids: ["b"] },
    deliveries: [],
  }));
  vi.stubGlobal("fetch", send);
  openChat();
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  expect(input).toHaveAttribute("placeholder", "给 #导出 发消息");
  fireEvent.change(input, { target: { value: "继续核查 @" } });
  fireEvent.keyDown(input, { key: "ArrowDown" });
  fireEvent.keyDown(input, { key: "Enter" });
  expect(screen.getByRole("button", { name: "移除收件人 李彤" })).toBeInTheDocument();
  expect(input).toHaveValue("继续核查 ");
  fireEvent.compositionStart(input);
  fireEvent.keyDown(input, { key: "Enter" });
  fireEvent.compositionEnd(input);
  fireEvent.change(screen.getByRole("combobox", { name: "发送快捷键" }), { target: { value: "modifier" } });
  fireEvent.keyDown(input, { key: "Enter" });
  expect(send).toHaveBeenCalledTimes(1);
  fireEvent.keyDown(input, { key: "Enter", ctrlKey: true });
  await screen.findByText("@李彤");
  expect(send).toHaveBeenCalledTimes(2);
  expect(JSON.parse(send.mock.calls[1][1].body)).toEqual({ content: "继续核查", recipient_member_ids: ["b"] });
});

it("历史中暂时找不到引用消息时可以再次定位", async () => {
  const reply = { ...message, id: "m2", sequence: 2, content: "已核对", reply_to_message_id: "m1", quote_excerpt: "原文摘要" };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(page(reply)).mockResolvedValueOnce(page()).mockResolvedValueOnce(page(message)));
  openChat();
  const quote = await screen.findByRole("button", { name: "原文摘要" });
  fireEvent.click(quote);
  await screen.findByText("无法定位该消息。");
  fireEvent.click(quote);
  await screen.findByText(message.content);
  expect(screen.queryByRole("alert")).toBeNull();
});

it("底部跟随内容和可视高度变化，向上滚动后保留原消息偏移", async () => {
  const observers = new Set<() => void>();
  vi.stubGlobal("ResizeObserver", class {
    constructor(readonly update: () => void) {}
    observe() { observers.add(this.update); }
    disconnect() { observers.delete(this.update); }
  });
  const resize = () => act(() => { observers.forEach(update => update()); });
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(page(message)));
  openChat();
  const row = await screen.findByRole("article");
  const history = screen.getByRole("region", { name: "消息时间线" });
  let height = 200, content = 900, top = 0, rowY = 160;
  Object.defineProperties(history, {
    scrollHeight: { get: () => content },
    clientHeight: { get: () => height },
    scrollTop: { get: () => top, set: value => { top = Math.min(value, content - height); } },
  });
  row.getBoundingClientRect = () => new DOMRect(0, rowY - top, 400, 100);
  resize();
  expect(history.scrollTop).toBe(700);
  height = 170;
  fireEvent.scroll(history);
  resize();
  expect(history.scrollTop).toBe(730);
  history.scrollTop = 185;
  fireEvent.scroll(history);
  rowY += 90;
  content += 200;
  resize();
  expect(row.getBoundingClientRect().top).toBe(-25);
  fireEvent.click(screen.getByRole("button", { name: "回到最新消息" }));
  await waitFor(() => expect(history.scrollTop).toBe(930));
});
