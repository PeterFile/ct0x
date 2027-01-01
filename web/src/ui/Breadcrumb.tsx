import { t } from "../i18n/ui";
import { useId, useLayoutEffect, useRef, useState, type KeyboardEvent, type MouseEvent, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { ChevronRight, MoreHorizontal } from "kubai-icons-react/line";
import { fastSpring as spring, useReduce } from "./useReduce";
import { useOnePress } from "./useOnePress";

export interface BreadcrumbItem {
  id?: string;
  label: string;
  href?: string;
  icon?: ReactNode;
}

export interface BreadcrumbsProps {
  items: BreadcrumbItem[];
  maxItems?: number;
  itemsAfterCollapse?: number;
  separator?: "chevron" | "slash";
  size?: "sm" | "md";
  onNavigate?: (item: BreadcrumbItem, index: number, event: MouseEvent<HTMLElement>) => void;
  "aria-label"?: string;
  className?: string;
}

const focusRing = "outline-none focus-visible:ring-2 focus-visible:ring-[var(--select)] focus-visible:ring-offset-2 focus-visible:ring-offset-[var(--bg)]";

function Separator({ kind }: { kind: "chevron" | "slash" }) {
  return (
    <span aria-hidden className="flex shrink-0 items-center text-fg-subtle/70">
      {kind === "chevron" ? <ChevronRight size={16} strokeWidth={1.5} trigger="none" /> : <span className="px-0.5 text-[14px] leading-5">/</span>}
    </span>
  );
}

function FoldMenu({
  items,
  offset,
  onPick,
  text,
  reduce,
}: {
  items: BreadcrumbItem[];
  offset: number;
  onPick: (item: BreadcrumbItem, index: number, event: MouseEvent<HTMLElement>) => void;
  text: string;
  reduce: boolean;
}) {
  const uid = useId();
  const [expanded, setOpen] = useState(false);
  const present = useIsPresent();
  const open = present && expanded;
  const [active, setActive] = useState(0);
  const wrap = useRef<HTMLDivElement>(null);
  const button = useRef<HTMLButtonElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const dialog = button.current?.closest("dialog[open]");

  useLayoutEffect(() => {
    const trigger = button.current;
    const menu = list.current;
    const popup = menu?.parentElement;
    if (!open || !trigger || !menu || !popup) return;

    const position = (event?: Event) => {
      if (event?.target instanceof Node && popup.contains(event.target)) return;
      if (!dialog) {
        const anchor = popup.offsetParent;
        if (!(anchor instanceof HTMLElement) || !anchor.offsetWidth) return;
        const { left, width } = anchor.getBoundingClientRect();
        const scale = width / anchor.offsetWidth || 1;
        const popupWidth = popup.offsetWidth * scale;
        const row = trigger.closest("nav")?.getBoundingClientRect();
        const viewport = document.documentElement.clientWidth - 8;
        const right = (row && row.width >= popupWidth ? Math.min(row.right, viewport) : viewport) - popupWidth;
        popup.style.left = `${(Math.max(8, Math.min(left, right)) - left) / scale}px`;
        return;
      }
      const rect = trigger.getBoundingClientRect();
      const below = rect.bottom + 6;
      const above = rect.top - popup.offsetHeight - 6;
      const top = below + popup.offsetHeight > window.innerHeight - 8 && above >= 8 ? above : below;
      popup.style.top = `${Math.max(8, Math.min(top, window.innerHeight - popup.offsetHeight - 8))}px`;
      popup.style.left = `${Math.max(8, Math.min(rect.left, window.innerWidth - popup.offsetWidth - 8))}px`;
    };
    const onDown = (event: PointerEvent) => {
      const target = event.target as Node;
      if (!wrap.current?.contains(target) && !popup.contains(target)) setOpen(false);
    };
    position();
    window.addEventListener("resize", position);
    window.addEventListener("scroll", position, true);
    menu.focus({ preventScroll: true });
    document.addEventListener("pointerdown", onDown);
    return () => {
      window.removeEventListener("resize", position);
      window.removeEventListener("scroll", position, true);
      document.removeEventListener("pointerdown", onDown);
    };
  }, [open, dialog]);

  useLayoutEffect(() => {
    if (!open) return;
    list.current?.children[active]?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
  }, [active, open]);

  const close = () => {
    setOpen(false);
    button.current?.focus({ preventScroll: true });
  };
  const pick = (i: number) => document.getElementById(`${uid}-${i}`)?.click();

  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.nativeEvent.isComposing || e.nativeEvent.keyCode === 229 || e.altKey || e.ctrlKey || e.metaKey) return;
    const n = items.length;
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      setActive((a) => (a + (e.key === "ArrowDown" ? 1 : -1) + n) % n);
    } else if (e.key === "Home" || e.key === "End") {
      e.preventDefault();
      setActive(e.key === "Home" ? 0 : n - 1);
    } else if (e.key === "Enter" || e.key === " ") {
      e.preventDefault();
      pick(active);
    } else if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      close();
    } else if (e.key === "Tab") {
      close();
    } else if (e.key.length === 1) {
      const from = (active + 1) % n;
      for (let k = 0; k < n; k++) {
        const i = (from + k) % n;
        if (items[i].label.toLowerCase().startsWith(e.key.toLowerCase())) return setActive(i);
      }
    }
  };

  const menu = (
    <AnimatePresence>
      {open && (
        <motion.div
          initial={reduce ? { opacity: 0 } : { opacity: 0, scale: 0.96, y: -4 }}
          animate={{ opacity: 1, scale: 1, y: 0, pointerEvents: "auto" }}
          exit={reduce ? { opacity: 0, pointerEvents: "none" } : { opacity: 0, scale: 0.96, y: -4, pointerEvents: "none", transition: { duration: 0.12 } }}
          transition={reduce ? { duration: 0 } : spring}
          className={`ui-kit ${dialog ? "fixed" : "absolute left-0 top-[calc(100%+6px)]"} z-40 w-max min-w-[180px] max-w-[min(260px,100vw-16px)] origin-top-left rounded-ui-card bg-surface p-1.5 shadow-[var(--shadow-overlay)]`}
        >
          <div
            ref={list}
            id={`${uid}-menu`}
            role="menu"
            tabIndex={-1}
            aria-label={text}
            aria-activedescendant={`${uid}-${active}`}
            onKeyDown={onKeyDown}
            onBlur={(e) => {
              if (!wrap.current?.contains(e.relatedTarget as Node | null)) setOpen(false);
            }}
            className="flex max-h-[min(16rem,60dvh)] flex-col gap-0.5 overflow-y-auto overscroll-contain outline-none"
          >
            {items.map((item, i) => {
              const Row = item.href ? "a" : "div";
              return (
                <Row
                  key={item.id ?? `${item.label}-${i}`}
                  id={`${uid}-${i}`}
                  href={item.href}
                  role="menuitem"
                  tabIndex={-1}
                  onPointerMove={() => i !== active && setActive(i)}
                  onMouseDown={(e: MouseEvent<HTMLElement>) => e.preventDefault()}
                  onClick={(e: MouseEvent<HTMLElement>) => {
                    close();
                    onPick(item, offset + i, e);
                  }}
                  className={`flex h-9 shrink-0 cursor-pointer select-none items-center gap-2 rounded-[calc(var(--radius-card)-6px)] px-2.5 text-[14px] leading-5 text-fg outline-none ${i === active ? "bg-fg/[0.06]" : ""}`}
                >
                  <span className="min-w-0 truncate">{item.label}</span>
                </Row>
              );
            })}
          </div>
        </motion.div>
      )}
    </AnimatePresence>
  );

  return (
    <div ref={wrap} inert={!present} className="flex">
      <motion.button
        ref={button}
        type="button"
        aria-label={text}
        title={text}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? `${uid}-menu` : undefined}
        whileTap={{ scale: reduce ? 1 : 0.94 }}
        transition={reduce ? { duration: 0 } : undefined}
        onClick={() => {
          setActive(0);
          setOpen((o) => !o);
        }}
        onKeyDown={(e) => {
          if (e.nativeEvent.isComposing || e.nativeEvent.keyCode === 229 || e.altKey || e.ctrlKey || e.metaKey) return;
          if (open || (e.key !== "ArrowDown" && e.key !== "ArrowUp")) return;
          e.preventDefault();
          setActive(e.key === "ArrowDown" ? 0 : items.length - 1);
          setOpen(true);
        }}
        className={`grid h-7 w-8 place-items-center rounded-full text-fg-muted transition-colors hover:bg-fg/[0.06] hover:text-fg ${open ? "bg-fg/[0.06] text-fg" : ""} ${focusRing}`}
      >
        <MoreHorizontal size={16} strokeWidth={1.5} trigger="none" />
      </motion.button>
      {dialog ? createPortal(menu, dialog) : menu}
    </div>
  );
}

