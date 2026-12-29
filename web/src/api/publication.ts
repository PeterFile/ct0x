import { t } from "../i18n/remote";
import type { Attempt, Scope } from "./types";

export const publicationActions = {
  get push() { return t("推送分支"); },
  get create() { return t("创建 PR"); },
  get merge() { return t("合并 PR"); },
  get refresh() { return t("刷新 GitHub 状态"); },
  get import() { return t("导回未解决评论"); },
};
export type PublicationAction = keyof typeof publicationActions;
export type RemoteAction = Exclude<PublicationAction, "refresh" | "import">;

export function isPublicationAction(value: unknown): value is PublicationAction {
  return typeof value === "string" && Object.hasOwn(publicationActions, value);
}

export interface Publication extends Scope {
  task_id: string;
  task_revision: number;
  attempt_id: string;
  revision: string;
  repository_key: string;
  repository: string;
  repository_id?: string;
  base: string;
  branch: string;
  parent?: string;
  head: string;
  title: string;
  published_head?: string;
  published_head_tree_id?: string;
  tree?: string;
  remote_head?: string;
  remote_base?: string;
  pull_request?: number;
  pr_state?: "OPEN" | "MERGED" | "CLOSED";
  ci?: string;
  review?: string;
  unresolved: number;
  merge_state?: string;
  merge_method?: string;
  can_merge: boolean;
  action?: PublicationAction;
  status: "ready" | "pending" | "uncertain" | "failed" | "succeeded";
  message?: string;
  version: number;
  updated_at?: string;
  imported: number;
}

export type PublicationPreview = Publication & { preview: RemoteAction; confirmation: string };

function present(value: unknown): value is string {
  return typeof value === "string" && !!value.trim();
}

function count(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0;
}

function commit(value: unknown) {
  return present(value) && /^[0-9a-f]{40}$/.test(value);
}

export function validPublication(value: unknown, attempt: Attempt): value is Publication {
  if (!value || typeof value !== "object") return false;
  const p = value as Partial<Publication>;
  return p.project_id === attempt.project_id && p.channel_id === attempt.channel_id && p.task_id === attempt.task_id &&
    present(p.attempt_id) && count(p.task_revision) && present(p.revision) && present(p.repository_key) && present(p.repository) &&
    /^[A-Za-z0-9][A-Za-z0-9-]{0,38}\/[A-Za-z0-9._-]{1,100}$/.test(p.repository) && !/\/\.{1,2}$/.test(p.repository) &&
    present(p.base) && present(p.branch) && p.branch !== p.base && present(p.title) && commit(p.head) &&
    [p.parent, p.remote_head, p.remote_base, p.published_head, p.tree].every(item => item === undefined || commit(item)) &&
    [p.repository_id, p.published_head_tree_id, p.ci, p.review, p.merge_state, p.merge_method, p.message].every(item => item === undefined || present(item)) &&
    (p.pull_request === undefined ? !p.pr_state : count(p.pull_request) && p.pull_request > 0 &&
      (p.pr_state === "OPEN" || p.pr_state === "MERGED" || p.pr_state === "CLOSED")) &&
    count(p.unresolved) && count(p.imported) && count(p.version) && typeof p.can_merge === "boolean" &&
    (p.action === undefined || isPublicationAction(p.action)) &&
    (p.updated_at === undefined || present(p.updated_at) && Number.isFinite(Date.parse(p.updated_at))) &&
    (p.status === "ready" || p.status === "pending" || p.status === "uncertain" || p.status === "failed" || p.status === "succeeded");
}

function sameTarget(p: Publication, target: Publication) {
  return p.repository_key === target.repository_key && p.repository === target.repository &&
    (!target.repository_id || p.repository_id === target.repository_id) && p.branch === target.branch && p.base === target.base;
}

export function remoteAction(p: Publication, treeID: string): RemoteAction | undefined {
  if (p.status === "pending" || p.status === "uncertain" || p.pr_state === "MERGED" || p.pr_state === "CLOSED") return;
  if (p.published_head_tree_id) {
    if (p.published_head_tree_id !== treeID || p.attempt_id === treeID || !p.repository_id || !p.parent ||
        p.branch !== "worktree/" + p.task_id || !p.version) return;
  } else {
    if (p.attempt_id !== treeID) return p.published_head === p.head && p.remote_head === p.head ? "push" : undefined;
    if (!p.published_head && !p.remote_head && !p.pull_request) return "push";
    if (p.status === "failed" && p.parent && p.head !== p.parent && p.remote_head === p.parent && p.published_head === p.parent) return "push";
  }
  if (p.head !== p.published_head || p.head !== p.remote_head || p.status !== "succeeded") return;
  if (!p.pull_request) return "create";
  if (p.can_merge && p.pr_state === "OPEN" && p.merge_state === "CLEAN" && p.remote_base &&
      (p.merge_method === "MERGE" || p.merge_method === "SQUASH" || p.merge_method === "REBASE") &&
      !p.unresolved && (p.ci === "SUCCESS" || p.ci === "NONE") && (p.review === "APPROVED" || p.review === "NONE")) return "merge";
}

export function matchesPreview(value: unknown, action: RemoteAction, target: Publication, attempt: Attempt, treeID: string): value is PublicationPreview {
  const nextRound = target.attempt_id !== treeID && action === "push";
  const synced = target.published_head_tree_id === treeID;
  return validPublication(value, attempt) && "preview" in value && value.preview === action &&
    "confirmation" in value && present(value.confirmation) && value.attempt_id === (synced ? target.attempt_id : treeID) &&
    value.task_revision === attempt.task_revision && value.published_head_tree_id === target.published_head_tree_id &&
    (!synced || value.task_revision === target.task_revision && value.title === target.title && value.tree === target.tree) &&
    sameTarget(value, target) && value.version === target.version && value.pull_request === target.pull_request &&
    value.remote_base === target.remote_base && value.remote_head === target.remote_head && value.published_head === target.published_head &&
    (action !== "merge" || value.merge_method === target.merge_method) &&
    value.pr_state === target.pr_state &&
    (nextRound ? (!value.parent || value.parent === target.head) && value.head !== target.head && value.status !== "pending" && value.status !== "uncertain" :
      value.revision === target.revision && value.head === target.head && value.parent === target.parent && remoteAction(value, treeID) === action);
}

export function matchesPublicationReceipt(value: unknown, action: PublicationAction, target: Publication, attempt: Attempt) {
  if (!validPublication(value, attempt) || value.action !== action || !sameTarget(value, target) ||
      value.attempt_id !== target.attempt_id || value.task_revision !== target.task_revision || value.revision !== target.revision ||
      value.head !== target.head || value.parent !== target.parent || value.version <= target.version || value.status === "ready" ||
      target.published_head_tree_id && (value.tree !== target.tree || value.title !== target.title ||
        value.published_head_tree_id && value.published_head_tree_id !== target.published_head_tree_id) ||
      (target.pull_request && value.pull_request !== target.pull_request)) return false;
  if (value.status !== "succeeded") return true;
  if (action === "merge") return value.pr_state === "MERGED";
  if (action === "push" || action === "create") {
    return value.published_head === value.head && value.remote_head === value.head &&
      (action === "push" || !!value.pull_request && (value.pr_state === "OPEN" || value.pr_state === "MERGED"));
  }
  return true;
}
