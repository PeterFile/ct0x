import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { afterEach, expect, it, vi } from "vitest";
import type { BotConversation, Member } from "../../api/types";
import { HoverCardGroup } from "../../ui/HoverCard";
import { MemberActivity } from "../members/MemberActivity";
import { BotLinks } from "./BotLink";
import { recipientNames } from "./mentions";
import { MessageContent } from "./MessageContent";
import { StreamingMessage } from "./StreamingMessage";

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

const bot: BotConversation = { id: "b1", name: "小圆", avatar: { shape: "star", tint: "blue" } };
const member: Member = { id: "m1", bot_id: bot.id, name: bot.name, project_id: "p", channel_id: "c",
  status: "active", lifecycle: "permanent", join_kind: "manual", created_at: "2026-12-29T00:00:00Z" };

it("中英文正文、流式回复和强调文本中的名字都打开对应 Bot，较长的名称优先", () => {
  const onOpen = vi.fn();
  const bots = [bot, { ...bot, id: "b2", name: "小圆组" }, { ...bot, id: "b3", name: "Talos" }];
  const { container } = render(<BotLinks bots={bots} onOpen={onOpen}>
    <MessageContent path="/chat" content="小圆组找到了**小圆**和 @Talos。" />
    <StreamingMessage path="/chat" content="请小圆确认，Talos稍后答复。" active />
  </BotLinks>);
  const links = screen.getAllByRole("button", { name: /^查看 Bot / });
  expect(links.map(item => item.textContent)).toEqual(["小圆组", "小圆", "@Talos", "小圆", "Talos"]);
  for (const link of links) {
    expect(link.querySelector("svg")).toHaveAttribute("data-shape", "star");
    fireEvent.click(link);
  }
  expect(onOpen.mock.calls).toEqual([["b2"], ["b1"], ["b3"], ["b1"], ["b3"]]);
  expect(container.textContent).toBe("小圆组找到了小圆和 @Talos。请小圆确认，Talos稍后答复。");
});

it("文件路径、链接、代码、邮件地址、较长的英文单词和冻结的分支内容不改写", () => {
  const bots = [bot, { ...bot, id: "b2", name: "Talos" }];
  const content = [
    "小圆.md /workspace/小圆.txt /小圆/任务 C:\\小圆\\output Talos.js fooTalos TalosBot Talos_1 x@Talos.io",
    "[小圆](https://example.org/Talos) `小圆`",
    "```js\nconst Talos = '小圆'\n```",
  ].join("\n\n");
  render(<BotLinks bots={bots} onOpen={vi.fn()}>
    <MessageContent path="/chat" content={content} />
    <MessageContent path="/branch" content="小圆与 Talos" staticLinks />
  </BotLinks>);
  expect(screen.queryByRole("button", { name: /^查看 Bot / })).toBeNull();
  expect(screen.getByRole("link", { name: "小圆" })).toHaveAttribute("href", "https://example.org/Talos");
});

it("收件人出现在路径和链接里时保留原文，只链接正文中的独立提及", () => {
  const content = [
    "/workspace/@小圆.txt [@小圆](https://example.org) git://host/@小圆?query=小圆",
    "/workspace/归档(@小圆).md 请看git://host/old/(@小圆)/ref git://host/find?names=小云,小圆 git://host/find?names=小云;owner=小圆",
    "file:///Users/trial/归档(小圆).md file:///Users/trial/doc[小圆].md 和 @小圆",
  ].join(" ");
  const { container } = render(<BotLinks bots={[bot]} members={[member]} onOpen={vi.fn()}>
    <MessageContent path="/chat" content={content} recipients={[member.id]} names={recipientNames([member])}
      members={new Map([[member.id, member]])} />
  </BotLinks>);
  const link = screen.getByRole("button", { name: "查看 Bot 小圆" });
  expect(link.closest("mark")).not.toBeNull();
  expect(container.querySelector("p")?.lastElementChild).toBe(link.closest("mark"));
  expect(screen.getByRole("link", { name: "@小圆" }).querySelector("button")).toBeNull();
});

