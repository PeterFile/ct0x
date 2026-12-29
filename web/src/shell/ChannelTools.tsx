import { useEffect, useEffectEvent, useLayoutEffect, useRef } from "react";

export function useChannelSearch(enabled: boolean, open: boolean, onChange: (open: boolean) => void) {
  const historyInput = useRef<HTMLInputElement>(null);
  const origin = useRef<HTMLElement | null>(null);
  const restore = useRef(false);

  function openSearch(trigger: HTMLElement | null) {
    if (historyInput.current) {
      historyInput.current.focus({ preventScroll: true });
      historyInput.current.select();
      return;
    }
    origin.current = trigger;
    onChange(true);
  }

  function closeSearch() {
    restore.current = true;
    onChange(false);
  }

  useLayoutEffect(() => {
    if (open) {
      historyInput.current?.select();
      return;
    }
    if (restore.current && origin.current?.isConnected) origin.current.focus({ preventScroll: true });
    restore.current = false;
    origin.current = null;
  }, [open]);

  const find = useEffectEvent((event: KeyboardEvent) => {
    if (!enabled || event.defaultPrevented || event.isComposing || event.keyCode === 229 ||
      event.ctrlKey === event.metaKey || event.altKey || event.shiftKey || event.key.toLowerCase() !== "f") return;
    const target = event.target instanceof Element ? event.target : document.activeElement;
    if (document.querySelector("dialog[open]") || target?.closest('dialog, [role="dialog"], [role="menu"], [role="listbox"], #project-list, .xterm')) return;
    if (!target?.closest(".history-search") && target?.closest('#channel-context, [role="search"], [type="search"]')) return;
    event.preventDefault();
    openSearch(target instanceof HTMLElement ? target : null);
  });

  useEffect(() => {
    if (!enabled) return;
    const listen = (event: KeyboardEvent) => find(event);
    window.addEventListener("keydown", listen);
    return () => window.removeEventListener("keydown", listen);
  }, [enabled]);

  return { historyInput, openSearch, closeSearch };
}
