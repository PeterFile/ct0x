import { readLocal, removeLocal, streamKey, writeLocal } from "../../api/client";
import type { Message, MessageInput, MessageReference, Task } from "../../api/types";

export type Quote = Pick<Message, "id" | "content" | "sender_id" | "source_kind" | "quoted_source_kind" | "inherited_author"> & {
  answer?: { id: string; version: number; automatic: boolean };
};
export type TaskReference = Pick<Task, "id" | "title">;
type DraftAttachment = string | { id: string; markdown: string };
export type Draft = {
  content: string;
  recipients: string[];
  runTarget?: string;
  quote?: Quote;
  ordinary?: boolean;
  references?: MessageReference[];
  attachments?: DraftAttachment[];
};
export const emptyDraft: Draft = { content: "", recipients: [] };
export const draftChanged = "aw:draft-changed";
export const draftPresenceChanged = "aw:draft-presence-changed";

export function hasChatDraft(draft: Draft) {
  return Boolean(draft && (draft.content?.trim() || draft.quote || draft.recipients?.length || draft.references?.length || draft.attachments?.length));
}

export function draftStorageKey(path: string) {
  return `aw:v1:draft:${path}`;
}

export function attachmentText(item: DraftAttachment) {
  return typeof item === "string" ? item : item.markdown;
}

export function draftAttachmentIDs(draft: Draft) {
  const ids = draft.attachments?.flatMap(item => typeof item === "string" ? [] : [item.id]);
  return ids?.length ? ids : undefined;
}

export function draftContent(draft: Draft) {
  return [draft.content.trim(), ...(draft.attachments ?? []).map(attachmentText)].filter(Boolean).join("\n\n");
}

export function appendDraftAttachment(path: string, attachment: DraftAttachment) {
  const key = draftStorageKey(path);
  const draft = readLocal(key, emptyDraft);
  if (draft.attachments?.some(item => attachmentText(item) === attachmentText(attachment))) return;
  const quote = draft.quote?.answer?.automatic ? undefined : draft.quote;
  writeLocal(key, { ...draft, quote, attachments: [...(draft.attachments ?? []), attachment] });
  window.dispatchEvent(new Event(draftChanged));
}

export function clearSentDraft(path: string, input: unknown) {
  const body = input as MessageInput;
  const key = draftStorageKey(streamKey(path.slice(0, -"/messages".length), body.subarea_id));
  const draft = readLocal(key, emptyDraft);
  if (draft.runTarget && draft.runTarget !== (body.queue_turn_id ?? body.steer_turn_id)) return false;
  if (draft.runTarget === "" && body.queue_turn_id) return false;
  if (JSON.stringify(draftAttachmentIDs(draft)) !== JSON.stringify(body.attachment_ids) ||
      draftContent(draft) !== body.content || draft.quote?.id !== body.reply_to_message_id ||
      JSON.stringify(draft.recipients) !== JSON.stringify(body.recipient_member_ids ?? []) ||
      JSON.stringify(draft.references ?? []) !== JSON.stringify(body.references ?? [])) return false;
  removeLocal(key);
  window.dispatchEvent(new Event(draftChanged));
  return true;
}
