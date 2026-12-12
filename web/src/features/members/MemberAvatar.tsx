import { useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Avatar, MemberName } from "../../Avatar";
import { Icon, type IconName } from "../../Icon";
import type { Member } from "../../api/types";
import "./avatar.css";

type Action = { label: string; icon?: IconName; danger?: boolean; run: (trigger: HTMLButtonElement) => void };

export function MemberAvatar({ member, onRecipient }: { member: Member; onRecipient: () => void }) {
  return <MemberMenu member={member} avatar actions={[{ label: "设为消息接收者", icon: "at", run: onRecipient }]} />;
}

export function MemberMenu({ member, actions, avatar = false, busy, autoFocus }: {
  member: Member; actions: Action[]; avatar?: boolean; busy?: boolean; autoFocus?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const name = member.name?.trim() || "成员";
  const identity = member.role ? `${name} · ${member.role}` : name;
  const enabled = !busy && member.status === "active";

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
      const y = bottom + height + 14 <= window.innerHeight ? bottom + 6 : top - height - 6;
      popup.style.top = `${Math.max(8, y)}px`;
      popup.style.left = `${Math.max(8, Math.min(avatar ? left : right - width, window.innerWidth - width - 8))}px`;
    };
    position();
    popup.querySelector("button")?.focus({ preventScroll: true });
    window.addEventListener("scroll", position, true);
    window.addEventListener("resize", position);
    return () => {
      window.removeEventListener("scroll", position, true);
      window.removeEventListener("resize", position);
    };
  }, [open, enabled, avatar]);

  return <div className={avatar ? "member-avatar-menu" : "member-actions"} onBlur={event => {
    if (!event.currentTarget.contains(event.relatedTarget) && !menu.current?.contains(event.relatedTarget)) setOpen(false);
  }}>
    <button type="button" className={avatar ? "member-avatar" : "icon-button"} ref={trigger} disabled={!enabled} autoFocus={autoFocus}
      aria-label={`${avatar ? "成员头像" : "成员操作"} ${identity}`} title={avatar ? identity : `管理${name}`}
      aria-haspopup="menu" aria-expanded={open && enabled}
      onClick={() => setOpen(value => !value)}
      onContextMenu={event => { event.preventDefault(); if (enabled) setOpen(true); }}
      onKeyDown={event => {
        if (event.key === "ContextMenu" || (event.shiftKey && event.key === "F10") || event.key === "ArrowDown") {
          event.preventDefault(); if (enabled) setOpen(true);
        }
      }}>{avatar ? <Avatar id={member.id} /> : <Icon name="more" />}</button>
    {open && enabled && createPortal(<div ref={menu} className="member-popup" role="menu" aria-label={identity} onKeyDown={event => {
      if (event.key === "Escape" || event.key === "Tab") {
        if (event.key === "Escape") event.preventDefault();
        event.stopPropagation();
        setOpen(false);
        trigger.current?.focus({ preventScroll: true });
      } else if (["ArrowUp", "ArrowDown", "Home", "End"].includes(event.key)) {
        event.preventDefault();
        const buttons = Array.from(event.currentTarget.querySelectorAll("button"));
        const current = buttons.findIndex(button => button === document.activeElement);
        const next = event.key === "Home" ? 0 : event.key === "End" ? buttons.length - 1 :
          (current + (event.key === "ArrowDown" ? 1 : -1) + buttons.length) % buttons.length;
        buttons[next].focus();
      }
    }}>
      <p role="presentation"><MemberName id={member.id}>{name}</MemberName>{member.role && <span>{member.role}</span>}</p>
      {actions.map(({ label, icon, danger, run }) => <button key={label} type="button" role="menuitem" tabIndex={-1}
        className={danger ? "danger" : undefined} onClick={() => {
          setOpen(false);
          if (trigger.current) run(trigger.current);
        }}>{label}{icon && <Icon name={icon} size={18} />}</button>)}
    </div>, document.body)}
  </div>;
}
