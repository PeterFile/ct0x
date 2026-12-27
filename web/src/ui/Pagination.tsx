import { useEffect, useId, useMemo, useRef, useState, type KeyboardEvent, type ReactNode, type RefObject } from "react";
import { AnimatePresence, motion } from "motion/react";
import { ChevronDown, ChevronFirst, ChevronLeft, ChevronRight } from "lucide-react";
import { fastSpring as spring, useReduce } from "./useReduce";

function useOnePress(root: RefObject<HTMLElement | null>) {
  useEffect(() => {
    let last = { on: null as Element | null, here: false, at: 0, x: 0, y: 0 };
    const press = (e: globalThis.MouseEvent) => {
      if (!e.detail || !e.isTrusted) return;
      const el = e.target;
      if (!(el instanceof Element)) return;
      const here = !!root.current?.contains(el);
      const { on, at, x, y } = last;
      const quick = e.timeStamp - at < 500 && Math.hypot(e.clientX - x, e.clientY - y) < 20;
      if (on && (here || last.here) && quick && !on.contains(el) && !on.contains(document.elementFromPoint(x, y))) {
        e.preventDefault();
        e.stopPropagation();
      } else if (e.type === "click") {
        last = { on: el.closest("a, button, input, label, [role]") ?? el, here, at: e.timeStamp, x: e.clientX, y: e.clientY };
      }
    };
    let enter = { on: null as Element | null, here: false };
    const key = (e: globalThis.KeyboardEvent) => {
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
      if (last.here || enter.here) setTimeout(() => off.abort(), 500);
      else off.abort();
    };
  }, [root]);
}

export type PaginationVariant = "default" | "compact";

export interface PaginationProps {
  total: number;
  page?: number;
  defaultPage?: number;
  onPageChange?: (page: number) => void;
  pageSize?: number;
  defaultPageSize?: number;
  onPageSizeChange?: (pageSize: number) => void;
  pageSizes?: number[];
  siblings?: number;
  variant?: PaginationVariant;
  compactSummary?: ReactNode;
  showRange?: boolean;
  itemLabel?: string;
  locale?: string;
  disabled?: boolean;
  "aria-label"?: string;
  className?: string;
}

const focusRing = "outline-none focus-visible:ring-2 focus-visible:ring-[var(--select)] focus-visible:ring-offset-2 focus-visible:ring-offset-[var(--bg)]";

type PageAction = {
  onClick: () => void;
  disabled?: boolean;
  label?: string;
};

const directions = {
  previous: { label: "上一页", icon: ChevronLeft },
  next: { label: "下一页", icon: ChevronRight },
  first: { label: "回到第一页", icon: ChevronFirst },
};

function PageButton({ direction, onClick, disabled, label }: PageAction & { direction: keyof typeof directions }) {
  const { icon: Icon, label: fallback } = directions[direction];
  return (
    <button type="button" onClick={onClick} disabled={disabled}
      className={`inline-flex h-8 pointer-coarse:h-11 items-center gap-1 rounded-full bg-raised px-3 text-[13px] font-medium text-fg shadow-ui-hairline enabled:hover:bg-track disabled:opacity-40 ${focusRing}`}>
      {direction !== "next" && <Icon aria-hidden size={16} strokeWidth={1.5} />}
      {label ?? fallback}
      {direction === "next" && <Icon aria-hidden size={16} strokeWidth={1.5} />}
    </button>
  );
}

export type CursorPaginationProps = Pick<PaginationProps, "aria-label" | "disabled" | "className"> & {
  first?: PageAction;
  previous?: PageAction;
  next?: PageAction;
};

export function CursorPagination({ first, previous, next, disabled, "aria-label": label = "分页", className = "" }: CursorPaginationProps) {
  if (!first && !previous && !next) return null;
  return (
    <nav aria-label={label} className={`ui-kit button-row ${className}`}>
      {first && <PageButton direction="first" {...first} disabled={disabled || first.disabled} />}
      {previous && <PageButton direction="previous" {...previous} disabled={disabled || previous.disabled} />}
      {next && <PageButton direction="next" {...next} disabled={disabled || next.disabled} />}
    </nav>
  );
}

