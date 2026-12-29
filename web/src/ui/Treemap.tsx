import { t } from "../i18n/ui";
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent, type PointerEvent } from "react";
import { treemapLayout, type TreemapNode } from "./treemapLayout";
import { useReduce } from "./useReduce";
import "./treemap.css";

export type { TreemapNode } from "./treemapLayout";

export type TreemapProps = {
  "aria-label": string;
  data: readonly TreemapNode[];
  valueLabel?: string;
  shareLabel?: string;
  format?: (value: number) => string;
  compact?: (value: number) => string;
  selection?: { selected?: string; select: (id: string) => void };
};

function percent(share: number) {
  const rounded = Math.round((share + Number.EPSILON) * 100);
  if (rounded === 100 && share < 1) return ">99%";
  return rounded ? rounded + "%" : "<1%";
}

function position(tip: HTMLElement, x: number, y: number, width: number, height: number) {
  const right = width - tip.offsetWidth - 2;
  const bottom = height - tip.offsetHeight - 2;
  const left = x + 12 <= right ? x + 12 : x - tip.offsetWidth - 12;
  tip.style.transform = `translate3d(${Math.max(0, Math.min(right, left))}px, ${Math.max(0, Math.min(bottom, y + 12))}px, 0)`;
}

export function Treemap({
  "aria-label": label, data, valueLabel = t("数值"), shareLabel = t("占比"), format = String, compact = format, selection,
}: TreemapProps) {
  const reduce = useReduce();
  const root = useRef<HTMLDivElement>(null);
  const tip = useRef<HTMLDivElement>(null);
  const pointer = useRef({ x: 0, y: 0 });
  const [size, setSize] = useState({ width: 640, height: 360 });
  const [hover, setHover] = useState<string>();
  const [focus, setFocus] = useState<string>();
  const { width, height } = size;
  const tiles = useMemo(() => treemapLayout(data, width, height), [data, width, height]);
  const active = tiles.find(tile => tile.node.id === hover);
  const tabStop = tiles.find(tile => tile.node.id === (focus ?? selection?.selected)) ?? tiles[0];
  const stagger = Math.min(35, 420 / tiles.length);
  const visible = !!active;
  const empty = !tiles.length;

  useLayoutEffect(() => {
    const el = root.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(([{ contentRect }]) => {
      if (contentRect.width && contentRect.height) setSize({ width: contentRect.width, height: contentRect.height });
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, [empty]);

  useLayoutEffect(() => {
    if (tip.current) position(tip.current, pointer.current.x, pointer.current.y, width, height);
  }, [active, width, height]);

  useEffect(() => {
    if (!visible) {
      setHover(undefined);
      return;
    }
    function dismiss(event: globalThis.KeyboardEvent) {
      if (event.key !== "Escape" || event.isComposing || event.keyCode === 229) return;
      event.preventDefault();
      event.stopPropagation();
      setHover(undefined);
    }
    document.addEventListener("keydown", dismiss, true);
    return () => document.removeEventListener("keydown", dismiss, true);
  }, [visible]);

  function point(event: PointerEvent, id: string) {
    const box = root.current!.getBoundingClientRect();
    const x = box.width ? (event.clientX - box.left) * width / box.width : width / 2;
    const y = box.height ? (event.clientY - box.top) * height / box.height : height / 2;
    pointer.current = { x, y };
    if (hover !== id) setHover(id);
    else if (tip.current) position(tip.current, x, y, width, height);
  }

  function navigate(event: KeyboardEvent<HTMLElement>, index: number) {
    if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey || event.nativeEvent.isComposing) return;
    const key = event.key;
    if (selection && (key === "Enter" || key === " ")) {
      event.preventDefault();
      selection.select(tiles[index].node.id);
      return;
    }
    const last = tiles.length - 1;
    const next = key === "Home" ? 0 : key === "End" ? last :
      key === "ArrowRight" || key === "ArrowDown" ? Math.min(index + 1, last) :
      key === "ArrowLeft" || key === "ArrowUp" ? Math.max(index - 1, 0) : undefined;
    if (next === undefined) return;
    event.preventDefault();
    (event.currentTarget.parentElement!.children[next] as HTMLElement).focus();
  }

  if (empty) return null;
  return <div className="ui-kit ui-treemap" ref={root} data-reduce={reduce || undefined} onPointerLeave={() => setHover(undefined)}>
    <div role={selection ? "listbox" : "group"} aria-label={label}>
      {tiles.map((tile, i) => {
        const { node, left, top, tone, parent, nested, share } = tile;
        const value = compact(node.value);
        const title = [node.label, node.detail, valueLabel + " " + format(node.value), shareLabel + " " + percent(share)];
        return <div key={node.id} className="ui-treemap-tile" role={selection ? "option" : "img"}
          aria-label={title.filter(Boolean).join(t("，"))} aria-selected={selection && node.id === selection.selected}
          tabIndex={tile === tabStop ? 0 : -1} data-active={tile === active || undefined} data-nested={nested || undefined} data-tone={tone}
          style={{
            left: left / width * 100 + "%", top: top / height * 100 + "%",
            width: tile.width / width * 100 + "%", height: tile.height / height * 100 + "%",
            animationDelay: i * stagger + "ms",
          }}
          onFocus={() => {
            pointer.current = { x: left + tile.width / 2, y: top + tile.height / 2 };
            setFocus(node.id);
            setHover(node.id);
          }}
          onBlur={() => { setFocus(undefined); setHover(undefined); }}
          onPointerEnter={event => point(event, node.id)} onPointerMove={event => point(event, node.id)}
          onKeyDown={event => navigate(event, i)} onClick={() => selection?.select(node.id)}>
          {tile.width >= 40 && tile.height >= 24 && <span className="ui-treemap-head">
            <span>{node.label}</span>
            {parent && <span className="ui-treemap-sub">{value}</span>}
          </span>}
          {!parent && tile.width >= 40 && tile.height >= 40 && <span className="ui-treemap-meta">
            <span>{value}</span>
            {!nested && <span>{percent(share)}</span>}
          </span>}
        </div>;
      })}
    </div>
    {active && <div ref={tip} className="ui-treemap-tip" role="tooltip">
      <span className="ui-treemap-tip-title">{active.node.label}</span>
      {active.node.detail && <span className="ui-treemap-tip-detail">{active.node.detail}</span>}
      <div>{valueLabel}<span>{format(active.node.value)}</span></div>
      <div>{shareLabel}<span>{percent(active.share)}</span></div>
    </div>}
  </div>;
}
