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

export type MemoryFields = { content: string; private?: boolean; project_id?: string; channel_id?: string; expires_at?: string };
export type MemoryItem = MemoryFields & Pick<BotDocument, "origin" | "updated_at"> & {
  id: string;
  source_revision: string;
  source?: MemorySource;
  revoked?: boolean;
  issue?: "expired" | "conflict";
};

export type MemorySuggestion = { id: string } & (
  { reason: "duplicate"; keep_id: string } | { reason: "expired"; keep_id?: never }
);

export type BotMemory = {
  bot_id: string;
  revision: string;
  items: MemoryItem[];
  organization?: MemorySuggestion[];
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
  { action: "organize"; selections: MemorySuggestion[] } |
  { action: "undo" }
);
export type MemoryWrite = { key: string; body: MemoryAction; expected?: MemoryItem[] };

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

function sameExpiry(a?: string, b?: string) {
  const fraction = (value: string) => (value.match(/\.(\d+)/)?.[1] ?? "").padEnd(9, "0");
  return a === b || !!a && !!b && Date.parse(a) === Date.parse(b) && fraction(a) === fraction(b);
}

export function sameMemoryItem(a: MemoryItem, b: MemoryItem) {
  return a.id === b.id && a.private === b.private && a.content === b.content && a.project_id === b.project_id && a.channel_id === b.channel_id &&
    sameExpiry(a.expires_at, b.expires_at) && a.revoked === b.revoked && a.origin === b.origin &&
    a.source_revision === b.source_revision && a.updated_at === b.updated_at && JSON.stringify(a.source) === JSON.stringify(b.source);
}

function validOrganization({ items, organization, conflict }: BotMemory) {
  if (organization === undefined) return true;
  if (!Array.isArray(organization) || conflict && organization.length > 0) return false;
  const positions = new Map(items.map((item, index) => [item.id, index]));
  const suggested = new Set<string>();
  let last = -1;
  for (const suggestion of organization) {
    const index = positions.get(suggestion?.id);
    if (index === undefined || index <= last || items[index].revoked ||
        Object.keys(suggestion).some(key => !["id", "reason", "keep_id"].includes(key))) return false;
    last = index;
    const item = items[index];
    suggested.add(item.id);
    if (suggestion.reason === "expired") {
      if (suggestion.keep_id !== undefined || item.issue !== "expired" || !item.expires_at) return false;
      continue;
    }
    if (suggestion.reason !== "duplicate" || item.issue || suggested.has(suggestion.keep_id)) return false;
    const earlier = positions.get(suggestion.keep_id);
    if (earlier === undefined || earlier >= index) return false;
    const keep = items[earlier];
    if (keep.revoked || keep.issue || keep.private !== item.private || keep.content !== item.content || keep.project_id !== item.project_id ||
        keep.channel_id !== item.channel_id || !sameExpiry(keep.expires_at, item.expires_at)) return false;
  }
  return true;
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
      (item.private === undefined || typeof item.private === "boolean" && (!item.private || !item.channel_id)) &&
      (item.revoked === undefined || typeof item.revoked === "boolean") &&
      typeof item.updated_at === "string" && Number.isFinite(Date.parse(item.updated_at)) &&
      ["initial", "disk", "editor", "restore", "conflict"].includes(item.origin) &&
      (item.project_id === undefined || typeof item.project_id === "string") &&
      (item.channel_id === undefined || typeof item.channel_id === "string" && (!item.channel_id || !!item.project_id)) &&
      (item.expires_at === undefined || typeof item.expires_at === "string" && Number.isFinite(Date.parse(item.expires_at))) &&
      (item.issue === undefined || item.issue === "expired" || item.issue === "conflict")) &&
    new Set(value.items.map(item => item.id)).size === value.items.length && validOrganization(value);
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

function matches({ items, revision, conflict, can_undo }: BotMemory, body: MemoryAction, expectedItems?: MemoryItem[]) {
  if (body.action === "reject") {
    return revision === body.base_revision && !items.some(item => item.source?.candidate_id === body.candidate_id);
  }
  if (conflict || revision === body.base_revision) return false;
  if (body.action === "undo") return true;
  if (body.action === "remove") return !items.some(item => item.id === body.id);
  if (body.action === "organize") {
    if (!can_undo || !body.selections.length) return false;
    const remaining = new Map(items.map(item => [item.id, item]));
    for (const { id, keep_id } of body.selections) {
      if (remaining.has(id)) return false;
      if (keep_id) {
        const keep = remaining.get(keep_id);
        if (!keep || keep.revoked || keep.issue === "conflict") return false;
      }
    }
    return !expectedItems || expectedItems.length === items.length && expectedItems.every((expected, index) =>
      sameMemoryItem(expected, items[index]) && (expected.issue === "conflict") === (items[index].issue === "conflict"));
  }
  const expected = memoryContent(body.content);
  return items.some(item => item.origin === "editor" && !item.revoked && item.source_revision === revision &&
    !!item.private === !!body.private &&
    (body.action !== "approve" || item.source?.candidate_id === body.candidate_id) && memoryContent(item.content) === expected &&
    (item.project_id || "") === (body.project_id || "") && (item.channel_id || "") === (body.channel_id || "") &&
    (item.expires_at ? Date.parse(item.expires_at) : null) === (body.expires_at ? Date.parse(body.expires_at) : null));
}

export async function writeMemory(bot: string, { key, body, expected }: MemoryWrite) {
  const value = await request<BotMemory>(memoryPath(bot) + "/actions", { method: "POST", key, body });
  if (!validMemory(value, bot) || !matches(value, body, expected)) {
    throw new ApiError(0, { code: "unavailable", message: "记忆回执与原请求不符，请核对最新内容。" });
  }
  return value;
}
