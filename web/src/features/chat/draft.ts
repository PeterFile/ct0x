import { readLocal, removeLocal, streamKey, writeLocal } from "../../api/client";
import type { Message, MessageInput, MessageReference, Task } from "../../api/types";
import type { ComposerToken } from "./composerTokens";

export type Quote = Pick<Message, "id" | "content" | "sender_id" | "source_kind" | "quoted_source_kind" | "inherited_author"> & {
  answer?: { id: string; version: number; automatic: boolean };
};
export type TaskReference = Pick<Task, "id" | "title">;
type DraftAttachment = string | { id: string; markdown: string };
export type Draft = {
  team_host_id?: string;
  content: string;
  recipients: string[];
  tokens?: ComposerToken[];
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

export function draftStorageKey(path: string, teamHostID?: string) {
  const owner = teamHostID ? `team/${encodeURIComponent(teamHostID)}:` : "";
  return `aw:v1:draft:${owner}${path}`;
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

export function appendDraftAttachment(path: string, attachment: DraftAttachment, teamHostID?: string) {
  const key = draftStorageKey(path, teamHostID);
  const draft = readLocal(key, emptyDraft);
  if (draft.attachments?.some(item => attachmentText(item) === attachmentText(attachment))) return;
  const quote = draft.quote?.answer?.automatic ? undefined : draft.quote;
  writeLocal(key, { ...draft, team_host_id: teamHostID, quote, attachments: [...(draft.attachments ?? []), attachment] });
  window.dispatchEvent(new Event(draftChanged));
}

export function clearSentDraft(path: string, input: unknown) {
  const body = input as MessageInput;
  const key = draftStorageKey(streamKey(path.slice(0, -"/messages".length), body.subarea_id), body.team_host_id);
  const draft = readLocal(key, emptyDraft);
  if (draft.team_host_id !== body.team_host_id) return false;
  if (draft.runTarget && draft.runTarget !== (body.queue_turn_id ?? body.steer_turn_id)) return false;
  if (draft.runTarget === "" && body.queue_turn_id) return false;
  if (JSON.stringify(draftAttachmentIDs(draft)) !== JSON.stringify(body.attachment_ids) ||
      draft.quote?.id !== body.reply_to_message_id ||
      JSON.stringify(draft.recipients) !== JSON.stringify(body.recipient_member_ids ?? []) ||
      JSON.stringify(draft.references ?? []) !== JSON.stringify(body.references ?? [])) return false;
  const unchanged = draftContent(draft) === body.content;
  if (unchanged) removeLocal(key);
  else {
    if (!body.team_host_id || body.subarea_id || body.task_id || !body.attachment_ids?.length ||
        !draft.attachments?.length || draft.attachments.some(item => typeof item === "string")) return false;
    const files = draft.attachments.map(attachmentText).join("\n\n");
    if (body.content !== files && !body.content.endsWith("\n\n" + files)) return false;
    writeLocal(key, { ...draft, attachments: undefined });
  }
  window.dispatchEvent(new Event(draftChanged));
  return unchanged;
}