function Crumb({ item, index, current, text, onNavigate }: {
  item: BreadcrumbItem;
  index: number;
  current: boolean;
  text: string;
  onNavigate: BreadcrumbsProps["onNavigate"];
}) {
  const present = useIsPresent();
  const icon = index === 0 && item.icon ? <span className="flex shrink-0 [&_svg]:size-4">{item.icon}</span> : null;
  const body = (
    <>
      {icon}
      <span className="min-w-0 truncate">{item.label}</span>
    </>
  );
  const box = `inline-flex h-7 min-w-0 max-w-[200px] items-center gap-1.5 rounded-ui-sm px-1.5 leading-5 ${text}`;
  if (!present || current || !(item.href || onNavigate)) {
    return (
      <span aria-hidden={!present || undefined} aria-current={present && current ? "page" : undefined} title={item.label} className={`${box} ${current ? "font-medium text-fg" : "text-fg-muted"}`}>
        {body}
      </span>
    );
  }
  const onClick = (e: MouseEvent<HTMLElement>) => onNavigate?.(item, index, e);
  const look = `${box} text-fg-muted transition-colors hover:bg-fg/[0.05] hover:text-fg ${focusRing}`;
  return item.href ? (
    <a href={item.href} title={item.label} onClick={onClick} className={look}>
      {body}
    </a>
  ) : (
    <button type="button" title={item.label} onClick={onClick} className={look}>
      {body}
    </button>
  );
}

