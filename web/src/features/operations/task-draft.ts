import { useState, useSyncExternalStore } from "react";
import type { DependencyInput, Task, TaskInput } from "../../api/types";
import type { TaskSource } from "./TaskSources";
import type { ChannelSelection } from "./ChannelScopePicker";

export type TaskDraft = Omit<TaskInput, "dependencies" | "acceptance"> & {
  selection?: ChannelSelection;
  upstream?: Pick<Task, "id" | "title">;
  condition?: DependencyInput["ready_when"];
  pinVersion?: boolean;
  versionKey?: string;
  versionPage?: string;
  expanded?: boolean;
  showOptions?: boolean;
  source?: TaskSource;
  scrollTop?: number;
  cursor?: { field: string; start: number; end: number };
  submitted?: string;
};

function createTaskDrafts() {
  const items = new Map<string, TaskDraft>();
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

  return { items, save, clear, subscribe };
}

export function useTaskDrafts() {
  const [drafts] = useState(createTaskDrafts);
  useSyncExternalStore(drafts.subscribe, () => drafts.items.size, () => 0);
  return drafts;
}

export type TaskDrafts = ReturnType<typeof useTaskDrafts>;
