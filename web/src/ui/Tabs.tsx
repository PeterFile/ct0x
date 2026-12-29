import { t } from "../i18n/ui";
import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { motion } from "motion/react";
import { spring, useReduce } from "./useReduce";

export function moveButtonFocus(event: KeyboardEvent<HTMLElement>, vertical = false) {
  if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
  const [back, forward] = vertical ? ["ArrowUp", "ArrowDown"] : ["ArrowLeft", "ArrowRight"];
  if (![back, forward, "Home", "End"].includes(event.key)) return;
  const buttons = Array.from(event.currentTarget.querySelectorAll<HTMLButtonElement>(":scope > button:enabled"));
  const current = buttons.findIndex(button => button === event.target);
  if (current < 0) return;
  event.preventDefault();
  const offset = event.key === forward ? 1 : -1;
  const next = event.key === "Home" ? 0 : event.key === "End" ? buttons.length - 1 :
    (current + offset + buttons.length) % buttons.length;
  buttons[next].focus();
  return buttons[next];
}

export type TabsVariant = "underline" | "pill" | "vertical";

export interface TabItem<T extends string = string> {
  value: T;
  label: string;
  icon?: ReactNode;
  count?: number | string;
  disabled?: boolean;
  content?: ReactNode;
}

export interface TabsProps<T extends string = string> {
  items: TabItem<T>[];
  value?: T;
  defaultValue?: T;
  onValueChange?: (value: T) => void;
  activationMode?: "automatic" | "manual";
  panelClassName?: string;
  focusPanel?: boolean;
  feedback?: ReactNode;
  children?: ReactNode;
  variant?: TabsVariant;
  size?: "sm" | "md";
  layout?: "hug" | "stretch";
  label?: string;
  className?: string;
}

const fade = 40;
const focusRing = "outline-none focus-visible:ring-2 focus-visible:ring-[var(--select)] focus-visible:ring-offset-2 focus-visible:ring-offset-[var(--bg)]";

function revealTab(row: HTMLDivElement, behavior: ScrollBehavior) {
  if (row.scrollWidth <= row.clientWidth) return;
  const tab = row.querySelector<HTMLElement>('[role="tab"][tabindex="0"]');
  if (!tab) return;
  const left = tab.getBoundingClientRect().left - row.getBoundingClientRect().left + row.scrollLeft;
  if (left < row.scrollLeft + fade) row.scrollTo({ left: Math.max(0, left - fade), behavior });
  else if (left + tab.offsetWidth > row.scrollLeft + row.clientWidth - fade)
    row.scrollTo({ left: left + tab.offsetWidth - row.clientWidth + fade, behavior });
}

const useIso = typeof window === "undefined" ? useEffect : useLayoutEffect;

const SIZES = {
  sm: { h: "h-8", text: "text-[13px]", gap: "gap-1.5", box: "h-6 px-2", pill: "h-6 px-2.5", row: "px-2.5" },
  md: { h: "h-9", text: "text-sm", gap: "gap-2", box: "h-7 px-2.5", pill: "h-7 px-3", row: "px-3" },
};

