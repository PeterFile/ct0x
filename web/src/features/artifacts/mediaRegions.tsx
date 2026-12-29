import { useEffect, useRef, useState, type PointerEvent, type RefObject } from "react";
import { Button } from "../../ui/Button";
import type { Anchor, PreviewProps } from "./preview";

type Point = { x: number; y: number };
type Rect = Point & { width: number; height: number };
type Gesture = { id: number; origin: Point; point: Point };
export type Pane = Omit<PreviewProps, "compare"> & {
  align?: (at: number) => void;
  destination?: { at: number };
};

function position(event: PointerEvent): Point {
  const bounds = event.currentTarget.getBoundingClientRect();
  const clamp = (n: number) => Math.max(0, Math.min(1, n));
  return { x: clamp((event.clientX - bounds.left) / bounds.width), y: clamp((event.clientY - bounds.top) / bounds.height) };
}

function box({ origin, point }: Gesture): Rect {
  return {
    x: Math.min(origin.x, point.x), y: Math.min(origin.y, point.y),
    width: Math.abs(origin.x - point.x), height: Math.abs(origin.y - point.y),
  };
}

function style({ x, y, width, height }: Rect) {
  return { left: `${100 * x}%`, top: `${100 * y}%`, width: `${100 * width}%`, height: `${100 * height}%` };
}

const percent = (value: number) => `${Number((100 * value).toFixed(2))}%`;

export function Regions({ pane, active, finish, page, time, prefix }: {
  pane: Pane;
  active: boolean;
  finish: () => void;
  page?: number;
  time?: number;
  prefix: string;
}) {
  const [drag, setDrag] = useState<Gesture>();
  const selected = useRef<HTMLButtonElement>(null);
  const layer = useRef<HTMLDivElement>(null);
  const { version, marks = [], focus, onSelectMark, onAnnotate } = pane;

  useEffect(() => {
    if (!active) setDrag(undefined);
    else if (!page) layer.current?.focus({ preventScroll: true });
  }, [active, page]);

  useEffect(() => {
    selected.current?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
  }, [focus]);

  function commit(rect: Rect) {
    const bounds = layer.current!.getBoundingClientRect();
    const point = rect.width * bounds.width < 3 || rect.height * bounds.height < 3;
    const dimensions = point ? "" : `，宽 ${percent(rect.width)}，高 ${percent(rect.height)}`;
    onAnnotate({
      kind: point ? "point" : "region",
      label: `${prefix} · 横向 ${percent(rect.x)}，纵向 ${percent(rect.y)}${dimensions}`,
      x: rect.x, y: rect.y,
      ...(!point && { width: rect.width, height: rect.height }),
      ...(page && { page }), ...(time !== undefined && { start: time }),
      fingerprint: version.digest,
    }, version.id);
    setDrag(undefined);
    finish();
  }

  const shown = marks.filter(mark => mark.version_id === version.id);
  if (focus && !shown.some(mark => mark.id === focus.id) &&
      (focus.version_id === version.id || focus.anchor.fingerprint && focus.anchor.fingerprint === version.digest)) shown.push(focus);

  return <div ref={layer} className="media-regions" data-active={active || undefined}
    tabIndex={active ? 0 : undefined} aria-label={active ? "点选位置或拖动框选，按回车标记中心" : undefined}
    onKeyDown={event => {
      if (active && event.key === "Escape" && !event.nativeEvent.isComposing) {
        event.preventDefault();
        event.stopPropagation();
        finish();
      }
      if (active && event.target === event.currentTarget && event.key === "Enter") commit({ x: .5, y: .5, width: 0, height: 0 });
    }}
    onPointerDown={event => {
      if (!active || !event.isPrimary || event.button !== 0) return;
      event.preventDefault();
      event.currentTarget.setPointerCapture(event.pointerId);
      const origin = position(event);
      setDrag({ id: event.pointerId, origin, point: origin });
    }}
    onPointerMove={event => {
      if (drag && drag.id === event.pointerId) setDrag({ ...drag, point: position(event) });
    }}
    onPointerCancel={() => setDrag(undefined)}
    onLostPointerCapture={() => setDrag(undefined)}
    onPointerUp={event => {
      if (active && drag && drag.id === event.pointerId) commit(box({ ...drag, point: position(event) }));
    }}>
    {drag && <span className="media-region" style={style(box(drag))} />}
    {shown.map(({ id, anchor }, index) => {
      const { x, y, width = 0, height = 0 } = anchor;
      if (x == null || y == null || anchor.page !== page ||
          time !== undefined && (anchor.start == null || Math.abs(time - anchor.start) > .025)) return null;
      const current = focus?.id === id;
      return <span className="media-region" data-current={current || undefined} key={id} style={style({ x, y, width, height })}>
        <button ref={current ? selected : undefined} type="button" aria-label={`查看批注 ${index + 1}，${anchor.label}`}
          disabled={active} style={{ transform: `translate(${x > .9 ? -100 : x < .1 ? 0 : -50}%, ${y > .9 ? -100 : y < .1 ? 0 : -50}%)` }}
          onClick={() => onSelectMark?.(id)}>{index + 1}</button>
      </span>;
    })}
  </div>;
}

export function useViewport(ref: RefObject<HTMLElement | null>) {
  const [size, resize] = useState({ width: 0, height: 0 });
  useEffect(() => {
    const target = ref.current;
    if (!target) return;
    function update() {
      resize({ width: target!.clientWidth, height: target!.clientHeight });
    }
    update();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(update);
    observer.observe(target);
    return () => observer.disconnect();
  }, [ref]);
  return size;
}

export function usePan(enabled: boolean) {
  const pan = useRef<{ x: number; y: number; id: number } | null>(null);
  return {
    "data-pan": enabled || undefined,
    onPointerDown(event: PointerEvent<HTMLDivElement>) {
      if (!enabled || event.pointerType === "touch" || event.button !== 0 || (event.target as Element).closest("button")) return;
      const target = event.currentTarget;
      event.preventDefault();
      target.setPointerCapture(event.pointerId);
      pan.current = { x: event.clientX + target.scrollLeft, y: event.clientY + target.scrollTop, id: event.pointerId };
    },
    onPointerMove(event: PointerEvent<HTMLDivElement>) {
      if (!enabled || pan.current?.id !== event.pointerId) return;
      event.currentTarget.scrollLeft = pan.current.x - event.clientX;
      event.currentTarget.scrollTop = pan.current.y - event.clientY;
    },
    onLostPointerCapture() { pan.current = null; },
  };
}

export function ScaleControls({ value, change }: { value: number; change: (scale: number | null) => void }) {
  return <>
    <Button variant="ghost" size="xs" aria-label="缩小" disabled={value <= .03} onClick={() => change(Math.max(.03, value / 1.25))}>−</Button>
    <Button variant="ghost" size="xs" aria-label="原始尺寸" data-tip="原始尺寸" onClick={() => change(1)}>{Math.round(value * 100)}%</Button>
    <Button variant="ghost" size="xs" aria-label="放大" disabled={value >= 8} onClick={() => change(Math.min(8, value * 1.25))}>＋</Button>
    <Button variant="ghost" size="xs" onClick={() => change(null)}>适应</Button>
  </>;
}

export function spatial(anchor: Anchor) {
  return anchor.kind === "point" || anchor.kind === "region";
}
