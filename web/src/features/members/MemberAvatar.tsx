import { t } from "../../i18n/members";
import { useContext, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { handleMenuKey } from "../../ui/menuKeys";
import { Avatar, useIdentity } from "../../Avatar";
import type { Member } from "../../api/types";
import type { ChatAuthor } from "../chat/authorNames";
import { useVisibleProgress } from "../chat/ProgressVisibility";
import { useMemberActivity, type MemberAction } from "./MemberActivity";
import { MemberWork, WorkMenu } from "./MemberWork";
import { ContextMenu } from "../../ui/ContextMenu";
import "./avatar.css";

function inSubmenu(target: EventTarget | null) {
  return target instanceof Element && !!target.closest('[data-member-popup-sub="true"]');
}

export function ActiveAvatar({ member, id, name, size, bodyTurn, author }: {
  author?: ChatAuthor;
  member?: Member; id: string; name: string; size?: number; bodyTurn?: string;
}) {
  const { actions, fallback } = useMemberActivity();
  const quiet = useVisibleProgress(bodyTurn);
  const work = useContext(MemberWork);
  const action = actions.get(id) ?? fallback;
  const hint = name + " " + (action.detail ?? action.label);
  const tip = t("{0} 整体活动 {1}", name, action.detail ?? action.label);
  if (member && member.id === id && work) return <MemberMenu member={member} author={author} activity={quiet ? undefined : action}
    live={{ hint, size, tip }} onRecipient={() => work.onMention(id)} />;
  return <span className="active-avatar" role="img" aria-label={hint} aria-description={[t("成员整体活动"), author?.description].filter(Boolean).join(" ")} data-action={hint} tabIndex={0}>
    <Avatar id={id} mood={quiet ? undefined : action.mood} size={size} />
  </span>;
}

export function MemberAvatar({ member, onRecipient, activity, size, displayName, recipientTarget, author }: {
  author?: ChatAuthor;
  displayName?: string; recipientTarget?: string; member: Member; onRecipient: () => void; activity?: MemberAction; size?: number }) {
  return <MemberMenu member={member} author={author} onRecipient={onRecipient} activity={activity} size={size} displayName={displayName} recipientTarget={recipientTarget} />;
}

export function MemberNameTrigger({ member, onRecipient, children, className, displayName, recipientTarget }: {
  displayName?: string; recipientTarget?: string;
  member: Member; onRecipient: () => void; children: ReactNode; className?: string;
}) {
  if (member.status !== "active") return <>{children}</>;
  return <MemberMenu member={member} onRecipient={onRecipient} nameTrigger={children} className={className} displayName={displayName} recipientTarget={recipientTarget} />;
}

export function MemberProfileTrigger({ member, children, label, author, onMenuOpenChange }: {
  member: Member; children: ReactNode; label?: string; author?: ChatAuthor; onMenuOpenChange?: (open: boolean) => void;
}) {
  const work = useContext(MemberWork);
  return <MemberMenu member={member} author={author} onRecipient={() => work?.onMention(member.id)} nameTrigger={children}
    profileLabel={label ?? t("查看成员 {0}", member.name)} onMenuOpenChange={onMenuOpenChange} />;
}

type MenuProps = {
  author?: ChatAuthor;
  recipientTarget?: string;
  displayName?: string;
  profileLabel?: string;
  member: Member; onRecipient: () => void; activity?: MemberAction;
  size?: number;
  live?: { hint: string; tip: string; size?: number };
  nameTrigger?: ReactNode;
  className?: string;
  onMenuOpenChange?: (open: boolean) => void;
};

function MemberMenu({ member, onRecipient, activity, size, live, nameTrigger, className, profileLabel, displayName, recipientTarget, author, onMenuOpenChange }: MenuProps) {
  const work = useContext(MemberWork);
  const isName = nameTrigger !== undefined;
  const [open, setOpen] = useState(false);
  const [hovered, setHovered] = useState(false);
  const [contextMenu, setContextMenu] = useState<{ x: number; y: number } | null>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const pointer = useRef<{ x: number; y: number } | null>(null);
  const { identifier } = useIdentity(member.id);
  const name = displayName || (member.name?.trim() || t("成员")) + (identifier ? " " + identifier : "");
  const identity = author?.name ?? (member.role ? `${name} ${member.role}` : name);
  const hint = live?.tip ?? activity?.detail ?? activity?.label;
  const enabled = !!profileLabel || member.status === "active";
  const canMention = member.status === "active" && !work?.readOnly && !member.task_id;
  const hoverable = !isName && !activity?.mood && member.status === "active";
  const hoverActive = hoverable && hovered;
  const mood = activity?.mood ?? (hoverActive ? "idle" : undefined);
  const hoverPointer = hoverActive ? pointer.current : undefined;
  const menuOpen = (open && enabled) || (!!contextMenu && canMention);
  const onMenuOpenChangeRef = useRef(onMenuOpenChange);
  useLayoutEffect(() => { onMenuOpenChangeRef.current = onMenuOpenChange; });
  useLayoutEffect(() => {
    onMenuOpenChangeRef.current?.(menuOpen);
  }, [menuOpen]);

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
      aria-label={profileLabel ?? (isName ? t("查看成员 {0}", identity) : t("成员头像 {0}", identity))}
      aria-description={author ? [hint, author.description].filter(Boolean).join(" ") : hint}
      data-action={!isName && !open && !contextMenu ? live?.hint ?? hint : undefined}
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
    {open && enabled && createPortal(<div ref={menu} className="member-popup member-work" role="menu" aria-label={identity} aria-description={author?.description} onKeyDown={event => {
      if (!inSubmenu(event.target)) handleMenuKey(event, close);
    }}>
      <WorkMenu member={member} author={author} recipientTarget={recipientTarget || work?.recipientTarget} onRecipient={onRecipient} close={close} />
    </div>, trigger.current?.closest("dialog[open]") ?? document.body)}
    {contextMenu && canMention && <ContextMenu
      anchor={trigger.current}
      x={contextMenu.x}
      y={contextMenu.y}
      label={t("{0} 快捷操作", identity)}
      groups={[[{ id: "mention", label: t("提及"), icon: "at", onSelect: onRecipient }]]}
      onClose={reason => {
        setContextMenu(null);
        if (reason === "escape") trigger.current?.focus({ preventScroll: true });
      }}
    />}
  </Wrapper>;
}
