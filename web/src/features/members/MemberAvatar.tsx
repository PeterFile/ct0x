import { useContext, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { Avatar, useIdentity } from "../../Avatar";
import type { Member } from "../../api/types";
import { useVisibleProgress } from "../chat/ProgressVisibility";
import { useMemberActivity, type MemberAction } from "./MemberActivity";
import { MemberWork, WorkMenu } from "./MemberWork";
import { ContextMenu } from "../../ui/ContextMenu";
import "./avatar.css";

function inSubmenu(target: EventTarget | null) {
  return target instanceof Element && !!target.closest('[data-member-popup-sub="true"]');
}

export function ActiveAvatar({ member, id, name, size, bodyTurn }: {
  member?: Member; id: string; name: string; size?: number; bodyTurn?: string;
}) {
  const { actions, fallback } = useMemberActivity();
  const quiet = useVisibleProgress(bodyTurn);
  const work = useContext(MemberWork);
  const action = actions.get(id) ?? fallback;
  const hint = name + " · " + (action.detail ?? action.label);
  const tip = name + " · 整体活动 · " + (action.detail ?? action.label);
  if (member && member.id === id && work) return <MemberMenu member={member} activity={quiet ? undefined : action}
    live={{ hint, size, tip }} onRecipient={() => work.onMention(id)} />;
  return <span className="active-avatar" role="img" aria-label={hint} aria-description="成员整体活动" data-action={hint} tabIndex={0}>
    <Avatar id={id} mood={quiet ? undefined : action.mood} size={size} />
  </span>;
}

export function MemberAvatar({ member, onRecipient, activity, size, displayName, recipientTarget }: {
  displayName?: string; recipientTarget?: string; member: Member; onRecipient: () => void; activity?: MemberAction; size?: number }) {
  return <MemberMenu member={member} onRecipient={onRecipient} activity={activity} size={size} displayName={displayName} recipientTarget={recipientTarget} />;
}

export function MemberNameTrigger({ member, onRecipient, children, className, displayName, recipientTarget }: {
  displayName?: string; recipientTarget?: string;
  member: Member; onRecipient: () => void; children: ReactNode; className?: string;
}) {
  if (member.status !== "active") return <>{children}</>;
  return <MemberMenu member={member} onRecipient={onRecipient} nameTrigger={children} className={className} displayName={displayName} recipientTarget={recipientTarget} />;
}

export function MemberProfileTrigger({ member, children, label }: { member: Member; children: ReactNode; label?: string }) {
  const work = useContext(MemberWork);
  return <MemberMenu member={member} onRecipient={() => work?.onMention(member.id)} nameTrigger={children}
    profileLabel={label ?? `查看成员 ${member.name}`} />;
}

type MenuProps = {
  recipientTarget?: string;
  displayName?: string;
  profileLabel?: string;
  member: Member; onRecipient: () => void; activity?: MemberAction;
  size?: number;
  live?: { hint: string; tip: string; size?: number };
  nameTrigger?: ReactNode;
  className?: string;
};

function MemberMenu({ member, onRecipient, activity, size, live, nameTrigger, className, profileLabel, displayName, recipientTarget }: MenuProps) {
  const work = useContext(MemberWork);
  const isName = nameTrigger !== undefined;
  const [open, setOpen] = useState(false);
  const [hovered, setHovered] = useState(false);
  const [contextMenu, setContextMenu] = useState<{ x: number; y: number } | null>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const pointer = useRef<{ x: number; y: number } | null>(null);
  const { identifier } = useIdentity(member.id);
  const name = displayName || (member.name?.trim() || "成员") + (identifier ? " · " + identifier : "");
  const identity = member.role ? `${name} · ${member.role}` : name;
  const hint = live?.tip ?? activity?.detail ?? activity?.label;
  const enabled = !!profileLabel || member.status === "active";
  const canMention = member.status === "active" && !work?.readOnly && !member.task_id;
  const hoverable = !isName && !activity?.mood && member.status === "active";
  const hoverActive = hoverable && hovered;
  const mood = activity?.mood ?? (hoverActive ? "idle" : undefined);
  const hoverPointer = hoverActive ? pointer.current : undefined;

  function close() {
    setOpen(false);
    trigger.current?.focus({ preventScroll: true });
  }

  useLayoutEffect(() => {
    const anchor = trigger.current, popup = menu.current;
    if (!open || !anchor || !popup) return;
    const position = (event?: Event) => {
      const scroller = event?.target;
      if (scroller instanceof Element && !scroller.contains(anchor)) return;
      const { top, bottom, left, right } = anchor.getBoundingClientRect();
      if (scroller instanceof Element) {
        const bounds = scroller.getBoundingClientRect();
        if (bottom <= bounds.top || top >= bounds.bottom) {
          setOpen(false);
          return;
        }
      }
      const { height, width } = popup.getBoundingClientRect();
      if (window.innerWidth < 480) {
        popup.style.top = "auto";
        popup.style.bottom = "8px";
        popup.style.left = `${(window.innerWidth - width) / 2}px`;
        return;
      }
      popup.style.bottom = "auto";
      const body = anchor.closest(".message")?.querySelector(".message-body")?.getBoundingClientRect();
      const start = Math.min(left, body?.left ?? left);
      const end = Math.max(right, body?.right ?? right);
      const before = start >= width + 14;
      const after = end + width + 14 <= window.innerWidth;
      const above = (body?.top ?? top) >= height + 14;
      const below = (body?.bottom ?? bottom) + height + 14 <= window.innerHeight;
      const x = before ? start - width - 6 : after ? end + 6 : below || above ? left : right + 6;
      const y = before || after ? top : below ? (body?.bottom ?? bottom) + 6 :
        above ? (body?.top ?? top) - height - 6 : top;
      popup.style.top = `${Math.max(8, Math.min(y, window.innerHeight - height - 8))}px`;
      popup.style.left = `${Math.max(8, Math.min(x, window.innerWidth - width - 8))}px`;
    };
    function dismiss(event: PointerEvent) {
      const target = event.target;
      if (target instanceof Node && !popup?.contains(target) && !anchor?.contains(target) && !inSubmenu(target)) setOpen(false);
    }
    position();
    (popup.querySelector<HTMLButtonElement>(".profile-mention-button")
      ?? popup.querySelector<HTMLButtonElement>("button:not(.work-close)")
      ?? popup.querySelector("button"))?.focus({ preventScroll: true });
    const resize = typeof ResizeObserver !== "undefined" && new ResizeObserver(() => position());
    if (resize) resize.observe(popup);
    window.addEventListener("pointerdown", dismiss, true);
    window.addEventListener("scroll", position, true);
    window.addEventListener("resize", position);
    return () => {
      if (resize) resize.disconnect();
      window.removeEventListener("pointerdown", dismiss, true);
      window.removeEventListener("scroll", position, true);
      window.removeEventListener("resize", position);
    };
  }, [open, enabled]);

  if (isName && !enabled) return <>{nameTrigger}</>;

  const Wrapper = isName ? "span" : "div";
  const wrapperClass = isName
    ? className ? `member-name-menu ${className}` : "member-name-menu"
    : "member-avatar-menu";

  return <Wrapper className={wrapperClass} onBlur={event => {
    if (event.relatedTarget && !event.currentTarget.contains(event.relatedTarget)
      && !menu.current?.contains(event.relatedTarget) && !inSubmenu(event.relatedTarget)) setOpen(false);
  }}>
    <button type="button" className={isName ? "member-name-trigger" : live ? "active-avatar" : "member-avatar"} ref={trigger} disabled={!enabled}
      aria-label={profileLabel ?? (isName ? `查看成员 ${identity}` : `成员头像 ${identity}`)}
      aria-description={hint} data-action={!isName && !open && !contextMenu ? live?.hint ?? hint : undefined}
      aria-haspopup="menu" aria-expanded={(open && enabled) || (!!contextMenu && canMention)}
      onPointerEnter={!isName ? event => {
        if (event.pointerType === "touch" || !hoverable) return;
        pointer.current = { x: event.clientX, y: event.clientY };
        setHovered(true);
      } : undefined}
      onPointerMove={!isName ? event => {
        if (event.pointerType === "touch" || !hoverable) return;
        pointer.current = { x: event.clientX, y: event.clientY };
        if (!hovered) setHovered(true);
      } : undefined}
      onPointerLeave={!isName ? event => {
        if (event.pointerType === "touch") return;
        pointer.current = null;
        if (hovered) setHovered(false);
      } : undefined}
      onPointerCancel={!isName ? event => {
        if (event.pointerType === "touch") return;
        pointer.current = null;
        if (hovered) setHovered(false);
      } : undefined}
      onClick={() => { setContextMenu(null); setOpen(value => !value); }}
      onContextMenu={event => {
        event.preventDefault();
        event.stopPropagation();
        if (!canMention) return;
        setOpen(false);
        setContextMenu({ x: event.clientX, y: event.clientY });
      }}
      onKeyDown={event => {
        const isContextKey = event.key === "ContextMenu" || (event.shiftKey && event.key === "F10");
        if (isContextKey) {
          event.preventDefault();
          event.stopPropagation();
          if (!canMention) return;
          const rect = trigger.current?.getBoundingClientRect();
          setOpen(false);
          setContextMenu({ x: rect?.left ?? 0, y: (rect?.bottom ?? 0) + 4 });
          return;
        }
        if (event.key === "ArrowDown") {
          event.preventDefault();
          if (enabled) {
            setContextMenu(null);
            setOpen(true);
          }
        }
      }}>{isName ? nameTrigger : live ? <span role="img" aria-label={live.hint}><Avatar id={member.id} mood={mood} size={live.size} pointer={hoverPointer} /></span>
        : <Avatar id={member.id} mood={mood} size={size} pointer={hoverPointer} />}</button>
    {open && enabled && createPortal(<div ref={menu} className="member-popup member-work" role="menu" aria-label={identity} onKeyDown={event => {
      if (inSubmenu(event.target)) return;
      if (event.key === "Escape" || event.key === "Tab") {
        if (event.key === "Escape") event.preventDefault();
        event.stopPropagation();
        close();
      } else if (["ArrowUp", "ArrowDown", "Home", "End"].includes(event.key)) {
        event.preventDefault();
        const buttons = Array.from(event.currentTarget.querySelectorAll<HTMLButtonElement>('button[role="menuitem"]:not(:disabled)'));
        const current = buttons.findIndex(button => button === document.activeElement);
        const next = event.key === "Home" ? 0 : event.key === "End" ? buttons.length - 1 :
          (current + (event.key === "ArrowDown" ? 1 : -1) + buttons.length) % buttons.length;
        buttons[next].focus();
      }
    }}>
      <WorkMenu member={member} recipientTarget={recipientTarget || work?.recipientTarget} onRecipient={onRecipient} close={close} />
    </div>, document.body)}
    {contextMenu && canMention && <ContextMenu
      x={contextMenu.x}
      y={contextMenu.y}
      label={`${identity} 快捷操作`}
      groups={[[{ id: "mention", label: "提及", icon: "at", onSelect: onRecipient }]]}
      onClose={reason => {
        setContextMenu(null);
        if (reason === "escape") trigger.current?.focus({ preventScroll: true });
      }}
    />}
  </Wrapper>;
}
