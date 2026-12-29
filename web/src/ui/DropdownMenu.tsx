import { t } from "../i18n/ui";
import {
  cloneElement,
  Fragment,
  useCallback,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type HTMLAttributes,
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent as ReactMouseEvent,
  type ReactElement,
  type ReactNode,
  type Ref,
  type RefObject,
} from "react";
import { createPortal } from "react-dom";
import { Check, Search } from "lucide-react";
import { ScrollRail } from "./ScrollRail";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { usePanelEntrance } from "./usePanelEntrance";
import { useOnePress } from "./useOnePress";
import "./dropdown-menu.css";

export type DropdownMenuPlacement = "top" | "bottom";
export type DropdownMenuAlign = "start" | "center" | "end";
export type DropdownMenuApi = { close: () => void };

export type DropdownMenuItem = {
  id: string;
  label: string;
  description?: ReactNode;
  describedBy?: string;
  icon?: ReactNode;
  shortcut?: string | readonly string[];
  badge?: ReactNode;
  count?: number | string;
  tone?: "default" | "danger";
  disabled?: boolean;
  checked?: boolean;
  closeOnSelect?: boolean;
  opensDialog?: boolean;
  keywords?: readonly string[];
  onSelect?: () => void;
  onCheckedChange?: (checked: boolean) => void;
};

export type DropdownMenuGroup = {
  id?: string;
  label?: ReactNode;
  items: readonly DropdownMenuItem[];
};

export type DropdownMenuProps = {
  trigger: ReactElement<HTMLAttributes<HTMLElement>>;
  groups: readonly DropdownMenuGroup[];
  header?: ReactNode;
  footer?: ReactNode | ((api: DropdownMenuApi) => ReactNode);
  searchable?: boolean;
  searchPlaceholder?: string;
  emptyText?: ReactNode;
  menuLabel?: string;
  placement?: DropdownMenuPlacement;
  align?: DropdownMenuAlign;
  avoidCollisions?: boolean;
  portal?: boolean;
  width?: number;
  open?: boolean;
  defaultOpen?: boolean;
  onOpenChange?: (open: boolean) => void;
  disabled?: boolean;
  className?: string;
};

type PositionState = {
  ready: boolean;
  top: number;
  left: number;
  side: DropdownMenuPlacement;
  maxHeight: number;
};

type InitialEdge = "first" | "last" | null;

type PanelProps = {
  menuId: string;
  menuLabel: string;
  groups: readonly DropdownMenuGroup[];
  header?: ReactNode;
  footer?: ReactNode | ((api: DropdownMenuApi) => ReactNode);
  searchable: boolean;
  searchPlaceholder: string;
  emptyText: ReactNode;
  placement: DropdownMenuPlacement;
  align: DropdownMenuAlign;
  avoidCollisions: boolean;
  portal: boolean;
  width: number;
  className: string;
  initialEdge: InitialEdge;
  rootRef: RefObject<HTMLSpanElement | null>;
  triggerRef: RefObject<HTMLElement | null>;
  onClose: (restoreFocus: boolean) => void;
};

const menuGap = 6;
const viewportMargin = 8;
const disableableTags = new Set(["button", "fieldset", "input", "optgroup", "option", "select", "textarea"]);
const focusableSelector = 'a[href], button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), [tabindex]:not([tabindex="-1"])';

function assignRef<T>(ref: Ref<T> | undefined, value: T | null) {
  if (typeof ref === "function") ref(value);
  else if (ref && typeof ref === "object") (ref as { current: T | null }).current = value;
}

function formatShortcut(shortcut: DropdownMenuItem["shortcut"]): string {
  if (!shortcut) return "";
  if (typeof shortcut === "string") return shortcut;
  return shortcut.join("");
}

