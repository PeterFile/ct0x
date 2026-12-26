import type { Write } from "./client";
import type { DirectChat, DirectChatInput, DirectReconciliation, Message, MessageInput, MessageResult } from "./types";

export const directChatsPath = "/api/v1/direct-chats";
export const directPath = (id: string) => directChatsPath + "/" + encodeURIComponent(id);

export function validId(value: unknown): value is string {
  return typeof value === "string" && /^[a-zA-Z0-9_-]{1,160}$/.test(value);
}

export function validDirectWrite({ method, path, body }: Pick<Write, "method" | "path" | "body">) {
  if (method !== "POST" || !body || typeof body !== "object") return false;
  const only = (...fields: string[]) => Object.keys(body).every(key => fields.includes(key));
  if (path === directChatsPath) {
    const { bot_id, title, project_id } = body as DirectChatInput;
    return only("bot_id", "title", "project_id") && validId(bot_id) && typeof title === "string" &&
      (project_id === undefined || validId(project_id));
  }
  const match = path.match(/^\/api\/v1\/direct-chats\/([a-zA-Z0-9_-]+)\/(messages|read|reconcile)$/);
  if (!match) return false;
  if (match[2] === "reconcile") return only("turn_id") && validId((body as DirectReconciliation).turn_id);
  if (match[2] === "read") return only("through_message_id") && validId((body as DirectChat).through_message_id);
  const { content, reply_to_message_id, attachment_ids } = body as MessageInput;
  return only("content", "reply_to_message_id", "attachment_ids") && typeof content === "string" && !!content.trim() &&
    (reply_to_message_id === undefined || validId(reply_to_message_id)) &&
    (attachment_ids === undefined || Array.isArray(attachment_ids) && attachment_ids.every(id =>
      validId(id) && content.includes(directPath(match[1]) + "/attachments/" + id + "/content")));
}

export function inDirectChat(message: Message, path: string) {
  return !!message.direct_chat_id && directPath(message.direct_chat_id) === path &&
    !message.channel_id && !message.subarea_id && !message.task_id && !message.recipient_member_ids?.length && !message.references?.length;
}

export function confirmedDirectWrite({ path, body }: Write, result: unknown) {
  if (path.endsWith("/reconcile")) {
    const receipt = result as DirectReconciliation | undefined;
    return receipt?.state === "failed" && receipt.turn_id === (body as DirectReconciliation).turn_id &&
      validId(receipt.direct_chat_id) && directPath(receipt.direct_chat_id) + "/reconcile" === path;
  }
  if (path.endsWith("/messages")) {
    const message = (result as MessageResult | undefined)?.message;
    const input = body as MessageInput;
    return !!message && validId(message.id) && inDirectChat(message, path.slice(0, -"/messages".length)) &&
      message.source_kind === "local_user_chat" && message.sender_id === "user" && Number.isSafeInteger(message.sequence) && message.sequence > 0 &&
      message.reply_to_message_id === input.reply_to_message_id && typeof message.content === "string" && message.content.trim() === input.content.trim();
  }
  const chat = result as DirectChat | undefined;
  if (!chat || !validId(chat.id)) return false;
  if (path.endsWith("/read")) return directPath(chat.id) + "/read" === path && validId(chat.through_message_id);
  const input = body as DirectChatInput;
  return chat.bot_id === input.bot_id && chat.project_id === input.project_id && !!chat.title && (!input.title || chat.title === input.title);
}
