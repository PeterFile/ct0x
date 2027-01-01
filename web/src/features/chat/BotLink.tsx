import { createContext, useContext, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import type { BotConversation, Member } from "../../api/types";
import { Avatar, MemberName, Portrait, resolveAppearance, storedAppearance, useIdentity } from "../../Avatar";
import { t } from "../../i18n/chat";
import { MemberProfileTrigger } from "../members/MemberAvatar";
import { botNameMatcher, botTextParts, recipientNames } from "./mentions";
import type { ChatAuthor } from "./authorNames";
import { BotHoverCard, MemberHoverCard, type BotMessageHandler } from "./MessageHoverCards";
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

type DirectoryValue = ReturnType<typeof directory> & {
  teamHostID?: string;
  onOpen: (id: string) => void;
  onMessage?: BotMessageHandler;
  outgoingTint: string;
};

const Directory = createContext<DirectoryValue | null>(null);
export const BotMatcher = createContext<ReturnType<typeof botNameMatcher>>(undefined);

export function useBotDirectory() {
  return useContext(Directory);
}

export function BotLinks({ bots, members, teamHostID, outgoingTint = "blue", onOpen, onMessage, children }: {
  teamHostID?: string;
  bots?: BotConversation[]; members?: Member[]; outgoingTint?: string; onOpen: (id: string) => void;
  onMessage?: BotMessageHandler; children: ReactNode;
}) {
  const open = useRef(onOpen);
  const message = useRef(onMessage);
  useLayoutEffect(() => {
    open.current = onOpen;
    message.current = onMessage;
  }, [onOpen, onMessage]);
  const hasMessage = Boolean(onMessage);
  const index = useMemo<DirectoryValue>(() => ({
    ...directory(bots ?? [], members ?? []),
    teamHostID,
    outgoingTint,
    onOpen: (id: string) => open.current(id),
    onMessage: hasMessage ? (bot: BotConversation) => message.current?.(bot) : undefined,
  }), [bots, members, teamHostID, outgoingTint, hasMessage]);
  const matchName = useMemo(() => botNameMatcher(index.byName.keys()), [index.names]);
  return <Directory value={index}><BotMatcher value={matchName}>{children}</BotMatcher></Directory>;
}

type LinkProps = { plain?: boolean; hoverCard?: boolean; children: ReactNode; author?: ChatAuthor };

function ChannelLink({ member, plain, hoverCard, children, author }: LinkProps & { member: Member }) {
  const index = useContext(Directory);
  const identity = useIdentity(member.id);
  const { suffix } = identity;
  const [menuOpen, setMenuOpen] = useState(false);
  const label = author?.name ?? (member.name || t("成员")) + (suffix ? " " + suffix : "");
  const fallback = isCloseBubbleTint(identity.tint.id, index?.outgoingTint) ? "true" : undefined;
  const trigger = <MemberProfileTrigger member={member} author={author} label={t("查看成员 {0}", label)}
    onMenuOpenChange={hoverCard && !plain ? setMenuOpen : undefined}>
    {plain ? children : <span className="chat-bot-name" data-member-tint={identity.tint.id} data-outgoing-fallback={fallback}>
      <Avatar id={member.id} size={24} /><MemberName id={member.id} tinted>{children}</MemberName>
    </span>}
  </MemberProfileTrigger>;
  if (!hoverCard || plain) return trigger;
  const displayName = index?.recipients.get(member.id)?.recipient ?? label;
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
  if (!bot || !index) return "channel_id" in entry
    ? <ChannelLink key={entry.id} member={entry} author={author} plain={plain} hoverCard={hoverCard}>{children}</ChannelLink> : <>{children}</>;
  const member = "channel_id" in entry ? index.recipients.get(entry.id) : undefined;
  const visible = typeof children === "string" ? children.replace(/^@/, "") : member?.recipient;
  const identity = member?.shared && member.name === bot.name && visible === member.recipient
    ? member.recipient : index.byName.get(bot.name) ? bot.name : bot.name + " " + entry.id;
  const label = author ? (member?.name === bot.name ? author.name : t("{0}（{1}）", author.name, bot.name)) :
    visible && visible !== bot.name && visible !== identity ? t("{0}（{1}）", visible, identity) : identity;
  const appearance = resolveAppearance(storedAppearance(bot.id, bot.avatar));
  const fallback = isCloseBubbleTint(appearance.tint.id, index.outgoingTint) ? "true" : undefined;
  const button = <button type="button" className={plain ? "chat-bot-link" : "chat-bot-link chat-bot-name"}
    data-member-tint={plain ? undefined : appearance.tint.id}
    data-outgoing-fallback={plain ? undefined : fallback}
    aria-label={t("查看 Bot {0}", label)} aria-description={author?.description} onClick={() => index.onOpen(bot.id)}>
    {plain ? children : <>
      <Portrait appearance={appearance} size={24} seed={bot.id} />
      <strong data-member-tint={appearance.tint.id}>{children}</strong>
    </>}
  </button>;
  if (!hoverCard || plain || index.teamHostID) return button;
  const resolvedMember = "channel_id" in entry ? entry : index.memberByBot.get(bot.id);
  if (resolvedMember) {
    const displayName = index.recipients.get(resolvedMember.id)?.recipient ?? resolvedMember.name ?? bot.name;
    return <MemberHoverCard member={resolvedMember} bot={bot} displayName={displayName} onMessage={index.onMessage} trigger={button} />;
  }
  return <BotHoverCard bot={bot} displayName={bot.name} onMessage={index.onMessage} trigger={button} />;
}

export function BotText({ text, hoverCard }: { text: string; hoverCard?: boolean }) {
  const matchName = useContext(BotMatcher);
  return matchName ? botTextParts(text, matchName).map((part, index) =>
    part.name ? <BotLink key={index} name={part.name} hoverCard={hoverCard}>{part.text}</BotLink> : part.text) : text;
}