it("同名正文不推测身份，已指定的成员使用绑定 ID，收件人信息保持原样", () => {
  const onOpen = vi.fn();
  const bots = [bot, { ...bot, id: "b2" }, { ...bot, id: "b3", name: "小" }];
  const members = [member, { ...member, id: "m2", bot_id: "b2", role: "整理" }];
  const { container } = render(<BotLinks bots={bots} members={members} onOpen={onOpen}>
    <MessageContent path="/chat" content="请小圆核对" recipients={["m2"]} names={recipientNames(members)}
      members={new Map(members.map(item => [item.id, item]))} />
  </BotLinks>);
  const link = screen.getByRole("button", { name: "查看 Bot 小圆 整理" });
  expect(link).toHaveTextContent("@小圆 整理");
  expect(container.querySelector("p")?.querySelector("button")).toBeNull();
  fireEvent.click(link);
  expect(onOpen).toHaveBeenCalledExactlyOnceWith("b2");
});

it("明确的频道提及保留原成员和任务预览，不嵌套其他按钮", () => {
  const onOpen = vi.fn();
  const { container } = render(<BotLinks bots={[bot]} members={[member]} onOpen={onOpen}>
    <MessageContent path="/chat" content="请 @小圆 检查 #小圆" recipients={["m1"]} names={recipientNames([member])}
      references={[{ kind: "task", task_id: "t", title: "小圆" }]}
      members={new Map([[member.id, member]])} hoverPreviews />
  </BotLinks>);
  const mark = container.querySelector<HTMLElement>("mark")!;
  fireEvent.click(within(mark).getByRole("button", { name: "查看 Bot 小圆" }));
  expect(onOpen).toHaveBeenCalledExactlyOnceWith("b1");
  expect(container.querySelector(".message-task-ref")).toHaveTextContent("#小圆");
  expect(container.querySelector("button button, .message-task-ref button")).toBeNull();
});

it("超长和含有符号的名字不改变其它匹配，花名册刷新后点击新身份", () => {
  const open = vi.fn();
  const name = "A+B(1)";
  const other = { ...bot, id: "other", name: "图".repeat(65536) };
  const view = (id: string) => <BotLinks bots={[{ ...bot, id, name }, other]} onOpen={open}>
    <MessageContent path="/chat" content="由 A+B(1) 和 AB1 对照。" />
  </BotLinks>;
  const { rerender } = render(view("former"));
  const link = screen.getByRole("button", { name: "查看 Bot " + name });
  link.focus();
  rerender(view("current"));
  expect(link).toHaveFocus();
  fireEvent.click(link);
  expect(open).toHaveBeenCalledExactlyOnceWith("current");
});

it("同一角色在频道和工作区的名称均可定位，退出后保留历史资料", () => {
  const open = vi.fn();
  const local = { ...member, name: "审稿人" };
  const guest = { ...member, id: "guest", bot_id: undefined, name: "校对", status: "left" as const };
  render(<BotLinks bots={[bot]} members={[local, guest]} onOpen={open}>
    <MessageContent path="/chat" content="请小圆以审稿人身份向校对确认。" />
  </BotLinks>);
  expect(screen.getByRole("button", { name: "查看 Bot 小圆" })).toHaveTextContent("小圆");
  const alias = screen.getByRole("button", { name: "查看 Bot 审稿人（小圆）" });
  expect(alias).toHaveTextContent("审稿人");
  fireEvent.click(alias);
  expect(open).toHaveBeenCalledExactlyOnceWith(bot.id);
  fireEvent.click(screen.getByRole("button", { name: "查看成员 校对" }));
  expect(screen.getByRole("menu", { name: "校对" })).toHaveTextContent("已退出");
});

