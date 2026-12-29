import { t } from "../i18n/ui";
import {
  cloneElement,
  useCallback,
  useEffect,
  useEffectEvent,
  useId,
  useRef,
  useState,
  useSyncExternalStore,
  type FocusEvent,
  type HTMLAttributes,
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent,
  type ReactElement,
  type ReactNode,
  type RefObject,
} from "react";
import { createPortal } from "react-dom";
import { AnimatePresence, motion } from "motion/react";
import { X } from "lucide-react";
import { usePanelEntrance } from "./usePanelEntrance";
import { useOnePress } from "./useOnePress";
import "./popover.css";

const noSubscribe = () => () => {};

export type PopoverPlacement = "top" | "bottom";
export type PopoverAlign = "start" | "center" | "end";

export interface PopoverApi {
  close: () => void;
}

export interface PopoverProps {
  trigger: ReactElement<HTMLAttributes<HTMLElement>>;
  children: ReactNode | ((api: PopoverApi) => ReactNode);
  title?: ReactNode;
  description?: ReactNode;
  showClose?: boolean;
  closeLabel?: string;
  placement?: PopoverPlacement;
  align?: PopoverAlign;
  avoidCollisions?: boolean;
  portal?: boolean;
  width?: number;
  gap?: number;
  isNestedOverlay?: (target: EventTarget | null) => boolean;
  arrow?: boolean;
  open?: boolean;
  defaultOpen?: boolean;
  onOpenChange?: (open: boolean) => void;
  initialFocus?: RefObject<HTMLElement | null> | "panel";
  autoFocus?: boolean;
  "aria-label"?: string;
  disabled?: boolean;
  className?: string;
}

const GAP = 10;
const EDGE = 8;
const owners = new WeakMap<Element, RefObject<HTMLDivElement | null>>();
const FOCUSABLE = 'button:not([disabled]), a[href], input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

function Arrow({ side, x }: { side: PopoverPlacement; x: number }) {
  const up = side === "bottom";
  return (
    <svg
      aria-hidden
      width="16"
      height="8"
      viewBox="0 0 16 8"
      style={{ left: x - 9 }}
      className={`ui-popover-arrow ${up ? "ui-popover-arrow-up" : "ui-popover-arrow-down"}`}
    >
      <path d="M0 9V8L6.3 1.2c.9-1 2.5-1 3.4 0L16 8v1Z" className="ui-popover-arrow-fill" />
      <path d="M0 8 6.3 1.2c.9-1 2.5-1 3.4 0L16 8" className="ui-popover-arrow-stroke" />
    </svg>
  );
}

