import { useLayoutEffect, useRef, useState, type PointerEvent } from "react";

type Point = { x: number; y: number };
type Target = { id: string; trigger: HTMLButtonElement; focus: boolean };
type Pending = { row: HTMLElement | null; timer: number; deadline?: number; safe?: boolean };

function headingToPanel(from: Point, to: Point, panel: HTMLElement) {
  const bounds = panel.getBoundingClientRect();
  const edge = panel.dataset.side === "left" ? bounds.right : bounds.left;
  const fraction = (to.x - from.x) / (edge - from.x);
  return fraction > 0 && fraction <= 1 &&
    to.y >= from.y + (bounds.top - from.y) * fraction &&
    to.y <= from.y + (bounds.bottom - from.y) * fraction;
}

export function useContextSubmenu() {
  const [active, setActive] = useState<Target>();
  const panel = useRef<HTMLDivElement>(null);
  const previous = useRef<Point | undefined>(undefined);
  const pending = useRef<Pending | undefined>(undefined);

  function cancel() {
    window.clearTimeout(pending.current?.timer);
    pending.current = undefined;
  }

  useLayoutEffect(() => cancel, []);

  function change(next?: Target, restore = false) {
    cancel();
    if (restore || panel.current?.contains(document.activeElement)) active?.trigger.focus({ preventScroll: true });
    setActive(next);
  }

  function hover(event: PointerEvent<HTMLElement>, id?: string) {
    if (event.pointerType === "touch" || event.buttons) return;
    const row = event.currentTarget;
    const from = previous.current;
    const to = { x: event.clientX, y: event.clientY };
    previous.current = to;
    if (id === active?.id) return cancel();
    const wait = pending.current;
    if (wait?.row === row && from?.x === to.x && from.y === to.y) return;
    const safe = from && panel.current && headingToPanel(from, to, panel.current);
    if (wait?.row === row && !!wait.safe === !!safe) return;
    const deadline = wait?.deadline ?? Date.now() + 1200;
    const remaining = Math.max(0, deadline - Date.now());
    const delay = safe ? remaining : active ? Math.min(180, remaining) : 220;
    cancel();
    pending.current = { row, deadline, safe: !!safe, timer: window.setTimeout(() => {
      const trigger = row.querySelector<HTMLButtonElement>('button[aria-haspopup="menu"]:enabled');
      change(id && trigger?.isConnected ? { id, trigger, focus: false } : undefined);
    }, delay) };
  }

  function leave(event: PointerEvent) {
    if (event.pointerType === "touch") return;
    cancel();
    previous.current = undefined;
    if (active) pending.current = { row: null, timer: window.setTimeout(() => change(), 360) };
  }

  return { active, panel, hover, leave, cancel, change };
}
