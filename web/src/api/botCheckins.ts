import { validId } from "./directChats";
import type { BotConversation, Decision, DirectChat } from "./types";

export type CheckinKey = { kind: "welcome" | "channel" | "direct"; id: string; version: number };
export type Checkin = CheckinKey & { at: string };
export type BotCheckins = { bot_id: string; chat_id?: string; items: Checkin[]; next_ms?: number };

export const checkinPath = (bot: string) => "/api/v1/bots/" + encodeURIComponent(bot) + "/check-ins";

export function sameCheckin(key: CheckinKey, candidate: unknown) {
  const value = candidate as CheckinKey | undefined;
  return validId(key?.id) && ["welcome", "channel", "direct"].includes(key.kind) &&
    Number.isSafeInteger(key.version) && key.version > 0 && key.id === value?.id && key.kind === value.kind && key.version === value.version;
}

export function checkinTarget(item: CheckinKey, decisions?: Decision[]) {
  return decisions?.find(d => d.id === item.id && d.version === item.version && d.status === "open" && !d.answer_id &&
    validId(d.source_message_id) && (!d.expires_at || Date.parse(d.expires_at) > Date.now()) &&
    (d.relay === "direct_chat" ? item.kind === "direct" && !d.native_reply_state && validId(d.direct_chat_id) :
      item.kind === "channel" && validId(d.project_id) && validId(d.channel_id)));
}

export function inPrimaryChat(bot: BotConversation, chat?: DirectChat, checked?: string) {
  return checked && !bot.primary_unavailable && bot.primary && !bot.team_host_id && bot.primary_chat_id === checked &&
    chat?.id === checked && chat.bot_id === bot.id && !chat.team_host_id && !chat.read_only && !chat.branch && !chat.project_id;
}
