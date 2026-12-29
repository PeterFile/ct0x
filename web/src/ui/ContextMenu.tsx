import "./context-menu.css";
import { handleMenuKey } from "./menuKeys";
import { Fragment, useId, useLayoutEffect, useRef } from "react";
import { useContextSubmenu } from "./useContextSubmenu";
import { useReduce } from "./useReduce";
import { createPortal } from "react-dom";
import { Icon, type IconName } from "../Icon";

type ContextMenuAction = {
  id: string;
  label: string;
  icon?: IconName;
  danger?: boolean;
  current?: boolean;
  disabled?: boolean;
  hint?: string;
  onSelect: () => void;
};

export type ContextMenuItem = ContextMenuAction & {
  submenu?: { label: string; items: readonly ContextMenuAction[] };
};

export type ContextMenuGroup = readonly ContextMenuItem[];

export type ContextMenuCloseReason = "escape" | "select" | "dismiss";

export type ContextMenuProps = {
  x: number;
  y: number;
  label: string;
  heading?: string;
  groups: readonly ContextMenuGroup[];
  anchor?: HTMLElement | null;
  avoid?: HTMLElement;
  onClose: (reason: ContextMenuCloseReason) => void;
};

const viewportMargin = 8;

export function ContextMenu({ x, y, label, heading, groups, anchor, avoid, onClose }: ContextMenuProps) {
  const visibleGroups = groups.filter(group => group.length > 0);
  const hasItems = visibleGroups.length > 0;
  const menuRef = useRef<HTMLDivElement>(null);
  const closeRef = useRef(onClose);
  const reduce = useReduce();
  const childId = useId();
  const { active, panel, hover, leave, cancel, change } = useContextSubmenu();
  const split = groups.some(group => group.some(item => item.submenu?.items.length));
  const child = active && groups.flat().find(item => item.id === active.id && !item.disabled)?.submenu;

  useLayoutEffect(() => {
    closeRef.current = onClose;
  });

  useLayoutEffect(() => {
    const menu = menuRef.current;
    if (!hasItems || !menu) return;

    const position = () => {
      const bounds = menu.getBoundingClientRect();
      const width = menu.offsetWidth || bounds.width;
      const height = menu.offsetHeight || bounds.height;
      const rawLeft = x + width + viewportMargin > window.innerWidth ? x - width : x;
      const rawTop = y + height + viewportMargin > window.innerHeight ? y - height : y;
      let left = Math.min(Math.max(viewportMargin, rawLeft), Math.max(viewportMargin, window.innerWidth - width - viewportMargin));
      let top = Math.min(Math.max(viewportMargin, rawTop), Math.max(viewportMargin, window.innerHeight - height - viewportMargin));
      const rect = avoid?.getBoundingClientRect();
      if (rect && left < rect.right && top < rect.bottom && left + width > rect.left && top + height > rect.top) {
        if (rect.right + width + 2 * viewportMargin <= window.innerWidth) left = rect.right + viewportMargin;
        else if (rect.bottom + height + 2 * viewportMargin <= window.innerHeight) top = rect.bottom + viewportMargin;
        else if (rect.top >= height + 2 * viewportMargin) top = rect.top - height - viewportMargin;
        else if (rect.left >= width + 2 * viewportMargin) left = rect.left - width - viewportMargin;
      }
      menu.dataset.side = top < y ? "top" : "bottom";
      menu.style.transformOrigin = `${Math.min(width, Math.max(0, x - left))}px ${top < y ? "bottom" : "top"}`;
      menu.style.position = "fixed";
      menu.style.left = `${left}px`;
      menu.style.top = `${top}px`;
    };

    position();
    const firstItem = menu.querySelector<HTMLButtonElement>('button[role="menuitem"]:not(:disabled)');
    (firstItem ?? menu).focus({ preventScroll: true });

    const observer = typeof ResizeObserver === "undefined" ? undefined : new ResizeObserver(position);
    observer?.observe(menu);

    const onOutside = (event: Event) => {
      if (event.target instanceof Node && !menu.contains(event.target) && !panel.current?.contains(event.target) && !anchor?.contains(event.target)) {
        closeRef.current("dismiss");
      }
    };
    const onScroll = (event: Event) => {
      if (event.target instanceof Node && (menu.contains(event.target) || panel.current?.contains(event.target))) return;
      if (anchor?.isConnected && event.target instanceof Element && !event.target.contains(anchor)) return;
      closeRef.current("dismiss");
    };
    const onDismiss = () => {
      closeRef.current("dismiss");
    };

    window.addEventListener("pointerdown", onOutside, true);
    window.addEventListener("contextmenu", onOutside, true);
    window.addEventListener("scroll", onScroll, true);
    window.addEventListener("resize", onDismiss);
    window.addEventListener("blur", onDismiss);

    return () => {
      observer?.disconnect();
      window.removeEventListener("pointerdown", onOutside, true);
      window.removeEventListener("contextmenu", onOutside, true);
      window.removeEventListener("scroll", onScroll, true);
      window.removeEventListener("resize", onDismiss);
      window.removeEventListener("blur", onDismiss);
    };
  }, [hasItems, x, y, anchor, avoid]);

  useLayoutEffect(() => {
    const menu = menuRef.current;
    const popup = panel.current;
    if (!active || !menu || !popup) return;
    const place = () => {
      const bounds = menu.getBoundingClientRect();
      const { width, height } = popup.getBoundingClientRect();
      const right = window.innerWidth - bounds.right;
      const left = right < width + 6 + viewportMargin && bounds.left > right;
      const x = left ? bounds.left - width - 6 : bounds.right + 6;
      const y = active.trigger.getBoundingClientRect().top - 6;
      menu.dataset.childSide = popup.dataset.side = left ? "left" : "right";
      popup.style.left = Math.max(viewportMargin, Math.min(x, window.innerWidth - width - viewportMargin)) + "px";
      popup.style.top = Math.max(viewportMargin, Math.min(y, window.innerHeight - height - viewportMargin)) + "px";
    };
    place();
    if (active.focus) (popup.querySelector<HTMLButtonElement>("button:enabled") ?? popup).focus({ preventScroll: true });
    const observer = typeof ResizeObserver === "undefined" ? undefined : new ResizeObserver(place);
    observer?.observe(menu);
    observer?.observe(popup);
    return () => observer?.disconnect();
  }, [active, panel]);

  if (!hasItems) return null;

  function action(item: ContextMenuAction) {
    return <button key={item.id} type="button" role="menuitem" tabIndex={-1}
      aria-current={item.current ? "page" : undefined}
      className={item.danger ? "context-menu-item danger" : "context-menu-item"}
      disabled={item.disabled}
      onClick={() => {
        onClose("select");
        item.onSelect();
      }}>
      {item.icon && <Icon name={item.icon} size={16} />}
      <span className="context-menu-label">
        <span>{item.label}</span>
        {item.hint && <small>{item.hint}</small>}
      </span>
    </button>;
  }

  return createPortal(<>
    <div
      ref={menuRef}
      className="context-menu"
      role="menu"
      aria-label={label}
      tabIndex={-1}
      data-reduce={reduce || undefined}
      data-child={child ? true : undefined}
      onContextMenu={event => event.preventDefault()}
      onPointerLeave={leave}
      onScroll={() => change()}
      onKeyDown={event => {
        if (event.defaultPrevented || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
        cancel();
        if (child && (event.key === "Escape" || event.key === "ArrowLeft")) {
          event.preventDefault();
          event.stopPropagation();
          change(undefined, true);
          return;
        }
        if (child && ["ArrowUp", "ArrowDown", "Home", "End"].includes(event.key)) change();
        handleMenuKey(event, () => onClose("escape"));
      }}
    >
      {heading && <div className="context-menu-heading" aria-hidden="true">{heading}</div>}
      {visibleGroups.map((group, groupIndex) => (
        <Fragment key={group.map(item => item.id).join("\0")}>
          {groupIndex > 0 && <div className="context-menu-separator" role="separator" />}
          {group.map(item => {
            if (!split) return action(item);
            const id = !item.disabled && item.submenu?.items.length ? item.id : undefined;
            const expanded = !!id && id === active?.id;
            return <div key={item.id} className="context-menu-row" data-open={expanded || undefined}
              onPointerEnter={event => hover(event, id)}
              onPointerLeave={active ? undefined : cancel}
              onPointerMove={event => hover(event, id)}
              onKeyDown={event => {
                if (!id || event.key !== "ArrowRight" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
                event.preventDefault();
                event.stopPropagation();
                change({ id, trigger: event.target as HTMLButtonElement, focus: true });
              }}>
              {action(item)}
              {id && <button type="button" role="menuitem" tabIndex={-1}
                className="context-menu-item context-menu-more" aria-haspopup="menu"
                aria-expanded={expanded} aria-controls={expanded ? childId : undefined}
                onClick={event => change({ id, trigger: event.currentTarget, focus: true })}>
                <span className="sr-only">{item.submenu?.label}</span>
                <Icon name="chevronRight" size={16} />
              </button>}
            </div>;
          })}
        </Fragment>
      ))}
    </div>
    {child && <div ref={panel} className="context-submenu" id={childId} role="menu" aria-label={child.label} tabIndex={-1}
      onContextMenu={event => event.preventDefault()}
      onPointerEnter={cancel} onPointerLeave={leave}
      onKeyDown={event => {
        if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
        if (event.key === "ArrowLeft") {
          event.preventDefault();
          event.stopPropagation();
          change(undefined, true);
        } else handleMenuKey(event, key => key === "Escape" ? change(undefined, true) : onClose("escape"));
      }}>
      <div className="context-menu" data-reduce={reduce || undefined}>{child.items.map(action)}</div>
    </div>}
  </>, anchor?.closest("dialog[open]") ?? document.body);
}