function DropdownMenuPanel({
  menuId,
  menuLabel,
  groups,
  header,
  footer,
  searchable,
  searchPlaceholder,
  emptyText,
  placement,
  align,
  avoidCollisions,
  portal,
  width,
  className,
  initialEdge,
  rootRef,
  triggerRef,
  onClose,
}: PanelProps) {
  const present = useIsPresent();
  const panelRef = useRef<HTMLDivElement>(null);
  const searchInputRef = useRef<HTMLInputElement>(null);
  const onCloseRef = useRef(onClose);
  useOnePress(panelRef);

  useLayoutEffect(() => {
    onCloseRef.current = onClose;
  });

  const [query, setQuery] = useState("");
  const [pos, setPos] = useState<PositionState>({
    ready: false,
    top: 0,
    left: 0,
    side: placement,
    maxHeight: 440,
  });

  const normalizedQuery = searchable ? query.trim().toLocaleLowerCase() : "";

  const visibleGroups = useMemo(() => {
    const result: DropdownMenuGroup[] = [];
    for (const group of groups) {
      const items = normalizedQuery
        ? group.items.filter(item => {
            if (item.label.toLocaleLowerCase().includes(normalizedQuery)) return true;
            if (typeof item.description === "string" && item.description.toLocaleLowerCase().includes(normalizedQuery)) return true;
            return !!item.keywords?.some(kw => kw.toLocaleLowerCase().includes(normalizedQuery));
          })
        : group.items;
      if (items.length > 0) result.push({ ...group, items });
    }
    return result;
  }, [groups, normalizedQuery]);

  const { enabledItems, itemDomIdMap } = useMemo(() => {
    const enabled: DropdownMenuItem[] = [];
    const map = new Map<string, string>();
    let index = 0;
    for (const group of visibleGroups) {
      for (const item of group.items) {
        map.set(item.id, `${menuId}-item-${index++}`);
        if (!item.disabled) enabled.push(item);
      }
    }
    return { enabledItems: enabled, itemDomIdMap: map };
  }, [visibleGroups, menuId]);

  const [activeId, setActiveId] = useState<string | null>(() => {
    if (initialEdge === "first") return enabledItems[0]?.id ?? null;
    if (initialEdge === "last") return enabledItems[enabledItems.length - 1]?.id ?? null;
    return null;
  });

  const activeItem = useMemo(() => {
    if (activeId) {
      const found = enabledItems.find(item => item.id === activeId);
      if (found) return found;
    }
    return normalizedQuery ? enabledItems[0] ?? null : null;
  }, [activeId, enabledItems, normalizedQuery]);

  const activeDomId = activeItem ? itemDomIdMap.get(activeItem.id) : undefined;

  useLayoutEffect(() => {
    if (!present) {
      const panel = panelRef.current;
      if (panel && document.activeElement instanceof HTMLElement && panel.contains(document.activeElement)) {
        document.activeElement.blur();
      }
      return;
    }
    const focusTarget = searchable ? searchInputRef.current : panelRef.current;
    focusTarget?.focus({ preventScroll: true });
  }, [present, searchable]);

  useLayoutEffect(() => {
    if (!present || !activeDomId) return;
    document.getElementById(activeDomId)?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
  }, [present, activeDomId]);

  useLayoutEffect(() => {
    const panel = panelRef.current;
    if (!panel || !present) return;

    const updatePosition = () => {
      const anchor = triggerRef.current ?? rootRef.current;
      const root = rootRef.current;
      if (!anchor || !root) return;
      const triggerRect = anchor.getBoundingClientRect();
      const rootRect = root.getBoundingClientRect();
      const vw = window.innerWidth;
      const vh = window.innerHeight;
      const scaleX = !portal && rootRect.width && root.offsetWidth ? rootRect.width / root.offsetWidth : 1;
      const scaleY = !portal && rootRect.height && root.offsetHeight ? rootRect.height / root.offsetHeight : 1;
      const panelWidth = (panel.offsetWidth || width) * scaleX;
      const panelHeight = panel.offsetHeight * scaleY;
      const gap = menuGap * scaleY;
      const spaceBelow = vh - triggerRect.bottom - gap - viewportMargin;
      const spaceAbove = triggerRect.top - gap - viewportMargin;

      let side: DropdownMenuPlacement = placement;
      if (avoidCollisions) {
        if (placement === "bottom" && panelHeight > spaceBelow && spaceAbove > spaceBelow) {
          side = "top";
        } else if (placement === "top" && panelHeight > spaceAbove && spaceBelow > spaceAbove) {
          side = "bottom";
        }
      }

      const available = side === "bottom" ? spaceBelow : spaceAbove;
      const viewportHeight = vh - viewportMargin * 2;
      const room = avoidCollisions && available > 0 ? Math.min(viewportHeight, available) : viewportHeight;
      const maxHeight = Math.max(120, room / scaleY);
      const effectiveHeight = Math.min(panelHeight, maxHeight * scaleY);
      let vpTop = side === "bottom"
        ? triggerRect.bottom + gap
        : triggerRect.top - effectiveHeight - gap;
      let vpLeft = align === "start"
        ? triggerRect.left
        : align === "center"
          ? triggerRect.left + (triggerRect.width - panelWidth) / 2
          : triggerRect.right - panelWidth;

      if (avoidCollisions) {
        vpLeft = Math.max(viewportMargin, Math.min(vpLeft, Math.max(viewportMargin, vw - panelWidth - viewportMargin)));
        vpTop = Math.max(viewportMargin, Math.min(vpTop, Math.max(viewportMargin, vh - effectiveHeight - viewportMargin)));
      }

      const left = portal ? vpLeft : (vpLeft - rootRect.left) / scaleX;
      const top = portal ? vpTop : (vpTop - rootRect.top) / scaleY;

      setPos(prev =>
        prev.ready &&
        prev.top === top &&
        prev.left === left &&
        prev.side === side &&
        prev.maxHeight === maxHeight
          ? prev
          : { ready: true, top, left, side, maxHeight },
      );
    };

    updatePosition();

    const onScroll = (event: Event) => {
      if (event.target instanceof Node && panel.contains(event.target)) return;
      updatePosition();
    };
    const onOutside = (event: Event) => {
      const target = event.target;
      if (!(target instanceof Node)) return;
      const anchor = triggerRef.current ?? rootRef.current;
      if (!panel.contains(target) && !anchor?.contains(target)) {
        onCloseRef.current(false);
      }
    };

    const observer = typeof ResizeObserver === "undefined" ? undefined : new ResizeObserver(updatePosition);
    observer?.observe(panel);
    const anchor = triggerRef.current ?? rootRef.current;
    if (anchor) observer?.observe(anchor);

    const ac = new AbortController();
    const opts = { capture: true, signal: ac.signal };
    window.addEventListener("pointerdown", onOutside, opts);
    document.addEventListener("focusin", onOutside, opts);
    window.addEventListener("resize", updatePosition, { signal: ac.signal });
    window.addEventListener("scroll", onScroll, opts);

    return () => {
      observer?.disconnect();
      ac.abort();
    };
  }, [present, placement, align, avoidCollisions, portal, width, rootRef, triggerRef, normalizedQuery, visibleGroups.length]);

  const invokeItem = useCallback((item: DropdownMenuItem) => {
    if (item.disabled) return;
    const isCheckable = item.checked !== undefined;
    const shouldClose = item.closeOnSelect ?? !isCheckable;
    if (shouldClose) {
      const focused = document.activeElement;
      if (item.opensDialog && focused instanceof HTMLElement && panelRef.current?.contains(focused)) focused.blur();
      onCloseRef.current(!item.opensDialog);
    }
    if (isCheckable) item.onCheckedChange?.(!item.checked);
    item.onSelect?.();
  }, []);

  const api = useMemo<DropdownMenuApi>(() => ({
    close: () => onCloseRef.current(true),
  }), []);

  const handleKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    if (!present || event.defaultPrevented || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
    if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      onCloseRef.current(true);
      return;
    }

    const target = event.target as HTMLElement | null;
    const inSearch = !!searchInputRef.current && target === searchInputRef.current;
    const inMenuSurface = target === panelRef.current || inSearch || !!target?.closest?.('[role="menuitem"], [role="menuitemcheckbox"]');
    if (!inMenuSurface) return;

    if (event.key === "Tab") {
      const panel = panelRef.current;
      const extraFocusables = panel
        ? [...panel.querySelectorAll<HTMLElement>(focusableSelector)].filter(el => el !== searchInputRef.current && el.tabIndex >= 0)
        : [];
      const direction = event.shiftKey ? Node.DOCUMENT_POSITION_PRECEDING : Node.DOCUMENT_POSITION_FOLLOWING;
      const hasTabTarget = !!target && extraFocusables.some(el => !!(target.compareDocumentPosition(el) & direction));
      if (!hasTabTarget) onCloseRef.current(true);
      return;
    }

    if (event.altKey || event.ctrlKey || event.metaKey) return;

    if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      if (enabledItems.length === 0) return;
      event.preventDefault();
      event.stopPropagation();
      const currentIndex = activeItem ? enabledItems.findIndex(item => item.id === activeItem.id) : -1;
      const nextIndex = event.key === "ArrowDown"
        ? (currentIndex < 0 ? 0 : (currentIndex + 1) % enabledItems.length)
        : (currentIndex <= 0 ? enabledItems.length - 1 : currentIndex - 1);
      setActiveId(enabledItems[nextIndex].id);
      return;
    }

    if ((event.key === "Home" || event.key === "End") && (!inSearch || query.length === 0)) {
      if (enabledItems.length === 0) return;
      event.preventDefault();
      event.stopPropagation();
      setActiveId(enabledItems[event.key === "Home" ? 0 : enabledItems.length - 1].id);
      return;
    }

    if (event.key === "Enter" || (event.key === " " && !inSearch)) {
      if (activeItem) {
        event.preventDefault();
        event.stopPropagation();
        invokeItem(activeItem);
      } else if (inSearch && event.key === "Enter") {
        event.preventDefault();
      }
      return;
    }

    if (!inSearch && event.key.length === 1 && event.key !== " ") {
      const char = event.key.toLocaleLowerCase();
      const start = activeItem ? (enabledItems.findIndex(item => item.id === activeItem.id) + 1) % enabledItems.length : 0;
      for (let offset = 0; offset < enabledItems.length; offset++) {
        const candidate = enabledItems[(start + offset) % enabledItems.length];
        if (candidate.label.toLocaleLowerCase().startsWith(char)) {
          setActiveId(candidate.id);
          break;
        }
      }
    }
  };

  const reduce = usePanelEntrance(panelRef, present && pos.ready, pos.side);
  const top = pos.side === "top";
  const from = reduce ? { opacity: 0 } : { opacity: 0, scale: 0.96, y: top ? 6 : -6 };
  const originX = align === "start" ? "0%" : align === "center" ? "50%" : "100%";
  const transformOrigin = `${originX} ${top ? "100%" : "0%"}`;
  const renderedFooter = typeof footer === "function" ? footer(api) : footer;
  const hasFooter = renderedFooter !== undefined && renderedFooter !== null && renderedFooter !== false;
  const hasHeader = header !== undefined && header !== null && header !== false;

  return (
    <motion.div
      ref={panelRef}
      id={present ? menuId : undefined}
      role="menu"
      aria-label={menuLabel}
      aria-activedescendant={activeDomId}
      aria-hidden={!present || undefined}
      inert={!present}
      tabIndex={-1}
      data-side={pos.side}
      data-align={align}
      data-reduce={reduce || undefined}
      initial={false}
      animate={{ opacity: 1, scale: 1, y: 0 }}
      exit={{ ...from, pointerEvents: "none", transition: { duration: reduce ? 0 : 0.12 } }}
      transition={{ duration: 0 }}
      onKeyDown={handleKeyDown}
      className={`ui-kit ui-dropdown-panel ${className}`.trim()}
      style={{
        position: portal ? "fixed" : "absolute",
        top: pos.top,
        left: pos.left,
        width: `${width}px`,
        maxHeight: `${pos.maxHeight}px`,
        transformOrigin,
      }}
    >
      {hasHeader && <div className="ui-dropdown-header">{header}</div>}
      {searchable && (
        <div className="ui-dropdown-search-wrap">
          <div className="ui-dropdown-search">
            <Search className="ui-dropdown-search-icon" size={15} strokeWidth={1.75} aria-hidden="true" />
            <input
              ref={searchInputRef}
              type="search"
              className="ui-dropdown-search-input outline-none"
              placeholder={searchPlaceholder}
              aria-label={searchPlaceholder}
              aria-activedescendant={activeDomId}
              autoComplete="off"
              spellCheck={false}
              value={query}
              onChange={event => {
                const next = event.target.value;
                setQuery(next);
                if (!next.trim()) setActiveId(null);
              }}
            />
          </div>
        </div>
      )}
      <div
        className="ui-dropdown-list"
        onPointerLeave={() => {
          if (!normalizedQuery) setActiveId(null);
        }}
      >
        <ScrollRail mode="menu" />
        {visibleGroups.length === 0 ? (
          <div className="ui-dropdown-empty" role="status">{emptyText}</div>
        ) : (
          visibleGroups.map((group, groupIndex) => {
            const groupHasCheck = group.items.some(item => item.checked !== undefined);
            const groupLabelId = group.label !== undefined && group.label !== null && group.label !== false
              ? `${menuId}-group-${groupIndex}`
              : undefined;
            const groupKey = group.id ?? `group-${groupIndex}`;
            return (
              <Fragment key={groupKey}>
                {groupIndex > 0 && <div className="ui-dropdown-separator" role="separator" />}
                <div className="ui-dropdown-group" role="group" aria-labelledby={groupLabelId}>
                  {groupLabelId && (
                    <div id={groupLabelId} className="ui-dropdown-group-label">{group.label}</div>
                  )}
                  {group.items.map(item => {
                    const isCheckable = item.checked !== undefined;
                    const showCheckSlot = isCheckable || (groupHasCheck && !item.icon);
                    const isActive = activeItem?.id === item.id;
                    const shortcutText = formatShortcut(item.shortcut);
                    const hasBadge = item.badge !== undefined && item.badge !== null && item.badge !== false;
                    const hasCount = item.count !== undefined;
                    const hasTrailing = hasBadge || hasCount || shortcutText.length > 0;
                    const hasDescription = item.description !== undefined && item.description !== null && item.description !== false;
                    const itemDomId = present ? itemDomIdMap.get(item.id) : undefined;
                    const descId = hasDescription && itemDomId ? `${itemDomId}-desc` : undefined;
                    const ariaDescribedBy = [descId, item.describedBy].filter(Boolean).join(" ") || undefined;
                    return (
                      <button
                        key={item.id}
                        id={itemDomId}
                        type="button"
                        role={isCheckable ? "menuitemcheckbox" : "menuitem"}
                        aria-label={item.label}
                        aria-haspopup={item.opensDialog ? "dialog" : undefined}
                        aria-describedby={ariaDescribedBy}
                        aria-checked={isCheckable ? item.checked : undefined}
                        disabled={item.disabled}
                        tabIndex={-1}
                        data-active={isActive ? "true" : undefined}
                        data-tone={item.tone === "danger" ? "danger" : undefined}
                        className="ui-dropdown-item outline-none"
                        onFocus={() => setActiveId(item.id)}
                        onPointerMove={() => {
                          if (!item.disabled && activeId !== item.id) setActiveId(item.id);
                        }}
                        onMouseDown={event => event.preventDefault()}
                        onClick={() => invokeItem(item)}
                      >
                        {showCheckSlot && (
                          <span className="ui-dropdown-check" aria-hidden="true">
                            {item.checked ? <Check size={15} strokeWidth={2.2} /> : null}
                          </span>
                        )}
                        {item.icon && (
                          <span className="ui-dropdown-icon" aria-hidden="true">
                            {item.icon}
                          </span>
                        )}
                        <span className="ui-dropdown-content">
                          <span className="ui-dropdown-label">{item.label}</span>
                          {hasDescription && (
                            <span id={descId} className="ui-dropdown-description">{item.description}</span>
                          )}
                        </span>
                        {hasTrailing && (
                          <span className="ui-dropdown-trailing">
                            {hasBadge && <span className="ui-dropdown-badge">{item.badge}</span>}
                            {hasCount && <span className="ui-dropdown-count">{item.count}</span>}
                            {shortcutText.length > 0 && (
                              <kbd className="ui-dropdown-shortcut" aria-hidden="true">
                                {shortcutText}
                              </kbd>
                            )}
                          </span>
                        )}
                      </button>
                    );
                  })}
                </div>
              </Fragment>
            );
          })
        )}
      </div>
      {hasFooter && <div className="ui-dropdown-footer">{renderedFooter}</div>}
    </motion.div>
  );
}

