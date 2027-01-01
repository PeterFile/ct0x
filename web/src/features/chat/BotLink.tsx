import { createContext, useContext, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import type { BotConversation, Member } from "../../api/types";
import { Avatar, MemberName, Portrait, resolveAppearance, storedAppearance, useIdentity } from "../../Avatar";
import { t } from "../../i18n/chat";
import { MemberProfileTrigger } from "../members/MemberAvatar";
import { botNameMatcher, botTextParts, recipientNames } from "./mentions";
import type { ChatAuthor } from "./authorNames";
import { BotHoverCard, MemberHoverCard } from "./MessageHoverCards";
import "./bot-link.css";

const closeBubbleTints: Record<string, readonly string[]> = {
  blue: ["blue", "cyan", "violet", "black", "gray"],
  cyan: ["cyan", "blue", "green", "black", "gray"],
  violet: ["violet", "blue", "magenta", "black", "gray"],
  red: ["red", "magenta", "orange", "brown", "black", "gray"],
  magenta: ["magenta", "red", "violet", "black", "gray"],
  orange: ["orange", "red", "yellow", "brown", "black", "gray"],
  yellow: ["yellow", "orange", "brown", "green", "black", "gray"],
  green: ["green", "cyan", "yellow", "black", "gray"],
  brown: ["brown", "orange", "red", "yellow", "black", "gray"],
  gray: ["gray", "black", "blue"],
  black: ["black", "gray", "blue"],
};

export function isCloseBubbleTint(tint: string, bubbleTint = "blue") {
  return (closeBubbleTints[bubbleTint] ?? closeBubbleTints.blue).includes(tint);
}

function directory(bots: BotConversation[], members: Member[]) {
  const byID = new Map(bots.map(bot => [bot.id, bot]));
  const byMember = new Map(members.map(member => [member.id, member]));
  const byName = new Map<string, BotConversation | Member | undefined>();
  const activeByBot = new Map<string, Member | undefined>();
  const leftByBot = new Map<string, Member | undefined>();
  function add(name: string | undefined, entry: BotConversation | Member) {
    if (!name?.trim()) return;
    byName.set(name, byName.has(name) && byName.get(name) !== entry ? undefined : entry);
  }
  for (const bot of bots) add(bot.name, bot);
  for (const member of members) {
    add(member.name, (member.bot_id && byID.get(member.bot_id)) || member);
    if (!member.bot_id) continue;
    const bucket = member.status === "active" ? activeByBot : leftByBot;
    bucket.set(member.bot_id, bucket.has(member.bot_id) ? undefined : member);
  }
  const memberByBot = new Map<string, Member>();
  for (const bot of bots) {
    const matched = activeByBot.has(bot.id) ? activeByBot.get(bot.id) : leftByBot.get(bot.id);
    if (matched) memberByBot.set(bot.id, matched);
  }
  return { byID, byMember, byName, memberByBot, recipients: recipientNames(members), names: JSON.stringify([...byName.keys()]) };
}

type BotActions = {
  onOpen: (id: string) => void;
  onMessage?: (bot: BotConversation) => void;
  onMention?: (member: Member) => void;
};

type DirectoryValue = ReturnType<typeof directory> & BotActions & {
  boundChat?: string;
  teamHostID?: string;
  outgoingTint: string;
};

const Directory = createContext<DirectoryValue | null>(null);
export const BotMatcher = createContext<ReturnType<typeof botNameMatcher>>(undefined);

export function useBotDirectory() {
  return useContext(Directory);
}

export function BotLinks({ bots, members, teamHostID, boundChat, outgoingTint = "blue", children, ...actions }: BotActions & {
  boundChat?: string;
  teamHostID?: string;
  bots?: BotConversation[]; members?: Member[]; outgoingTint?: string; children: ReactNode;
}) {
  const latest = useRef(actions);
  useLayoutEffect(() => { latest.current = actions; });
  const canMessage = !teamHostID && !!actions.onMessage;
  const canMention = !teamHostID && !!actions.onMention;
  const index = useMemo<DirectoryValue>(() => {
    const entries = directory(bots ?? [], members ?? []);
    const local = boundChat && !teamHostID && !members?.length && bots && entries.byID.size === bots.length &&
      bots.every(bot => !bot.team_host_id);
    return {
      ...entries, teamHostID, outgoingTint, boundChat: local ? boundChat : undefined,
      onOpen: id => latest.current.onOpen(id),
      onMessage: canMessage ? bot => latest.current.onMessage?.(bot) : undefined,
      onMention: canMention ? member => latest.current.onMention?.(member) : undefined,
    };
  }, [bots, members, teamHostID, boundChat, outgoingTint, canMessage, canMention]);
  const matchName = useMemo(() => botNameMatcher(index.byName.keys()), [index.names]);
  return <Directory value={index}><BotMatcher value={matchName}>{children}</BotMatcher></Directory>;
}

export function DirectBotName({ chat, id, children }: { chat: string; id: string; children?: ReactNode }) {
  const index = useBotDirectory();
  const bot = index?.byID.get(id);
  if (!index || index.boundChat !== chat || !bot || bot.name !== children || index.byName.get(bot.name) !== bot) return <>{children}</>;
  return <BotLink botId={id}>{children}</BotLink>;
}

export function DirectNoticeNames({ botId, name, text, children }: {
  botId: string; name: string; text: string; children: ReactNode;
}) {
  const index = useContext(Directory);
  const matchName = useContext(BotMatcher);
  const bot = index?.byID.get(botId);
  const verified = bot?.name === name && index?.byName.get(name) === bot && matchName?.(text, 0) === name &&
    /^已(?:添加|创建|更新|暂停|恢复|取消|删除)(?:例行任务|定时任务|定时计划)[。！]?$/.test(text.slice(name.length));
  const match = useMemo(() => verified ? (value: string, offset: number) =>
    value === text && offset === 0 ? name : undefined : undefined, [verified, name, text]);
  return <BotMatcher value={match}>{children}</BotMatcher>;
}

type LinkProps = { plain?: boolean; hoverCard?: boolean; children: ReactNode; author?: ChatAuthor };

function ChannelLink({ member, plain, hoverCard, children, author, onMention }: LinkProps & {
  member: Member; onMention?: BotActions["onMention"];
}) {
  const index = useContext(Directory);
  const identity = useIdentity(member.id);
  const { suffix } = identity;
  const [menuOpen, setMenuOpen] = useState(false);
  const label = author?.name ?? (member.name || t("成员")) + (suffix ? " " + suffix : "");
  const fallback = isCloseBubbleTint(identity.tint.id, index?.outgoingTint) ? "true" : undefined;
  const displayName = index?.recipients.get(member.id)?.recipient ?? label;
  if (onMention && member.status === "active" && !member.task_id) {
    const trigger = <button type="button" className="chat-bot-link chat-bot-name"
      data-member-tint={identity.tint.id} data-outgoing-fallback={fallback}
      aria-label={t("提及 {0}", displayName)} onClick={() => onMention(member)}>
      <Avatar id={member.id} size={24} /><MemberName id={member.id} tinted>{children}</MemberName>
    </button>;
    return hoverCard ? <MemberHoverCard member={member} displayName={displayName} trigger={trigger} /> : trigger;
  }
  const trigger = <MemberProfileTrigger member={member} author={author} label={t("查看成员 {0}", label)}
    onMenuOpenChange={hoverCard && !plain ? setMenuOpen : undefined}>
    {plain ? children : <span className="chat-bot-name" data-member-tint={identity.tint.id} data-outgoing-fallback={fallback}>
      <Avatar id={member.id} size={24} /><MemberName id={member.id} tinted>{children}</MemberName>
    </span>}
  </MemberProfileTrigger>;
  if (!hoverCard || plain) return trigger;
  return <MemberHoverCard member={member} displayName={displayName} disabled={menuOpen}
    trigger={<span className="chat-bot-hover-trigger">{trigger}</span>} />;
}

type Target = { botId: string } | { member: Member | undefined } | { memberId: string } | { name: string };

export function BotLink({ plain, hoverCard, children, author, ...target }: LinkProps & Target) {
  const index = useContext(Directory);
  const entry = "botId" in target ? index?.byID.get(target.botId) : "name" in target ? index?.byName.get(target.name)
    : "member" in target ? target.member : index?.byMember.get(target.memberId);
  if (!entry) return <>{children}</>;
  const bot = "channel_id" in entry ? entry.bot_id && index?.byID.get(entry.bot_id) : entry;
  if (index?.teamHostID && (!bot || bot.team_host_id !== index.teamHostID ||
      "name" in target && target.name !== bot.name ||
      "channel_id" in entry && (index.byMember.get(entry.id) !== entry || entry.name !== bot.name))) return <>{children}</>;
  const inline = !plain && ("name" in target || "member" in target);
  const mention = inline ? index?.onMention : undefined;
  if (!bot || !index) return "channel_id" in entry
    ? <ChannelLink key={entry.id} member={entry} author={author} plain={plain} hoverCard={hoverCard} onMention={mention}>{children}</ChannelLink> : <>{children}</>;
  const member = "channel_id" in entry ? index.recipients.get(entry.id) : undefined;
  const visible = typeof children === "string" ? children.replace(/^@/, "") : member?.recipient;
  const identity = member?.shared && member.name === bot.name && visible === member.recipient
    ? member.recipient : index.byName.get(bot.name) ? bot.name : bot.name + " " + entry.id;
  const label = author ? (member?.name === bot.name ? author.name : t("{0}（{1}）", author.name, bot.name)) :
    visible && visible !== bot.name && visible !== identity ? t("{0}（{1}）", visible, identity) : identity;
  const appearance = resolveAppearance(storedAppearance(bot.id, bot.avatar));
  const fallback = isCloseBubbleTint(appearance.tint.id, index.outgoingTint) ? "true" : undefined;
  const resolvedMember = "channel_id" in entry ? entry : index.memberByBot.get(bot.id);
  const message = inline && index.onMessage;
  const unavailable = mention && (resolvedMember?.status !== "active" || resolvedMember.task_id)
    ? t("当前频道没有可明确提及的对应成员")
    : message && bot.primary_unavailable ? t("主会话暂不可用") : undefined;
  const button = <button type="button" className={plain ? "chat-bot-link" : "chat-bot-link chat-bot-name"}
    data-member-tint={plain ? undefined : appearance.tint.id}
    data-outgoing-fallback={plain ? undefined : fallback}
    aria-label={mention ? t("提及 {0}", label) : message ? t("与{0}私聊", label) : t("查看 Bot {0}", label)}
    aria-description={unavailable ?? author?.description} aria-disabled={unavailable ? true : undefined}
    onClick={() => {
      if (unavailable) return;
      if (mention && resolvedMember) mention(resolvedMember);
      else if (message) message(bot);
      else index.onOpen(bot.id);
    }}>
    {plain ? children : <>
      <Portrait appearance={appearance} size={24} seed={bot.id} />
      <strong data-member-tint={appearance.tint.id}>{children}</strong>
    </>}
  </button>;
  if (!hoverCard || plain || index.teamHostID) return button;
  if (resolvedMember) {
    const displayName = index.recipients.get(resolvedMember.id)?.recipient ?? resolvedMember.name ?? bot.name;
    return <MemberHoverCard member={resolvedMember} bot={bot} displayName={displayName} trigger={button} />;
  }
  return <BotHoverCard bot={bot} displayName={bot.name} trigger={button} />;
}

export function BotText({ text, hoverCard }: { text: string; hoverCard?: boolean }) {
  const matchName = useContext(BotMatcher);
  return matchName ? botTextParts(text, matchName).map((part, index) =>
    part.name ? <BotLink key={index} name={part.name} hoverCard={hoverCard}>{part.text}</BotLink> : part.text) : text;
}
