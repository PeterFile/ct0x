import { useLayoutEffect, useRef, type ReactNode } from "react";
import { observeAutoHide, scrollRailMedia, scrollRevealMs, scrollThumb } from "./scrollThumb";
import { useReduce } from "./useReduce";
import { useScrollableContent } from "./useScrollableContent";
import "./table-scroll.css";

export function TableScroll({ className, children }: { className: string; children: ReactNode }) {
  const viewport = useScrollableContent<HTMLDivElement>(children);
  const rail = useRef<HTMLDivElement>(null);
  const thumb = useRef<HTMLSpanElement>(null);
  const reduce = useReduce();

  useLayoutEffect(() => {
    const node = viewport.current;
    const track = rail.current;
    const handle = thumb.current;
    const media = window.matchMedia?.(scrollRailMedia);
    if (!node || !track || !handle || !media || typeof ResizeObserver === "undefined") return;
    let drag: { id: number; grip: number } | undefined;
    let release: (() => void) | undefined;
    let timer: number | undefined;

    const measure = () => scrollThumb(node.clientWidth, node.scrollWidth, track.clientWidth);
    const sync = () => {
      const { length, travel, range } = measure();
      if (range <= 0) return;
      const position = Math.min(1, Math.max(0, node.scrollLeft / range));
      handle.style.width = length + "px";
      handle.style.transform = `translateX(${position * travel}px)`;
    };
    const pin = () => {
      const bottom = track.getBoundingClientRect().bottom;
      track.toggleAttribute("data-pinned", bottom < node.getBoundingClientRect().bottom - .5);
    };
    const end = () => {
      drag = undefined;
      track.removeAttribute("data-dragging");
    };
    const scroll = (event: Event) => {
      if (event.target === node) sync();
      else if (event.target instanceof Node && event.target.contains(node)) pin();
      else return;
      if (!track.hasAttribute("data-auto")) return;
      track.setAttribute("data-scrolling", "");
      window.clearTimeout(timer);
      timer = window.setTimeout(() => track.removeAttribute("data-scrolling"), scrollRevealMs);
    };
    const resize = () => {
      const enabled = media.matches && node.clientWidth > 0 && node.scrollWidth > node.clientWidth;
      track.hidden = !enabled;
      node.toggleAttribute("data-table-rail", enabled);
      if (!enabled) {
        end();
        release?.();
        release = undefined;
        window.removeEventListener("scroll", scroll, true);
        return;
      }
      release ??= observeAutoHide(auto => track.toggleAttribute("data-auto", auto));
      window.addEventListener("scroll", scroll, true);
      sync();
      pin();
    };
    const move = (event: PointerEvent) => {
      if (!drag || drag.id !== event.pointerId) return;
      const { travel, range } = measure();
      if (travel <= 0) return;
      const x = event.clientX - track.getBoundingClientRect().left - drag.grip;
      node.scrollLeft = Math.max(0, Math.min(1, x / travel)) * range;
    };
    const start = (event: PointerEvent) => {
      if (drag || event.button !== 0 || event.pointerType === "touch") return;
      event.preventDefault();
      track.setPointerCapture(event.pointerId);
      const grip = event.target === handle ? event.clientX - handle.getBoundingClientRect().left : measure().length / 2;
      drag = { id: event.pointerId, grip };
      track.setAttribute("data-dragging", "");
      move(event);
    };
    const observer = new ResizeObserver(resize);
    observer.observe(node);
    const table = node.querySelector("table");
    if (table) observer.observe(table);
    const controller = new AbortController();
    const options = { signal: controller.signal };
    let reader = node.parentElement;
    while (reader && !["auto", "scroll", "hidden"].includes(getComputedStyle(reader).overflowY)) {
      reader = reader.parentElement;
    }
    if (reader) observer.observe(reader);
    else window.addEventListener("resize", resize, options);
    media.addEventListener("change", resize, options);
    track.addEventListener("pointerdown", start, options);
    track.addEventListener("pointermove", move, options);
    track.addEventListener("pointercancel", end, options);
    track.addEventListener("lostpointercapture", end, options);
    resize();
    return () => {
      controller.abort();
      observer.disconnect();
      release?.();
      window.clearTimeout(timer);
      window.removeEventListener("scroll", scroll, true);
    };
  }, [viewport]);

  return <div className="table-scroll-frame">
    <div className={className} ref={viewport}>{children}</div>
    <div className="table-scroll-track" ref={rail} hidden aria-hidden="true" data-reduced={reduce || undefined}>
      <span ref={thumb} />
    </div>
  </div>;
}