type Slot = number | { gap: "start" | "end"; to: number };

function pageSlots(page: number, count: number, siblings: number): Slot[] {
  const size = siblings * 2 + 5;
  if (count <= size) return Array.from({ length: count }, (_, i) => i + 1);
  const left = Math.max(page - siblings, 3);
  const right = Math.min(page + siblings, count - 2);
  const startNear = page - siblings <= 3;
  const endNear = page + siblings >= count - 2;
  const span = siblings * 2 + 3;
  if (startNear) return [...Array.from({ length: span }, (_, i) => i + 1), { gap: "end", to: Math.min(span + siblings + 1, count - 1) }, count];
  if (endNear) return [1, { gap: "start", to: Math.max(count - span - siblings, 2) }, ...Array.from({ length: span }, (_, i) => count - span + i + 1)];
  const middle = Array.from({ length: right - left + 1 }, (_, i) => left + i);
  return [1, { gap: "start", to: Math.max(page - siblings * 2 - 1, 2) }, ...middle, { gap: "end", to: Math.min(page + siblings * 2 + 1, count - 1) }, count];
}

function PageSizeSelect({ value, options, onChange, disabled, reduce, nf }: { value: number; options: number[]; onChange: (n: number) => void; disabled: boolean; reduce: boolean; nf: Intl.NumberFormat }) {
  const uid = useId();
  const [open, setOpen] = useState(false);
  const [active, setActive] = useState(0);
  const wrap = useRef<HTMLDivElement>(null);
  const current = Math.max(0, options.indexOf(value));

  useEffect(() => {
    if (!open) return;
    if (disabled) return setOpen(false);
    const onDown = (e: PointerEvent) => !wrap.current?.contains(e.target as Node) && setOpen(false);
    document.addEventListener("pointerdown", onDown);
    return () => document.removeEventListener("pointerdown", onDown);
  }, [open, disabled]);

  const show = (at: number) => {
    setActive(at);
    setOpen(true);
  };
  const pick = (i: number) => {
    setOpen(false);
    if (!disabled && options[i] !== undefined && options[i] !== value) onChange(options[i]);
  };

  const onKeyDown = (e: KeyboardEvent<HTMLButtonElement>) => {
    if (disabled || e.nativeEvent.isComposing || e.nativeEvent.keyCode === 229) return;
    const k = e.key;
    if (!open) {
      if (k === "ArrowDown" || k === "ArrowUp") {
        e.preventDefault();
        show(current);
      }
      return;
    }
    if (k === "ArrowDown" || k === "ArrowUp") {
      e.preventDefault();
      setActive((a) => Math.min(options.length - 1, Math.max(0, a + (k === "ArrowDown" ? 1 : -1))));
    } else if (k === "Home" || k === "End") {
      e.preventDefault();
      setActive(k === "Home" ? 0 : options.length - 1);
    } else if (k === "Enter" || k === " ") {
      e.preventDefault();
      pick(active);
    } else if (k === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      setOpen(false);
    } else if (k === "Tab") {
      setOpen(false);
    } else if (/^\d$/.test(k)) {
      const i = options.findIndex((o) => String(o).startsWith(k));
      if (i >= 0) setActive(i);
    }
  };

  return (
    <div ref={wrap} className="relative">
      <button
        type="button"
        role="combobox"
        aria-haspopup="listbox"
        aria-expanded={open}
        aria-controls={`${uid}-list`}
        aria-activedescendant={open ? `${uid}-${active}` : undefined}
        aria-labelledby={`${uid}-label ${uid}-value`}
        disabled={disabled}
        onClick={(e) => {
          e.currentTarget.focus();
          if (open) setOpen(false);
          else show(current);
        }}
        onKeyDown={onKeyDown}
        className={`inline-flex h-8 items-center gap-1 rounded-full bg-surface pl-3 pr-2 dark:bg-raised text-[13px] font-medium leading-5 text-fg shadow-[var(--shadow-btn-secondary)] relative after:pointer-events-none after:absolute after:inset-0 after:rounded-[inherit] after:opacity-0 after:shadow-[inset_0_0_0_1px_color-mix(in_srgb,var(--fg)_18%,transparent)] dark:after:opacity-100 transition-[scale] active:scale-[0.97] disabled:opacity-50 ${focusRing}`}
      >
        <span id={`${uid}-label`} className="sr-only">
          每页行数
        </span>
        <span id={`${uid}-value`} className="tabular-nums">
          {nf.format(value)}
        </span>
        <motion.span aria-hidden initial={false} animate={{ rotate: open ? 180 : 0 }} transition={reduce ? { duration: 0 } : spring} className="flex text-fg-subtle">
          <ChevronDown size={16} strokeWidth={1.5} />
        </motion.span>
      </button>
      <AnimatePresence>
        {open && (
          <motion.div
            initial={reduce ? { opacity: 0 } : { opacity: 0, scale: 0.96, y: 4 }}
            animate={{ opacity: 1, scale: 1, y: 0, pointerEvents: "auto" }}
            exit={reduce ? { opacity: 0, pointerEvents: "none" } : { opacity: 0, scale: 0.96, y: 4, pointerEvents: "none", transition: { duration: 0.12 } }}
            transition={reduce ? { duration: 0 } : spring}
            onMouseDown={(e) => e.preventDefault()}
            className="absolute bottom-[calc(100%+6px)] left-0 z-30 w-[96px] origin-bottom-left rounded-[16px] bg-surface p-1.5 shadow-[var(--shadow-overlay)]"
          >
            <div role="listbox" id={`${uid}-list`} aria-label="每页行数" className="flex flex-col gap-0.5">
              {options.map((o, i) => (
                <div
                  key={o}
                  id={`${uid}-${i}`}
                  role="option"
                  aria-selected={o === value}
                  onPointerMove={() => i !== active && setActive(i)}
                  onClick={() => pick(i)}
                  className={`flex h-8 cursor-pointer items-center rounded-[10px] px-2.5 text-[13px] leading-5 tabular-nums text-fg ${o === value ? "font-medium" : ""} ${
                    i === active ? "bg-fg/[0.06]" : ""
                  }`}
                >
                  {nf.format(o)}
                </div>
              ))}
            </div>
          </motion.div>
        )}
      </AnimatePresence>
    </div>
  );
}