export function Tabs<T extends string>({
  items, value, defaultValue, onValueChange, variant = "underline", size = "md", layout = "hug", label, className = "",
  activationMode = "automatic", panelClassName = "", focusPanel = true, feedback, children,
}: TabsProps<T>) {
  const id = useId();
  const reduce = useReduce();
  const [focused, setFocused] = useState<T>();
  const [inner, setInner] = useState(defaultValue);
  const [switched, setSwitched] = useState(false);
  const first = items.find((t) => !t.disabled)?.value;
  const current = value ?? (items.some((t) => t.value === inner && !t.disabled) ? inner : first);
  const tabStop = items.find((t) => t.value === (focused ?? current) && !t.disabled)?.value ?? first;
  const hasPanel = (item: TabItem<T>) => item.content !== undefined || children !== undefined;
  const [seen, setSeen] = useState(current);
  if (seen !== current) {
    setSeen(current);
    setSwitched(true);
  }
  const active = items.find((t) => t.value === current);
  const vertical = variant === "vertical";
  const stretch = layout === "stretch" && !vertical;
  const s = SIZES[size];
  const move = reduce ? { duration: 0 } : spring;

  const listRef = useRef<HTMLDivElement>(null);
  const itemKey = items.map((t) => t.value).join("|");
  const [mark, setMark] = useState<{ x: number; y: number; w: number; h: number; value: string; glide: boolean } | null>(null);
  useIso(() => {
    const list = listRef.current;
    if (!list) return;
    const place = () => {
      const tab = list.querySelector<HTMLElement>('[role="tab"][aria-selected="true"]');
      if (!tab) return setMark(null);
      if (!tab.offsetWidth) return;
      const value = tab.dataset.value ?? "";
      const [x, y, w, h] = [tab.offsetLeft, tab.offsetTop, tab.offsetWidth, tab.offsetHeight];
      setMark((m) => (m && m.x === x && m.y === y && m.w === w && m.h === h && m.value === value ? m : { x, y, w, h, value, glide: m !== null && m.value !== value }));
    };
    place();
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(place);
    ro.observe(list);
    for (const tab of list.querySelectorAll('[role="tab"]')) ro.observe(tab);
    return () => ro.disconnect();
  }, [current, itemKey, variant, layout, size]);
  const indicatorMove = mark?.glide ? move : { duration: 0 };
  const indicatorLook = {
    underline: "bottom-0 h-0.5 rounded-full bg-fg",
    pill: "rounded-full bg-surface shadow-[var(--shadow-btn-secondary)] dark:bg-[color-mix(in_srgb,var(--fg)_16%,var(--surface))]",
    vertical: "rounded-ui-control bg-raised shadow-[var(--shadow-hairline)]",
  }[variant];

  const row = useRef<HTMLDivElement>(null);
  const [edges, setEdges] = useState({ start: 0, end: 0 });
  const measure = useCallback(() => {
    const el = row.current;
    if (!el) return;
    const box = el.getBoundingClientRect();
    let start = el.scrollLeft > 1 ? 8 : 0;
    let end = el.scrollLeft + el.clientWidth < el.scrollWidth - 1 ? 8 : 0;
    for (const tab of el.querySelectorAll<HTMLElement>('[role="tab"]')) {
      const r = tab.getBoundingClientRect();
      if (start && r.left < box.left && r.right > box.left && r.right - box.left < 56) start = r.right - box.left;
      if (end && r.right > box.right && r.left < box.right && box.right - r.left < 24) end = box.right - r.left;
    }
    setEdges((e) => (e.start === start && e.end === end ? e : { start, end }));
  }, []);
  useEffect(() => {
    const el = row.current;
    if (!el) return;
    measure();
    if (typeof ResizeObserver === "undefined") return;
    let width = el.clientWidth;
    const ro = new ResizeObserver(() => {
      if (width !== el.clientWidth) {
        width = el.clientWidth;
        revealTab(el, "auto");
      }
      measure();
    });
    ro.observe(el);
    if (el.firstElementChild) ro.observe(el.firstElementChild);
    return () => ro.disconnect();
  }, [measure, vertical]);
  useEffect(() => {
    if (row.current) revealTab(row.current, reduce ? "auto" : "smooth");
  }, [tabStop, reduce, vertical]);
  const ramp = (clear: number) => (clear > 8 ? clear + 12 : fade);
  const mask =
    edges.start || edges.end
      ? `linear-gradient(to right, ${edges.start ? `transparent ${edges.start}px, var(--fg) ${ramp(edges.start)}px` : "var(--fg) 0"}, ${
          edges.end ? `var(--fg) calc(100% - ${ramp(edges.end)}px), transparent calc(100% - ${edges.end}px)` : "var(--fg) 100%"
        })`
      : undefined;

  const select = (v: T) => {
    if (v === current) return;
    if (value === undefined) setInner(v);
    onValueChange?.(v);
  };

  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const next = moveButtonFocus(event, vertical);
    if (!next || activationMode === "manual") return;
    const item = items.find((t) => t.value === next.dataset.value);
    if (item) select(item.value);
  };

  const list = {
    underline: "relative flex w-max min-w-full gap-1",
    pill: `relative flex w-max gap-0.5 rounded-full bg-[color-mix(in_srgb,var(--fg)_6%,transparent)] p-1 dark:bg-black/25 ${stretch ? "min-w-full" : ""}`,
    vertical: "relative flex w-full max-w-[248px] shrink-0 flex-col gap-0.5",
  }[variant];

  const tablist = (
    <div ref={listRef} role="tablist" aria-label={label} aria-orientation={vertical ? "vertical" : "horizontal"} onKeyDown={onKeyDown}
      onBlur={(event) => { if (!event.currentTarget.contains(event.relatedTarget)) setFocused(undefined); }} className={list}>
      {mark && (
        <motion.span
          aria-hidden
          className={`pointer-events-none absolute left-0 ${variant === "underline" ? "" : "top-0"} ${indicatorLook}`}
          initial={false}
          animate={variant === "underline" ? { x: mark.x, width: mark.w } : { x: mark.x, y: mark.y, width: mark.w, height: mark.h }}
          transition={indicatorMove}
        />
      )}
      {items.map((item) => {
        const on = item.value === current;
        const inside = (
          <>
            {item.icon && <span className="flex shrink-0">{item.icon}</span>}
            <span className={vertical ? "min-w-0 flex-1 truncate text-left" : "whitespace-nowrap"}>{item.label}</span>
            {item.count !== undefined && (
              <span aria-hidden className="inline-flex h-5 min-w-5 shrink-0 items-center justify-center rounded-full bg-current/10 px-1.5 text-xs font-medium tabular-nums">{item.count}</span>
            )}
          </>
        );
        const shared = {
          type: "button" as const,
          role: "tab",
          id: `${id}-tab-${item.value}`,
          "aria-selected": on,
          "aria-label": item.label,
          "aria-description": item.count === undefined ? undefined : t("{0} 项", item.count),
          "aria-controls": hasPanel(item) ? `${id}-panel-${item.value}` : undefined,
          tabIndex: item.value === tabStop ? 0 : -1,
          onFocus: () => setFocused(item.value),
          disabled: item.disabled,
          "data-value": item.value,
          onClick: () => select(item.value),
        };

        if (variant === "underline") {
          return (
            <button key={item.value} {...shared} className={`group relative flex ${s.h} ${stretch ? "flex-1" : "shrink-0"} items-center justify-center rounded-ui-control font-medium disabled:opacity-50 ${focusRing}`}>
              <span
                className={`flex ${s.box} ${s.gap} ${s.text} items-center rounded-ui-control transition-colors ${on ? "text-fg" : "text-fg-muted"} ${item.disabled ? "" : "group-hover:bg-fg/5"}`}
              >
                {inside}
              </span>
              {on && !mark && <span aria-hidden className="absolute inset-x-0 bottom-0 h-0.5 rounded-full bg-fg" />}
            </button>
          );
        }

        if (variant === "pill") {
          return (
            <button
              key={item.value}
              {...shared}
              className={`relative flex ${s.pill} ${stretch ? "flex-1" : "shrink-0"} items-center justify-center rounded-full ${s.text} font-medium transition-colors duration-200 disabled:opacity-50 ${focusRing} ${
                on ? "text-fg" : "text-fg-muted enabled:hover:text-fg"
              }`}
            >
              {on && !mark && <span aria-hidden className={`absolute inset-0 ${indicatorLook}`} />}
              <span className={`relative flex items-center ${s.gap}`}>{inside}</span>
            </button>
          );
        }

        return (
          <button
            key={item.value}
            {...shared}
            className={`relative flex ${s.h} w-full ${s.row} items-center rounded-ui-control ${s.text} font-medium transition-colors disabled:opacity-50 ${focusRing} ${
              on ? "text-fg" : "text-fg-muted enabled:hover:bg-fg/5"
            }`}
          >
            {on && !mark && <span aria-hidden className={`absolute inset-0 ${indicatorLook}`} />}
            <span className={`relative flex min-w-0 flex-1 items-center ${s.gap}`}>{inside}</span>
          </button>
        );
      })}
    </div>
  );

  return (
    <div className={`ui-kit min-w-0 ${vertical ? "flex items-start gap-6" : "grid grid-cols-[minmax(0,1fr)] content-start gap-4"} ${className}`}>
      {vertical ? (
        tablist
      ) : (
        <div className="ui-tabs-strip relative min-w-0">
          {variant === "underline" && <span aria-hidden className="pointer-events-none absolute inset-x-0 bottom-0 h-px bg-track" />}
          <div
            ref={row}
            onScroll={measure}
            style={{ maskImage: mask, WebkitMaskImage: mask }}
            className="-m-1 overflow-x-auto p-1 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
          >
            {tablist}
          </div>
        </div>
      )}

      {feedback}
      {items.map((item) => item !== active && hasPanel(item) && (
        <div key={item.value} role="tabpanel" hidden id={`${id}-panel-${item.value}`} aria-labelledby={`${id}-tab-${item.value}`} />
      ))}
      {active && hasPanel(active) && (
        <motion.div
          key={active.value}
          role="tabpanel"
          id={`${id}-panel-${active.value}`}
          aria-labelledby={`${id}-tab-${active.value}`}
          tabIndex={focusPanel ? 0 : undefined}
          initial={switched && !reduce ? { opacity: 0 } : false}
          animate={{ opacity: 1 }}
          transition={{ duration: 0.2, ease: "easeOut" }}
          className={`min-w-0 rounded-ui-control ${vertical ? "flex-1" : ""} ${focusRing} ${panelClassName}`}
        >
          {active.content === undefined ? children : active.content}
        </motion.div>
      )}
    </div>
  );
}
