import { createContext, useCallback, useContext, useId, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import type { Decision } from "../../api/types";
import { answerDraftKey } from "../chat/answers";

export type AnswerPlace = "channel" | "subarea" | "summary" | "task" | "list" | "inbox" | "popover" | "composer";
type Entry = { id: string; key: string; place: AnswerPlace; collapsed?: boolean };
type Workspace = {
  current?: Entry;
  register: (entry: Entry) => () => void;
  choose: (entry: Entry) => void;
  locate: (item: Decision) => void;
  saving: ReadonlySet<string>;
  setSaving: (key: string, active: boolean) => void;
};

const AnswerContext = createContext<Workspace | null>(null);
const priority: Record<AnswerPlace, number> = {
  inbox: 6, popover: 6, summary: 5, subarea: 4, channel: 3, task: 2, list: 1, composer: 0,
};

function foreground(place: AnswerPlace) {
  return place === "inbox" || place === "popover";
}

export function AnswerWorkspace({ children, locate }: { children: ReactNode; locate: Workspace["locate"] }) {
  const [entries, setEntries] = useState<Entry[]>([]);
  const [selected, setSelected] = useState<Entry>();
  const [dialogSelection, setDialogSelection] = useState<Entry>();
  const [saving, updateSaving] = useState(new Set<string>());
  const setSaving = useCallback((key: string, active: boolean) => {
    updateSaving(items => {
      const next = new Set(items);
      if (active) next.add(key);
      else next.delete(key);
      return next;
    });
  }, []);
  const register = useCallback((entry: Entry) => {
    setEntries(items => [...items, entry]);
    return () => setEntries(items => items.filter(item => item.id !== entry.id));
  }, []);
  const choose = useCallback((entry: Entry) => {
    const select = foreground(entry.place) ? setDialogSelection : setSelected;
    select(previous => previous?.id === entry.id && previous.key === entry.key ? previous : entry);
  }, []);
  const front = entries.some(item => foreground(item.place));
  const relevant = entries.filter(item => foreground(item.place) === front);
  const preferred = front ? dialogSelection : selected;
  const current = relevant.find(item => item.id === preferred?.id && item.key === preferred.key)
    ?? relevant.find(item => item.key === preferred?.key && !(item.place === "list" && item.collapsed))
    ?? relevant.filter(item => !item.collapsed).reduce<Entry | undefined>((best, item) =>
      !best || priority[item.place] > priority[best.place] ? item : best, undefined);
  return <AnswerContext.Provider value={{ current, register, choose, locate, saving, setSaving }}>{children}</AnswerContext.Provider>;
}

export function useAnswerPlace(decision: Decision | undefined, place: AnswerPlace, ref: RefObject<HTMLElement | null>, focused: boolean | undefined,
  open: boolean, collapsed = false, host?: HTMLElement | null) {
  const workspace = useContext(AnswerContext);
  const register = workspace?.register;
  const choose = workspace?.choose;
  const id = useId();
  const key = decision ? answerDraftKey(decision) : "";
  const active = !workspace || workspace.current?.id === id;
  const transfer = useRef(false);

  useLayoutEffect(() => {
    const node = ref.current;
    if (!node || !register || !key || !open) return;
    let unregister: (() => void) | undefined;
    const update = () => {
      const visible = !node.closest("details:not([open])") && node.checkVisibility?.() !== false;
      if (visible && !unregister) unregister = register({ id, key, place, collapsed });
      if (!visible && unregister) {
        unregister();
        unregister = undefined;
      }
    };
    update();
    const observer = typeof ResizeObserver !== "undefined" ? new ResizeObserver(update) : undefined;
    observer?.observe(node);
    return () => {
      observer?.disconnect();
      unregister?.();
    };
  }, [id, key, place, ref, register, open, collapsed, host]);

  useLayoutEffect(() => {
    if (focused && open && key) choose?.({ id, key, place });
  }, [id, key, place, focused, open, choose]);
  useLayoutEffect(() => {
    if (!active || !transfer.current) return;
    transfer.current = false;
    const node = ref.current;
    const target = node?.querySelector<HTMLElement>("input:checked:not(:disabled), textarea:not([readonly]), .decision-retry button") ?? node;
    target?.focus({ preventScroll: true });
    target?.scrollIntoView?.({ block: "nearest" });
  }, [active, ref]);

  return {
    active,
    saving: workspace?.saving.has(key) ?? false,
    setSaving: (saving: boolean) => workspace?.setSaving(key, saving),
    duplicate: workspace?.current?.key === key,
    locate: workspace && decision?.channel_id && decision.source_message_id ? () => workspace.locate(decision) : undefined,
    retain: () => {
      if (!active || workspace?.current?.id !== id) return;
      choose?.({ id, key, place });
    },
    edit: () => {
      transfer.current = true;
      choose?.({ id, key, place });
    },
  };
}
