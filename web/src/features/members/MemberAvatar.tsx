import { useContext, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { Avatar, MemberName } from "../../Avatar";
import { Icon, type IconName } from "../../Icon";
import type { Member } from "../../api/types";
import { useMemberActivity, type MemberAction } from "./MemberActivity";
import { MemberWork, WorkMenu } from "./MemberWork";
import { ContextMenu } from "../../ui/ContextMenu";
import "./avatar.css";

type Action = { label: string; icon?: IconName; danger?: boolean; run: (trigger: HTMLButtonElement) => void };

function inSubmenu(target: EventTarget | null) {
  return target instanceof Element && !!target.closest('[data-member-popup-sub="true"]');
}

export function ActiveAvatar({ member, id, name, size }: { member?: Member; id: string; name: string; size?: number }) {
  const { actions, fallback } = useMemberActivity();
  const work = useContext(MemberWork);
  const action = actions.get(id) ?? fallback;
  const hint = name + " · " + (action.detail ?? action.label);
  if (member && member.id === id && work) return <MemberMenu member={member} activity={action} live={{ hint, size }} onRecipient={() => work.onMention(id)} />;
  return <span className="active-avatar" role="img" aria-label={hint} data-action={hint} tabIndex={0}>
    <Avatar id={id} mood={action.mood} size={size} />
  </span>;
}

export function MemberAvatar({ member, onRecipient, activity }: { member: Member; onRecipient: () => void; activity?: MemberAction }) {
  return <MemberMenu member={member} onRecipient={onRecipient} activity={activity} />;
}

export function MemberNameTrigger({ member, onRecipient, children, className }: {
  member: Member; onRecipient: () => void; children: ReactNode; className?: string;
}) {
  if (member.status !== "active") return <>{children}</>;
  return <MemberMenu member={member} onRecipient={onRecipient} nameTrigger={children} className={className} />;
}

type MenuProps = {
  member: Member; busy?: boolean; autoFocus?: boolean; activity?: MemberAction;
  live?: { hint: string; size?: number };
  nameTrigger?: ReactNode;
  className?: string;
} & ({ actions: Action[]; onRecipient?: never } | { actions?: never; onRecipient: () => void });

export function MemberMenu({ member, actions, onRecipient, busy, autoFocus, activity, live, nameTrigger, className }: MenuProps) {
  const work = useContext(MemberWork);
  const avatar = !!onRecipient;
  const isName = nameTrigger !== undefined;
  const [open, setOpen] = useState(false);
  const [contextMenu, setContextMenu] = useState<{ x: number; y: number } | null>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const name = member.name?.trim() || "成员";
  const identity = member.role ? `${name} · ${member.role}` : name;
  const hint = live?.hint ?? activity?.detail ?? activity?.label;
  const enabled = !busy && member.status === "active";
  const canMention = enabled && !work?.readOnly && !member.task_id;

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
      if (avatar && window.innerWidth < 480) {
        popup.style.top = "auto";
        popup.style.bottom = "8px";
        popup.style.left = `${(window.innerWidth - width) / 2}px`;
        return;
      }
      popup.style.bottom = "auto";
      const side = avatar && (right + width + 14 <= window.innerWidth || left >= width + 14);
      const x = side ? right + width + 14 <= window.innerWidth ? right + 6 : left - width - 6 : avatar ? left : right - width;
      const y = side ? top : bottom + height + 14 <= window.innerHeight ? bottom + 6 : top - height - 6;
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
  }, [open, enabled, avatar]);

  if (isName && member.status !== "active") return <>{nameTrigger}</>;

  const Wrapper = isName ? "span" : "div";
  const wrapperClass = isName
    ? className ? `member-name-menu ${className}` : "member-name-menu"
    : avatar ? "member-avatar-menu" : "member-actions";

  return <Wrapper className={wrapperClass} onBlur={event => {
    if (event.relatedTarget && !event.currentTarget.contains(event.relatedTarget)
      && !menu.current?.contains(event.relatedTarget) && !inSubmenu(event.relatedTarget)) setOpen(false);
  }}>
    <button type="button" className={isName ? "member-name-trigger" : live ? "active-avatar" : avatar ? "member-avatar" : "icon-button"} ref={trigger} disabled={!enabled} autoFocus={autoFocus}
      aria-label={isName ? `查看成员 ${identity}` : `${avatar ? "成员头像" : "成员操作"} ${identity}`} title={hint ? undefined : avatar ? identity : `管理${name}`}
      aria-description={hint} data-action={!isName && !open && !contextMenu ? hint : undefined}
      aria-haspopup="menu" aria-expanded={(open && enabled) || (!!contextMenu && canMention)}
      onClick={() => { setContextMenu(null); setOpen(value => !value); }}
      onContextMenu={event => {
        if (avatar) {
          event.preventDefault();
          event.stopPropagation();
          if (!canMention) return;
          setOpen(false);
          setContextMenu({ x: event.clientX, y: event.clientY });
          return;
        }
        event.preventDefault();
        if (enabled) setOpen(true);
      }}
      onKeyDown={event => {
        const isContextKey = event.key === "ContextMenu" || (event.shiftKey && event.key === "F10");
        if (avatar && isContextKey) {
          event.preventDefault();
          event.stopPropagation();
          if (!canMention) return;
          const rect = trigger.current?.getBoundingClientRect();
          setOpen(false);
          setContextMenu({ x: rect?.left ?? 0, y: (rect?.bottom ?? 0) + 4 });
          return;
        }
        if (isContextKey || event.key === "ArrowDown") {
          event.preventDefault();
          if (enabled) {
            setContextMenu(null);
            setOpen(true);
          }
        }
      }}>{isName ? nameTrigger : live ? <span role="img" aria-label={live.hint}><Avatar id={member.id} mood={activity?.mood} size={live.size} /></span>
        : avatar ? <Avatar id={member.id} mood={activity?.mood} /> : <Icon name="more" />}</button>
    {open && enabled && createPortal(<div ref={menu} className={avatar ? "member-popup member-work" : "member-popup"} role="menu" aria-label={identity} onKeyDown={event => {
      if (inSubmenu(event.target)) return;
      if (event.key === "Escape" || event.key === "Tab") {
        if (event.key === "Escape") event.preventDefault();
        event.stopPropagation();
        close();
      } else if (["ArrowUp", "ArrowDown", "Home", "End"].includes(event.key)) {
        event.preventDefault();
        const buttons = Array.from(event.currentTarget.querySelectorAll("button"));
        const current = buttons.findIndex(button => button === document.activeElement);
        const next = event.key === "Home" ? 0 : event.key === "End" ? buttons.length - 1 :
          (current + (event.key === "ArrowDown" ? 1 : -1) + buttons.length) % buttons.length;
        buttons[next].focus();
      }
    }}>
      {onRecipient ? <WorkMenu member={member} onRecipient={onRecipient} close={close} /> : <>
        <p role="presentation"><MemberName id={member.id}>{name}</MemberName>{member.role && <span>{member.role}</span>}</p>
        {actions.map(({ label, icon, danger, run }) => <button key={label} type="button" role="menuitem" tabIndex={-1}
          className={danger ? "danger" : undefined} onClick={() => {
            setOpen(false);
            if (trigger.current) run(trigger.current);
          }}>{label}{icon && <Icon name={icon} size={18} />}</button>)}
      </>}
    </div>, document.body)}
    {contextMenu && canMention && onRecipient && <ContextMenu
      x={contextMenu.x}
      y={contextMenu.y}
      label={`${name} 快捷操作`}
      groups={[[{ id: "mention", label: "提及", icon: "at", onSelect: onRecipient }]]}
      onClose={reason => {
        setContextMenu(null);
        if (reason === "escape") trigger.current?.focus({ preventScroll: true });
      }}
    />}
  </Wrapper>;
}
