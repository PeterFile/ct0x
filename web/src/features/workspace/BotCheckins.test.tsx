import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { checkinPath, checkinTarget, inPrimaryChat, type BotCheckins, type Checkin } from "../../api/botCheckins";
import { pendingWrites, request, type Write } from "../../api/client";
import type { BotConversation, Decision, DirectChat, DirectDecision } from "../../api/types";
import { holdDialogExit, stubDialogMethods } from "../../test/dialog";
import { useBotCheckins } from "./BotCheckins";
import { writeDetails } from "./writeDetails";

stubDialogMethods();

const primary: BotConversation = { id: "main", primary: true, primary_chat_id: "home", name: "小满", avatar: { shape: "cloud", tint: "blue" } };
const chat: DirectChat = { id: "home", bot_id: "main", title: "小满", bot_name: "小满", bot_avatar: primary.avatar, unread: 0, created_at: "2026-12-10", updated_at: "2026-12-10" };
const at = "2026-12-22T10:00:00Z";
const ask: DirectDecision = { id: "dq_first", author_member_id: "", author_turn_id: "run", source_message_id: "source",
  status: "open", created_at: at, version: 1, project_id: "", kind: "decision", relay: "direct_chat", bot_id: "peer",
  direct_chat_id: "private", direct_chat_title: "不应展示的标题", question: { action: "native_reply", text: "不应展示的问题" } };
const welcome: Checkin = { id: "workspace-default", kind: "welcome", version: 1, at };
const item: Checkin = { id: ask.id, kind: "direct", version: 1, at };
const path = checkinPath(primary.id);
const dismiss = path + "/dismiss";
const locate = vi.fn();
const profile = vi.fn();
const button = (name: string) => screen.getByRole("button", { name });

function View({ bot = primary, decisions = [ask], writes = [], revision = 1, current = chat, guard, unavailable, narrow }: {
  guard?: (leave: () => void) => void; unavailable?: boolean; narrow?: boolean;
  bot?: BotConversation; decisions?: Decision[]; writes?: Write[]; revision?: number; current?: DirectChat;
}) {
  const source = { primary: bot, chat: current, decisions: unavailable ? undefined : decisions, writes, revision,
    decisionError: unavailable ? "暂时无法读取收件箱" : undefined, beforeLocate: guard, onProfile: profile, onLocate: locate };
  const { card, notice, dialog } = useBotCheckins(source);
  return <><button data-route="inbox" hidden={narrow}>收件箱</button>
    <div className="composer-line"><textarea aria-label="消息" /></div>{notice}{card}{dialog}</>;
}

function respond(items: Checkin[], extra: Partial<BotCheckins> = {}) {
  return Response.json({ bot_id: "main", chat_id: "home", items, ...extra });
}

beforeEach(() => {
  localStorage.clear();
  locate.mockClear();
  profile.mockClear();
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("只在同一主 Bot 的普通工作区主会话内展示跟进，保留侧栏入口", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => respond([welcome])));
  const view = render(<View />);
  fireEvent.click(await screen.findByRole("button", { name: "查看 小满 的资料" }));
  expect(profile).toHaveBeenCalledWith(primary.id);
  for (const change of [{ id: "another" }, { project_id: "project" }, { read_only: true }, { bot_id: "peer" }, { team_host_id: "other" }]) {
    view.rerender(<View current={{ ...chat, ...change }} />);
    expect(screen.queryByRole("button", { name: "查看跟进" })).toBeNull();
    expect(button("小满 向你问好")).toBeVisible();
  }
  expect(inPrimaryChat(primary, { ...chat, branch: {} as DirectChat["branch"] }, "home")).toBe(false);
  expect(inPrimaryChat(primary, chat)).toBeFalsy();
  view.rerender(<View bot={{ ...primary, team_host_id: "foreign" }} />);
  expect(screen.queryByText("小满 向你问好")).toBeNull();
});

