import type { SkillImportInput, SkillImportResult, SkillLocation, SkillSnapshot } from "./types";

export function importKind(skill: SkillSnapshot) {
  if (skill.channel_id || skill.source !== (skill.project_id ? "project_draft" : "user") || typeof skill.source_uri !== "string") return;
  if (skill.source_uri.startsWith("import/git/")) return "git";
  if (skill.source_uri.startsWith("import/local/")) return "local";
}

export function localWatch(skill: SkillSnapshot) {
  if (importKind(skill) !== "local") return;
  const state = skill.local_watch;
  if (state === "watching" || state === "update" || state === "unavailable") return state;
}

export function matchesImport(skill: SkillSnapshot, projectId?: string, kind?: SkillLocation["kind"]) {
  return typeof skill?.id === "string" && !!skill.id && typeof skill.name === "string" && !!skill.name &&
    typeof skill.content_sha256 === "string" && !!skill.content_sha256 && (skill.project_id || undefined) === projectId &&
    (kind ? importKind(skill) === kind : !!importKind(skill)) && skill.local_watch === localWatch(skill);
}

export function matchesSkillImport(body: SkillImportInput, result: SkillImportResult) {
  if (!Array.isArray(body?.items) || !body.items.length || !Array.isArray(result?.items) ||
      body.items.length !== result.items.length) return false;
  const kind = "kind" in body ? body.kind : body.commit ? "git" : "local";
  if (kind === "git" && !body.commit) return false;
  if (body.watch_local && (!("kind" in body) || kind !== "local" || body.items.some(item => item.current_id))) return false;
  const received = new Map(result.items.map(skill => [skill?.name, skill]));
  return received.size === body.items.length && body.items.every(item => {
    const skill = received.get(item.name);
    return skill && matchesImport(skill, body.project_id, kind) && skill.id === item.snapshot_id &&
      skill.content_sha256 === item.content_sha256 && skill.commit === body.commit &&
      (item.current_id !== undefined || !!skill.local_watch === !!body.watch_local);
  });
}