export function DropdownMenu({
  trigger,
  groups,
  header,
  footer,
  searchable = false,
  searchPlaceholder = t("搜索..."),
  emptyText = t("未找到匹配项"),
  menuLabel = t("下拉菜单"),
  placement = "bottom",
  align = "end",
  avoidCollisions = true,
  portal = false,
  width = 248,
  open,
  defaultOpen = false,
  onOpenChange,
  disabled = false,
  className = "",
}: DropdownMenuProps) {
  const menuId = useId();
  const rootRef = useRef<HTMLSpanElement>(null);
  const triggerRef = useRef<HTMLElement | null>(null);
  const onOpenChangeRef = useRef(onOpenChange);

  useLayoutEffect(() => {
    onOpenChangeRef.current = onOpenChange;
  });

  const isControlled = open !== undefined;
  const [uncontrolledOpen, setUncontrolledOpen] = useState(defaultOpen);
  const [initialEdge, setInitialEdge] = useState<InitialEdge>(null);
  const [dialogContainer, setDialogContainer] = useState<Element | null>(null);
  const rawOpen = isControlled ? open : uncontrolledOpen;
  const isOpen = !disabled && rawOpen;

  const [session, setSession] = useState(0);
  const [wasOpen, setWasOpen] = useState(isOpen);
  if (isOpen !== wasOpen) {
    setWasOpen(isOpen);
    if (isOpen) setSession(value => value + 1);
    else setInitialEdge(null);
  }

  useLayoutEffect(() => {
    if (disabled && !isControlled && uncontrolledOpen) {
      setUncontrolledOpen(false);
      onOpenChangeRef.current?.(false);
    }
  }, [disabled, isControlled, uncontrolledOpen]);

  const setOpen = useCallback((next: boolean) => {
    if (disabled && next) return;
    if (!isControlled) setUncontrolledOpen(next);
    if (next !== rawOpen) onOpenChangeRef.current?.(next);
  }, [disabled, isControlled, rawOpen]);

  const closeMenu = useCallback((restoreFocus: boolean) => {
    setInitialEdge(null);
    setOpen(false);
    if (restoreFocus) {
      const target = triggerRef.current ?? rootRef.current?.querySelector<HTMLElement>('[aria-haspopup="menu"]');
      target?.focus({ preventScroll: true });
    }
  }, [setOpen]);

  const triggerProps = trigger.props as HTMLAttributes<HTMLElement> & {
    disabled?: boolean;
    ref?: Ref<HTMLElement>;
  };
  const existingTriggerRef = useRef<Ref<HTMLElement> | undefined>(triggerProps.ref);

  useLayoutEffect(() => {
    existingTriggerRef.current = triggerProps.ref;
  });

  useLayoutEffect(() => {
    if (!portal) return;
    const next = triggerRef.current?.closest("dialog[open]") ?? null;
    setDialogContainer(prev => (prev === next ? prev : next));
  }, [portal, isOpen]);

  const setTriggerNode = useCallback((node: HTMLElement | null) => {
    triggerRef.current = node;
    assignRef(existingTriggerRef.current, node);
  }, []);

  const triggerDisabled = !!triggerProps.disabled;
  const isDisabled = disabled || triggerDisabled;
  const supportsDisabledAttr = typeof trigger.type !== "string" || disableableTags.has(trigger.type);

  const clonedProps: Record<string, unknown> = {
    ref: setTriggerNode,
    "aria-haspopup": "menu",
    "aria-expanded": isOpen,
    "aria-controls": isOpen ? menuId : undefined,
    "aria-disabled": disabled ? true : triggerProps["aria-disabled"],
    onClick: (event: ReactMouseEvent<HTMLElement>) => {
      if (isDisabled) {
        event.preventDefault();
        return;
      }
      triggerProps.onClick?.(event);
      if (event.defaultPrevented) return;
      setInitialEdge(event.detail === 0 ? "first" : null);
      setOpen(!isOpen);
    },
    onKeyDown: (event: ReactKeyboardEvent<HTMLElement>) => {
      if (isDisabled) return;
      triggerProps.onKeyDown?.(event);
      if (event.defaultPrevented || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
      if (event.altKey || event.ctrlKey || event.metaKey) return;
      if (!isOpen && (event.key === "ArrowDown" || event.key === "ArrowUp")) {
        event.preventDefault();
        event.stopPropagation();
        setInitialEdge(event.key === "ArrowUp" ? "last" : "first");
        setOpen(true);
      } else if (isOpen && event.key === "Escape") {
        event.preventDefault();
        event.stopPropagation();
        closeMenu(true);
      }
    },
  };

  if (supportsDisabledAttr && disabled) {
    clonedProps.disabled = true;
  }

  const triggerElement = cloneElement(trigger as ReactElement<Record<string, unknown>>, clonedProps);

  const presence = (
    <AnimatePresence key={session}>
      {isOpen && (
        <DropdownMenuPanel
          menuId={menuId}
          menuLabel={menuLabel}
          groups={groups}
          header={header}
          footer={footer}
          searchable={searchable}
          searchPlaceholder={searchPlaceholder}
          emptyText={emptyText}
          placement={placement}
          align={align}
          avoidCollisions={avoidCollisions}
          portal={portal}
          width={width}
          className={className}
          initialEdge={initialEdge}
          rootRef={rootRef}
          triggerRef={triggerRef}
          onClose={closeMenu}
        />
      )}
    </AnimatePresence>
  );

  const portalTarget = portal && typeof document !== "undefined"
    ? (dialogContainer ?? document.body)
    : null;

  return (
    <span ref={rootRef} className="ui-dropdown-root">
      {triggerElement}
      {portalTarget ? createPortal(presence, portalTarget) : presence}
    </span>
  );
}
