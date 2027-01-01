import { useState, useSyncExternalStore } from "react";
import type { TaskInput, WorkInput } from "../../api/types";
import type { TaskSource } from "./TaskSources";

export type TaskDraft = Omit<TaskInput, "requirement"> & {
  showOptions?: boolean;
  budgetUSD?: string;
  source?: TaskSource;
  sourceOpen?: boolean;
  preview?: string;
  before?: string;
  scrollTop?: number;
  cursor?: { field: string; start: number; end: number };
  submitted?: string;
};

export type WorkDraft = WorkInput & {
  authority: string;
  submitted?: string;
};

export type CollaborationDraft = {
  authority: string;
  member?: string;
  reselect?: boolean;
  text: string;
  submitted?: string;
};

export function hasTaskContent(draft?: TaskDraft) {
  return !!draft && !!(draft.title || draft.description || draft.budgetUSD || draft.assignee_member_id || draft.depends_on?.length ||
    draft.repository_ids?.length || draft.kind === "coding" || draft.source || draft.preview);
}

function createTaskDrafts() {
  const items = new Map<string, TaskDraft>();
  const inputs = new Map<string, WorkDraft>();
  const collaboration = new Map<string, CollaborationDraft>();
  const listeners = new Set<() => void>();
  function subscribe(listener: () => void) {
    listeners.add(listener);
    return () => listeners.delete(listener);
  }

  function save(path: string, draft: TaskDraft) {
    items.set(path, draft);
    listeners.forEach(listener => listener());
  }

  function clear(path: string, sent?: unknown) {
    if (sent !== undefined && items.get(path)?.submitted !== JSON.stringify(sent)) return false;
    if (!items.delete(path)) return false;
    listeners.forEach(listener => listener());
    return true;
  }

  function saveInput(path: string, draft: WorkDraft) {
    if (draft.content || draft.constraint) inputs.set(path, draft);
    else inputs.delete(path);
    listeners.forEach(listener => listener());
  }

  function clearInput(path: string, sent: unknown) {
    if (inputs.get(path)?.submitted !== JSON.stringify(sent)) return;
    inputs.delete(path);
    listeners.forEach(listener => listener());
  }

  function saveCollaboration(path: string, entry: CollaborationDraft) {
    if (entry.text || entry.member) collaboration.set(path, entry);
    else collaboration.delete(path);
    listeners.forEach(listener => listener());
  }

  function clearCollaboration(path: string, sent: unknown) {
    if (collaboration.get(path)?.submitted !== JSON.stringify(sent)) return;
    collaboration.delete(path);
    listeners.forEach(listener => listener());
  }

  return { items, inputs, collaboration, save, clear, saveInput, clearInput, saveCollaboration, clearCollaboration, subscribe };
}

export function useTaskDrafts() {
  const [drafts] = useState(createTaskDrafts);
  useSyncExternalStore(drafts.subscribe, () => Array.from(drafts.items.values()).filter(hasTaskContent).length, () => 0);
  return drafts;
}

export type TaskDrafts = ReturnType<typeof useTaskDrafts>;
