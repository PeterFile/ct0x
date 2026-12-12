import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Member, Message } from "../../api/types";
import { Chat } from "./Chat";

const scope = { project_id: "p1", channel_id: "c1", created_at: "2026-12-02T10:00:00" };
const member: Member = { ...scope, id: "a", name: "林青", lifecycle: "permanent", status: "active", join_kind: "manual" };
const message: Message = { ...scope, id: "m1", sender_id: "a", source_kind: "member", sequence: 1, content: "请确认版本" };

function chat(members: Member[], policyRevision = 0) {
  return <Chat channelName="导出" path="/api/v1/projects/p1/channels/c1" messageRevision={0} visible
    members={members} uploads={[]} onUpload={vi.fn()} onRemoveUpload={vi.fn()}
    onRetryUpload={vi.fn()} onDecision={vi.fn()} onOpenTask={vi.fn()} onSent={vi.fn()} policyRevision={policyRevision} />;
}

function openChat() {
  return render(chat([member, { ...member, id: "b", name: "李彤" }]));
}

function readyToSend() {
  return waitFor(() => expect(screen.getByRole("button", { name: "发送" })).toBeEnabled());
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
  const send = vi.fn().mockResolvedValueOnce(page(message)).mockResolvedValueOnce(Response.json({})).mockResolvedValueOnce(Response.json({
    message: { ...message, id: "m2", sequence: 2, sender_id: "me", source_kind: "local_user_chat", content: "继续核查 @李彤", recipient_member_ids: ["b"] },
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
  expect(input).toHaveValue("继续核查 @李彤");
  fireEvent.compositionStart(input);
  fireEvent.keyDown(input, { key: "Enter" });
  fireEvent.compositionEnd(input);
  fireEvent.change(screen.getByRole("combobox", { name: "发送快捷键" }), { target: { value: "modifier" } });
  fireEvent.keyDown(input, { key: "Enter" });
  expect(send).toHaveBeenCalledTimes(2);
  expect(send.mock.calls[1][0]).toBe("/api/v1/projects/p1/channels/c1/policy");
  await readyToSend();
  fireEvent.keyDown(input, { key: "Enter", ctrlKey: true });
  await within(screen.getByRole("region", { name: "消息时间线" })).findByText("@李彤");
  expect(send).toHaveBeenCalledTimes(3);
  expect(JSON.parse(send.mock.calls[2][1].body)).toEqual({ content: "继续核查 @李彤", recipient_member_ids: ["b"] });
});

const whale = { ...member, id: "whale", name: "蓝鲸" };
const sentence = "请 @蓝鲸 核对表头";

function captureMessage(policy = {}) {
  const writes: { body: unknown; key: string | null }[] = [];
  vi.stubGlobal("fetch", vi.fn(async (path: string, init: RequestInit) => {
    if (path.endsWith("/policy")) return Response.json(policy);
    if (init.method !== "POST") return page({ ...message, sender_id: whale.id });
    const body = JSON.parse(String(init.body));
    writes.push({ body, key: new Headers(init.headers).get("Idempotency-Key") });
    return Response.json({ message: { ...message, ...body, id: "m2", sequence: 2, source_kind: "local_user_chat" }, deliveries: [] });
  }));
  return writes;
}

it("输入法组词结束再显示候选，补全句中姓名，重复指定不会改变正文或收件人数", async () => {
  const writes = captureMessage();
  render(chat([whale, member]));
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  for (const value of ["请", "请 ", "请 @"]) fireEvent.change(input, { target: { value } });
  fireEvent.compositionStart(input);
  fireEvent.change(input, { target: { value: "请 @蓝" } });
  fireEvent.keyDown(input, { key: "Enter", isComposing: true });
  expect(writes).toEqual([]);
  expect(screen.queryByRole("button", { name: "蓝鲸" })).toBeNull();
  fireEvent.compositionEnd(input);
  fireEvent.click(screen.getByRole("button", { name: "蓝鲸" }));
  expect(input).toHaveValue("请 @蓝鲸");
  fireEvent.change(input, { target: { value: sentence } });
  fireEvent.click(screen.getByRole("button", { name: "提及成员" }));
  expect(screen.queryByRole("button", { name: "蓝鲸" })).toBeNull();
  expect(screen.getByRole("button", { name: "林青" })).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "成员头像 蓝鲸" }));
  fireEvent.click(screen.getByRole("menuitem", { name: "设为消息接收者" }));
  expect(screen.getAllByRole("button", { name: "移除收件人 蓝鲸" })).toHaveLength(1);
  expect(input).toHaveValue(sentence);
  await readyToSend();
  fireEvent.keyDown(input, { key: "Enter" });
  await screen.findByText(sentence);
  expect(writes.map(write => write.body)).toEqual([{ content: sentence, recipient_member_ids: ["whale"] }]);
});