it.each([
  ["请核对", true],
  ["请 @小圆 核对", true],
  ["请小圆核对", false],
] as const)("名册刷新后保留资料卡和原入口的焦点 %s", (content, directed) => {
  const view = (role: string, id = member.id) => {
    const current = { ...member, id, bot_id: undefined, role };
    return <BotLinks members={[current]} onOpen={vi.fn()}>
      <MessageContent path="/chat" content={content} recipients={directed ? [id] : undefined}
        names={recipientNames([current])} members={new Map([[id, current]])} hoverPreviews />
    </BotLinks>;
  };
  const { rerender } = render(view("初审"));
  const trigger = screen.getByRole("button", { name: "查看成员 小圆" });
  fireEvent.click(trigger);
  expect(screen.getByRole("menu", { name: "小圆 初审" })).toBeVisible();
  rerender(view("复审"));
  fireEvent.keyDown(screen.getByRole("menu", { name: "小圆 复审" }), { key: "Escape" });
  expect(trigger).toHaveFocus();
  rerender(view("复审"));
  expect(trigger).toHaveFocus();
  fireEvent.click(trigger);
  expect(screen.getByRole("menu", { name: "小圆 复审" })).toBeVisible();
  rerender(view("接任", "replacement"));
  expect(screen.queryByRole("menu")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "查看成员 小圆" }));
  expect(screen.getByRole("menu", { name: "小圆 接任" })).toBeVisible();
});

it.each([
  ["小圆", "小云", 0],
  ["小云", "小圆", 240],
] as const)("从 %s 快速划过 %s 时仍需停留才展示预览", (from, to, gap) => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
  render(
    <HoverCardGroup>
      <BotLinks bots={[bot, { ...bot, id: "b2", name: "小云" }]} members={[member]} onOpen={vi.fn()}>
        <MessageContent path="/chat" content="小圆和小云" hoverPreviews />
      </BotLinks>
    </HoverCardGroup>,
  );
  const first = screen.getByRole("button", { name: "查看 Bot " + from });
  const next = screen.getByRole("button", { name: "查看 Bot " + to });
  const mouse = { pointerType: "mouse" };
  fireEvent.pointerEnter(first, mouse);
  act(() => vi.advanceTimersByTime(350));
  expect(screen.getByRole("dialog", { name: "成员预览 " + from })).toBeInTheDocument();
  fireEvent.pointerLeave(first, mouse);
  act(() => vi.advanceTimersByTime(gap));
  fireEvent.pointerEnter(next, mouse);
  act(() => vi.advanceTimersByTime(90));
  expect(screen.queryByRole("dialog", { name: "成员预览 " + to })).toBeNull();
  fireEvent.pointerLeave(next, mouse);
  act(() => vi.advanceTimersByTime(350));
  expect(screen.queryByRole("dialog")).toBeNull();
  fireEvent.pointerEnter(next, mouse);
  act(() => vi.advanceTimersByTime(350));
  expect(screen.getByRole("dialog", { name: "成员预览 " + to })).toBeInTheDocument();
});

