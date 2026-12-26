import { channelPath, getAnswerPath, pendingWrites, readLocal, streamKey } from "../../api/client";
import { directChatsPath, validDirectWrite } from "../../api/directChats";
import type { AnswerInput, Decision, Message, MessageInput } from "../../api/types";
import { clearSentDraft, draftStorageKey, emptyDraft, type Draft, type Quote } from "./draft";

export const answerDraftKey = ({ id, version }: Pick<Decision, "id" | "version">) => `aw:v1:answer:${id}:${version}`;

export function confirmedAnswer(url: string, input: AnswerInput, result: unknown): result is Decision {
  const receipt = result as Decision | undefined;
  if (receipt?.status !== "answered" || !receipt.id || getAnswerPath(receipt.id) !== url || receipt.version !== input.version) return false;
  const source = input.chat_source;
  return !source || receipt.project_id === source.project_id && receipt.channel_id === source.channel_id &&
    receipt.subarea_id === source.subarea_id && receipt.source_message_id === source.message_id;
}

export function canReply(path: string, quote: Quote, decision?: Decision): decision is Decision {
  return !!decision && decision.kind === "decision" && decision.status === "open" &&
    !decision.question.permission && (!decision.question.action || decision.question.action === "native_reply") &&
    (!decision.expires_at || Date.parse(decision.expires_at) > Date.now()) &&
    channelPath(decision) === path && decision.source_message_id === quote.id &&
    quote.source_kind === "member" && quote.sender_id === decision.author_member_id && !!decision.owner_member_id;
}

export function answerQuote(message: Message, decision: Decision, automatic = false): Quote {
  return { id: message.id, sender_id: message.sender_id, source_kind: message.source_kind, content: decision.question.text,
    answer: { id: decision.id, version: decision.version, automatic } };
}

export function hasMention(text: string) {
  return /(?:^|[\s\p{P}])@[^\s@\p{P}]/u.test(text);
}

export function plainReply(draft: Draft) {
  return !draft.runTarget && !draft.recipients.length && !draft.references?.length && !draft.attachments?.length && !hasMention(draft.content);
}

export function matchAnswer(path: string, draft: Draft, latest?: Message, decisions?: ReadonlyMap<string, Decision>): Quote | undefined {
  if (draft.quote && !draft.quote.answer?.automatic) return draft.quote;
  if (draft.ordinary || !draft.content.trim() || !plainReply(draft)) return;
  if (!latest || decisions?.size !== 1) return draft.quote;
  const choice = draft.content.trim().match(/^(?:我选择?|就选|选择?)(.*)$/u)?.[1].replace(/[。!！]$/u, "").trim();
  if (!choice || /[?？]/u.test(choice)) return;
  const d = decisions.get(latest.id);
  if (!canReply(path, latest, d) || (draft.quote?.answer && (draft.quote.answer.id !== d.id ||
    draft.quote.answer.version !== d.version || draft.quote.id !== latest.id))) return draft.quote;
  const { items, options } = d.question;
  if (items && items.length !== 1) return;
  const labels = items?.[0]?.options ?? options;
  if (labels?.filter(option => option.label.trim() === choice).length === 1) return answerQuote(latest, d, true);
}

export function pendingChatWrite(path: string, subareaId?: string) {
  return pendingWrites().find(write => {
    if (write.method !== "POST") return false;
    if (path.startsWith(directChatsPath)) return write.path === path + "/messages" && validDirectWrite(write);
    if (write.path === path + "/messages") return (write.body as MessageInput | undefined)?.subarea_id === subareaId;
    const source = (write.body as AnswerInput | undefined)?.chat_source;
    return !!source && write.path.endsWith("/answer") && channelPath(source) === path && source.subarea_id === subareaId;
  });
}

export function clearSentAnswer(url: string, body: AnswerInput) {
  const source = body.chat_source;
  if (!source) return false;
  const path = channelPath(source);
  const draft = readLocal(draftStorageKey(streamKey(path, source.subarea_id)), emptyDraft);
  const target = draft.quote?.answer;
  if (!target || target.version !== body.version || getAnswerPath(target.id) !== url) return false;
  const cleared = clearSentDraft(path + "/messages", { content: body.text, subarea_id: source.subarea_id, reply_to_message_id: source.message_id });
  if (cleared) localStorage.removeItem(answerDraftKey(target));
  return cleared;
}
