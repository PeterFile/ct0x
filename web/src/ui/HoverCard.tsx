import { t } from "../i18n/ui";
import {
  cloneElement,
  createContext,
  useCallback,
  useContext,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type FocusEvent,
  type HTMLAttributes,
  type KeyboardEvent,
  type MouseEvent,
  type PointerEvent,
  type ReactElement,
  type ReactNode,
  type Ref,
  type RefObject,
} from "react";
import { createPortal } from "react-dom";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { fastSpring, useReduce } from "./useReduce";
import "./hover-card.css";

export type HoverCardPlacement = "top" | "bottom";
export type HoverCardAlign = "start" | "center" | "end";

export type HoverCardApi = {
  close: () => void;
};

export type HoverCardGroupProps = {
  children: ReactNode;
  warmWindow?: number;
  warmOpenDelay?: number;
};

export type HoverCardProps = {
  trigger: ReactElement<HTMLAttributes<HTMLElement>>;
  children: ReactNode | ((api: HoverCardApi) => ReactNode);
  placement?: HoverCardPlacement;
  align?: HoverCardAlign;
  avoidCollisions?: boolean;
  portal?: boolean;
  width?: number;
  openDelay?: number;
  allowWarmOpen?: boolean;
  closeDelay?: number;
  open?: boolean;
  defaultOpen?: boolean;
  onOpenChange?: (open: boolean) => void;
  disabled?: boolean;
  "aria-label"?: string;
  "data-member-tint"?: string;
  className?: string;
};

type GroupController = {
  warmOpenDelay: number;
  prepareOpen: (id: string) => boolean;
  claimOpen: (id: string, closeNow: () => void) => void;
  notifyClose: (id: string) => void;
  unregister: (id: string) => void;
};

type PanelPosition = {
  x: number;
  y: number;
  side: HoverCardPlacement;
  originX: number;
  ready: boolean;
};

type TriggerElementProps = HTMLAttributes<HTMLElement> & {
  ref?: Ref<HTMLElement>;
  "data-hover-open"?: "true";
};

const GAP = 8;
const VIEWPORT_MARGIN = 8;
const INTENT_MIN_DISTANCE = 10;
const INTENT_MIN_VELOCITY = 0.15;
const INTERACTIVE_TAGS = new Set(["a", "button", "input", "select", "textarea", "summary"]);
const INTERACTIVE_ROLES = new Set([
  "application", "button", "checkbox", "combobox", "gridcell", "link", "listbox",
  "menuitem", "menuitemcheckbox", "menuitemradio", "option", "radio", "row",
  "rowheader", "searchbox", "slider", "spinbutton", "switch", "tab", "textbox",
  "treegrid", "treeitem",
]);

const HoverCardGroupContext = createContext<GroupController | null>(null);

function isAnchorClippedOut(anchorEl: HTMLElement, scrollTarget?: EventTarget | null) {
  if (!anchorEl.isConnected) return true;
  const rect = anchorEl.getBoundingClientRect();
  if (rect.width === 0 && rect.height === 0) return false;
  if (
    rect.bottom <= 0 ||
    rect.top >= window.innerHeight ||
    rect.right <= 0 ||
    rect.left >= window.innerWidth
  ) {
    return true;
  }
  if (
    scrollTarget instanceof Element &&
    scrollTarget !== document.documentElement &&
    scrollTarget !== document.body &&
    scrollTarget.contains(anchorEl)
  ) {
    const bounds = scrollTarget.getBoundingClientRect();
    if (
      (bounds.width > 0 || bounds.height > 0) &&
      (rect.bottom <= bounds.top ||
        rect.top >= bounds.bottom ||
        rect.right <= bounds.left ||
        rect.left >= bounds.right)
    ) {
      return true;
    }
  }
  let current = anchorEl.parentElement;
  while (current && current !== document.documentElement) {
    const style = window.getComputedStyle(current);
    const clipY = /(auto|scroll|hidden|clip)/.test(style.overflowY);
    const clipX = /(auto|scroll|hidden|clip)/.test(style.overflowX);
    if (clipY || clipX) {
      const bounds = current.getBoundingClientRect();
      if (bounds.width > 0 || bounds.height > 0) {
        if (clipY && (rect.bottom <= bounds.top || rect.top >= bounds.bottom)) return true;
        if (clipX && (rect.right <= bounds.left || rect.left >= bounds.right)) return true;
      }
    }
    current = current.parentElement;
  }
  return false;
}