export function Breadcrumbs({
  items,
  maxItems = 4,
  itemsAfterCollapse = 2,
  separator = "chevron",
  size = "md",
  onNavigate,
  "aria-label": ariaLabel = t("面包屑导航"),
  className = "",
}: BreadcrumbsProps) {
  const reduce = useReduce();
  const list = useRef<HTMLOListElement>(null);
  useOnePress(list);
  const sig = `${maxItems}:${items.map((it) => it.id ?? it.label).join("/")}`;
  const [fit, setFit] = useState({ key: "", limit: maxItems });
  const limit = Math.max(2, fit.key === sig ? fit.limit : maxItems);
  const fold = items.length > limit;
  const squeeze = limit <= 2 || items.length <= 2;
  const tail = Math.min(Math.max(1, itemsAfterCollapse), limit - 1, items.length - 1);

  useLayoutEffect(() => {
    const el = list.current;
    if (!el) return;
    let width = el.clientWidth;
    const measure = () => {
      if (width && limit > 2 && el.scrollWidth > width + 1) setFit({ key: sig, limit: limit - 1 });
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(() => {
      const next = el.clientWidth;
      if (!next || next === width) return;
      const wider = next > width;
      width = next;
      if (wider && limit < maxItems) setFit({ key: "", limit: maxItems });
      else measure();
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, [limit, maxItems, sig]);

  const hidden = fold ? items.slice(1, items.length - tail) : [];
  const shown = fold ? [items[0], ...items.slice(items.length - tail)] : items;
  const [seen, setSeen] = useState({ sig, hid: hidden.length, late: false });
  if (seen.sig !== sig || seen.hid !== hidden.length) setSeen({ sig, hid: hidden.length, late: seen.hid !== hidden.length });
  const indexOf = (i: number) => (fold && i > 0 ? items.length - tail + i - 1 : i);
  const text = size === "sm" ? "text-[13px]" : "text-[14px]";
  const enter = reduce ? { opacity: 0 } : { opacity: 0, x: -6 };

  return (
    <nav aria-label={ariaLabel} className={`ui-kit w-full min-w-0 ${className}`}>
      <ol ref={list} className="relative m-0 flex min-w-0 list-none items-center gap-0.5 p-0">
        <AnimatePresence mode="popLayout" initial={false}>
          {shown.flatMap((item, i) => {
            const index = indexOf(i);
            const li = (
              <motion.li
                key={item.id ?? `${item.label}-${index}`}
                layout={reduce ? false : "position"}
                initial={enter}
                animate={{ opacity: 1, x: 0, transition: reduce ? undefined : { x: spring, opacity: { duration: 0.16, delay: seen.late ? 0.2 : 0 } } }}
                exit={reduce ? { opacity: 0 } : { opacity: 0, x: -6, pointerEvents: "none", transition: { duration: 0.08 } }}
                transition={reduce ? { duration: 0 } : spring}
                className={`flex min-w-0 items-center gap-0.5 ${!squeeze ? "shrink-0" : i === shown.length - 1 ? "shrink-[0.4]" : ""}`}
              >
                {i > 0 && <Separator kind={separator} />}
                <Crumb item={item} index={index} current={index === items.length - 1} text={text} onNavigate={onNavigate} />
              </motion.li>
            );
            if (!(fold && i === 0)) return [li];
            return [li, (
              <motion.li key="fold" layout={reduce ? false : "position"} initial={enter}
                animate={{ opacity: 1, x: 0 }} exit={{ opacity: 0, pointerEvents: "none", transition: { duration: reduce ? 0 : 0.1 } }}
                transition={reduce ? { duration: 0 } : spring} className="relative flex shrink-0 items-center gap-0.5">
                <Separator kind={separator} />
                <FoldMenu key={sig} items={hidden} offset={1} onPick={(it, at, e) => onNavigate?.(it, at, e)}
                  text={t("显示其余 {0} 项", hidden.length)} reduce={reduce} />
              </motion.li>
            )];
          })}
        </AnimatePresence>
      </ol>
    </nav>
  );
}