it("粘贴含姓名的整句只产生文字，手动指定再取消后不再向请求写入收件人", async () => {
  const writes = captureMessage();
  render(chat([whale]));
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.paste(input, { clipboardData: { files: [], getData: () => sentence } });
  fireEvent.change(input, { target: { value: sentence } });
  expect(screen.getByText(/未指定收件人/)).toBeVisible();
  expect(screen.queryByRole("button", { name: /移除收件人/ })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "提及成员" }));
  fireEvent.click(screen.getByRole("button", { name: "蓝鲸" }));
  expect(input).toHaveValue(sentence);
  fireEvent.click(screen.getByRole("button", { name: "移除收件人 蓝鲸" }));
  expect(input).toHaveFocus();
  expect(input).toHaveValue(sentence);
  await readyToSend();
  fireEvent.keyDown(input, { key: "Enter" });
  await screen.findByText(sentence);
  expect(writes.map(write => write.body)).toEqual([{ content: sentence }]);
});

it("同名不会按默认顺序指定成员，选择的身份在名单重排后保持不变", async () => {
  const writes = captureMessage();
  const reviewer = { ...whale, id: "reviewer", role: "复核" };
  const author = { ...whale, role: "开发" };
  const view = render(chat([author, reviewer]));
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "请 @蓝鲸" } });
  fireEvent.keyDown(input, { key: "Enter" });
  expect(screen.queryByRole("button", { name: /移除收件人/ })).toBeNull();
  expect(writes).toEqual([]);
  fireEvent.keyDown(input, { key: "ArrowUp" });
  view.rerender(chat([reviewer, author]));
  fireEvent.keyDown(input, { key: "Enter" });
  expect(screen.getByRole("button", { name: "移除收件人 蓝鲸 · 复核" })).toBeVisible();
  fireEvent.change(input, { target: { value: sentence } });
  await readyToSend();
  fireEvent.click(screen.getByRole("button", { name: "发送" }));
  await screen.findByText(sentence);
  expect(writes.map(write => write.body)).toEqual([{ content: sentence, recipient_member_ids: ["reviewer"] }]);
});

it("姓名和角色完全相同时以成员 ID 区分，补全保留光标后面的文字", async () => {
  const writes = captureMessage();
  render(chat([whale, { ...whale, id: "other" }]));
  await screen.findByText(message.content);
  const input = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "请 @蓝 核对表头", selectionStart: 4, selectionEnd: 4 } });
  fireEvent.click(screen.getByRole("button", { name: "蓝鲸 · other" }));
  expect(input).toHaveValue(sentence);
  expect(input.selectionStart).toBe(5);
  expect(screen.getByRole("button", { name: "移除收件人 蓝鲸 · other" })).toBeVisible();
  await readyToSend();
  fireEvent.keyDown(input, { key: "Enter" });
  await screen.findByText(sentence);
  expect(writes.map(write => write.body)).toEqual([{ content: sentence, recipient_member_ids: ["other"] }]);
});

it("从头像指定收件人只绑定身份，修改正文不会改投其他人", async () => {
  const writes = captureMessage();
  render(chat([whale, member]));
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "请 @林" } });
  fireEvent.click(screen.getByRole("button", { name: "成员头像 蓝鲸" }));
  fireEvent.click(screen.getByRole("menuitem", { name: "设为消息接收者" }));
  expect(input).toHaveValue("请 @林");
  fireEvent.change(input, { target: { value: "请 @林青 核对表头" } });
  await readyToSend();
  fireEvent.keyDown(input, { key: "Enter" });
  await screen.findByText("请 @林青 核对表头");
  expect(writes.map(write => write.body)).toEqual([{ content: "请 @林青 核对表头", recipient_member_ids: ["whale"] }]);
});

