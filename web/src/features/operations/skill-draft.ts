import { useState, useSyncExternalStore } from "react";
import type { SkillInput } from "../../api/types";

type Draft = Pick<SkillInput, "name" | "content"> & { pending?: boolean; rejected?: boolean; submitted?: SkillInput };
const blank: Draft = { name: "", content: "" };

function draftKey({ project_id, channel_id }: Partial<SkillInput>) {
  return JSON.stringify([project_id, channel_id]);
}

export function createSkillDrafts() {
  const items = new Map<string, Draft>();
  const listeners = new Set<() => void>();
  function subscribe(listener: () => void) {
    listeners.add(listener);
    return () => listeners.delete(listener);
  }
  function save(key: string, draft: Draft) {
    if (draft.content || draft.name) items.set(key, draft);
    else items.delete(key);
    listeners.forEach(listener => listener());
  }
  function clear(sent: SkillInput) {
    if (sent?.promote_from || !sent?.channel_id) return;
    const key = draftKey(sent);
    const prior = items.get(key)?.submitted;
    if (prior && prior.name === sent.name && prior.content === sent.content) save(key, blank);
  }
  return { items, subscribe, save, clear };
}

export type SkillDrafts = ReturnType<typeof createSkillDrafts>;

export function useSkillDraft(scope?: Partial<SkillInput>, shared?: SkillDrafts) {
  const [local] = useState(createSkillDrafts);
  const store = shared ?? local;
  const key = draftKey(scope ?? {});
  const draft = useSyncExternalStore(store.subscribe, () => store.items.get(key) ?? blank);
  return { draft, save: (next: Draft) => store.save(key, next), clear: store.clear };
}
