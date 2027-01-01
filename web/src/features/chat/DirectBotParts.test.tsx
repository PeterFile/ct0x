import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { BotConversation, DirectChat, Message } from "../../api/types";
import { setLocale } from "../../i18n";
import { BotLinks } from "./BotLink";
import { MessageContent } from "./MessageContent";

const avatar = { shape: "star", tint: "blue" };
const short = { id: "first", name: "星🌙", avatar };
const long = { id: "second", name: "星🌙助理", avatar };
const direct: DirectChat = {
  id: "room", bot_id: "owner", bot_name: "总管", bot_avatar: avatar, title: "原聊",
  created_at: "2026-12-29", updated_at: "2026-12-29", unread: 0,
};
const part = { start: 3, length: 4, bot_id: long.id };
const notice: Message = {
  id: "reply", project_id: "", direct_chat_id: direct.id, sequence: 1, source_kind: "platform", sender_id: "platform",
  content: "收到 星🌙助理 的回复", created_at: direct.created_at, direct_bot_parts: [part],
};
const open = vi.fn();
const links = () => screen.queryAllByRole("button", { name: /^查看 Bot / });

function view(message: Message, options: {
  chat?: DirectChat; bots?: BotConversation[]; boundChat?: string; teamHostID?: string; fresh?: boolean;
  content?: string; path?: string; frozen?: boolean;
} = {}) {
  return <BotLinks bots={options.bots ?? [short, long]} boundChat={options.boundChat ?? direct.id}
    teamHostID={options.teamHostID} onOpen={open}>
    <MessageContent path={options.path ?? "/api/v1/direct-chats/room"} content={options.content ?? message.content}
      directText={{ direct: options.chat ?? direct, message, fresh: options.fresh ?? true }} staticLinks={options.frozen} />
  </BotLinks>;
}

afterEach(() => { open.mockClear(); });

it("平台建群与自动建队按码点链接已创建的两人，保留群名中的重复文字", () => {
  const created = {
    ...notice, content: "已创建 Bot 星🌙、星🌙助理。已创建群聊「星🌙、星🌙助理的群聊」。",
    direct_bot_parts: [{ start: 8, length: 2, bot_id: short.id }, { start: 11, length: 4, bot_id: long.id }],
  };
  const { container, rerender } = render(view(created));
  expect(container.textContent).toBe(created.content);
  expect(links().map(button => button.textContent)).toEqual([short.name, long.name]);
  for (const button of links()) {
    expect(button.querySelector("svg.avatar-art")).toHaveAttribute("data-shape", "star");
    fireEvent.click(button);
  }
  expect(open.mock.calls).toEqual([["first"], ["second"]]);
  rerender(view({ ...created, source_kind: "member", sender_id: direct.bot_id, has_team_plan: true,
    content: "已创建 Bot 星🌙、星🌙助理。" }));
  expect(links().map(button => button.textContent)).toEqual([short.name, long.name]);
  rerender(view({ ...created, source_kind: "member", sender_id: direct.bot_id, has_team_plan: true, direct_bot_parts: undefined }));
  expect(links()).toHaveLength(0);
});

it("接力只链接显式位置，同名、前缀和失效空 ID 不产生其他目标", () => {
  const message = {
    ...notice, content: "星🌙助理 请 星🌙助理 核对星🌙",
    direct_bot_parts: [{ start: 0, length: 4, bot_id: "" }, { start: 7, length: 4, bot_id: long.id }],
  };
  const { container, rerender } = render(view(message));
  const target = screen.getByRole("button", { name: "查看 Bot 星🌙助理" });
  expect(links()).toHaveLength(1);
  expect(target.previousSibling?.textContent).toBe("星🌙助理 请 ");
  expect(target.nextSibling?.textContent).toBe(" 核对星🌙");
  expect(container.textContent).toBe(message.content);
  fireEvent.click(target);
  expect(open).toHaveBeenCalledExactlyOnceWith(long.id);
  rerender(view({ ...message, direct_bot_parts: [{ ...part, start: 7, bot_id: "" }] }));
  expect(links()).toHaveLength(0);
  expect(container.textContent).toBe(message.content);
});

