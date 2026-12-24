import "./context-menu.css";
import { handleMenuKey } from "./menuKeys";
import { Fragment, useLayoutEffect, useRef } from "react";
import { createPortal } from "react-dom";
import { Icon, type IconName } from "../Icon";

export type ContextMenuItem = {
  id: string;
  label: string;
  icon?: IconName;
  danger?: boolean;
  current?: boolean;
  disabled?: boolean;
  hint?: string;
  onSelect: () => void;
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

  useLayoutEffect(() => {
    closeRef.current = onClose;
  });

  useLayoutEffect(() => {
    const menu = menuRef.current;
    if (!hasItems || !menu) return;

    const position = () => {
      const { width, height } = menu.getBoundingClientRect();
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
      if (event.target instanceof Node && !menu.contains(event.target) && !anchor?.contains(event.target)) {
        closeRef.current("dismiss");
      }
    };
    const onScroll = (event: Event) => {
      if (event.target instanceof Node && menu.contains(event.target)) return;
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

  if (!hasItems) return null;

  return createPortal(
    <div
      ref={menuRef}
      className="context-menu"
      role="menu"
      aria-label={label}
      tabIndex={-1}
      onContextMenu={event => event.preventDefault()}
      onKeyDown={event => handleMenuKey(event, () => onClose("escape"))}
    >
      {heading && <div className="context-menu-heading" aria-hidden="true">{heading}</div>}
      {visibleGroups.map((group, groupIndex) => (
        <Fragment key={group.map(item => item.id).join("\0")}>
          {groupIndex > 0 && <div className="context-menu-separator" role="separator" />}
          {group.map(item => (
            <button
              key={item.id}
              type="button"
              role="menuitem"
              aria-current={item.current ? "page" : undefined}
              tabIndex={-1}
              className={item.danger ? "context-menu-item danger" : "context-menu-item"}
              disabled={item.disabled}
              onClick={() => {
                onClose("select");
                item.onSelect();
              }}
            >
              {item.icon && <Icon name={item.icon} size={16} />}
              <span className="context-menu-label">
                <span>{item.label}</span>
                {item.hint && <small>{item.hint}</small>}
              </span>
            </button>
          ))}
        </Fragment>
      ))}
    </div>,
    anchor?.closest("dialog[open]") ?? document.body,
  );
}