export function Pagination({
  total,
  page: pageProp,
  defaultPage = 1,
  onPageChange,
  pageSize: sizeProp,
  defaultPageSize,
  onPageSizeChange,
  pageSizes = [10, 20, 50, 100],
  siblings = 1,
  variant = "default",
  compactSummary,
  showRange = true,
  itemLabel,
  locale = "zh-CN",
  disabled = false,
  "aria-label": ariaLabel = "分页",
  className = "",
}: PaginationProps) {
  const uid = useId();
  const reduce = useReduce();
  const root = useRef<HTMLDivElement>(null);
  const nf = useMemo(() => new Intl.NumberFormat(locale), [locale]);
  const [ownSize, setOwnSize] = useState(defaultPageSize ?? pageSizes[0] ?? 10);
  const size = Math.max(1, sizeProp ?? ownSize);
  const count = Math.max(1, Math.ceil(total / size));
  const [ownPage, setOwnPage] = useState(defaultPage);
  const page = Math.min(Math.max(1, pageProp ?? ownPage), count);
  const nav = useRef<HTMLElement>(null);
  useOnePress(variant === "compact" && compactSummary == null ? nav : root);

  const [announce, setAnnounce] = useState(false);
  useEffect(() => {
    if (!announce) return;
    const id = setTimeout(() => setAnnounce(false), 1500);
    return () => clearTimeout(id);
  }, [announce, page, size]);

  const go = (next: number) => {
    const p = Math.min(Math.max(1, next), count);
    if (disabled || p === page) return;
    if (variant !== "compact" || compactSummary == null) setAnnounce(true);
    if (pageProp === undefined) setOwnPage(p);
    onPageChange?.(p);
  };

  const resize = (next: number) => {
    const first = (page - 1) * size;
    setAnnounce(true);
    if (sizeProp === undefined) setOwnSize(next);
    onPageSizeChange?.(next);
    const p = Math.floor(first / next) + 1;
    if (pageProp === undefined) setOwnPage(p);
    if (p !== page) onPageChange?.(p);
  };

  const onKeyDown = (e: KeyboardEvent<HTMLElement>) => {
    if (disabled || e.nativeEvent.isComposing || e.nativeEvent.keyCode === 229) return;
    const target =
      e.key === "ArrowLeft" ? page - 1 : e.key === "ArrowRight" ? page + 1 : e.key === "Home" ? 1 : e.key === "End" ? count : e.key === "PageUp" ? page - 5 : e.key === "PageDown" ? page + 5 : null;
    if (target === null) return;
    e.preventDefault();
    go(target);
    if (variant === "default") requestAnimationFrame(() => nav.current?.querySelector<HTMLElement>('[aria-current="page"]')?.focus());
  };

  const from = total === 0 ? 0 : (page - 1) * size + 1;
  const to = Math.min(total, page * size);
  const range = `${nf.format(from)}–${nf.format(to)}`;
  const roll = reduce
    ? { initial: { opacity: 0 }, animate: { opacity: 1, position: "static" }, exit: { opacity: 0, position: "absolute" } }
    : { initial: { opacity: 0, y: 6 }, animate: { opacity: 1, y: 0, position: "static" }, exit: { opacity: 0, y: -6, position: "absolute" } };

  const arrow = (dir: -1 | 1) => {
    const off = disabled || (dir < 0 ? page <= 1 : page >= count);
    const Icon = dir < 0 ? ChevronLeft : ChevronRight;
    return (
      <button
        type="button"
        aria-label={dir < 0 ? "上一页" : "下一页"}
        aria-disabled={off || undefined}
        onClick={() => !off && go(page + dir)}
        className={`grid size-8 shrink-0 place-items-center rounded-full bg-surface text-fg shadow-[var(--shadow-btn-secondary)] relative after:pointer-events-none after:absolute after:inset-0 after:rounded-[inherit] after:opacity-0 after:shadow-[inset_0_0_0_1px_color-mix(in_srgb,var(--fg)_18%,transparent)] dark:after:opacity-100 dark:bg-raised transition-[scale,opacity] ${off ? "cursor-default opacity-40" : "active:scale-[0.94]"} ${focusRing}`}
      >
        <Icon size={16} strokeWidth={1.5} />
      </button>
    );
  };

  const status = (
    <p className="flex min-w-0 max-w-full items-center gap-1 overflow-hidden text-[13px] leading-5 text-fg-muted tabular-nums">
      <span aria-live="polite" className="sr-only">
        {announce && `${range}，共 ${nf.format(total)} ${itemLabel ?? "条"}`}
      </span>
      <span aria-hidden className="inline-grid [clip-path:inset(0)]">
        <AnimatePresence mode="popLayout" initial={false}>
          <motion.span key={range} {...roll} transition={reduce ? { duration: 0 } : spring} className="whitespace-nowrap text-fg">
            {range}
          </motion.span>
        </AnimatePresence>
      </span>
      <span aria-hidden className="whitespace-nowrap">
        共 {nf.format(total)} {itemLabel ?? "条"}
      </span>
    </p>
  );

  if (variant === "compact" && compactSummary != null) {
    return (
      <div ref={root} role="group" aria-label={ariaLabel} onKeyDown={onKeyDown} className={`ui-kit button-row ${className}`}>
        <PageButton direction="previous" disabled={disabled || page === 1} onClick={() => go(page - 1)} />
        {compactSummary}
        <PageButton direction="next" disabled={disabled || page === count} onClick={() => go(page + 1)} />
      </div>
    );
  }

  if (variant === "compact") {
    return (
      <nav ref={nav} aria-label={ariaLabel} onKeyDown={onKeyDown} className={`ui-kit inline-flex items-center gap-2 ${disabled ? "opacity-60" : ""} ${className}`}>
        {arrow(-1)}
        <span aria-live="polite" className="sr-only">
          {announce && `第 ${nf.format(page)} 页，共 ${nf.format(count)} 页`}
        </span>
        <span aria-hidden className="min-w-[96px] px-1 text-center text-[13px] leading-5 text-fg-muted tabular-nums">
          第{" "}
          <span className="relative inline-grid justify-items-center overflow-hidden align-bottom [&>*]:col-start-1 [&>*]:row-start-1">
            <AnimatePresence initial={false}>
              <motion.span key={page} {...roll} transition={reduce ? { duration: 0 } : spring} className="font-medium text-fg">
                {nf.format(page)}
              </motion.span>
            </AnimatePresence>
          </span>{" "}
          / {nf.format(count)} 页
        </span>
        {arrow(1)}
      </nav>
    );
  }

  const slots = pageSlots(page, count, Math.max(0, siblings));
  const tight = count >= 1000;

  return (
    <div ref={root} className={`ui-kit @container relative flex w-full flex-wrap items-center gap-x-4 gap-y-3 ${className}`}>
      {(pageSizes.length > 0 || showRange) && (
        <div className="flex w-full min-w-0 flex-wrap items-center justify-between gap-x-3 gap-y-2 @[560px]:w-auto @[560px]:justify-start">
          {pageSizes.length > 0 && (
            <div className="flex items-center gap-2">
              <span aria-hidden className="whitespace-nowrap text-[13px] leading-5 text-fg-muted @max-[420px]:hidden">
                每页行数
              </span>
              <PageSizeSelect value={size} options={pageSizes.includes(size) ? pageSizes : [...pageSizes, size].sort((a, b) => a - b)} onChange={resize} disabled={disabled} reduce={reduce} nf={nf} />
            </div>
          )}
          {showRange && status}
        </div>
      )}
      <nav ref={nav} aria-label={ariaLabel} onKeyDown={onKeyDown} className="flex w-full items-center justify-between gap-1 @max-[300px]:gap-0 @[560px]:ml-auto @[560px]:w-auto @[560px]:justify-start">
        {arrow(-1)}
        <ul className="m-0 flex list-none items-center p-0 gap-0.5 @max-[300px]:gap-0">
          {slots.map((s) =>
            typeof s === "number" ? (
              <li key={s} className={s === page || s === 1 || s === count ? undefined : tight ? "@max-[560px]:hidden" : Math.abs(s - page) > 2 ? "@max-[300px]:hidden" : undefined}>
                <button
                  type="button"
                  aria-label={`第 ${nf.format(s)} 页`}
                  aria-current={s === page ? "page" : undefined}
                  disabled={disabled}
                  onClick={() => go(s)}
                  className={`relative grid h-8 min-w-8 place-items-center rounded-full px-1.5 text-[13px] @max-[300px]:min-w-[26px] @max-[300px]:px-1 font-medium leading-5 tabular-nums transition-colors ${
                    s === page ? "text-fg" : "text-fg-muted enabled:hover:bg-fg/[0.04] enabled:hover:text-fg"
                  } ${focusRing}`}
                >
                  {s === page && (
                    <motion.span layoutId={reduce ? undefined : `${uid}-page`} transition={spring} aria-hidden className="absolute inset-0 rounded-full bg-surface shadow-[var(--shadow-control)] dark:bg-raised" />
                  )}
                  <span className="relative">{nf.format(s)}</span>
                </button>
              </li>
            ) : (
              <li key={s.gap}>
                <button
                  type="button"
                  aria-label={`跳至第 ${nf.format(s.to)} 页`}
                  title={`第 ${nf.format(s.to)} 页`}
                  disabled={disabled}
                  onClick={() => go(s.to)}
                  className={`grid h-8 w-7 place-items-center @max-[300px]:w-5 rounded-full text-[13px] font-medium text-fg-subtle transition-colors enabled:hover:bg-fg/[0.04] enabled:hover:text-fg ${focusRing}`}
                >
                  …
                </button>
              </li>
            )
          )}
        </ul>
        {arrow(1)}
      </nav>
    </div>
  );
}
