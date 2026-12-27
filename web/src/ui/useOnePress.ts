import { useEffect, type RefObject } from "react";

const repeatWindow = 500;

export function useOnePress(root: RefObject<HTMLElement | null>) {
  useEffect(() => {
    let last = { on: null as Element | null, here: false, at: 0, x: 0, y: 0 };
    const press = (e: MouseEvent) => {
      if (!e.detail || !e.isTrusted) return;
      const el = e.target;
      if (!(el instanceof Element)) return;
      const here = !!root.current?.contains(el);
      const { on, at, x, y } = last;
      const quick = e.timeStamp - at < repeatWindow && Math.hypot(e.clientX - x, e.clientY - y) < 20;
      if (on && (here || last.here) && quick && !on.contains(el) && !on.contains(document.elementFromPoint(x, y))) {
        e.preventDefault();
        e.stopPropagation();
      } else if (e.type === "click") {
        last = { on: el.closest("a, button, input, label, [role]") ?? el, here, at: e.timeStamp, x: e.clientX, y: e.clientY };
      }
    };
    let enter = { on: null as Element | null, here: false };
    const key = (e: KeyboardEvent) => {
      if (e.key !== "Enter" || e.isComposing || e.keyCode === 229) return;
      const el = e.target;
      if (!(el instanceof Element)) return;
      const here = !!root.current?.contains(el);
      if (!e.repeat) enter = { on: el, here };
      else if ((here || enter.here) && !(el === enter.on && el.tagName === "TEXTAREA")) {
        e.preventDefault();
        e.stopPropagation();
      }
    };
    const off = new AbortController();
    const to = { capture: true, signal: off.signal };
    window.addEventListener("mousedown", press, to);
    window.addEventListener("click", press, to);
    window.addEventListener("keydown", key, to);

    return () => {
      if (last.here || enter.here) setTimeout(() => off.abort(), repeatWindow);
      else off.abort();
    };
  }, [root]);
}