it("按服务端指定的间隔只刷新一次，待答变更不遗留计时器", async () => {
  vi.useFakeTimers();
  const read = vi.fn().mockImplementationOnce(async () => respond([], { next_ms: 900_000 })).mockImplementation(async () => respond([item]));
  vi.stubGlobal("fetch", read);
  const view = render(<View />);
  await act(() => vi.advanceTimersByTimeAsync(0));
  await act(() => vi.advanceTimersByTimeAsync(899999));
  expect(read).toHaveBeenCalledTimes(1);
  expect(screen.queryByText("小满 的跟进")).toBeNull();
  await act(() => vi.advanceTimersByTimeAsync(1));
  expect(screen.getByText("小满 的跟进")).toBeVisible();
  view.rerender(<View decisions={[]} />);
  expect(screen.queryByText("小满 的跟进")).toBeNull();
  await act(() => vi.advanceTimersByTimeAsync(1800000));
  expect(read).toHaveBeenCalledTimes(2);
});

it("只显示待答类别和时间，定位前再确认，既不复制私聊也不发消息", async () => {
  const read = vi.fn(async () => respond([item]));
  vi.stubGlobal("fetch", read);
  render(<View />);
  fireEvent.click(await screen.findByRole("button", { name: "查看跟进" }));
  expect(screen.getByText("私聊待答")).toBeVisible();
  expect(document.body.textContent).not.toContain("不应展示");
  fireEvent.click(button("查看原问题"));
  await waitFor(() => expect(locate).toHaveBeenCalledWith(ask));
  expect(read).toHaveBeenCalledTimes(2);
  expect(read.mock.calls.every(([url, init]: [string?, RequestInit?]) => url === path && init?.method === "GET")).toBe(true);
});

it("定位时服务端发现版本变化则不跳转，切换主 Bot 也清除旧弹窗", async () => {
  const read = vi.fn().mockImplementationOnce(async () => respond([item])).mockImplementation(async () => respond([{ ...item, version: 2 }]));
  vi.stubGlobal("fetch", read);
  const view = render(<View />);
  fireEvent.click(await screen.findByRole("button", { name: "查看跟进" }));
  fireEvent.click(button("查看原问题"));
  expect(await screen.findByRole("alert")).toHaveTextContent("跟进事项已变化");
  view.rerender(<View bot={{ ...primary, id: "new" }} />);
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(locate).not.toHaveBeenCalled();
});

it("忽略只提交原种类、身份与版本，退出后不会自动发出另一个写入", async () => {
  const writes: unknown[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit) => {
    if (url === path) return respond(writes.length ? [] : [welcome]);
    if (url !== dismiss || init.method !== "PUT") throw Error("意外的写入");
    const result = JSON.parse(String(init.body));
    writes.push(result);
    return Response.json(result);
  }));
  render(<View />);
  fireEvent.click(await screen.findByRole("button", { name: "查看跟进" }));
  fireEvent.click(button("知道了"));
  expect(await screen.findByText("没有待跟进的事项。")).toBeVisible();
  expect(writes).toEqual([{ id: welcome.id, kind: welcome.kind, version: welcome.version }]);
  expect(pendingWrites()).toHaveLength(0);
  expect(locate).not.toHaveBeenCalled();
});

it("回执错配时保留原操作，不能用卡片再次忽略", async () => {
  const { id, kind, version } = item;
  const read = vi.fn(async (url: string) => url === path ? respond([item]) : Response.json({ kind, id, version: 2 }));
  vi.stubGlobal("fetch", read);
  await expect(request(dismiss, { method: "PUT", body: { kind, id, version } })).rejects.toThrow("跟进回执与原请求不符");
  const writes = pendingWrites();
  expect(writes).toHaveLength(1);
  expect(writeDetails(writes[0], {}).action).toBe("忽略主 Bot 跟进");
  render(<View writes={writes} />);
  fireEvent.click(await screen.findByRole("button", { name: "查看跟进" }));
  expect(screen.queryByRole("button", { name: "忽略" })).toBeNull();
  expect(screen.getByText("正在确认是否保存")).toBeVisible();
  expect(read.mock.calls.filter(([url]) => url === dismiss)).toHaveLength(1);
});

it("未核实的原题、过期、撤回、已经回答或不同来源都不能定位", () => {
  for (const change of [{ version: 2 }, { source_message_id: "" }, { status: "withdrawn" as const }, { status: "answered" as const },
    { expires_at: "2020-01-01" }, { answer_id: "stored" }, { native_reply_state: "sending" as const }]) {
    expect(checkinTarget(item, [{ ...ask, ...change }])).toBeUndefined();
  }
  expect(checkinTarget({ ...item, kind: "channel" }, [ask])).toBeUndefined();
  const channel: Decision = { id: "d", version: 2, kind: "decision", created_at: at, status: "open", relay: "origin_channel",
    source_message_id: "msg", project_id: "p", channel_id: "c", author_member_id: "m", question: { text: "私密问题" } };
  expect(checkinTarget({ id: "d", kind: "channel", version: 2 }, [channel])).toEqual(channel);
});

