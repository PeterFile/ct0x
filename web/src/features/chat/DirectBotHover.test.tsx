import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { BotConversation, DirectChat, Message } from "../../api/types";
import { HoverCardGroup } from "../../ui/HoverCard";
import { BotLinks } from "./BotLink";
import { MessageContent } from "./MessageContent";

const bot: BotConversation = {
  id: "peer", name: "星🌙助理", avatar: { shape: "star", tint: "blue" },
  role: "内部说明", model: "local-model", provider_id: "local-driver",
};
const direct: DirectChat = {
  id: "room", bot_id: "owner", bot_name: "总管", bot_avatar: bot.avatar, title: "协作记录",
  created_at: "2026-12-29", updated_at: "2026-12-29", unread: 0,
};
const notice: Message = {
  project_id: "", direct_chat_id: direct.id, id: "notice", sequence: 1, created_at: direct.created_at,
  sender_id: "platform", source_kind: "platform", content: "收到 星🌙助理 的回复",
  direct_bot_parts: [{ start: 3, length: 4, bot_id: bot.id }],
};
const path = "/api/v1/direct-chats/room";

afterEach(() => { vi.useRealTimers(); });

it("同名通知仅打开资料，普通正文仍可预览和发起私聊", () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
  const profile = vi.fn();
  const contact = vi.fn();
  render(<HoverCardGroup>
    <BotLinks bots={[bot]} boundChat={direct.id} onOpen={profile} onMessage={contact}>
      <MessageContent path={path} content={notice.content} directText={{ direct, message: notice, fresh: true }} hoverPreviews />
      <MessageContent path={path} content="请联系星🌙助理。" hoverPreviews />
    </BotLinks>
  </HoverCardGroup>);
  const identity = screen.getByRole("button", { name: "查看 Bot 星🌙助理" });
  const ordinary = screen.getByRole("button", { name: "与星🌙助理私聊" });
  expect(identity).toHaveClass("chat-bot-link", "chat-bot-name");
  expect(identity).toHaveAttribute("data-member-tint", "blue");
  expect(identity).toHaveAttribute("data-outgoing-fallback", "true");
  fireEvent.pointerEnter(identity, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(500));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.queryByText(/内部说明|local-model|local-driver/)).toBeNull();
  fireEvent.click(identity);
  expect(profile).toHaveBeenCalledExactlyOnceWith(bot.id);
  expect(contact).not.toHaveBeenCalled();
  fireEvent.pointerLeave(identity, { pointerType: "mouse" });
  fireEvent.pointerEnter(ordinary, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(350));
  const preview = screen.getByRole("dialog", { name: "成员预览 星🌙助理" });
  expect(preview).toHaveTextContent("内部说明");
  expect(within(preview).queryByRole("button")).toBeNull();
  fireEvent.click(ordinary);
  expect(contact).toHaveBeenCalledExactlyOnceWith(bot);
  expect(profile).toHaveBeenCalledTimes(1);
});

it("接管、换区、过期和模型正文不能把原 ID 切换成提及或联系动作", () => {
  const profile = vi.fn();
  const contact = vi.fn();
  const mention = vi.fn();
  function view(message: Message, target: BotConversation, boundChat?: string, teamHostID?: string) {
    return <BotLinks bots={[target]} boundChat={boundChat} teamHostID={teamHostID}
      onOpen={profile} onMessage={contact} onMention={mention}>
      <MessageContent path={path} content={message.content} directText={{ direct, message, fresh: true }} hoverPreviews />
    </BotLinks>;
  }
  const { container, rerender } = render(view(notice, bot, direct.id));
  fireEvent.click(screen.getByRole("button", { name: "查看 Bot 星🌙助理" }));
  for (const changed of [
    view(notice, { ...bot, id: "replacement" }, direct.id),
    view(notice, { ...bot, name: "更名" }, direct.id),
    view(notice, bot),
    view(notice, bot, "other"),
    view(notice, { ...bot, team_host_id: "other" }, direct.id),
    view(notice, { ...bot, team_host_id: "team" }, direct.id, "team"),
    view({ ...notice, direct_bot_parts: [{ start: 3, length: 4, bot_id: "" }] }, bot, direct.id),
    view({ ...notice, source_kind: "member", sender_id: direct.bot_id }, bot, direct.id),
  ]) {
    rerender(changed);
    expect(container.textContent).toBe(notice.content);
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.queryByRole("dialog")).toBeNull();
  }
  expect(contact).not.toHaveBeenCalled();
  expect(mention).not.toHaveBeenCalled();
  expect(profile).toHaveBeenCalledExactlyOnceWith(bot.id);
});
