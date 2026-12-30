import { ApiError, request } from "./client";
import { directPath, validId } from "./directChats";
import type { DirectChat, MessageInput } from "./types";

type MemoryTarget = {
  id: string;
  content: string;
  private?: boolean;
  project_id?: string;
  expires_at?: string;
};

type Source = { kind: "user" | "soul" | "memory"; revision: string; item_id?: string; content: string; expires_at?: string };
type Identity = { chat_id: string; bot_id: string };
export type MemorySources = Identity & { action: "references"; references?: Source[]; reply_id?: string; hidden?: number };
type MemoryChange = Identity & {
  action: "add" | "edit" | "protect" | "remove";
  preview_id: string;
  base_revision: string;
  content?: string;
  private?: boolean;
  project_id?: string;
  matches?: MemoryTarget[];
};
type Preview = MemorySources | MemoryChange | Identity & { action: "pass" };

export type DirectMemory = MemorySources | (MemoryChange & { original: string });

const directive = /^(?:(?:请|麻烦)?你?(?:帮我|替我)?(?:(?:(?:私下|保密)[\s:：,，]*)?(?:记住|记下)|(?:新增|添加|保存|修改|更新|更改|删除|移除)(?:我的)?记忆|(?:把|将)(?:这条|我的)?记忆|忘掉|忘记|遗忘)|(?:remember|forget|change memory)\s)/i;
const inquiry = /^(?:[^\n]{0,30}记忆(?:条目|内容)?(?:吗|呢)?[。？！.!?]*|what memor(?:y|ies) did you use(?: this time)?[.!?]*)$/i;

export function directMemoryCandidate(message: MessageInput) {
  if (message.attachment_ids?.length || message.references?.length) return false;
  return directive.test(message.content) ? !message.reply_to_message_id : inquiry.test(message.content);
}

function validSources(result: MemorySources, reply?: string) {
  return (!reply || result.reply_id === reply) && (result.reply_id === undefined ? !result.references && !result.hidden : validId(result.reply_id)) &&
    (result.hidden === undefined || Number.isSafeInteger(result.hidden) && result.hidden > 0) &&
    (result.references === undefined || Array.isArray(result.references) && result.references.every(ref =>
      ["user", "soul", "memory"].includes(ref?.kind) && validId(ref.revision) && typeof ref.content === "string" &&
      (ref.expires_at === undefined || typeof ref.expires_at === "string" && Number.isFinite(Date.parse(ref.expires_at))) &&
      (ref.kind === "memory" ? validId(ref.item_id) : ref.item_id === undefined)));
}

function validPreview(result: MemoryChange, chat: DirectChat) {
  return ["add", "edit", "protect", "remove"].includes(result.action) && validId(result.base_revision) && validId(result.preview_id) &&
    (result.action !== "protect" || result.private === true) && result.project_id === chat.project_id &&
    (result.private === undefined || typeof result.private === "boolean") &&
    (result.action === "remove" || result.action === "protect" ? result.content === undefined : typeof result.content === "string" && !!result.content.trim()) &&
    (result.matches === undefined || result.action !== "add" && Array.isArray(result.matches) && result.matches.every(item =>
      validId(item?.id) && typeof item.content === "string" && (item.private === undefined || typeof item.private === "boolean") &&
      (!item.project_id || item.project_id === chat.project_id) && (!item.expires_at || Number.isFinite(Date.parse(item.expires_at)))) &&
      new Set(result.matches.map(item => item.id)).size === result.matches.length);
}

export async function previewDirectMemory(chat: DirectChat, message: MessageInput, signal?: AbortSignal): Promise<DirectMemory | undefined> {
  const body = { content: message.content, reply_id: message.reply_to_message_id };
  const result = await request<Preview>(directPath(chat.id) + "/memory/preview", { method: "POST", body, signal });
  if (result?.chat_id === chat.id && result.bot_id === chat.bot_id) {
    if (result.action === "pass") return;
    if (result.action === "references") {
      if (validSources(result, body.reply_id)) return result;
    } else if (!body.reply_id && validPreview(result, chat)) {
      return { ...result, original: message.content };
    }
  }
  throw new ApiError(0, { code: "unavailable", message: "记忆预览与当前私聊不符，请重新核对。" });
}

export async function applyDirectMemory(change: MemoryChange & { original: string }, key: string, id?: string) {
  const body = { content: change.original, base_revision: change.base_revision, preview_id: change.preview_id, id };
  type Receipt = Identity & { preview_id: string; revision: string; action: string; id?: string };
  const result = await request<Receipt>(directPath(change.chat_id) + "/memory/actions", { method: "POST", body, key });
  if (result?.chat_id !== change.chat_id || result.bot_id !== change.bot_id || result.action !== change.action || result.id !== id ||
      result.preview_id !== change.preview_id || !validId(result.revision) || result.revision === change.base_revision) {
    throw new ApiError(0, { code: "unavailable", message: "尚未核对记忆变更，请重试原请求。" });
  }
}
