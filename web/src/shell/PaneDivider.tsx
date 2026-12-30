import { useLayoutEffect, useRef } from "react";
import { t } from "../i18n/shell";
import { readLocal, removeLocal, writeLocal } from "../api/client";

export function PaneDivider({ pane }: { pane: "subarea" | "context" }) {
  const handle = useRef<HTMLDivElement>(null);
  const drag = useRef<{ id: number; x: number; width: number } | undefined>(undefined);
  const id = pane === "subarea" ? "subarea-split" : "channel-context";
  const label = pane === "subarea" ? t("调整子区宽度") : t("调整右栏宽度");
  const property = "--preferred-" + pane;
  const storageKey = "aw:v1:pane-width:" + pane;
  const minWidth = pane === "subarea" ? 320 : 288;

  useLayoutEffect(() => {
    const width = readLocal<unknown>(storageKey, null);
    if (typeof width === "number" && Number.isFinite(width) && width >= minWidth) {
      handle.current?.parentElement?.style.setProperty(property, width + "px");
    }
  }, [minWidth, property, storageKey]);

  function remember(reset = false) {
    const target = document.getElementById(id);
    try {
      if (reset) removeLocal(storageKey);
      else if (target && target.offsetWidth >= minWidth) writeLocal(storageKey, target.offsetWidth);
    } catch {
      return;
    }
  }

  useLayoutEffect(() => {
    const node = handle.current;
    const target = document.getElementById(id);
    if (!node || !target || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(() => {
      const width = target.offsetWidth;
      node.setAttribute("aria-valuenow", String(width));
      node.setAttribute("aria-valuetext", t("{0} 像素", width));
      node.setAttribute("aria-valuemax", String(node.parentElement!.clientWidth));
    });
    observer.observe(target);
    observer.observe(node.parentElement!);
    return () => observer.disconnect();
  }, [id, label]);

  function resize(width?: number) {
    const main = handle.current?.parentElement;
    if (!main) return;
    if (width === undefined) main.style.removeProperty(property);
    else main.style.setProperty(property, Math.max(minWidth, Math.min(main.clientWidth, width)) + "px");
  }

  return <div ref={handle} className="pane-divider" data-pane={pane} role="separator" tabIndex={0}
    aria-label={label} aria-controls={id} aria-orientation="vertical" aria-valuemin={minWidth}
    aria-description={t("左右方向键每次调整 16 像素，按 Enter 或双击复位")}
    onDoubleClick={() => { resize(); remember(true); }}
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
    onLostPointerCapture={event => {
      if (drag.current?.id !== event.pointerId) return;
      drag.current = undefined;
      remember();
    }}
    onKeyDown={event => {
      const target = document.getElementById(id);
      if (!target || !["ArrowLeft", "ArrowRight", "Enter"].includes(event.key)) return;
      event.preventDefault();
      resize(event.key === "Enter" ? undefined : target.offsetWidth + (event.key === "ArrowLeft" ? 16 : -16));
      remember(event.key === "Enter");
    }} />;
}
