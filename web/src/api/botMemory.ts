import type { BotDocument } from "./botDocuments";
import { api, ApiError, query, request } from "./client";
import type { Scope } from "./types";

export type MemorySource = Required<Scope> & {
  candidate_id: string;
  member_id: string;
  turn_id: string;
  message_id?: string;
  source: string;
  created_at: string;
};

export type MemoryCandidate = MemorySource & { bot_id: string; content: string } & (
  { status: "pending"; reviewed_at?: never; memory_id?: never } |
  { status: "approved"; reviewed_at: string; memory_id: string } |
  { status: "rejected"; reviewed_at: string; memory_id?: never }
);
export type CandidatePage = { items: MemoryCandidate[]; next_cursor?: string; pending_count: number };
export type CandidateQuery = { status: MemoryCandidate["status"]; before?: string };
export type PendingCandidate = Extract<MemoryCandidate, { status: "pending" }>;

export type MemoryFields = { content: string; project_id?: string; channel_id?: string; expires_at?: string };
export type MemoryItem = MemoryFields & Pick<BotDocument, "origin" | "updated_at"> & {
  id: string;
  source_revision: string;
  source?: MemorySource;
  revoked?: boolean;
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
  { action: "approve"; candidate_id: string } & MemoryFields & (
    { project_id: string; confirm_global?: never } | { project_id?: never; channel_id?: never; confirm_global: true }
  ) |
  { action: "reject"; candidate_id: string } |
  { action: "save"; id?: string } & MemoryFields |
  { action: "resolve"; id: string } & MemoryFields |
  { action: "remove"; id: string } |
  { action: "undo" }
);
export type MemoryWrite = { key: string; body: MemoryAction };

export function memoryPath(bot: string) {
  return api + "/bots/" + encodeURIComponent(bot) + "/memory";
}

export function candidatePath(bot: string, view?: CandidateQuery) {
  return query(memoryPath(bot) + "/candidates", { status: view?.status ?? "pending", before: view?.before, limit: view ? 10 : 1 });
}

function nonempty(value: unknown) {
  return typeof value === "string" && !!value.trim();
}

function validSource(value: MemorySource) {
  return !!value && [value.candidate_id, value.project_id, value.channel_id, value.member_id, value.turn_id, value.source].every(nonempty) &&
    (value.message_id === undefined || nonempty(value.message_id)) &&
    typeof value.created_at === "string" && Number.isFinite(Date.parse(value.created_at));
}

export function validCandidates(page: CandidatePage, bot: string, status: MemoryCandidate["status"]) {
  return Number.isSafeInteger(page?.pending_count) && page.pending_count >= 0 &&
    (page.next_cursor === undefined || typeof page.next_cursor === "string") &&
    Array.isArray(page.items) && (status !== "pending" || page.pending_count >= page.items.length) &&
    page.items.every(item => validSource(item) && item.bot_id === bot && item.status === status && nonempty(item.content) &&
      (item.status === "pending" ? item.reviewed_at === undefined :
        typeof item.reviewed_at === "string" && Number.isFinite(Date.parse(item.reviewed_at))) &&
      (item.status === "approved" ? nonempty(item.memory_id) : item.memory_id === undefined)) &&
    new Set(page.items.map(item => item.candidate_id)).size === page.items.length;
}

export function validMemory(value: BotMemory, bot: string) {
  return value?.bot_id === bot && typeof value.revision === "string" && !!value.revision &&
    (value.conflict === undefined || typeof value.conflict === "boolean") &&
    (value.can_undo === undefined || typeof value.can_undo === "boolean") &&
    Array.isArray(value.items) && value.items.every(item =>
      typeof item?.id === "string" && !!item.id && typeof item.content === "string" &&
      typeof item.source_revision === "string" && !!item.source_revision &&
      (item.source === undefined || validSource(item.source)) &&
      (item.revoked === undefined || typeof item.revoked === "boolean") &&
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
  if (!validMemory(value, bot)) {
    throw new ApiError(0, { code: "unavailable", message: "记忆与所选 Bot 不符或内容不完整，请重新读取。" });
  }
  return value;
}

export function memoryContent(value: string) {
  return value.replace(/\r\n?/g, "\n").replace(/^\n+|\n+$/g, "");
}

function matches({ items, revision, conflict }: BotMemory, body: MemoryAction) {
  if (body.action === "reject") {
    return revision === body.base_revision && !items.some(item => item.source?.candidate_id === body.candidate_id);
  }
  if (conflict || revision === body.base_revision) return false;
  if (body.action === "undo") return true;
  if (body.action === "remove") return !items.some(item => item.id === body.id);
  const expected = memoryContent(body.content);
  return items.some(item => item.origin === "editor" && !item.revoked && item.source_revision === revision &&
    (body.action !== "approve" || item.source?.candidate_id === body.candidate_id) && memoryContent(item.content) === expected &&
    (item.project_id || "") === (body.project_id || "") && (item.channel_id || "") === (body.channel_id || "") &&
    (item.expires_at ? Date.parse(item.expires_at) : null) === (body.expires_at ? Date.parse(body.expires_at) : null));
}

export async function writeMemory(bot: string, { key, body }: MemoryWrite) {
  const value = await request<BotMemory>(memoryPath(bot) + "/actions", { method: "POST", key, body });
  if (!validMemory(value, bot) || !matches(value, body)) {
    throw new ApiError(0, { code: "unavailable", message: "记忆回执与原请求不符，请核对最新内容。" });
  }
  return value;
}
