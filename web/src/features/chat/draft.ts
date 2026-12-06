import { readLocal, writeLocal } from "../../api/client";
import type { Message, MessageInput, Routing } from "../../api/types";

export type Quote = Pick<Message, "id" | "content" | "sender_id" | "source_kind">;
export type Draft = { content: string; quote?: Quote; recipients: string[]; routing: Routing; attachments?: string[] };
export const emptyDraft: Draft = { content: "", recipients: [], routing: "default" };
export const draftChanged = "aw:draft-changed";

export function draftStorageKey(path: string) {
  return `aw:v1:draft:${path}`;
}

export function draftContent(draft: Draft) {
  return [draft.content.trim(), ...(draft.attachments ?? [])].filter(Boolean).join("\n\n");
}

export function appendDraftAttachment(path: string, markdown: string) {
  const key = draftStorageKey(path);
  const draft = readLocal(key, emptyDraft);
  if (draft.attachments?.includes(markdown)) return;
  writeLocal(key, { ...draft, attachments: [...(draft.attachments ?? []), markdown] });
  window.dispatchEvent(new Event(draftChanged));
}

export function clearSentDraft(path: string, input: unknown) {
  const body = input as MessageInput;
  const key = draftStorageKey(path.slice(0, -"/messages".length));
  const draft = readLocal(key, emptyDraft);
  if (draftContent(draft) !== body.content || draft.quote?.id !== body.reply_to_message_id ||
      JSON.stringify(draft.routing === "public" ? [] : draft.recipients) !== JSON.stringify(body.recipient_member_ids ?? []) ||
      draft.routing !== body.routing) return false;
  localStorage.removeItem(key);
  window.dispatchEvent(new Event(draftChanged));
  return true;
}
