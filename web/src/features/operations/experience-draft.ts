import { useState, useSyncExternalStore } from "react";
import type { ExperienceInput, Message, Scope, Task, WorkReport } from "../../api/types";

type Candidate = { message: Message; location: string; author: string };
export type MessageSelection = { subarea?: string; original?: Candidate; confirmed?: Candidate };
export type WorkSelection = { task?: Task; report?: WorkReport };
type Fields = Pick<ExperienceInput, "problem" | "decision" | "component" | "applicable_version" | "conditions">;
type Content = Fields & MessageSelection & WorkSelection;
type Draft = Content & { pending?: boolean; rejected?: boolean; submitted?: ExperienceInput };
const empty: Draft = { problem: "", decision: "", component: "", applicable_version: "" };

function draftKey(scope: Scope) {
  return JSON.stringify([scope.project_id, scope.channel_id]);
}

function hasContent(draft: Content) {
  return !!(draft.problem || draft.decision || draft.component || draft.applicable_version || draft.conditions ||
    draft.original || draft.confirmed || draft.task || draft.report);
}

export function createExperienceDrafts() {
  const entries = new Map<string, Draft>();
  const listeners = new Set<() => void>();
  function subscribe(listener: () => void) {
    listeners.add(listener);
    return () => listeners.delete(listener);
  }
  function save(key: string, draft: Draft) {
    if (draft.subarea || hasContent(draft)) entries.set(key, draft);
    else entries.delete(key);
    listeners.forEach(listener => listener());
  }
  function clear(project: string, sent: ExperienceInput) {
    if (!sent?.channel_id || !sent.original_message_id) return;
    const key = draftKey({ project_id: project, channel_id: sent.channel_id });
    const prior = entries.get(key)?.submitted;
    if (prior && JSON.stringify(prior) === JSON.stringify(sent)) save(key, empty);
  }
  return { entries, subscribe, save, clear };
}

export type ExperienceDrafts = ReturnType<typeof createExperienceDrafts>;

export function useExperienceDraft(scope: Scope, shared?: ExperienceDrafts) {
  const [local] = useState(createExperienceDrafts);
  const store = shared ?? local;
  const key = draftKey(scope);
  const draft = useSyncExternalStore(store.subscribe, () => store.entries.get(key) ?? empty);
  function edit(patch: Partial<Content>) {
    const current = store.entries.get(key) ?? empty;
    if (current.pending) return;
    const browsing = Object.keys(patch).length === 1 && "subarea" in patch;
    store.save(key, browsing ? { ...current, ...patch } : { ...current, ...patch, submitted: undefined, rejected: false });
  }
  function submit(body: ExperienceInput) {
    store.save(key, { ...draft, pending: true, submitted: body, rejected: false });
  }
  function fail(body: ExperienceInput, rejected: boolean) {
    if (store.entries.get(key)?.submitted === body) {
      store.save(key, { ...draft, pending: false, rejected, submitted: rejected ? undefined : body });
    }
  }
  return { draft, dirty: hasContent(draft), edit, submit, fail, clear: store.clear, discard: () => store.save(key, empty) };
}
