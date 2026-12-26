import { api, ApiError, request } from "./client";
import type { Page } from "./types";

export const documentNames = { user: "USER.md", soul: "SOUL.md", memory: "MEMORY.md" };
export type DocumentKind = keyof typeof documentNames;
export type BotDocument = {
  kind: DocumentKind;
  bot_id?: string;
  path: string;
  revision: string;
  parent_revision?: string;
  restore_revision?: string;
  content: string;
  origin: "initial" | "disk" | "editor" | "restore" | "conflict";
  updated_at: string;
  missing?: boolean;
  invalid_backup?: string;
  conflict?: boolean;
};

export type DocumentWrite = {
  key: string;
  body: { base_revision: string; resolve_conflict?: true } & ({ content: string } | { restore_revision: string });
  expected: Pick<BotDocument, "content" | "missing" | "path">;
};

export function documentPath(bot: string, kind: DocumentKind) {
  return api + "/bots/" + encodeURIComponent(bot) + "/documents/" + kind;
}

function matches(value: BotDocument, bot: string, kind: DocumentKind) {
  return value?.kind === kind && (kind === "user" ? !value.bot_id : value.bot_id === bot) &&
    typeof value.path === "string" && !!value.path && typeof value.revision === "string" && !!value.revision &&
    typeof value.content === "string" && (!value.missing || !value.content) && typeof value.updated_at === "string" &&
    (value.invalid_backup === undefined || typeof value.invalid_backup === "string") &&
    (value.missing === undefined || typeof value.missing === "boolean") &&
    (value.conflict === undefined || typeof value.conflict === "boolean") &&
    (value.restore_revision === undefined || typeof value.restore_revision === "string") &&
    (value.parent_revision === undefined || typeof value.parent_revision === "string") &&
    ["initial", "disk", "editor", "restore", "conflict"].includes(value.origin);
}

export function validVersions(page: Page<BotDocument>, bot: string, current: BotDocument) {
  return Array.isArray(page?.items) && page.items.every(item =>
    matches(item, bot, current.kind) && item.path === current.path);
}

export async function readDocument(bot: string, kind: DocumentKind, signal: AbortSignal) {
  const value = await request<BotDocument>(documentPath(bot, kind), { signal });
  if (!matches(value, bot, kind)) {
    throw new ApiError(0, { code: "unavailable", message: "文档与所选文件不符，请重新读取。" });
  }
  return value;
}

export async function writeDocument(bot: string, kind: DocumentKind, { key, body, expected }: DocumentWrite) {
  const value = await request<BotDocument>(documentPath(bot, kind), { method: "PUT", key, body });
  if (!matches(value, bot, kind) || value.conflict || value.path !== expected.path || value.revision === body.base_revision ||
      value.origin !== ("restore_revision" in body ? "restore" : "editor") ||
      (value.parent_revision && value.parent_revision !== body.base_revision) ||
      (value.restore_revision && (!("restore_revision" in body) || value.restore_revision !== body.restore_revision)) ||
      value.content !== expected.content || !!value.missing !== !!expected.missing) {
    throw new ApiError(0, { code: "unavailable", message: "文档回执与原请求不符，请核对磁盘内容。" });
  }
  return value;
}