function hasExternalSelection(panelEl: HTMLElement | null) {
  const selection = typeof window !== "undefined" ? window.getSelection?.() : null;
  if (!selection || selection.isCollapsed || selection.toString().length === 0) return false;
  if (
    panelEl &&
    selection.anchorNode &&
    selection.focusNode &&
    panelEl.contains(selection.anchorNode) &&
    panelEl.contains(selection.focusNode)
  ) {
    return false;
  }
  return true;
}

function assignRef<T>(ref: Ref<T> | undefined, value: T | null) {
  if (typeof ref === "function") return ref(value);
  if (ref && typeof ref === "object") ref.current = value;
  return undefined;
}

function matchesFocusVisible(el: HTMLElement) {
  try {
    return el.matches(":focus-visible");
  } catch {
    return false;
  }
}

function isImeEvent(event: { isComposing?: boolean; keyCode?: number }) {
  return Boolean(event.isComposing) || event.keyCode === 229;
}

export function HoverCardGroup({
  children,
  warmWindow = 350,
  warmOpenDelay = 0,
}: HoverCardGroupProps) {
  const stateRef = useRef<{
    active: { id: string; close: () => void } | null;
    lastClosedAt: number | null;
  }>({ active: null, lastClosedAt: null });
  const warmWindowRef = useRef(warmWindow);
  useLayoutEffect(() => {
    warmWindowRef.current = warmWindow;
  }, [warmWindow]);

  const controller = useMemo<GroupController>(
    () => ({
      warmOpenDelay,
      prepareOpen(id) {
        const now = Date.now();
        const current = stateRef.current.active;
        const other = current && current.id !== id ? current : null;
        const warm =
          Boolean(other) ||
          (stateRef.current.lastClosedAt !== null &&
            now - stateRef.current.lastClosedAt <= warmWindowRef.current);
        if (other) {
          stateRef.current.active = null;
          stateRef.current.lastClosedAt = now;
          other.close();
        }
        return warm;
      },
      claimOpen(id, closeNow) {
        const current = stateRef.current.active;
        if (current && current.id !== id) {
          stateRef.current.active = null;
          stateRef.current.lastClosedAt = Date.now();
          current.close();
        }
        stateRef.current.active = { id, close: closeNow };
      },
      notifyClose(id) {
        if (stateRef.current.active?.id === id) {
          stateRef.current.active = null;
        }
        stateRef.current.lastClosedAt = Date.now();
      },
      unregister(id) {
        if (stateRef.current.active?.id === id) {
          stateRef.current.active = null;
        }
      },
    }),
    [warmOpenDelay],
  );

  return (
    <HoverCardGroupContext.Provider value={controller}>
      {children}
    </HoverCardGroupContext.Provider>
  );
}

type HoverCardPanelProps = {
  id: string;
  ariaLabel: string;
  memberTint?: string;
  className: string;
  width: number;
  placement: HoverCardPlacement;
  align: HoverCardAlign;
  avoidCollisions: boolean;
  portal: boolean;
  reduce: boolean;
  triggerRef: RefObject<HTMLElement | null>;
  wrapperRef: RefObject<HTMLSpanElement | null>;
  panelRef: RefObject<HTMLDivElement | null>;
  onPointerEnter: (event: PointerEvent<HTMLDivElement>) => void;
  onPointerLeave: (event: PointerEvent<HTMLDivElement>) => void;
  onFocus: (event: FocusEvent<HTMLDivElement>) => void;
  onBlur: (event: FocusEvent<HTMLDivElement>) => void;
  onKeyDown: (event: KeyboardEvent<HTMLDivElement>) => void;
  onOutOfView: () => void;
  children: ReactNode;
};