it("弹窗退出期间问题已由别处处理则放弃定位", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => respond([item])));
  const view = render(<View />);
  fireEvent.click(await screen.findByRole("button", { name: "查看跟进" }));
  const dialog = screen.getByRole("dialog");
  const finish = holdDialogExit(dialog);
  fireEvent.click(button("查看原问题"));
  await waitFor(() => expect(dialog).not.toHaveAttribute("open"));
  view.rerender(<View decisions={[]} />);
  await act(async () => finish());
  expect(locate).not.toHaveBeenCalled();
  expect(dialog).not.toBeInTheDocument();
});

it.each([false, true])("关闭最后一条后恢复可见操作，窄屏 %s", async narrow => {
  let dismissed = false;
  vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    if (url === path) return respond(dismissed ? [] : [welcome]);
    dismissed = true;
    return Response.json({ kind: welcome.kind, id: welcome.id, version: welcome.version });
  }));
  render(<View narrow={narrow} />);
  const trigger = await screen.findByRole("button", { name: narrow ? "查看跟进" : "小满 向你问好" });
  trigger.focus();
  fireEvent.click(trigger);
  fireEvent.click(button("知道了"));
  await screen.findByText("没有待跟进的事项。");
  fireEvent.click(button("关闭"));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(narrow ? screen.getByRole("textbox", { name: "消息" }) : button("收件箱")).toHaveFocus();
});

it("收件箱暂时不可用也可以确认独立的首次问候", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => respond([welcome])));
  render(<View unavailable />);
  fireEvent.click(await screen.findByRole("button", { name: "小满 向你问好" }));
  expect(button("知道了")).toBeEnabled();
  expect(screen.queryByRole("button", { name: "查看原问题" })).toBeNull();
});

it.each([true, false])("编辑器放弃修改后再次核对当前提问，问题仍有效 %s", async stillOpen => {
  let leave: (() => void) | undefined;
  let available = true;
  const read = vi.fn(async () => respond(available ? [item] : []));
  vi.stubGlobal("fetch", read);
  render(<View guard={go => { leave = go; }} />);
  fireEvent.click(await screen.findByRole("button", { name: "查看跟进" }));
  fireEvent.click(button("查看原问题"));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(locate).not.toHaveBeenCalled();
  expect(leave).toBeDefined();
  available = stillOpen;
  const before = read.mock.calls.length;
  await act(async () => leave!());
  await waitFor(() => expect(read.mock.calls.length).toBeGreaterThan(before));
  if (stillOpen) expect(locate).toHaveBeenCalledWith(ask);
  else expect(locate).not.toHaveBeenCalled();
});

it("主会话仍有输入未核实时只显示侧栏入口", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => respond([welcome])));
  render(<View writes={[{ path: "/api/v1/direct-chats/home/messages", method: "POST", key: "unknown", body: { content: "只问一次" } }]} />);
  expect(await screen.findByRole("button", { name: "小满 向你问好" })).toBeVisible();
  expect(screen.queryByRole("button", { name: "查看跟进" })).toBeNull();
});

it("离开编辑器后的核对响应迟到，不能覆盖另一窗口已忽略的新列表", async () => {
  let deliver: (r: Response) => void;
  const late = new Promise<Response>(resolve => { deliver = resolve; });
  const read = vi.fn().mockResolvedValueOnce(respond([item])).mockResolvedValueOnce(respond([item]))
    .mockReturnValueOnce(late).mockImplementation(async () => respond([]));
  vi.stubGlobal("fetch", read);
  const view = render(<View guard={go => go()} />);
  fireEvent.click(await screen.findByRole("button", { name: "查看跟进" }));
  fireEvent.click(button("查看原问题"));
  await waitFor(() => expect(read).toHaveBeenCalledTimes(3));
  view.rerender(<View guard={go => go()} revision={2} />);
  await waitFor(() => expect(read).toHaveBeenCalledTimes(4));
  await act(async () => deliver(respond([item])));
  expect(locate).not.toHaveBeenCalled();
  expect(screen.queryByRole("button", { name: "查看跟进" })).toBeNull();
});
