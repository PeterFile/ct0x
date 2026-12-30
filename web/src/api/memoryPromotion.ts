import { memoryPath, type MemoryItem } from "./botMemory";
import { ApiError, request } from "./client";
import type { ExperienceInput, ProjectExperience } from "./types";

export type PromotionSource = { bot: string; revision: string; item: MemoryItem };
export type PromotionFields = Pick<ExperienceInput, "channel_id" | "problem" | "decision" | "component" | "applicable_version" | "conditions"> &
  { project_id: string };
export type PromotionPreview = PromotionFields & {
  id: string; base_revision: string; bot_id: string; source_revision: string;
  project_name: string; channel_name: string; preview_id: string;
} & ({ notice: string; original_message_id?: never } | { original_message_id: string; notice?: never });

export function activeMemory(item: MemoryItem) {
  return !item.private && !item.revoked && !item.issue && item.origin !== "conflict" && (!item.expires_at || Date.parse(item.expires_at) > Date.now());
}

function sameFields(value: PromotionFields, input: PromotionFields) {
  return value?.project_id === input.project_id && value.channel_id === input.channel_id &&
    value.problem === input.problem && value.decision === input.decision && value.component === input.component &&
    value.applicable_version === input.applicable_version && (value.conditions ?? "") === (input.conditions ?? "");
}

function nonempty(value: unknown) {
  return typeof value === "string" && !!value.trim();
}

export async function previewPromotion({ bot, revision, item }: PromotionSource, draft: PromotionFields, signal: AbortSignal): Promise<PromotionPreview> {
  const body = { id: item.id, base_revision: revision, project_id: draft.project_id, channel_id: draft.channel_id,
    component: draft.component.trim(), applicable_version: draft.applicable_version.trim(), problem: draft.problem.trim(),
    decision: draft.decision.trim(), conditions: draft.conditions?.trim() || undefined };
  const result = await request<PromotionPreview>(memoryPath(bot) + "/promotions/preview",
    { method: "POST", key: crypto.randomUUID(), body, signal });
  const origin = item.source;
  const original = origin?.project_id === draft.project_id && origin.channel_id === draft.channel_id ? origin.message_id : undefined;
  if (!sameFields(result, body) || result.id !== item.id || result.bot_id !== bot || result.base_revision !== revision ||
    result.source_revision !== item.source_revision || !nonempty(result.preview_id) || !nonempty(result.project_name) ||
    !nonempty(result.channel_name) || (result.notice !== undefined ?
      !!original || result.notice !== "已确认一条来自 Bot 记忆的项目经验。" || result.original_message_id !== undefined :
      !original || result.original_message_id !== original)) {
    throw new ApiError(0, { code: "unavailable", message: "预览与所选记忆、频道或草稿不符，请重新预览。" });
  }
  const { bot_id, source_revision, project_name, channel_name, preview_id } = result;
  return { ...body, bot_id, source_revision, project_name, channel_name, preview_id,
    ...(result.notice !== undefined ? { notice: result.notice } : { original_message_id: result.original_message_id }) };
}

export async function confirmPromotion(preview: PromotionPreview, key: string) {
  const item = await request<ProjectExperience>(memoryPath(preview.bot_id) + "/promotions",
    { method: "POST", key, body: { ...preview, confirm: true } });
  const source = item?.memory_source;
  if (!sameFields(item, preview) || !nonempty(item.id) || !nonempty(item.original_message_id) ||
      (preview.original_message_id && item.original_message_id !== preview.original_message_id) ||
      source?.bot_id !== preview.bot_id || source.source_memory_id !== preview.id ||
      source.source_revision !== preview.source_revision || source.system_receipt !== !!preview.notice) {
    throw new ApiError(0, { code: "unavailable", message: "项目经验回执与预览不符，请核对写入结果。" });
  }
}
