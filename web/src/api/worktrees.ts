import type { Attempt, RepositoryWorktree } from "./types";

export type WorktreeOwner = Pick<Attempt, "id" | "project_id" | "channel_id" | "task_id" | "task_revision"> & {
  repository_id?: string;
};

export function worktreeOwner(attempt: Attempt, tree: RepositoryWorktree): WorktreeOwner {
  const { id, project_id, channel_id, task_id, task_revision } = attempt;
  return { id, project_id, channel_id, task_id, task_revision, repository_id: tree.repository_id };
}

export function validTreeList(attempt: Attempt) {
  const trees = attempt.repository_worktrees;
  return trees === undefined || Array.isArray(trees) && (
    trees.length === 0 || trees[0]?.id === attempt.id && trees[0].worktree?.state === attempt.worktree?.state &&
    trees.every(tree => !!tree?.id && !!tree.repository_id && !!tree.name &&
      (!tree.worktree || tree.worktree.state === "active" || tree.worktree.state === "released")) &&
    new Set(trees.map(tree => tree.id)).size === trees.length && new Set(trees.map(tree => tree.repository_id)).size === trees.length
  );
}

export function releasedWorktree(attempt: Attempt | undefined, treeID: string, owner?: WorktreeOwner) {
  if (!attempt?.id || !validTreeList(attempt)) return false;
  if (owner && (owner.id !== attempt.id || owner.project_id !== attempt.project_id || owner.channel_id !== attempt.channel_id ||
      owner.task_id !== attempt.task_id || owner.task_revision !== attempt.task_revision)) return false;
  if (!attempt.repository_worktrees?.length) return !owner?.repository_id && attempt.id === treeID && attempt.worktree?.state === "released";
  const target = attempt.repository_worktrees.find(tree => tree.id === treeID);
  return target?.worktree?.state === "released" && (!owner || owner.repository_id === target.repository_id);
}
