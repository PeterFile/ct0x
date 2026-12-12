import { useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Avatar, identityColor } from "../../Avatar";
import { Icon } from "../../Icon";
import type { Member } from "../../api/types";
import "./avatar.css";

export function MemberAvatar({ member, onRecipient }: { member: Member; onRecipient: () => void }) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const action = useRef<HTMLButtonElement>(null);
  const name = member.name?.trim() || "成员";
  const identity = member.role ? `${name} · ${member.role}` : name;
  const eligible = member.status === "active";

  useLayoutEffect(() => {
    const anchor = trigger.current, popup = menu.current;
    if (!open || !anchor || !popup) return;
    const position = (event?: Event) => {
      const scroller = event?.target;
      if (scroller instanceof Element && !scroller.contains(anchor)) return;
      const { top, bottom, left } = anchor.getBoundingClientRect();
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
      popup.style.left = `${Math.max(8, Math.min(left, window.innerWidth - width - 8))}px`;
    };
    position();
    action.current?.focus({ preventScroll: true });
    window.addEventListener("scroll", position, true);
    window.addEventListener("resize", position);
    return () => {
      window.removeEventListener("scroll", position, true);
      window.removeEventListener("resize", position);
    };
  }, [open, eligible]);

  return <div className="member-avatar-menu" onBlur={event => {
    if (!event.currentTarget.contains(event.relatedTarget) && !menu.current?.contains(event.relatedTarget)) setOpen(false);
  }}>
    <button type="button" className="member-avatar" ref={trigger} disabled={!eligible}
      aria-label={`成员头像 ${identity}`} title={identity}
      aria-haspopup="menu" aria-expanded={open && eligible}
      onClick={() => setOpen(value => !value)}
      onContextMenu={event => { event.preventDefault(); if (eligible) setOpen(true); }}
      onKeyDown={event => {
        if (event.key === "ContextMenu" || (event.shiftKey && event.key === "F10") || event.key === "ArrowDown") {
          event.preventDefault(); if (eligible) setOpen(true);
        }
      }}><Avatar id={member.id} /></button>
    {open && eligible && createPortal(<div ref={menu} className="member-popup" role="menu" aria-label={identity} onKeyDown={event => {
      if (event.key !== "Escape" && event.key !== "Tab") return;
      if (event.key === "Escape") event.preventDefault();
      event.stopPropagation();
      setOpen(false);
      trigger.current?.focus({ preventScroll: true });
    }}>
      <p role="presentation"><strong style={{ color: identityColor(member.id) }}>{name}</strong>{member.role && <span>{member.role}</span>}</p>
      <button type="button" role="menuitem" ref={action} onClick={() => { setOpen(false); onRecipient(); }}>
        设为消息接收者<Icon name="at" size={18} />
      </button>
    </div>, document.body)}
  </div>;
}