function HoverCardPanel({
  id,
  ariaLabel,
  memberTint,
  className,
  width,
  placement,
  align,
  avoidCollisions,
  portal,
  reduce,
  triggerRef,
  wrapperRef,
  panelRef,
  onPointerEnter,
  onPointerLeave,
  onFocus,
  onBlur,
  onKeyDown,
  onOutOfView,
  children,
}: HoverCardPanelProps) {
  const present = useIsPresent();
  const onOutOfViewRef = useRef(onOutOfView);
  useLayoutEffect(() => {
    onOutOfViewRef.current = onOutOfView;
  });
  const [pos, setPos] = useState<PanelPosition>(() => ({
    x: 0,
    y: 0,
    side: placement,
    originX: Math.round(width / 2),
    ready: false,
  }));

  useLayoutEffect(() => {
    if (!present) return;
    const panelEl = panelRef.current;
    const anchorEl = triggerRef.current ?? wrapperRef.current;
    if (!panelEl || !anchorEl) return;

    const measure = () => {
      const triggerRect = anchorEl.getBoundingClientRect();
      const root = portal ? null : wrapperRef.current;
      const rootRect = root?.getBoundingClientRect();
      const scaleX = rootRect?.width && root?.offsetWidth ? rootRect.width / root.offsetWidth : 1;
      const scaleY = rootRect?.height && root?.offsetHeight ? rootRect.height / root.offsetHeight : 1;
      const panelWidth = panelEl.offsetWidth * scaleX || panelEl.getBoundingClientRect().width || width * scaleX;
      const panelHeight = panelEl.offsetHeight * scaleY || panelEl.getBoundingClientRect().height;
      const gap = GAP * scaleY;
      const vw = window.innerWidth;
      const vh = window.innerHeight;

      const spaceBelow = vh - triggerRect.bottom - gap - VIEWPORT_MARGIN;
      const spaceAbove = triggerRect.top - gap - VIEWPORT_MARGIN;
      let side: HoverCardPlacement = placement;
      if (avoidCollisions) {
        if (placement === "bottom" && spaceBelow < panelHeight && spaceAbove > spaceBelow) {
          side = "top";
        } else if (placement === "top" && spaceAbove < panelHeight && spaceBelow > spaceAbove) {
          side = "bottom";
        }
      }

      let viewportTop =
        side === "top" ? triggerRect.top - panelHeight - gap : triggerRect.bottom + gap;
      if (avoidCollisions) {
        const maxTop = Math.max(VIEWPORT_MARGIN, vh - panelHeight - VIEWPORT_MARGIN);
        viewportTop = Math.min(Math.max(VIEWPORT_MARGIN, viewportTop), maxTop);
      }

      let viewportLeft =
        align === "center"
          ? triggerRect.left + triggerRect.width / 2 - panelWidth / 2
          : align === "end"
            ? triggerRect.right - panelWidth
            : triggerRect.left;
      if (avoidCollisions) {
        const maxLeft = Math.max(VIEWPORT_MARGIN, vw - panelWidth - VIEWPORT_MARGIN);
        viewportLeft = Math.min(Math.max(VIEWPORT_MARGIN, viewportLeft), maxLeft);
      }

      const triggerCenterX = triggerRect.left + triggerRect.width / 2;
      const originX = Math.round(Math.min(Math.max(0, triggerCenterX - viewportLeft), panelWidth) / scaleX);
      const x = Math.round(rootRect ? (viewportLeft - rootRect.left) / scaleX : viewportLeft);
      const rawY = rootRect ? (viewportTop - rootRect.top) / scaleY : viewportTop;
      const y = side === "bottom" ? Math.floor(rawY) : Math.ceil(rawY);

      setPos(prev =>
        prev.ready &&
        prev.x === x &&
        prev.y === y &&
        prev.side === side &&
        prev.originX === originX
          ? prev
          : { x, y, side, originX, ready: true },
      );
    };

    const onScroll = (event: Event) => {
      if (event.target instanceof Node && panelEl.contains(event.target)) return;
      if (
        event.target instanceof Node &&
        event.target !== document &&
        event.target !== document.documentElement &&
        !event.target.contains(anchorEl)
      ) {
        return;
      }
      if (isAnchorClippedOut(anchorEl, event.target)) {
        onOutOfViewRef.current();
        return;
      }
      measure();
    };

    measure();
    const observer = typeof ResizeObserver === "undefined" ? undefined : new ResizeObserver(measure);
    observer?.observe(panelEl);
    observer?.observe(anchorEl);
    window.addEventListener("resize", measure);
    window.addEventListener("scroll", onScroll, true);
    return () => {
      observer?.disconnect();
      window.removeEventListener("resize", measure);
      window.removeEventListener("scroll", onScroll, true);
    };
  }, [present, placement, align, avoidCollisions, portal, width, panelRef, triggerRef, wrapperRef]);

  const top = pos.side === "top";
  const from = reduce ? { opacity: 0 } : { opacity: 0, scale: 0.96, y: top ? 6 : -6 };
  const panelClass = className ? `ui-kit ui-hover-card ${className}` : "ui-kit ui-hover-card";

  const node = (
    <motion.div
      ref={panelRef}
      id={id}
      role="dialog"
      aria-label={ariaLabel}
      aria-hidden={!present || undefined}
      inert={!present}
      data-placement={pos.side}
      data-state={present ? "open" : "closed"}
      data-reduce={reduce || undefined}
      data-member-tint={memberTint}
      className={panelClass}
      style={{
        position: portal ? "fixed" : "absolute",
        left: pos.x,
        top: pos.y,
        width,
        transformOrigin: `${pos.originX}px ${top ? "100%" : "0%"}`,
      }}
      initial={from}
      animate={{ opacity: pos.ready ? 1 : 0, scale: 1, y: 0 }}
      exit={{ ...from, pointerEvents: "none", transition: { duration: reduce ? 0 : 0.12 } }}
      transition={reduce ? { duration: 0 } : fastSpring}
      onPointerEnter={event => {
        if (!present) return;
        onPointerEnter(event);
      }}
      onPointerLeave={event => {
        if (!present) return;
        onPointerLeave(event);
      }}
      onFocus={event => {
        if (!present) return;
        onFocus(event);
      }}
      onBlur={event => {
        if (!present) return;
        onBlur(event);
      }}
      onKeyDown={event => {
        if (!present) return;
        onKeyDown(event);
      }}
    >
      {children}
    </motion.div>
  );

  if (portal && typeof document !== "undefined") {
    const container =
      (triggerRef.current ?? wrapperRef.current)?.closest("dialog[open]") ?? document.body;
    return createPortal(node, container);
  }
  return node;
}

