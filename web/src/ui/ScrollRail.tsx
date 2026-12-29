import { t } from "../i18n/ui";
import { useLayoutEffect, useRef, useState } from "react";
import { observeAutoHide, scrollRailMedia, scrollRevealMs, scrollThumb } from "./scrollThumb";
import "./scroll-rail.css";

export type ScrollMark = {
  id: string;
  target: HTMLElement;
  preview: () => string;
  jump: () => void;
};

type Props = { mode: "menu" } | {
  mode: "hit" | "turn";
  marks: (list: HTMLElement) => ScrollMark[];
};

type Marker = ScrollMark & { top: number; height: number };

function showHint(bubble: HTMLElement, text: string, y: number) {
  if (bubble.textContent !== text) bubble.textContent = text;
  bubble.hidden = false;
  const half = bubble.offsetHeight / 2;
  bubble.style.top = `clamp(${half}px, ${y}px, 100% - ${half}px)`;
}

export function ScrollRail(props: Props) {
  const { mode } = props;
  const marks = props.mode === "menu" ? undefined : props.marks;
  const latest = useRef(marks);
  const refresh = useRef<() => void>(undefined);
  useLayoutEffect(() => {
    latest.current = marks;
    refresh.current?.();
  }, [marks]);
  const rail = useRef<HTMLDivElement>(null);
  const track = useRef<HTMLDivElement>(null);
  const thumb = useRef<HTMLDivElement>(null);
  const hint = useRef<HTMLDivElement>(null);
  const [markers, setMarkers] = useState<Marker[]>([]);

  useLayoutEffect(() => {
    const host = rail.current!;
    const list = host.parentElement!;
    const bar = track.current!;
    const handle = thumb.current!;
    const bubble = hint.current!;
    const media = window.matchMedia?.(scrollRailMedia);
    if (!media || typeof ResizeObserver === "undefined") return;

    const stop = observeAutoHide(auto => { host.dataset.auto = String(auto); });
    let geometry = { range: 0, travel: 0, length: 0 };
    let drag: { id: number; y: number; offset: number } | undefined;
    let groups: { top: number; text: string }[] = [];
    let timer: number | undefined;
    function paint() {
      if (host.hidden) return;
      const { range, travel, length } = geometry;
      if (range <= 0) return;
      const top = Math.min(1, Math.max(0, list.scrollTop / range)) * travel;
      handle.style.transform = `translateY(${top}px)`;
      if (drag && groups.length) {
        const group = groups.find(item => item.top <= list.scrollTop + 1) ?? groups.at(-1)!;
        showHint(bubble, group.text, top + length / 2);
      }
    }

    function measure() {
      const enabled = media?.matches && list.clientHeight > 0;
      if (!enabled) {
        host.hidden = true;
        delete list.dataset.rail;
        release();
        return;
      }
      if (list.dataset.rail !== mode) list.dataset.rail = mode;
      const margin = mode === "menu" ? 6 : 3;
      const inset = mode === "turn" ? parseFloat(getComputedStyle(list).paddingTop) || 0 : 0;
      const height = list.clientHeight - inset;
      const size = Math.max(0, height - 2 * margin);
      bar.style.height = `${size}px`;
      bubble.style.maxHeight = `${size}px`;
      const content = list.scrollHeight - inset;
      geometry = scrollThumb(height, content, size);
      host.hidden = geometry.range <= 0 || !size;
      if (host.hidden) { release(); return; }
      handle.style.height = `${geometry.length}px`;
      if (latest.current) {
        const origin = list.getBoundingClientRect().top + inset - list.scrollTop;
        const offset = (node: HTMLElement) => node.getBoundingClientRect().top - origin;
        const targets = latest.current(list);
        const height = Math.min(8, size / Math.max(targets.length, 1));
        let next = height / 2;
        setMarkers(targets.map((mark, index) => {
          const end = size - (targets.length - index - .5) * height;
          const top = Math.max(next, Math.min(end, offset(mark.target) / content * size));
          next = top + height;
          return { ...mark, top, height };
        }));
        groups = Array.from(list.querySelectorAll<HTMLElement>("[data-scroll-group]"),
          node => ({ text: node.dataset.scrollGroup!, top: offset(node) })).reverse();
      }
      paint();
    }

    function onScroll() {
      paint();
      if (mode === "turn") return;
      list.dataset.scrolling = "true";
      window.clearTimeout(timer);
      timer = window.setTimeout(() => { delete list.dataset.scrolling; }, scrollRevealMs);
    }

    function down(event: PointerEvent) {
      if (event.button !== 0 || drag || (event.target !== bar && event.target !== handle)) return;
      event.preventDefault();
      bar.setPointerCapture(event.pointerId);
      if (event.target === bar) {
        const y = event.clientY - bar.getBoundingClientRect().top - geometry.length / 2;
        list.scrollTop = Math.max(0, Math.min(1, y / geometry.travel)) * geometry.range;
      }
      drag = { id: event.pointerId, y: event.clientY, offset: list.scrollTop };
      bar.dataset.dragging = "true";
      paint();
    }

    function move(event: PointerEvent) {
      if (!drag || event.pointerId !== drag.id || !geometry.travel) return;
      const next = drag.offset + (event.clientY - drag.y) * geometry.range / geometry.travel;
      list.scrollTop = Math.max(0, Math.min(geometry.range, next));
      paint();
    }

    function release() {
      drag = undefined;
      delete bar.dataset.dragging;
      bubble.hidden = true;
    }

    const resize = new ResizeObserver(measure);
    function observe() {
      resize.disconnect();
      resize.observe(list);
      for (const item of list.children) if (item !== host) resize.observe(item);
      measure();
    }
    refresh.current = measure;
    observe();
    const changes = new MutationObserver(observe);
    changes.observe(list, { childList: true });
    const events = new AbortController();
    const options = { signal: events.signal };
    media.addEventListener?.("change", measure, options);
    list.addEventListener("scroll", onScroll, options);
    bar.addEventListener("pointerdown", down, options);
    bar.addEventListener("pointermove", move, options);
    bar.addEventListener("lostpointercapture", release, options);
    window.addEventListener("blur", release, options);
    return () => {
      events.abort();
      refresh.current = undefined;
      resize.disconnect();
      changes.disconnect();
      window.clearTimeout(timer);
      stop();
      delete list.dataset.rail;
      if (mode !== "turn") delete list.dataset.scrolling;
      release();
    };
  }, [mode]);

  function preview(mark: Marker) {
    showHint(hint.current!, mark.preview(), mark.top);
  }

  return <div className="scroll-rail" ref={rail} hidden>
    <div className="scroll-track" ref={track}>
      <div className="scroll-thumb" ref={thumb} />
      {markers.map((mark, index) => <button key={mark.id} type="button" tabIndex={index === 0 ? 0 : -1}
        className="scroll-mark" style={{ top: mark.top, height: mark.height }}
        aria-label={mode === "turn" ? t("跳转到第 {0} 轮提问", index + 1) : t("跳转到第 {0} 条搜索结果", index + 1)}
        onPointerEnter={() => preview(mark)} onFocus={() => preview(mark)}
        onPointerLeave={() => { hint.current!.hidden = true; }} onBlur={() => { hint.current!.hidden = true; }}
        onMouseDown={event => event.preventDefault()}
        onClick={event => {
          hint.current!.hidden = true;
          if (mode === "turn" && event.detail === 0) mark.target.focus({ preventScroll: true });
          mark.jump();
        }}
        onKeyDown={event => {
          if (event.key !== "ArrowUp" && event.key !== "ArrowDown") return;
          event.preventDefault();
          const next = event.key === "ArrowUp" ? event.currentTarget.previousElementSibling : event.currentTarget.nextElementSibling;
          if (next instanceof HTMLButtonElement) next.focus({ preventScroll: true });
        }} />)}
      <div ref={hint} className="scroll-hint" role="tooltip" hidden />
    </div>
  </div>;
}