it("消息中的 Bot 采用整体圆角背景高亮而非下划线，悬停按 Hover Intent 延迟展示成员信息卡并保留离场缓冲", () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
  const css = readFileSync(resolve(import.meta.dirname, "bot-link.css"), "utf8");
  const chatCss = readFileSync(resolve(import.meta.dirname, "chat.css"), "utf8");
  const cardCss = readFileSync(resolve(import.meta.dirname, "message-hover-cards.css"), "utf8");
  expect(css).not.toContain(".chat-bot-link:is(:hover, :focus-visible) strong");
  expect(css).toContain(".chat-bot-link.chat-bot-name:is(:hover, [data-hover-open=\"true\"])");
  expect(css).toContain("margin: -.06em .16em;");
  expect(css).toContain("padding: .06em .32em .06em .26em;");
  expect(css).toContain("border-radius: var(--radius-sm);");
  expect(css).toContain("background-color: var(--member-tint-hover, var(--color-hover-strong));");
  expect(css).toContain("background-color: var(--color-outgoing-bot-hover);");
  expect(css).toContain(".member-name-trigger:has(> .chat-bot-name):is(:hover, :focus-visible) strong");
  expect(css).toContain("text-decoration: none;");
  expect(chatCss).toContain('.message:has([data-hover-open="true"]) .message-actions:not(:has([role=status], [role=alert]))');
  expect(cardCss).toMatch(/\.msg-hover-member\s*\{\s*border: 0;/);

  const open = vi.fn();
  const message = vi.fn();
  const detailedBot: BotConversation = {
    ...bot,
    id: "b-cloud",
    name: "小云",
    role: "负责架构评审",
    provider_id: "codex",
    model: "gpt-5",
    primary: true,
    avatar: { shape: "cloud", tint: "red" },
  };
  const channelBot: BotConversation = {
    ...bot,
    id: "b-star",
    name: "小圆",
    role: "默认说明",
    avatar: { shape: "star", tint: "blue" },
  };
  const unavailableBot: BotConversation = {
    ...bot,
    id: "b-archived",
    name: "归档助手",
    primary_unavailable: true,
    avatar: { shape: "capsule", tint: "cyan" },
  };
  const channelMember: Member = {
    ...member,
    id: "m-star",
    bot_id: channelBot.id,
    name: channelBot.name,
    role: "频道前端",
    provider_id: "claude",
    model: "sonnet",
  };
  const guestMember: Member = {
    ...member,
    id: "m-guest",
    bot_id: undefined,
    name: "校对",
    role: "文案复核",
    provider_id: "pi",
  };

  render(
    <MemberActivity runs={new Map()} fresh offline={false} decisions={[]}>
      <HoverCardGroup>
        <BotLinks bots={[detailedBot, channelBot, unavailableBot]} members={[channelMember, guestMember]} outgoingTint="blue" onOpen={open} onMessage={message}>
          <MessageContent path="/chat" content="现有 小云、小圆、归档助手 和 校对 参与核对。" hoverPreviews />
          <StreamingMessage path="/chat" content="流式中的 小云 不弹出。" active />
        </BotLinks>
      </HoverCardGroup>
    </MemberActivity>,
  );

  const cloudButtons = screen.getAllByRole("button", { name: "与小云私聊" });
  const persistedCloud = cloudButtons[0];
  const streamingCloud = cloudButtons[1];
  expect(streamingCloud.closest(".ui-hover-card-root")).toBeNull();
  expect(persistedCloud).toHaveAttribute("data-member-tint", "red");
  expect(persistedCloud).not.toHaveAttribute("data-outgoing-fallback");

  const starButton = screen.getByRole("button", { name: "与小圆私聊" });
  expect(starButton).toHaveAttribute("data-member-tint", "blue");
  expect(starButton).toHaveAttribute("data-outgoing-fallback", "true");

  fireEvent.pointerEnter(persistedCloud, { pointerType: "mouse", buttons: 0, clientX: 10, clientY: 10 });
  act(() => vi.advanceTimersByTime(150));
  fireEvent.pointerLeave(persistedCloud, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(400));
  expect(screen.queryByRole("dialog")).toBeNull();

  fireEvent.pointerEnter(persistedCloud, { pointerType: "mouse", buttons: 0, clientX: 10, clientY: 10 });
  act(() => vi.advanceTimersByTime(349));
  expect(screen.queryByRole("dialog")).toBeNull();
  act(() => vi.advanceTimersByTime(1));
  const cloudCard = screen.getByRole("dialog", { name: "成员预览 小云" });
  expect(persistedCloud).toHaveAttribute("data-hover-open", "true");
  expect(within(cloudCard).queryByRole("button")).toBeNull();
  expect(cloudCard.querySelector("svg.avatar-art")).toHaveAttribute("width", "42");
  expect(cloudCard).toHaveTextContent("主 Bot");
  expect(cloudCard).toHaveTextContent("负责架构评审");
  expect(cloudCard).toHaveTextContent("codex");
  expect(cloudCard).toHaveTextContent("gpt-5");

  fireEvent.pointerLeave(persistedCloud, { pointerType: "mouse", relatedTarget: cloudCard });
  fireEvent.pointerEnter(cloudCard, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(400));
  expect(screen.getByRole("dialog", { name: "成员预览 小云" })).toBeInTheDocument();
  expect(persistedCloud).toHaveAttribute("data-hover-open", "true");

  fireEvent.pointerLeave(cloudCard, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(219));
  expect(screen.getByRole("dialog", { name: "成员预览 小云" })).toBeInTheDocument();
  fireEvent.pointerEnter(cloudCard, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(400));
  expect(screen.getByRole("dialog", { name: "成员预览 小云" })).toBeInTheDocument();

  fireEvent.click(persistedCloud);
  expect(message).toHaveBeenCalledWith(detailedBot);
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(persistedCloud).not.toHaveAttribute("data-hover-open");

  act(() => vi.advanceTimersByTime(400));
  fireEvent.pointerEnter(starButton, { pointerType: "mouse", buttons: 0 });
  act(() => vi.advanceTimersByTime(350));
  const starCard = screen.getByRole("dialog", { name: "成员预览 小圆" });
  expect(within(starCard).queryByRole("button")).toBeNull();
  expect(starCard.querySelector("svg.avatar-art")).toHaveAttribute("width", "42");
  expect(starCard).toHaveTextContent("空闲");
  expect(starCard).toHaveTextContent("频道前端");
  expect(starCard).toHaveTextContent("claude");
  expect(starCard).toHaveTextContent("sonnet");
  fireEvent.click(starButton);
  expect(message).toHaveBeenLastCalledWith(channelBot);
  expect(open).not.toHaveBeenCalled();
  expect(screen.queryByRole("dialog")).toBeNull();

  act(() => vi.advanceTimersByTime(400));
  const unavailableButton = screen.getByRole("button", { name: "与归档助手私聊" });
  fireEvent.pointerEnter(unavailableButton, { pointerType: "mouse", buttons: 0 });
  act(() => vi.advanceTimersByTime(350));
  const unavailableCard = screen.getByRole("dialog", { name: "成员预览 归档助手" });
  expect(within(unavailableCard).queryByRole("button")).toBeNull();
  expect(unavailableButton).toHaveAttribute("aria-disabled", "true");
  fireEvent.pointerLeave(unavailableButton, { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(220));
  expect(screen.queryByRole("dialog")).toBeNull();

  act(() => vi.advanceTimersByTime(400));
  fireEvent.click(unavailableButton);
  expect(message).toHaveBeenCalledTimes(2);
  const guestButton = screen.getByRole("button", { name: "查看成员 校对" });
  const guestTrigger = guestButton.closest(".chat-bot-hover-trigger") as HTMLElement;
  fireEvent.pointerEnter(guestTrigger, { pointerType: "mouse", buttons: 0 });
  act(() => vi.advanceTimersByTime(350));
  const guestCard = screen.getByRole("dialog", { name: "成员预览 校对" });
  expect(guestCard).toHaveTextContent("文案复核");
  expect(within(guestCard).queryByRole("button")).toBeNull();
  expect(guestTrigger).toHaveAttribute("data-hover-open", "true");
  fireEvent.click(guestButton);
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.getByRole("menu", { name: "校对 文案复核" })).toBeVisible();
  fireEvent.keyDown(screen.getByRole("menu", { name: "校对 文案复核" }), { key: "Escape" });
  expect(guestButton).toHaveFocus();
  expect(screen.queryByRole("dialog")).toBeNull();
});