export function Popover({
  trigger,
  children,
  title,
  description,
  showClose = false,
  closeLabel = t("关闭"),
  placement = "bottom",
  align = "center",
  avoidCollisions = true,
  portal = false,
  width = 320,
  gap = GAP,
  isNestedOverlay,
  arrow = true,
  open: openProp,
  defaultOpen = false,
  onOpenChange,
  initialFocus,
  autoFocus = true,
  "aria-label": ariaLabel,
  disabled = false,
  className = "",
}: PopoverProps) {
  const id = useId();
  const hydrated = useSyncExternalStore(noSubscribe, () => true, () => false);
  const [inner, setInner] = useState(defaultOpen);
  const open = !disabled && (openProp ?? inner);
  const [pos, setPos] = useState({ side: placement, left: 0, y: gap, arrow: width / 2, ready: false });
  const wrap = useRef<HTMLDivElement>(null);
  const panel = useRef<HTMLDivElement | null>(null);
  useOnePress(wrap);
  useOnePress(panel);
  const [engaged, setEngaged] = useState(false);
  const [restoreOnExit, setRestoreOnExit] = useState(false);

  const triggerEl = () => wrap.current?.firstElementChild as HTMLElement | null;

  const holds = (node: Node | null) => {
    if (isNestedOverlay?.(node)) return true;
    for (let n = node; n; ) {
      if (wrap.current?.contains(n) || panel.current?.contains(n)) return true;
      const host = (n instanceof Element ? n : n.parentElement)?.closest("[data-popover-portal]");
      n = (host && owners.get(host)?.current) ?? null;
    }
    return false;
  };

  const setOpen = useCallback(
    (next: boolean) => {
      if (openProp === undefined) setInner(next);
      onOpenChange?.(next);
    },
    [openProp, onOpenChange]
  );

  const close = useCallback(
    (restore: boolean) => {
      setEngaged(false);
      setRestoreOnExit(restore);
      setOpen(false);
    },
    [setOpen]
  );

  const place = useCallback(() => {
    const w = wrap.current;
    const c = panel.current;
    const t0 = w?.firstElementChild;
    if (!w || !c || !t0) return;
    const t = t0.getBoundingClientRect();
    const rect = w.getBoundingClientRect();
    const box = portal ? { left: 0 } : rect;
    const k = !portal && w.offsetWidth ? rect.width / w.offsetWidth : 1;
    const cw = c.offsetWidth * k || c.getBoundingClientRect().width;
    const ch = c.offsetHeight * k || c.getBoundingClientRect().height;
    const below = window.innerHeight - t.bottom - gap * k;
    const above = t.top - gap * k;
    const flip = avoidCollisions && (placement === "bottom" ? below < ch && above > below : above < ch && below > above);
    const side: PopoverPlacement = flip ? (placement === "bottom" ? "top" : "bottom") : placement;
    const want = align === "start" ? t.left : align === "end" ? t.right - cw : t.left + t.width / 2 - cw / 2;
    const vw = Math.min(window.innerWidth, document.documentElement.clientWidth || window.innerWidth);
    const max = Math.max(EDGE, vw - EDGE - cw);
    const left = ((avoidCollisions ? Math.min(Math.max(want, EDGE), max) : want) - box.left) / k;
    const rawArrow = (t.left + t.width / 2 - box.left) / k - left;
    const arrowX = c.offsetWidth >= 36 ? Math.min(Math.max(rawArrow, 18), c.offsetWidth - 18) : (c.offsetWidth || width) / 2;
    const targetY = side === "bottom" ? t.bottom + gap * k : t.top - ch - gap * k;
    const y = portal
      ? avoidCollisions ? Math.max(EDGE, Math.min(targetY, window.innerHeight - ch - EDGE)) : targetY
      : side === "bottom" ? (t.bottom - rect.top) / k + gap : (rect.bottom - t.top) / k + gap;
    setPos((p) =>
      p.side === side && Math.abs(p.left - left) < 0.5 && Math.abs(p.y - y) < 0.5 && Math.abs(p.arrow - arrowX) < 0.5 && p.ready
        ? p
        : { side, left, y, arrow: arrowX, ready: true }
    );
  }, [placement, align, avoidCollisions, portal, width, gap]);

  if (!open && pos.ready) setPos({ ...pos, ready: false });

  const panelRef = useCallback(
    (node: HTMLDivElement | null) => {
      panel.current = node;
      if (node) {
        owners.set(node, wrap);
        place();
      }
    },
    [place]
  );

  const canDismiss = (e: KeyboardEvent) =>
    e.key === "Escape" && !e.defaultPrevented && !e.isComposing && e.keyCode !== 229 && !isNestedOverlay?.(e.target);

  const onKey = useEffectEvent((e: KeyboardEvent) => {
    if (!canDismiss(e)) return;
    const focused = document.activeElement;
    const inside = holds(focused);
    const nested = Array.from(document.querySelectorAll("[data-popover-panel]")).some((q) => {
      const w = owners.get(q)?.current;
      return q !== panel.current && !!w && w !== wrap.current && holds(w) && (w.contains(focused) || q.contains(focused));
    });
    if (nested) return;
    if (!inside && !engaged) return;
    e.preventDefault();
    close(inside);
  });

  const onOutside = useEffectEvent((e: PointerEvent) => {
    const target = e.target instanceof Element ? e.target : e.target instanceof Node ? e.target.parentElement : null;
    if (!target || holds(target)) return;
    const inside = !!panel.current?.contains(document.activeElement);
    close(inside && !target.closest(FOCUSABLE));
  });

  useEffect(() => {
    if (!open) return;
    const key = (e: KeyboardEvent) => onKey(e);
    const down = (e: PointerEvent) => onOutside(e);
    document.addEventListener("keydown", key);
    document.addEventListener("pointerdown", down, true);
    window.addEventListener("resize", place);
    window.addEventListener("scroll", place, true);
    return () => {
      document.removeEventListener("keydown", key);
      document.removeEventListener("pointerdown", down, true);
      window.removeEventListener("resize", place);
      window.removeEventListener("scroll", place, true);
    };
  }, [open, place]);

  useEffect(() => {
    const c = panel.current;
    if (!open || !c || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(() => place());
    ro.observe(c);
    if (wrap.current) ro.observe(wrap.current);
    return () => ro.disconnect();
  }, [open, place]);

  useEffect(() => {
    if (!open || !engaged || !autoFocus) return;
    const raf = requestAnimationFrame(() => {
      const c = panel.current;
      if (!c || isNestedOverlay?.(document.activeElement)) return;
      const target = initialFocus === "panel" ? c : initialFocus?.current ?? c.querySelector<HTMLElement>(FOCUSABLE) ?? c;
      target.focus({ preventScroll: true });
    });
    return () => cancelAnimationFrame(raf);
  }, [open, engaged, autoFocus, initialFocus, isNestedOverlay]);

  const restore = () => {
    if (!restoreOnExit) return;
    setRestoreOnExit(false);
    const t = triggerEl();
    const on = document.activeElement;
    if (t?.isConnected && (!on || on === document.body || holds(on))) t.focus({ preventScroll: true });
  };

  const onBlur = (e: FocusEvent<HTMLDivElement>) => {
    const next = e.relatedTarget as Node | null;
    if (open && next && !holds(next)) close(false);
  };

  const onKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    if (e.defaultPrevented || !open) return;
    if (canDismiss(e.nativeEvent)) {
      e.preventDefault();
      e.stopPropagation();
      close(true);
      return;
    }
    if (e.key !== "Tab" || !portal) return;
    const c = panel.current;
    const t = triggerEl();
    if (!c || !t) return;
    const target = e.target as HTMLElement;
    const items = Array.from(c.querySelectorAll<HTMLElement>(FOCUSABLE)).filter((el) => el.tabIndex >= 0 && el.getClientRects().length > 0);
    if (t.contains(target)) {
      if (e.shiftKey) return;
      e.preventDefault();
      (items[0] ?? c).focus({ preventScroll: true });
    } else if (c.contains(target)) {
      const side = e.shiftKey ? Node.DOCUMENT_POSITION_PRECEDING : Node.DOCUMENT_POSITION_FOLLOWING;
      const edge = !items.some((el) => el !== target && target.compareDocumentPosition(el) & side);
      if (!edge) return;
      if (e.shiftKey) e.preventDefault();
      else {
        c.inert = true;
        setTimeout(() => (c.inert = false));
        close(false);
      }
      t.focus({ preventScroll: true });
    }
  };

  const toggle = (e: MouseEvent<HTMLDivElement>) => {
    if (!triggerEl()?.contains(e.target as Node) || e.defaultPrevented || disabled) return;
    if (open) close(true);
    else {
      setRestoreOnExit(false);
      setEngaged(true);
      if (panel.current) place();
      setOpen(true);
    }
  };

  const layer = (node: ReactNode) => (portal ? hydrated && createPortal(node, document.body) : node);
  const reduce = usePanelEntrance(panel, open && pos.ready, pos.side);
  const top = pos.side === "top";
  const from = reduce ? { opacity: 0 } : { opacity: 0, scale: 0.96, y: top ? 6 : -6 };
  const api: PopoverApi = { close: () => close(true) };
  const hasHeader = Boolean(title || description);

  return (
    <div ref={wrap} onBlur={onBlur} onClick={toggle} onKeyDown={onKeyDown} className="ui-kit ui-popover">
      {cloneElement(trigger, {
        "aria-haspopup": "dialog",
        "aria-expanded": open,
        "aria-controls": open ? id : undefined,
      })}
      {layer(
        <AnimatePresence onExitComplete={restore}>
          {open && (
            <motion.div
              ref={panelRef}
              id={id}
              data-popover-panel=""
              data-popover-portal={portal ? "" : undefined}
              data-reduce={reduce || undefined}
              role="dialog"
              aria-labelledby={title ? `${id}-title` : undefined}
              aria-describedby={description ? `${id}-desc` : undefined}
              aria-label={title ? undefined : ariaLabel}
              tabIndex={-1}
              initial={false}
              animate={{ opacity: 1, scale: 1, y: 0, pointerEvents: "auto" }}
              exit={{ ...from, pointerEvents: "none", transition: { duration: reduce ? 0 : 0.12 } }}
              transition={{ duration: 0 }}
              style={{
                width,
                maxWidth: `calc(100vw - ${EDGE * 2}px)`,
                left: pos.left,
                [top && !portal ? "bottom" : "top"]: pos.y,
                transformOrigin: `${pos.arrow}px ${top ? "100%" : "0%"}`,
              }}
              className={`ui-kit ui-popover-panel ${portal ? "ui-popover-portal" : ""} ${className}`}
            >
              {arrow && <Arrow side={pos.side} x={pos.arrow} />}
              {hasHeader && (
                <div className="ui-popover-header" data-closable={showClose || undefined}>
                  {title && (
                    <h2 id={`${id}-title`} className="ui-popover-title">
                      {title}
                    </h2>
                  )}
                  {description && (
                    <p id={`${id}-desc`} className="ui-popover-description">
                      {description}
                    </p>
                  )}
                </div>
              )}
              <div className="ui-popover-body" data-standalone={!hasHeader || undefined}>
                {typeof children === "function" ? children(api) : children}
              </div>
              {showClose && (
                <button
                  type="button"
                  aria-label={closeLabel}
                  onClick={() => close(true)}
                  className="ui-popover-close outline-none"
                >
                  <X size={20} strokeWidth={1.5} aria-hidden />
                </button>
              )}
            </motion.div>
          )}
        </AnimatePresence>
      )}
    </div>
  );
}
