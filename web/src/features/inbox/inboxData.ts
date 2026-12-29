import { t } from "../../i18n/schedules";
import { channelPath, streamKey } from "../../api/client";
import { inQuestionChat } from "../../api/answers";
import { directChatsPath, directPath } from "../../api/directChats";
import type { Decision, DecisionQuestion, DirectChat, InboxChannel, Message, Scope } from "../../api/types";

export function inlineDecisionKind({ kind, question, owner_member_id }: Decision) {
  if (kind !== "decision") return;
  if (question.permission || question.action === "native_reply" || (!question.action && question.items?.length)) return "question";
  if (!question.action && owner_member_id) return "decision";
}

export function questionTitle(question: DecisionQuestion, index = 0) {
  const items = question.items;
  const generic = question.text === "请确认以下问题" || question.text === "请回答以下问题";
  if (question.action !== "native_reply" || question.permission || !generic || !items?.[index] || items.length < 2) return question.text;
  return items[index].text;
}

export function questionSummary(question: DecisionQuestion) {
  const title = questionTitle(question);
  return !question.permission && question.items && question.items.length > 1 ? t("{0} 共 {1} 题", title, question.items.length) : title;
}

export function matchesQuestionMessage(message: Message, decision: Decision, retiredChatId?: string) {
  if (decision.relay !== "direct_chat") return !message.direct_chat_id;
  const projectId = retiredChatId === decision.direct_chat_id && decision.status !== "open" ? "" : message.project_id;
  return message.direct_chat_id === decision.direct_chat_id && projectId === decision.project_id &&
    message.source_kind === "member" && message.sender_id === decision.bot_id && message.id === decision.source_message_id;
}

export function questionPreview(message: Message, decision?: Decision) {
  if (!decision || decision.status !== "open" || inlineDecisionKind(decision) !== "question" ||
    decision.question.permission || message.source_kind !== "member" || !message.id || !message.sender_id ||
    !matchesQuestionMessage(message, decision) || decision.source_message_id !== message.id ||
    (decision.relay !== "direct_chat" && decision.author_member_id !== message.sender_id) ||
    decision.project_id !== message.project_id || decision.channel_id !== message.channel_id ||
    decision.subarea_id !== message.subarea_id || decision.task_id !== message.task_id ||
    decision.expires_at && !(Date.parse(decision.expires_at) > Date.now())) return;
  const { text, items } = decision.question;
  if (!items?.length || !text.trim()) return;
  let source = text;
  for (const item of items) {
    if (!item.options?.length || !item.text.trim()) return;
    if (items.length > 1 || item.text !== text) source += "\n\n" + item.text;
    if (item.kind === "multiple") source += "（可多选）";
    for (const option of item.options) {
      source += "\n- " + option.label;
      if (option.impact) source += "，" + option.impact;
      if (option.recommended_reason) source += "（推荐，" + option.recommended_reason + "）";
    }
  }
  if (source !== message.content) return;
  return questionSummary(decision.question);
}

export function inboxReadBody(channels: InboxChannel[]) {
  return { channels: channels.map(({ project_id, channel_id, subarea_id, through_message_id }) => ({ project_id, channel_id, subarea_id, through_message_id })) };
}

export function summarizeInbox(channels: InboxChannel[] = [], chats: DirectChat[] = []) {
  const projects = new Map<string, number>();
  const channelUnread = new Map<string, number>();
  const byPath = new Map<string, InboxChannel>();
  const direct = chats.filter(chat => chat.unread > 0);
  let unread = direct.reduce((total, chat) => total + chat.unread, 0);
  let mentions = 0;
  for (const channel of channels) {
    projects.set(channel.project_id, (projects.get(channel.project_id) ?? 0) + channel.unread);
    const path = channelPath(channel);
    channelUnread.set(path, (channelUnread.get(path) ?? 0) + channel.unread);
    byPath.set(streamKey(path, channel.subarea_id), channel);
    unread += channel.unread;
    mentions += channel.mentions;
  }
  const directById = new Map(chats.map(chat => [chat.id, chat]));
  return { channels, direct, directById, channelUnread, byPath, projects, unread, mentions };
}

export type InboxSummary = ReturnType<typeof summarizeInbox>;
export type InboxTab = "unread" | "mentions" | "pending" | "answered";

type Location = Scope & { subarea_id?: string; subarea_name?: string; project_name?: string; channel_name?: string };
export type InboxRow = { origin: Location; direct?: DirectChat; count: number; waiting: number; decisions: Decision[] };
type Section = { name: string; count: number; waiting: number; rows: Map<string, InboxRow> };

export function groupInbox(tab: InboxTab, summary: InboxSummary, decisions: Decision[], waiting: ReadonlySet<string>) {
  const sections = new Map<string, Section>();
  function add(origin: Location, count: number, decision?: Decision) {
    const direct = decision?.relay === "direct_chat" ? summary.directById.get(decision.direct_chat_id) : undefined;
    if (decision?.relay === "direct_chat" && (!inQuestionChat(decision, direct) || decision.status !== (tab === "answered" ? "answered" : "open"))) return;
    const id = direct ? directChatsPath : origin.project_id;
    const path = direct ? directPath(direct.id) : streamKey(channelPath(origin), decision ? undefined : origin.subarea_id);
    const group = sections.get(id) ?? { name: direct ? t("私聊") : origin.project_name || t("未命名项目"), count: 0, waiting: 0, rows: new Map<string, InboxRow>() };
    const row: InboxRow = group.rows.get(path) ?? { origin, direct, count: 0, waiting: 0, decisions: [] };
    if (decision) row.decisions.push(decision);
    if (decision && !count) {
      row.waiting++;
      group.waiting++;
    }
    row.count += count;
    group.count += count;
    group.rows.set(path, row);
    sections.set(id, group);
  }
  if (tab === "unread" || tab === "mentions") {
    for (const channel of summary.channels) {
      if (channel[tab]) add(channel, channel[tab]);
    }
  } else {
    for (const item of decisions) add(item, tab === "pending" && waiting.has(item.id) ? 0 : 1, item);
  }
  return sections;
}
