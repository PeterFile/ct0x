import { createContext, useContext, useLayoutEffect, useRef, useSyncExternalStore } from "react";
import type { LiveRunActivity } from "../../api/liveActivity";

export function progressKey(run: LiveRunActivity) {
  return JSON.stringify([run.turn_id, run.member_id, run.subarea_id, run.attempt_id]);
}

export function createProgressVisibility() {
  const entries = new Map<Element, { turn: string; step?: string }>();
  const listeners = new Set<() => void>();
  return {
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => { listeners.delete(listener); };
    },
    has(key: string) {
      for (const entry of entries.values()) if (entry.turn === key || entry.step === key) return true;
      return false;
    },
    update(node: Element, turn?: string, step?: string) {
      const previous = entries.get(node);
      if (turn === previous?.turn && step === previous?.step) return;
      if (turn) entries.set(node, { turn, step });
      else entries.delete(node);
      for (const listener of listeners) listener();
    },
  };
}

export const ProgressVisibility = createContext<ReturnType<typeof createProgressVisibility> | null>(null);
const unsubscribe = () => () => {};

export function useVisibleProgress(key?: string) {
  const registry = useContext(ProgressVisibility);
  return useSyncExternalStore(key && registry ? registry.subscribe : unsubscribe, () => !!key && !!registry?.has(key));
}

export function useProgressSource(turn?: string, step?: string) {
  const ref = useRef<HTMLButtonElement>(null);
  const registry = useContext(ProgressVisibility);
  useLayoutEffect(() => {
    const button = ref.current;
    const row = button?.closest(".live-progress");
    if (!turn || !registry || !button || !row || typeof IntersectionObserver === "undefined") return;
    const action = button.querySelector(".live-step-action");
    let visible = false;
    const update = () => {
      const full = visible && action && action.clientWidth > 0 && action.scrollWidth <= action.clientWidth;
      registry.update(button, visible ? turn : undefined, full ? step : undefined);
    };
    const observer = new IntersectionObserver(([entry]) => {
      visible = entry.isIntersecting && entry.intersectionRatio >= 0.999 && entry.intersectionRect.width > 0;
      update();
    }, { threshold: 0.999 });
    observer.observe(row);
    const resize = typeof ResizeObserver !== "undefined" && new ResizeObserver(update);
    if (resize && action) resize.observe(action);
    return () => {
      observer.disconnect();
      if (resize) resize.disconnect();
      registry.update(button);
    };
  }, [registry, turn, step]);
  return ref;
}