it("频道中无法唯一匹配在场成员的 Bot 不误提及或跳到编辑页", () => {
  const onMention = vi.fn();
  const onOpen = vi.fn();
  const view = (members: Member[]) => <BotLinks bots={[bot]} members={members} onOpen={onOpen} onMention={onMention}>
    <MessageContent path="/chat" content="请小圆核对。" hoverPreviews />
  </BotLinks>;
  const { rerender } = render(view([]));
  for (const members of [[], [{ ...member, status: "left" as const }], [member, { ...member, id: "other" }]]) {
    rerender(view(members));
    const link = screen.getByRole("button", { name: "提及 小圆" });
    expect(link).toHaveAttribute("aria-disabled", "true");
    fireEvent.click(link);
  }
  expect(onMention).not.toHaveBeenCalled();
  expect(onOpen).not.toHaveBeenCalled();
});

it("团队静态正文只启用同主机 Bot，保留普通链接与代码限制，本机静态正文不变", () => {
  const onOpen = vi.fn();
  const peer = { ...bot, team_host_id: "team-a" };
  const view = (teamHostID?: string) => <BotLinks teamHostID={teamHostID} bots={[peer]} members={[member]} onOpen={onOpen}>
    <MessageContent staticLinks path="/chat" content="请 @小圆 看小圆，`小圆` [小圆](https://example.org)"
      recipients={["m1"]} names={recipientNames([member])} members={new Map([[member.id, member]])} hoverPreviews />
  </BotLinks>;
  const { container, rerender } = render(view());
  expect(container.querySelector("button, a")).toBeNull();
  rerender(view("team-a"));
  const links = screen.getAllByRole("button", { name: "查看 Bot 小圆" });
  expect(links.map(item => item.textContent)).toEqual(["@小圆", "小圆"]);
  fireEvent.click(links[0]);
  expect(onOpen).toHaveBeenCalledExactlyOnceWith("b1");
  expect(container.querySelector("button button, a, code button")).toBeNull();
  rerender(view("team-b"));
  expect(container.querySelector("button, a")).toBeNull();
  expect(container).toHaveTextContent("请 @小圆 看小圆，小圆 小圆");
});

