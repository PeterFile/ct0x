import { readLocal, writeLocal } from "../../api/client";
import type { Message, MessageInput, Task } from "../../api/types";

export type Quote = Pick<Message, "id" | "content" | "sender_id" | "source_kind" | "quoted_source_kind"> & {
  answer?: { id: string; version: number; automatic: boolean };
};
export type TaskReference = Pick<Task, "id" | "title">;
export type Draft = { content: string; quote?: Quote; ordinary?: boolean; recipients: string[]; task?: TaskReference; attachments?: string[] };
export const emptyDraft: Draft = { content: "", recipients: [] };
export const draftChanged = "aw:draft-changed";
export const draftPresenceChanged = "aw:draft-presence-changed";

export function hasChatDraft(draft: Draft) {
  return Boolean(draft && (draft.content?.trim() || draft.quote || draft.recipients?.length || draft.task || draft.attachments?.length));
}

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
      JSON.stringify(draft.recipients) !== JSON.stringify(body.recipient_member_ids ?? []) ||
      draft.task?.id !== body.task_id) return false;
  localStorage.removeItem(key);
  window.dispatchEvent(new Event(draftChanged));
  return true;
}
