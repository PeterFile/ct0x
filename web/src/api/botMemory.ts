import type { BotDocument } from "./botDocuments";
import { api, ApiError, request } from "./client";

export type MemoryFields = { content: string; project_id?: string; channel_id?: string; expires_at?: string };
export type MemoryItem = MemoryFields & Pick<BotDocument, "origin" | "updated_at"> & {
  id: string;
  source_revision: string;
  issue?: "expired" | "conflict";
};

export type BotMemory = {
  bot_id: string;
  revision: string;
  items: MemoryItem[];
  conflict?: boolean;
  can_undo?: boolean;
};

export type MemoryAction = { base_revision: string } & (
  { action: "save"; id?: string } & MemoryFields |
  { action: "resolve"; id: string } & MemoryFields |
  { action: "remove"; id: string } |
  { action: "undo" }
);
export type MemoryWrite = { key: string; body: MemoryAction };

function memoryPath(bot: string) {
  return api + "/bots/" + encodeURIComponent(bot) + "/memory";
}

function valid(value: BotMemory, bot: string) {
  return value?.bot_id === bot && typeof value.revision === "string" && !!value.revision &&
    (value.conflict === undefined || typeof value.conflict === "boolean") &&
    (value.can_undo === undefined || typeof value.can_undo === "boolean") &&
    Array.isArray(value.items) && value.items.every(item =>
      typeof item?.id === "string" && !!item.id && typeof item.content === "string" &&
      typeof item.source_revision === "string" && !!item.source_revision &&
      typeof item.updated_at === "string" && Number.isFinite(Date.parse(item.updated_at)) &&
      ["initial", "disk", "editor", "restore", "conflict"].includes(item.origin) &&
      (item.project_id === undefined || typeof item.project_id === "string") &&
      (item.channel_id === undefined || typeof item.channel_id === "string" && (!item.channel_id || !!item.project_id)) &&
      (item.expires_at === undefined || typeof item.expires_at === "string" && Number.isFinite(Date.parse(item.expires_at))) &&
      (item.issue === undefined || item.issue === "expired" || item.issue === "conflict")) &&
    new Set(value.items.map(item => item.id)).size === value.items.length;
}

export async function readMemory(bot: string, signal: AbortSignal) {
  const value = await request<BotMemory>(memoryPath(bot), { signal });
  if (!valid(value, bot)) {
    throw new ApiError(0, { code: "unavailable", message: "记忆与所选 Bot 不符或内容不完整，请重新读取。" });
  }
  return value;
}

export function memoryContent(value: string) {
  return value.replace(/\r\n?/g, "\n").replace(/^\n+|\n+$/g, "");
}

function matches({ items, revision }: BotMemory, body: MemoryAction) {
  if (body.action === "undo") return true;
  if (body.action === "remove") return !items.some(item => item.id === body.id);
  const expected = memoryContent(body.content);
  return items.some(item => item.origin === "editor" && item.source_revision === revision && memoryContent(item.content) === expected &&
    (item.project_id || "") === (body.project_id || "") && (item.channel_id || "") === (body.channel_id || "") &&
    (item.expires_at ? Date.parse(item.expires_at) : null) === (body.expires_at ? Date.parse(body.expires_at) : null));
}

export async function writeMemory(bot: string, { key, body }: MemoryWrite) {
  const value = await request<BotMemory>(memoryPath(bot) + "/actions", { method: "POST", key, body });
  if (!valid(value, bot) || value.conflict || value.revision === body.base_revision || !matches(value, body)) {
    throw new ApiError(0, { code: "unavailable", message: "记忆回执与原请求不符，请核对最新内容。" });
  }
  return value;
}