it("团队目录重名、缺失或未匹配成员时不降级到本机成员资料", () => {
  const peer = { ...bot, team_host_id: "team-a" };
  const missing = { ...member, bot_id: "missing", name: "已移除" };
  const { container } = render(<BotLinks teamHostID="team-a" bots={[peer, { ...peer, id: "duplicate" }]} members={[missing]} onOpen={vi.fn()}>
    <MessageContent staticLinks path="/chat" content="小圆 请 @已移除 核对" recipients={[missing.id]}
      names={recipientNames([missing])} members={new Map([[missing.id, missing]])} />
  </BotLinks>);
  expect(container).toHaveTextContent("小圆 请 @已移除 核对");
  expect(container.querySelector("button, a")).toBeNull();
});

it("切换到团队正文时关闭本机预览，同主机只打开公开资料，跨主机不保留私聊入口", () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
  const onOpen = vi.fn();
  const onMessage = vi.fn();
  const peer = { ...bot, team_host_id: "team-a" };
  const view = (teamHostID?: string) => <BotLinks teamHostID={teamHostID} bots={[teamHostID ? peer : bot]}
    members={[member]} onOpen={onOpen} onMessage={onMessage}>
    <MessageContent path="/chat" content="请 @小圆 找小圆" staticLinks={!!teamHostID} hoverPreviews
      recipients={[member.id]} names={recipientNames([member])} members={new Map([[member.id, member]])} />
  </BotLinks>;
  const { rerender } = render(view());
  const links = () => screen.getAllByRole("button", { name: "查看 Bot 小圆" });
  fireEvent.pointerEnter(screen.getAllByRole("button", { name: "与小圆私聊" })[0], { pointerType: "mouse" });
  act(() => vi.advanceTimersByTime(350));
  const preview = screen.getByRole("dialog", { name: "成员预览 小圆" });
  expect(within(preview).queryByRole("button")).toBeNull();

  rerender(view("team-a"));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(links()).toHaveLength(2);
  for (const link of links()) {
    fireEvent.pointerEnter(link, { pointerType: "mouse" });
    act(() => vi.advanceTimersByTime(500));
    expect(screen.queryByRole("dialog")).toBeNull();
    fireEvent.click(link);
  }
  expect(onOpen.mock.calls).toEqual([[bot.id], [bot.id]]);
  rerender(view("team-b"));
  expect(screen.queryByRole("button")).toBeNull();
  expect(onMessage).not.toHaveBeenCalled();
});
