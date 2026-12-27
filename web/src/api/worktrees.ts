import type { Attempt, RepositoryWorktree, Worktree, WorktreeSync, WorktreeSyncResult } from "./types";

export type WorktreeOwner = Pick<Attempt, "id" | "project_id" | "channel_id" | "task_id" | "task_revision"> & {
  repository_id?: string;
  sync?: Pick<WorktreeSyncResult, "previous_tree_id" | "target_commit">;
};

export function worktreeOwner(attempt: Attempt, tree: RepositoryWorktree): WorktreeOwner {
  const { id, project_id, channel_id, task_id, task_revision } = attempt;
  return { id, project_id, channel_id, task_id, task_revision, repository_id: tree.repository_id || project_id };
}

export type WorktreeCopy = RepositoryWorktree & {
  current: boolean;
  copy?: "original" | WorktreeSync["status"];
  sync?: WorktreeSync;
};

function validState(tree: Worktree | null) {
  return tree?.state === "active" || tree?.state === "released";
}

function present(value: unknown): value is string {
  return typeof value === "string" && !!value.trim();
}

export function worktreeCopies(attempt: Attempt) {
  const { repository_worktrees: trees = [], worktree_syncs: syncs = [] } = attempt;
  if (!Array.isArray(trees) || !Array.isArray(syncs) ||
    trees.length && (trees[0]?.id !== attempt.id || trees[0].worktree?.state !== attempt.worktree?.state) ||
    !trees.every(tree => present(tree?.id) && present(tree.repository_id) && present(tree.name)) ||
    new Set(trees.map(tree => tree.repository_id)).size !== trees.length) return;

  const originals = trees.length ? trees :
    attempt.worktree ? [{ id: attempt.id, repository_id: "", name: "", worktree: attempt.worktree }] : [];
  const ids = new Set(originals.map(tree => tree.id));
  if (ids.size !== originals.length || originals.some(tree => tree.worktree && !validState(tree.worktree)) ||
      syncs.some(sync => !sync || sync.attempt_id !== attempt.id)) return;
  const copies: WorktreeCopy[] = [];
  for (const original of originals) {
    const repository = original.repository_id || attempt.project_id;
    const versions = syncs.filter(sync => sync.repository_id === repository);
    let previous = original.id;
    let pending = false;
    let current: WorktreeSync | undefined;
    for (const sync of versions) {
      if (!original.worktree || current && sync.status !== "pending" || pending ||
          sync.previous_tree_id !== previous || !present(sync.tree_id) || ids.has(sync.tree_id) ||
          !validState(sync.worktree) || !present(sync.target_commit) ||
          sync.worktree.base_commit && sync.worktree.base_commit !== sync.target_commit) return;
      ids.add(sync.tree_id);
      if (sync.status === "pending") {
        if (sync.revision !== "") return;
        pending = sync.worktree.state === "active";
      } else {
        if (!present(sync.revision) || sync.status !== "current" && sync.status !== "superseded") return;
        previous = sync.tree_id;
        if (sync.status === "current") current = sync;
      }
    }
    if (previous !== original.id && !current) return;
    for (const sync of versions.reverse()) {
      copies.push({ id: sync.tree_id, name: original.name, repository_id: repository, worktree: sync.worktree,
        current: !pending && sync === current, copy: sync.status, sync });
    }
    copies.push({ ...original, current: !pending && !current, copy: versions.length ? "original" : undefined });
  }
  return copies.length === originals.length + syncs.length ? copies : undefined;
}

export function matchesOwner(attempt: Attempt, owner: WorktreeOwner) {
  return owner.id === attempt.id && owner.project_id === attempt.project_id && owner.channel_id === attempt.channel_id &&
    owner.task_id === attempt.task_id && owner.task_revision === attempt.task_revision;
}

export function validSyncRequest(owner: WorktreeOwner | undefined, body: unknown, path: string) {
  return !!owner?.sync && present(owner.id) && present(owner.task_id) && present(owner.project_id) && present(owner.channel_id) &&
    Number.isSafeInteger(owner.task_revision) && present(owner.repository_id) && present(owner.sync.previous_tree_id) &&
    present(owner.sync.target_commit) && path === "/api/v1/projects/" + encodeURIComponent(owner.project_id) +
      "/attempts/" + encodeURIComponent(owner.sync.previous_tree_id) + "/worktree/sync" &&
    !!body && typeof body === "object" && "revision" in body && present(body.revision) &&
    "merge_version" in body && present(body.merge_version);
}

export function matchesSyncReceipt(value: unknown, owner: WorktreeOwner, revision: string): value is WorktreeSyncResult {
  return !!owner.sync && !!value && typeof value === "object" &&
    "attempt_id" in value && value.attempt_id === owner.id && "repository_id" in value && value.repository_id === owner.repository_id &&
    "previous_tree_id" in value && value.previous_tree_id === owner.sync.previous_tree_id &&
    "tree_id" in value && present(value.tree_id) && value.tree_id !== value.previous_tree_id && value.tree_id !== owner.id &&
    "target_commit" in value && value.target_commit === owner.sync.target_commit &&
    "revision" in value && present(value.revision) && value.revision !== revision;
}

export function releasedWorktree(attempt: Attempt | undefined, treeID: string, owner?: WorktreeOwner) {
  if (!attempt?.id || owner && !matchesOwner(attempt, owner)) return false;
  const target = worktreeCopies(attempt)?.find(tree => tree.id === treeID);
  const repository = target?.repository_id || (target?.copy ? attempt.project_id : undefined);
  return target?.worktree?.state === "released" && (!owner || owner.repository_id === repository) && (!target.sync || !!owner);
}
