import type { Write } from "./client";
import { validId } from "./directChats";

export const grantsPath = "/api/v1/me/look-around/grants";
export const inspectionsPath = "/api/v1/me/look-around/inspections";
export const suggestionsPath = "/api/v1/me/suggestions";

export type InspectionTarget = {
  project_id: string;
  channel_id: string;
  member_id: string;
  bot_id: string;
  provider_id: string;
  model: string;
};

export type InspectionGrant = InspectionTarget & {
  id: string;
  created_at: string;
  revoked_at?: string;
  unavailable?: string;
};

export type Inspection = InspectionTarget & {
  id: string;
  grant_id: string;
  state: "running" | "succeeded" | "failed";
  started_at: string;
  finished_at?: string;
  error?: string;
  partial: boolean;
  source_count: number;
  files_read: number;
  found: number;
  added: number;
  reserved_usd: number;
  actual_usd?: number;
  estimated_usd?: number;
  pending_charge: boolean;
  usage?: import("./types").Usage;
};

export type SuggestionAction = { version: number } & (
  | { action: "accept" | "ignore" }
  | { action: "defer"; until: string }
);

export type SuggestionSource = { path: string; line: number; start_line: number; lines: string[] };

export type SuggestionDiscovery = Pick<InspectionTarget, "bot_id" | "member_id" | "channel_id"> & {
  inspection_id: string;
  seen_at: string;
};

export type Suggestion = InspectionTarget & {
  id: string;
  original_grant_id?: string;
  first_inspection_id?: string;
  grant_id: string;
  inspection_id: string;
  title: string;
  reason: string;
  status: "pending" | "deferred" | "ignored" | "accepted";
  created_at: string;
  last_seen_at: string;
  seen_count: number;
  version: number;
  evidence: {
    kind: "task" | "failure" | "code";
    channel_id?: string;
    task_id?: string;
    message_id?: string;
    failure_id?: string;
    revision?: number;
    path?: string;
    line?: number;
    text: string;
  };
  until?: string;
  task_id?: string;
  history?: { action: SuggestionAction["action"]; at: string; until?: string }[];
  unavailable?: string;
};

export type InspectionReference = Pick<Inspection, "id" | "project_id" | "grant_id" | "bot_id">;
export type InspectionReport = { inspection: Inspection; suggestions: Suggestion[] };

export function matchesInspectionReport(expected: InspectionReference, report: InspectionReport) {
  const { inspection, suggestions } = report;
  return inspection?.id === expected.id && inspection.project_id === expected.project_id &&
    inspection.grant_id === expected.grant_id && inspection.bot_id === expected.bot_id &&
    Array.isArray(suggestions) && suggestions.every(item => validId(item?.id) && item.project_id === expected.project_id) &&
    new Set(suggestions.map(item => item.id)).size === suggestions.length;
}

export function inspectionTarget({ project_id, channel_id, member_id, bot_id, provider_id, model }: InspectionTarget) {
  return { project_id, channel_id, member_id, bot_id, provider_id, model };
}

export function sameInspectionTarget(a: InspectionTarget, b?: InspectionTarget) {
  return !!a?.project_id && a.project_id === b?.project_id && a.channel_id === b.channel_id && a.member_id === b.member_id &&
    a.bot_id === b.bot_id && a.provider_id === b.provider_id && a.model === b.model;
}

export function confirmedSuggestionWrite({ path, method, body, inspectionTarget: expected }: Write, value: unknown) {
  if (path === grantsPath) {
    const grant = value as InspectionGrant | undefined;
    return method === "POST" && !!grant?.id && !grant.revoked_at && sameInspectionTarget(grant, body as InspectionTarget);
  }
  if (!path.startsWith(grantsPath + "/") && !path.startsWith(suggestionsPath + "/")) return true;
  if (!expected || !sameInspectionTarget(expected, value as InspectionTarget)) return false;
  if (path.startsWith(grantsPath + "/")) {
    if (method === "DELETE") {
      const grant = value as InspectionGrant | undefined;
      return !!grant?.revoked_at && path === grantsPath + "/" + encodeURIComponent(grant.id);
    }
    const run = value as Inspection | undefined;
    return method === "POST" && !!run?.id && !!run.grant_id && ["succeeded", "failed", "running"].includes(run.state) &&
      path === grantsPath + "/" + encodeURIComponent(run.grant_id) + "/inspect";
  }
  const item = value as Suggestion | undefined;
  const action = body as SuggestionAction | undefined;
  if (method !== "POST" || !item?.id || path !== suggestionsPath + "/" + encodeURIComponent(item.id) + "/actions") return false;
  if (action?.action === "accept") return item.status === "accepted" && !!item.task_id;
  if (item.task_id) return false;
  if (action?.action === "defer") return item.status === "deferred" && !!item.until && Date.parse(item.until) === Date.parse(action.until);
  return action?.action === "ignore" && item.status === "ignored";
}
