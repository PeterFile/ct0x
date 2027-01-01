import { createContext, useContext, useLayoutEffect, useMemo, useRef, type ReactNode } from "react";
import type { BotConversation, Member } from "../../api/types";
import { Avatar, MemberName, Portrait, resolveAppearance, storedAppearance, useIdentity } from "../../Avatar";
import { t } from "../../i18n/chat";
import { MemberProfileTrigger } from "../members/MemberAvatar";
import { botNameMatcher, botTextParts, recipientNames } from "./mentions";
import type { ChatAuthor } from "./authorNames";
import "./bot-link.css";

function directory(bots: BotConversation[], members: Member[]) {
  const byID = new Map(bots.map(bot => [bot.id, bot]));
  const byMember = new Map(members.map(member => [member.id, member]));
  const byName = new Map<string, BotConversation | Member | undefined>();
  function add(name: string | undefined, entry: BotConversation | Member) {
    if (!name?.trim()) return;
    byName.set(name, byName.has(name) && byName.get(name) !== entry ? undefined : entry);
  }
  for (const bot of bots) add(bot.name, bot);
  for (const member of members) {
    add(member.name, (member.bot_id && byID.get(member.bot_id)) || member);
  }
  return { byID, byMember, byName, recipients: recipientNames(members), names: JSON.stringify([...byName.keys()]) };
}

const Directory = createContext<(ReturnType<typeof directory> & { teamHostID?: string; onOpen: (id: string) => void }) | null>(null);
export const BotMatcher = createContext<ReturnType<typeof botNameMatcher>>(undefined);

export function useTeamBotLinks() {
  return !!useContext(Directory)?.teamHostID;
}

export function BotLinks({ bots, members, onOpen, children, teamHostID }: {
  teamHostID?: string;
  bots?: BotConversation[]; members?: Member[]; onOpen: (id: string) => void; children: ReactNode;
}) {
  const open = useRef(onOpen);
  useLayoutEffect(() => { open.current = onOpen; }, [onOpen]);
  const index = useMemo(() => ({
    ...directory(bots ?? [], members ?? []), teamHostID,
    onOpen: (id: string) => open.current(id),
  }), [bots, members, teamHostID]);
  const matchName = useMemo(() => botNameMatcher(index.byName.keys()), [index.names]);
  return <Directory value={index}><BotMatcher value={matchName}>{children}</BotMatcher></Directory>;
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

type LinkProps = { plain?: boolean; children: ReactNode; author?: ChatAuthor };

function ChannelLink({ member, plain, children, author }: LinkProps & { member: Member }) {
  const { suffix } = useIdentity(member.id);
  const label = author?.name ?? (member.name || t("成员")) + (suffix ? " " + suffix : "");
  return <MemberProfileTrigger member={member} author={author} label={t("查看成员 {0}", label)}>
    {plain ? children : <span className="chat-bot-name">
      <Avatar id={member.id} size={24} /><MemberName id={member.id} tinted>{children}</MemberName>
    </span>}
  </MemberProfileTrigger>;
}

type Target = { botId: string } | { member: Member | undefined } | { memberId: string } | { name: string };

export function BotLink({ plain, children, author, ...target }: LinkProps & Target) {
  const index = useContext(Directory);
  const entry = "botId" in target ? index?.byID.get(target.botId) : "name" in target ? index?.byName.get(target.name)
    : "member" in target ? target.member : index?.byMember.get(target.memberId);
  if (!entry) return <>{children}</>;
  const bot = "channel_id" in entry ? entry.bot_id && index?.byID.get(entry.bot_id) : entry;
  if (index?.teamHostID && (!bot || bot.team_host_id !== index.teamHostID ||
      "name" in target && target.name !== bot.name ||
      "channel_id" in entry && (index.byMember.get(entry.id) !== entry || entry.name !== bot.name))) return <>{children}</>;
  if (!bot || !index) return "channel_id" in entry
    ? <ChannelLink key={entry.id} member={entry} author={author} plain={plain}>{children}</ChannelLink> : <>{children}</>;
  const member = "channel_id" in entry ? index.recipients.get(entry.id) : undefined;
  const visible = typeof children === "string" ? children.replace(/^@/, "") : member?.recipient;
  const identity = member?.shared && member.name === bot.name && visible === member.recipient
    ? member.recipient : index.byName.get(bot.name) ? bot.name : bot.name + " " + entry.id;
  const label = author ? (member?.name === bot.name ? author.name : t("{0}（{1}）", author.name, bot.name)) :
    visible && visible !== bot.name && visible !== identity ? t("{0}（{1}）", visible, identity) : identity;
  const appearance = resolveAppearance(storedAppearance(bot.id, bot.avatar));
  return <button type="button" className={plain ? "chat-bot-link" : "chat-bot-link chat-bot-name"}
    aria-label={t("查看 Bot {0}", label)} aria-description={author?.description} onClick={() => index.onOpen(bot.id)}>
    {plain ? children : <>
      <Portrait appearance={appearance} size={24} seed={bot.id} />
      <strong data-member-tint={appearance.tint.id}>{children}</strong>
    </>}
  </button>;
}

export function BotText({ text }: { text: string }) {
  const matchName = useContext(BotMatcher);
  return matchName ? botTextParts(text, matchName).map((part, index) =>
    part.name ? <BotLink key={index} name={part.name}>{part.text}</BotLink> : part.text) : text;
}