it("按下回车不会把无候选提及、退出或仅限任务的收件人改为频道自动安排", async () => {
  const writes = captureMessage();
  const view = render(chat([whale, member]));
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: "请 @不存在" } });
  fireEvent.keyDown(input, { key: "Enter" });
  expect(writes).toEqual([]);
  fireEvent.change(input, { target: { value: sentence } });
  fireEvent.click(screen.getByRole("button", { name: "提及成员" }));
  fireEvent.click(screen.getByRole("button", { name: "蓝鲸" }));
  for (const current of [[{ ...whale, status: "left" as const }], [{ ...whale, task_id: "t1" }], []]) {
    view.rerender(chat([...current, member]));
    expect(screen.getByRole("alert")).toHaveTextContent(/收件人/);
    expect(screen.getByRole("button", { name: "发送" })).toBeDisabled();
    fireEvent.keyDown(input, { key: "Enter" });
    fireEvent.submit(input.closest("form")!);
    expect(writes).toEqual([]);
  }
  view.rerender(chat([whale, member]));
  await readyToSend();
  fireEvent.keyDown(input, { key: "Enter" });
  await screen.findByText(sentence);
  expect(writes.map(write => write.body)).toEqual([{ content: sentence, recipient_member_ids: ["whale"] }]);
});

it("首次指定才读取频道策略，名单收紧时复核所有已选身份，包括管理员", async () => {
  const policy = { allowed_worker_ids: ["whale", "a"], coordinator_member_id: "a" };
  const writes = captureMessage(policy);
  const view = render(chat([whale, member]));
  await screen.findByText(message.content);
  const reads = () => vi.mocked(fetch).mock.calls.filter(([url]) => String(url).endsWith("/policy"));
  expect(reads()).toHaveLength(0);
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: sentence } });
  fireEvent.click(screen.getByRole("button", { name: "提及成员" }));
  fireEvent.click(screen.getByRole("button", { name: "蓝鲸" }));
  fireEvent.click(screen.getByRole("button", { name: "提及成员" }));
  fireEvent.click(screen.getByRole("button", { name: "林青" }));
  expect(reads()).toHaveLength(1);
  fireEvent.keyDown(input, { key: "Enter" });
  expect(writes).toEqual([]);
  await readyToSend();
  policy.allowed_worker_ids = ["other"];
  view.rerender(chat([whale, member], 1));
  expect(await screen.findByRole("alert")).toHaveTextContent("蓝鲸");
  expect(reads()).toHaveLength(2);
  fireEvent.keyDown(input, { key: "Enter" });
  expect(writes).toEqual([]);
  fireEvent.click(screen.getByRole("button", { name: "移除收件人 蓝鲸" }));
  expect(screen.getByRole("alert")).toHaveTextContent("林青");
  expect(screen.getByRole("button", { name: "发送" })).toBeDisabled();
  policy.allowed_worker_ids = ["a"];
  view.rerender(chat([whale, member], 2));
  await readyToSend();
  fireEvent.keyDown(input, { key: "Enter" });
  await screen.findByText(sentence);
  expect(writes.map(write => write.body)).toEqual([{ content: sentence, recipient_member_ids: ["a"] }]);
});

it("重试始终沿用待确认消息原先的 ID、正文和幂等键，不覆盖后来编辑的草稿", async () => {
  const writes = captureMessage();
  const body = { content: sentence, recipient_member_ids: ["whale"] };
  localStorage.setItem("aw:v1:writes", JSON.stringify([{ method: "POST", path: "/api/v1/projects/p1/channels/c1/messages", key: "original", body }]));
  render(chat([{ ...whale, status: "left" }, member]));
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  expect(screen.getByText("原收件人 · 蓝鲸")).toBeVisible();
  fireEvent.change(input, { target: { value: "稍后再处理" } });
  fireEvent.click(screen.getByRole("button", { name: "重试原消息" }));
  await waitFor(() => expect(screen.queryByRole("button", { name: "重试原消息" })).toBeNull());
  expect(writes).toEqual([{ body, key: "original" }]);
  expect(input).toHaveValue("稍后再处理");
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

it("频道策略核对失败时保留收件人和正文，重试成功后才允许发送", async () => {
  const writes = captureMessage();
  const view = render(chat([whale]));
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(input, { target: { value: sentence } });
  fireEvent.click(screen.getByRole("button", { name: "提及成员" }));
  fireEvent.click(screen.getByRole("button", { name: "蓝鲸" }));
  await readyToSend();
  vi.mocked(fetch).mockRejectedValueOnce(new TypeError("offline"));
  await act(async () => { view.rerender(chat([whale], 1)); });
  expect(screen.getByRole("button", { name: "发送" })).toBeDisabled();
  fireEvent.keyDown(input, { key: "Enter" });
  expect(writes).toEqual([]);
  expect(input).toHaveValue(sentence);
  fireEvent.click(screen.getByRole("button", { name: "重新核对收件人" }));
  await readyToSend();
  fireEvent.keyDown(input, { key: "Enter" });
  await screen.findByText(sentence);
  expect(writes.map(write => write.body)).toEqual([{ content: sentence, recipient_member_ids: [whale.id] }]);
});