it("名册更新时校验原 ID 与逐字姓名，旧名接管、重复条目、未核实的工作区均保留原文", () => {
  const { container, rerender } = render(view(notice));
  expect(links()).toHaveLength(1);
  for (const bots of [
    [], [short], [{ ...long, id: "replacement" }],
    [{ ...long, name: "已改名" }, { ...long, id: "replacement" }],
    [long, { ...long, id: "duplicate" }], [{ ...long, name: "原名" }, long], [{ ...long, team_host_id: "other" }],
  ]) {
    rerender(view(notice, { bots }));
    expect(links()).toHaveLength(0);
    expect(container.textContent).toBe(notice.content);
  }
  rerender(view(notice));
  expect(links()).toHaveLength(1);
  rerender(view(notice, { boundChat: "" }));
  expect(links()).toHaveLength(0);
  expect(open).not.toHaveBeenCalled();
});

it("缺失、重叠、倒序、非整数、越界或冒用 ID 的位置不能触发姓名猜测", () => {
  const { rerender } = render(view(notice));
  for (const parts of [
    [], [{ ...part, length: 0 }], [{ ...part, start: -1 }], [{ ...part, start: 3.5 }], [part, part],
    [part, { ...part, start: 1 }], [part, { ...part, start: 8, length: 100 }],
    [{ ...part, length: Number.NaN }], [{ ...part, length: 1 }], [{ ...part, bot_id: short.id }],
    [part, { start: 8, length: 1, bot_id: "../other" }],
  ]) {
    rerender(view({ ...notice, direct_bot_parts: parts }));
    expect(links()).toHaveLength(0);
  }
});

it("来源、聊天、项目和当前访问条件必须一致", () => {
  const { rerender } = render(view(notice));
  const changes: Partial<Message>[] = [
    { source_kind: "local_user_chat", sender_id: "user" }, { source_kind: "member", sender_id: direct.bot_id },
    { source_kind: "member", sender_id: long.id, has_team_plan: true }, { sender_id: "user" },
    { direct_chat_id: "other" }, { project_id: "other" }, { channel_id: "elsewhere" },
    { inherited_author: "旧名字" }, { handoff_request: true }, { has_bot_lookup: true },
  ];
  for (const change of changes) {
    rerender(view({ ...notice, ...change }));
    expect(links()).toHaveLength(0);
  }
  const branch = { source: { direct_chat_id: "old", message_id: "old-message" },
    source_title: "来源", message_count: 1, anchor_message_id: "anchor" };
  for (const options of [
    { chat: { ...direct, read_only: true } }, { chat: { ...direct, branch } }, { chat: { ...direct, handoff: true } },
    { chat: { ...direct, team_host_id: "other" } }, { boundChat: "other" }, { path: "/api/v1/direct-chats/other" },
    { teamHostID: "team" }, { fresh: false }, { frozen: true }, { content: notice.content + "。" },
  ]) {
    rerender(view(notice, options));
    expect(links()).toHaveLength(0);
  }
});

it("保留 Markdown，网址、链接、代码、引用、图片、路径、脚本及非目标正文不链接 Bot", () => {
  const bot = { ...long, name: "月" };
  const content = "分给 月\n\n[月](https://example.org/a)\n\nhttps://example.org/月\n\n`月`\n\n> 月\n\n![月](thing)\n\n~~~\n月\n~~~\n\n/path/月.txt\n\n<script>月</script>\n\n正文 月";
  const parts = [3, 7, 54, 58, 64, 69, 84, 97, 112].map(start => ({ start, length: 1, bot_id: bot.id }));
  const { container } = render(view({ ...notice, content, direct_bot_parts: parts }, { bots: [bot] }));
  expect(links()).toHaveLength(1);
  expect(links()[0].closest("p")).toHaveTextContent("分给 月");
  expect(screen.getByRole("link", { name: "月" })).toHaveAttribute("href", "https://example.org/a");
  expect(container.querySelector("pre")).toHaveTextContent("月");
  expect(container.querySelector("blockquote")).toHaveTextContent("月");
  expect(container.querySelector("a button, code button, blockquote button, script")).toBeNull();
  expect(screen.getByText("正文 月")).toBeVisible();
});

it("英文界面保留组合码点原名与资料入口，等价拼写不能替换原名", async () => {
  await setLocale("en-US", false);
  try {
    const bot = { ...long, name: "A\u0301" };
    const msg = { ...notice, content: "已交给 A\u0301，等待回复", direct_bot_parts: [{ start: 4, length: 2, bot_id: bot.id }] };
    const { rerender } = render(view(msg, { bots: [bot] }));
    const button = screen.getByRole("button", { name: "View Bot A\u0301" });
    fireEvent.click(button);
    expect(open).toHaveBeenCalledExactlyOnceWith(bot.id);
    rerender(view(msg, { bots: [{ ...bot, name: "Á" }] }));
    expect(screen.queryByRole("button")).toBeNull();
  } finally {
    await setLocale("zh-CN", false);
  }
});
