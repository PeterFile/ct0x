import { useLayoutEffect, useRef } from "react";

export function PaneDivider({ pane }: { pane: "subarea" | "context" }) {
  const handle = useRef<HTMLDivElement>(null);
  const drag = useRef<{ id: number; x: number; width: number } | undefined>(undefined);
  const id = pane === "subarea" ? "subarea-split" : "channel-context";
  const label = pane === "subarea" ? "调整子区宽度" : "调整右栏宽度";
  const property = "--preferred-" + pane;

  useLayoutEffect(() => {
    const node = handle.current;
    const target = document.getElementById(id);
    if (!node || !target || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(() => {
      const width = target.offsetWidth;
      node.setAttribute("aria-valuenow", String(width));
      node.setAttribute("aria-valuetext", width + " 像素");
      node.setAttribute("aria-valuemax", String(node.parentElement!.clientWidth));
    });
    observer.observe(target);
    observer.observe(node.parentElement!);
    return () => observer.disconnect();
  }, [id]);

  function resize(width?: number) {
    const main = handle.current?.parentElement;
    if (!main) return;
    if (width === undefined) main.style.removeProperty(property);
    else main.style.setProperty(property, Math.max(288, Math.min(main.clientWidth, width)) + "px");
  }

  return <div ref={handle} className="pane-divider" data-pane={pane} role="separator" tabIndex={0}
    aria-label={label} aria-controls={id} aria-orientation="vertical" aria-valuemin={288}
    title={label + "，双击恢复默认宽度"}
    onDoubleClick={() => resize()}
    onPointerDown={event => {
      const target = document.getElementById(id);
      if (!target || event.button !== 0 || !event.isPrimary) return;
      event.preventDefault();
      event.currentTarget.setPointerCapture(event.pointerId);
      drag.current = { id: event.pointerId, x: event.clientX, width: target.offsetWidth };
    }}
    onPointerMove={event => {
      const start = drag.current;
      if (start?.id === event.pointerId) resize(start.width + start.x - event.clientX);
    }}
    onLostPointerCapture={() => { drag.current = undefined; }}
    onKeyDown={event => {
      const target = document.getElementById(id);
      if (!target || !["ArrowLeft", "ArrowRight", "Enter"].includes(event.key)) return;
      event.preventDefault();
      resize(event.key === "Enter" ? undefined : target.offsetWidth + (event.key === "ArrowLeft" ? 16 : -16));
    }} />;
}
