import { createContext, useContext, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import type { BotConversation, Member } from "../../api/types";
import { Avatar, MemberName, Portrait, resolveAppearance, storedAppearance, useIdentity } from "../../Avatar";
import { t } from "../../i18n/chat";
import { MemberProfileTrigger } from "../members/MemberAvatar";
import { botNameMatcher, botTextParts, recipientNames } from "./mentions";
import type { ChatAuthor } from "./authorNames";
import { BotHoverCard, MemberHoverCard } from "./MessageHoverCards";
import "./bot-link.css";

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

const Directory = createContext<(ReturnType<typeof directory> & { onOpen: (id: string) => void }) | null>(null);
export const BotMatcher = createContext<ReturnType<typeof botNameMatcher>>(undefined);

export function BotLinks({ bots, members, onOpen, children }: {
  bots?: BotConversation[]; members?: Member[]; onOpen: (id: string) => void; children: ReactNode;
}) {
  const open = useRef(onOpen);
  useLayoutEffect(() => { open.current = onOpen; }, [onOpen]);
  const index = useMemo(() => ({
    ...directory(bots ?? [], members ?? []),
    onOpen: (id: string) => open.current(id),
  }), [bots, members]);
  const matchName = useMemo(() => botNameMatcher(index.byName.keys()), [index.names]);
  return <Directory value={index}><BotMatcher value={matchName}>{children}</BotMatcher></Directory>;
}

type LinkProps = { plain?: boolean; hoverCard?: boolean; children: ReactNode; author?: ChatAuthor };

function ChannelLink({ member, plain, hoverCard, children, author }: LinkProps & { member: Member }) {
  const index = useContext(Directory);
  const { suffix } = useIdentity(member.id);
  const [menuOpen, setMenuOpen] = useState(false);
  const label = author?.name ?? (member.name || t("成员")) + (suffix ? " " + suffix : "");
  const trigger = <MemberProfileTrigger member={member} author={author} label={t("查看成员 {0}", label)}
    onMenuOpenChange={hoverCard && !plain ? setMenuOpen : undefined}>
    {plain ? children : <span className="chat-bot-name">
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
  if (!bot || !index) return "channel_id" in entry
    ? <ChannelLink key={entry.id} member={entry} author={author} plain={plain} hoverCard={hoverCard}>{children}</ChannelLink> : <>{children}</>;
  const member = "channel_id" in entry ? index.recipients.get(entry.id) : undefined;
  const visible = typeof children === "string" ? children.replace(/^@/, "") : member?.recipient;
  const identity = member?.shared && member.name === bot.name && visible === member.recipient
    ? member.recipient : index.byName.get(bot.name) ? bot.name : bot.name + " " + entry.id;
  const label = author ? (member?.name === bot.name ? author.name : t("{0}（{1}）", author.name, bot.name)) :
    visible && visible !== bot.name && visible !== identity ? t("{0}（{1}）", visible, identity) : identity;
  const appearance = resolveAppearance(storedAppearance(bot.id, bot.avatar));
  const button = <button type="button" className={plain ? "chat-bot-link" : "chat-bot-link chat-bot-name"}
    aria-label={t("查看 Bot {0}", label)} aria-description={author?.description} onClick={() => index.onOpen(bot.id)}>
    {plain ? children : <>
      <Portrait appearance={appearance} size={24} seed={bot.id} />
      <strong data-member-tint={appearance.tint.id}>{children}</strong>
    </>}
  </button>;
  if (!hoverCard || plain) return button;
  const resolvedMember = "channel_id" in entry ? entry : index.memberByBot.get(bot.id);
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