export function HoverCard({
  trigger,
  children,
  placement = "bottom",
  align = "start",
  avoidCollisions = true,
  portal = true,
  width = 300,
  openDelay = 500,
  allowWarmOpen = true,
  closeDelay = 150,
  open,
  defaultOpen = false,
  onOpenChange,
  disabled = false,
  "aria-label": ariaLabel,
  "data-member-tint": memberTint,
  className = "",
}: HoverCardProps) {
  const cardId = useId();
  const panelId = useId();
  const reduce = useReduce();
  const group = useContext(HoverCardGroupContext);

  const controlled = open !== undefined;
  const [uncontrolledOpen, setUncontrolledOpen] = useState(Boolean(defaultOpen));
  const isOpen = !disabled && (controlled ? Boolean(open) : uncontrolledOpen);

  const wrapperRef = useRef<HTMLSpanElement | null>(null);
  const triggerRef = useRef<HTMLElement | null>(null);
  const panelRef = useRef<HTMLDivElement | null>(null);
  const openTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const closeTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const intentAnchorRef = useRef<{ x: number; y: number; at: number; delay: number } | null>(null);
  const pointerInsideTriggerRef = useRef(false);
  const pointerInsidePanelRef = useRef(false);
  const focusInsideTriggerRef = useRef(false);
  const focusInsidePanelRef = useRef(false);
  const pointerFocusRef = useRef(false);
  const pointerDownAbortRef = useRef<AbortController | null>(null);
  const openGuardAbortRef = useRef<AbortController | null>(null);
  const suppressFocusOpenRef = useRef(false);
  const prevOpenRef = useRef(isOpen);

  const isOpenRef = useRef(isOpen);
  const disabledRef = useRef(disabled);
  const controlledRef = useRef(controlled);
  const onOpenChangeRef = useRef(onOpenChange);

  useLayoutEffect(() => {
    isOpenRef.current = isOpen;
    disabledRef.current = disabled;
    controlledRef.current = controlled;
    onOpenChangeRef.current = onOpenChange;
  });

  const clearOpenTimer = useCallback(() => {
    intentAnchorRef.current = null;
    openGuardAbortRef.current?.abort();
    openGuardAbortRef.current = null;
    if (openTimerRef.current !== null) {
      clearTimeout(openTimerRef.current);
      openTimerRef.current = null;
    }
  }, []);

  const clearCloseTimer = useCallback(() => {
    if (closeTimerRef.current !== null) {
      clearTimeout(closeTimerRef.current);
      closeTimerRef.current = null;
    }
  }, []);

  const clearTimers = useCallback(() => {
    clearOpenTimer();
    clearCloseTimer();
  }, [clearOpenTimer, clearCloseTimer]);

  const setOpen = useCallback(
    (next: boolean) => {
      clearTimers();
      if (next && disabledRef.current) return;
      if (next === isOpenRef.current) return;
      if (!next) {
        pointerInsidePanelRef.current = false;
        focusInsideTriggerRef.current = false;
        focusInsidePanelRef.current = false;
      }
      if (!controlledRef.current) {
        isOpenRef.current = next;
        setUncontrolledOpen(next);
      }
      onOpenChangeRef.current?.(next);
    },
    [clearTimers],
  );

  const closeImmediate = useCallback(() => {
    setOpen(false);
  }, [setOpen]);

  const scheduleClose = useCallback(() => {
    clearOpenTimer();
    clearCloseTimer();
    if (!isOpenRef.current) return;
    if (
      pointerInsideTriggerRef.current ||
      pointerInsidePanelRef.current ||
      focusInsideTriggerRef.current ||
      focusInsidePanelRef.current
    ) {
      return;
    }
    if (closeDelay <= 0) {
      setOpen(false);
      return;
    }
    closeTimerRef.current = setTimeout(() => {
      closeTimerRef.current = null;
      setOpen(false);
    }, closeDelay);
  }, [clearOpenTimer, clearCloseTimer, closeDelay, setOpen]);

  const scheduleOpen = useCallback(
    (delay: number) => {
      clearCloseTimer();
      clearOpenTimer();
      if (disabledRef.current || isOpenRef.current) return;
      if (delay <= 0) {
        const anchor = triggerRef.current ?? wrapperRef.current;
        if (anchor && isAnchorClippedOut(anchor)) return;
        setOpen(true);
        return;
      }
      const ac = new AbortController();
      openGuardAbortRef.current = ac;
      const onScrollDuringWait = (event: Event) => {
        const anchor = triggerRef.current ?? wrapperRef.current;
        if (
          !anchor ||
          !(event.target instanceof Node) ||
          event.target === document ||
          event.target === document.documentElement ||
          event.target.contains(anchor)
        ) {
          clearOpenTimer();
        }
      };
      const onSelectionDuringWait = () => {
        if (hasExternalSelection(panelRef.current)) clearOpenTimer();
      };
      window.addEventListener("scroll", onScrollDuringWait, { capture: true, signal: ac.signal });
      document.addEventListener("selectionchange", onSelectionDuringWait, { signal: ac.signal });
      openTimerRef.current = setTimeout(() => {
        openTimerRef.current = null;
        openGuardAbortRef.current?.abort();
        openGuardAbortRef.current = null;
        const anchor = triggerRef.current ?? wrapperRef.current;
        if (anchor && isAnchorClippedOut(anchor)) return;
        setOpen(true);
      }, delay);
    },
    [clearCloseTimer, clearOpenTimer, setOpen],
  );

  const dismissByEscape = useCallback(
    (restoreFocus: boolean) => {
      setOpen(false);
      if (restoreFocus && triggerRef.current) {
        suppressFocusOpenRef.current = true;
        triggerRef.current.focus({ preventScroll: true });
        suppressFocusOpenRef.current = false;
      }
    },
    [setOpen],
  );

  useLayoutEffect(() => {
    const wasOpen = prevOpenRef.current;
    prevOpenRef.current = isOpen;
    if (isOpen) {
      group?.claimOpen(cardId, closeImmediate);
    } else if (wasOpen) {
      pointerInsidePanelRef.current = false;
      focusInsideTriggerRef.current = false;
      focusInsidePanelRef.current = false;
      group?.notifyClose(cardId);
    }
  }, [isOpen, group, cardId, closeImmediate]);

  useEffect(() => {
    if (!disabled) return;
    clearTimers();
    pointerInsideTriggerRef.current = false;
    pointerInsidePanelRef.current = false;
    focusInsideTriggerRef.current = false;
    focusInsidePanelRef.current = false;
    if (!controlled) {
      setUncontrolledOpen(false);
    }
  }, [disabled, controlled, clearTimers]);

  useEffect(() => {
    return () => {
      clearTimers();
      pointerDownAbortRef.current?.abort();
      group?.unregister(cardId);
    };
  }, [clearTimers, group, cardId]);

  useEffect(() => {
    if (!isOpen) return;
    const onWindowKeyDown = (event: globalThis.KeyboardEvent) => {
      if (event.defaultPrevented || event.key !== "Escape" || isImeEvent(event)) return;
      const focusInPanel = Boolean(
        panelRef.current &&
          document.activeElement &&
          panelRef.current.contains(document.activeElement),
      );
      event.preventDefault();
      dismissByEscape(focusInPanel);
    };
    const onOutsidePointerDown = (event: Event) => {
      const target = event.target;
      if (!(target instanceof Node)) return;
      if (triggerRef.current?.contains(target) || panelRef.current?.contains(target)) return;
      setOpen(false);
    };
    const onSelectionChange = () => {
      if (hasExternalSelection(panelRef.current)) setOpen(false);
    };
    window.addEventListener("keydown", onWindowKeyDown);
    window.addEventListener("pointerdown", onOutsidePointerDown, true);
    document.addEventListener("selectionchange", onSelectionChange);
    return () => {
      window.removeEventListener("keydown", onWindowKeyDown);
      window.removeEventListener("pointerdown", onOutsidePointerDown, true);
      document.removeEventListener("selectionchange", onSelectionChange);
    };
  }, [isOpen, dismissByEscape, setOpen]);

  const isInsideCard = useCallback((node: EventTarget | null) => {
    if (!(node instanceof Node)) return false;
    return Boolean(triggerRef.current?.contains(node) || panelRef.current?.contains(node));
  }, []);

  const triggerProps = trigger.props as TriggerElementProps;
  const externalTriggerRef = triggerProps.ref;
  const setTriggerRef = useCallback(
    (node: HTMLElement | null) => {
      triggerRef.current = node;
      const cleanup = assignRef(externalTriggerRef, node);
      if (typeof cleanup === "function") {
        return () => {
          triggerRef.current = null;
          cleanup();
        };
      }
      return undefined;
    },
    [externalTriggerRef],
  );

  const handleTriggerPointerEnter = (event: PointerEvent<HTMLElement>) => {
    triggerProps.onPointerEnter?.(event);
    if (disabled || event.pointerType === "touch" || Boolean(event.buttons)) return;
    pointerInsideTriggerRef.current = true;
    clearCloseTimer();
    if (isOpenRef.current) return;
    const warm = group?.prepareOpen(cardId) ?? false;
    const delay = allowWarmOpen && warm && group ? Math.min(openDelay, group.warmOpenDelay) : openDelay;
    scheduleOpen(delay);
    if (delay > 0) {
      intentAnchorRef.current = { x: event.clientX, y: event.clientY, at: Date.now(), delay };
    }
  };

  const handleTriggerPointerMove = (event: PointerEvent<HTMLElement>) => {
    triggerProps.onPointerMove?.(event);
    if (
      disabled ||
      isOpenRef.current ||
      openTimerRef.current === null ||
      event.pointerType === "touch" ||
      Boolean(event.buttons)
    ) {
      return;
    }
    const anchor = intentAnchorRef.current;
    if (!anchor) return;
    const distance = Math.hypot(event.clientX - anchor.x, event.clientY - anchor.y);
    if (distance < INTENT_MIN_DISTANCE) return;
    const now = Date.now();
    const velocity = distance / Math.max(now - anchor.at, 1);
    const nextAnchor = { x: event.clientX, y: event.clientY, at: now, delay: anchor.delay };
    if (velocity >= INTENT_MIN_VELOCITY) {
      scheduleOpen(anchor.delay);
    }
    intentAnchorRef.current = nextAnchor;
  };

  const handleTriggerPointerLeave = (event: PointerEvent<HTMLElement>) => {
    triggerProps.onPointerLeave?.(event);
    if (event.pointerType === "touch") return;
    pointerInsideTriggerRef.current = false;
    if (event.relatedTarget instanceof Node && panelRef.current?.contains(event.relatedTarget)) {
      return;
    }
    scheduleClose();
  };

  const handleTriggerPointerDown = (event: PointerEvent<HTMLElement>) => {
    triggerProps.onPointerDown?.(event);
    clearOpenTimer();
    pointerDownAbortRef.current?.abort();
    pointerFocusRef.current = true;
    const ac = new AbortController();
    pointerDownAbortRef.current = ac;
    const clear = () => {
      pointerFocusRef.current = false;
      ac.abort();
    };
    window.addEventListener("pointerup", clear, { capture: true, signal: ac.signal });
    window.addEventListener("pointercancel", clear, { capture: true, signal: ac.signal });
    window.addEventListener("keydown", clear, { capture: true, signal: ac.signal });
  };

  const handleTriggerFocus = (event: FocusEvent<HTMLElement>) => {
    triggerProps.onFocus?.(event);
    if (disabled) return;
    const wasPointer = pointerFocusRef.current;
    pointerFocusRef.current = false;
    pointerDownAbortRef.current?.abort();
    if (suppressFocusOpenRef.current) {
      suppressFocusOpenRef.current = false;
      return;
    }
    const focusVisible = matchesFocusVisible(event.currentTarget);
    if (wasPointer && !focusVisible) return;
    focusInsideTriggerRef.current = true;
    clearTimers();
    if (!isOpenRef.current) {
      group?.prepareOpen(cardId);
      setOpen(true);
    }
  };

  const handleTriggerBlur = (event: FocusEvent<HTMLElement>) => {
    triggerProps.onBlur?.(event);
    if (isInsideCard(event.relatedTarget)) {
      if (event.relatedTarget instanceof Node && panelRef.current?.contains(event.relatedTarget)) {
        focusInsideTriggerRef.current = false;
        focusInsidePanelRef.current = true;
      }
      return;
    }
    focusInsideTriggerRef.current = false;
    focusInsidePanelRef.current = false;
    clearOpenTimer();
    if (isOpenRef.current && !pointerInsideTriggerRef.current && !pointerInsidePanelRef.current) {
      setOpen(false);
    }
  };

  const handleTriggerKeyDown = (event: KeyboardEvent<HTMLElement>) => {
    triggerProps.onKeyDown?.(event);
    if (
      !isOpenRef.current ||
      event.defaultPrevented ||
      event.key !== "Escape" ||
      isImeEvent(event.nativeEvent)
    ) {
      return;
    }
    event.preventDefault();
    event.stopPropagation();
    dismissByEscape(false);
  };

  const handlePanelPointerEnter = (event: PointerEvent<HTMLDivElement>) => {
    if (disabled || event.pointerType === "touch") return;
    pointerInsidePanelRef.current = true;
    clearCloseTimer();
  };

  const handlePanelPointerLeave = (event: PointerEvent<HTMLDivElement>) => {
    if (event.pointerType === "touch") return;
    pointerInsidePanelRef.current = false;
    if (event.relatedTarget instanceof Node && triggerRef.current?.contains(event.relatedTarget)) {
      return;
    }
    scheduleClose();
  };

  const handlePanelFocus = () => {
    focusInsidePanelRef.current = true;
    clearCloseTimer();
  };

  const handlePanelBlur = (event: FocusEvent<HTMLDivElement>) => {
    if (isInsideCard(event.relatedTarget)) {
      if (event.relatedTarget instanceof Node && triggerRef.current?.contains(event.relatedTarget)) {
        focusInsidePanelRef.current = false;
        focusInsideTriggerRef.current = true;
      }
      return;
    }
    focusInsidePanelRef.current = false;
    focusInsideTriggerRef.current = false;
    clearOpenTimer();
    if (isOpenRef.current && !pointerInsideTriggerRef.current && !pointerInsidePanelRef.current) {
      setOpen(false);
    }
  };

  const handlePanelKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (
      !isOpenRef.current ||
      event.defaultPrevented ||
      event.key !== "Escape" ||
      isImeEvent(event.nativeEvent)
    ) {
      return;
    }
    event.preventDefault();
    event.stopPropagation();
    dismissByEscape(true);
  };

  const api = useMemo<HoverCardApi>(() => ({ close: closeImmediate }), [closeImmediate]);
  const isInteractiveTrigger =
    typeof trigger.type !== "string" ||
    INTERACTIVE_TAGS.has(trigger.type) ||
    (typeof triggerProps.role === "string" && INTERACTIVE_ROLES.has(triggerProps.role));
  const describedBy = isOpen
    ? [triggerProps["aria-describedby"], panelId].filter(Boolean).join(" ")
    : triggerProps["aria-describedby"];

  const handleTriggerClick = (event: MouseEvent<HTMLElement>) => {
    triggerProps.onClick?.(event);
    if (event.defaultPrevented) return;
    if (
      triggerProps.onClick ||
      (event.target instanceof Element &&
        event.target.closest('button, a[href], [role="button"]'))
    ) {
      closeImmediate();
    }
  };

  const clonedTrigger = cloneElement(trigger, {
    ref: setTriggerRef,
    "data-hover-open": isOpen ? "true" : undefined,
    ...(isInteractiveTrigger
      ? {
          "aria-expanded": isOpen,
          "aria-controls": isOpen ? panelId : undefined,
        }
      : {
          "aria-describedby": describedBy,
        }),
    onClick: handleTriggerClick,
    onPointerEnter: handleTriggerPointerEnter,
    onPointerMove: handleTriggerPointerMove,
    onPointerLeave: handleTriggerPointerLeave,
    onPointerDown: handleTriggerPointerDown,
    onFocus: handleTriggerFocus,
    onBlur: handleTriggerBlur,
    onKeyDown: handleTriggerKeyDown,
  } as TriggerElementProps);

  return (
    <span ref={wrapperRef} className="ui-kit ui-hover-card-root" data-portal={portal ? "true" : undefined}>
      {clonedTrigger}
      <AnimatePresence>
        {isOpen && (
          <HoverCardPanel
            key="hover-card"
            id={panelId}
            ariaLabel={ariaLabel ?? t("预览卡片")}
            memberTint={memberTint}
            className={className}
            width={width}
            placement={placement}
            align={align}
            avoidCollisions={avoidCollisions}
            portal={portal}
            reduce={reduce}
            triggerRef={triggerRef}
            wrapperRef={wrapperRef}
            panelRef={panelRef}
            onPointerEnter={handlePanelPointerEnter}
            onPointerLeave={handlePanelPointerLeave}
            onFocus={handlePanelFocus}
            onBlur={handlePanelBlur}
            onKeyDown={handlePanelKeyDown}
            onOutOfView={closeImmediate}
          >
            {typeof children === "function" ? children(api) : children}
          </HoverCardPanel>
        )}
      </AnimatePresence>
    </span>
  );
}
