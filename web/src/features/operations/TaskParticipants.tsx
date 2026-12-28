import { useId, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Avatar, MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import type { Member, TaskDetails } from "../../api/types";
import { recipientNames } from "../chat/mentions";
import { MemberProfileTrigger } from "../members/MemberAvatar";
import type { PanelContext } from "./shared";
import { StatusMark, type MarkState } from "./StatusMark";
import { taskStatusMood } from "./task-status";
import type { taskActivity } from "./TaskTimeline";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import "./task-participants.css";

const MAX_VISIBLE = 4;
const VIEWPORT_MARGIN = 8;
const POPOVER_GAP = 6;

const participantStates: Partial<Record<string, MarkState>> = {
  执行中: "running", 执行失败: "failed", 待执行: "queued", 已接手: "queued", 已交接: "transferred",
  已回报: "completed", 已交付: "completed", 已回交: "transferred", 受阻: "blocked", 待核对: "awaiting_review",
  等待依赖: "queued", 等待子委派: "queued", 未交回: "blocked", 已停止: "stopped",
  已终止: "stopped", 已中断: "stopped", 未启动: "queued", 输出截断: "partial", 取消中: "stopped",
};

export type ParticipantEntry = {
  id: string;
  member?: Member;
  name?: string;
  role: "负责人" | "协作成员";
  status: string;
  mark?: MarkState;
};

export type TaskParticipantsProps = {
  task: TaskDetails;
  context: PanelContext;
  activity: ReturnType<typeof taskActivity>;
};

function inNestedOverlay(target: EventTarget | null) {
  return target instanceof Element && !!target.closest('.member-popup, .context-menu, [data-member-popup-sub="true"], dialog');
}

export function buildParticipants(
  activity: ReturnType<typeof taskActivity>,
  context: PanelContext,
  task: TaskDetails,
): ParticipantEntry[] {
  if (!activity.members.size) return [];
  const roster = new Map(context.members.map(member => [member.id, member]));
  const names = recipientNames(context.members);
  const ownerId = task.assignee_member_id;
  const entries = Array.from(activity.members, ([id, status]): ParticipantEntry => {
    const member = roster.get(id);
    const role = id === ownerId ? "负责人" : "协作成员";
    return {
      id,
      member,
      name: member ? names.get(id)?.recipient : undefined,
      role,
      status,
      mark: participantStates[status],
    };
  });
  if (ownerId) {
    const ownerIndex = entries.findIndex(entry => entry.id === ownerId);
    if (ownerIndex > 0) {
      const [owner] = entries.splice(ownerIndex, 1);
      entries.unshift(owner);
    }
  }
  return entries;
}

export function TaskParticipants({ activity, context, task }: TaskParticipantsProps) {
  const entries = buildParticipants(activity, context, task);
  const [openTaskId, setOpenTaskId] = useState<string | null>(null);
  const open = openTaskId === task.id && entries.length > 0;
  const triggerRef = useRef<HTMLButtonElement>(null);
  const popoverRef = useRef<HTMLDivElement>(null);
  const popoverId = useId();
  const headingId = useId();

  function closeAndFocusTrigger() {
    setOpenTaskId(null);
    triggerRef.current?.focus({ preventScroll: true });
  }

  useLayoutEffect(() => {
    const trigger = triggerRef.current;
    const popover = popoverRef.current;
    if (!open || !trigger || !popover) return;

    const position = () => {
      const rect = trigger.getBoundingClientRect();
      const { width, height } = popover.getBoundingClientRect();
      const viewportWidth = window.innerWidth;
      const viewportHeight = window.innerHeight;
      const maxLeft = Math.max(VIEWPORT_MARGIN, viewportWidth - width - VIEWPORT_MARGIN);
      const left = Math.min(Math.max(VIEWPORT_MARGIN, rect.left), maxLeft);
      const belowTop = rect.bottom + POPOVER_GAP;
      const aboveTop = rect.top - height - POPOVER_GAP;
      const fitsBelow = belowTop + height + VIEWPORT_MARGIN <= viewportHeight;
      const rawTop = fitsBelow || aboveTop < VIEWPORT_MARGIN ? belowTop : aboveTop;
      const maxTop = Math.max(VIEWPORT_MARGIN, viewportHeight - height - VIEWPORT_MARGIN);
      const top = Math.min(Math.max(VIEWPORT_MARGIN, rawTop), maxTop);
      popover.style.left = `${left}px`;
      popover.style.top = `${top}px`;
    };

    const onScroll = (event: Event) => {
      if (event.target instanceof Node && popover.contains(event.target)) return;
      position();
    };

    const onPointerDown = (event: PointerEvent) => {
      const target = event.target;
      if (
        target instanceof Node &&
        !popover.contains(target) &&
        !trigger.contains(target) &&
        !inNestedOverlay(target)
      ) {
        setOpenTaskId(null);
      }
    };

    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || event.isComposing || event.keyCode === 229 || event.defaultPrevented) return;
      if (inNestedOverlay(event.target)) return;
      event.preventDefault();
      setOpenTaskId(null);
      trigger.focus({ preventScroll: true });
    };

    position();
    popover.focus({ preventScroll: true });

    const resizeObserver = typeof ResizeObserver !== "undefined" ? new ResizeObserver(position) : undefined;
    resizeObserver?.observe(popover);
    window.addEventListener("pointerdown", onPointerDown, true);
    window.addEventListener("keydown", onKeyDown);
    window.addEventListener("scroll", onScroll, true);
    window.addEventListener("resize", position);
    return () => {
      resizeObserver?.disconnect();
      window.removeEventListener("pointerdown", onPointerDown, true);
      window.removeEventListener("keydown", onKeyDown);
      window.removeEventListener("scroll", onScroll, true);
      window.removeEventListener("resize", position);
    };
  }, [open]);

  if (!entries.length) return null;

  const mood = taskStatusMood(task);
  const visible = entries.slice(0, MAX_VISIBLE);
  const overflow = entries.length - visible.length;

  return <div className="task-participants" role="group" aria-label="参与成员">
    <button
      ref={triggerRef}
      type="button"
      className="participant-stack-trigger"
      aria-haspopup="dialog"
      aria-expanded={open}
      aria-controls={open ? popoverId : undefined}
      aria-label={`查看参与成员，共 ${entries.length} 人`}
      onClick={() => setOpenTaskId(current => current === task.id ? null : task.id)}
      onKeyDown={event => {
        if (!open || event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 || event.defaultPrevented) return;
        event.preventDefault();
        event.stopPropagation();
        closeAndFocusTrigger();
      }}
    >
      <span className="participant-stack" aria-hidden="true">
        {visible.map(entry => (
          <span
            key={entry.id}
            className={entry.member ? "participant-stack-avatar" : "participant-stack-avatar participant-stack-avatar-missing"}
          >
            <Avatar id={entry.id} size={32} kind={entry.member ? "member" : "system"} mood={entry.member ? mood : undefined} once={entry.member ? task.id : undefined} />
          </span>
        ))}
        {overflow > 0 && <span className="participant-stack-overflow">+{overflow}</span>}
      </span>
    </button>
    {open && createPortal(
      <div
        ref={popoverRef}
        id={popoverId}
        className="participant-popover"
        role="dialog"
        aria-labelledby={headingId}
        tabIndex={-1}
        onKeyDown={event => {
          if (event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 || event.defaultPrevented) return;
          if (inNestedOverlay(event.target)) return;
          event.preventDefault();
          event.stopPropagation();
          closeAndFocusTrigger();
        }}
      >
        <div className="participant-popover-header">
          <div className="participant-popover-title">
            <h4 id={headingId}>参与成员</h4>
            <Badge size="sm">{entries.length}</Badge>
          </div>
          <Button
            type="button"
            variant="icon" className="participant-popover-close"
            aria-label="关闭参与成员列表"
            onClick={closeAndFocusTrigger}
          >
            <Icon name="close" size={14} />
          </Button>
        </div>
        <ul className="participant-popover-list">
          {entries.map(entry => {
            const detail = entry.status === entry.role ? "" : " " + entry.status;
            if (!entry.member) {
              return <li key={entry.id} className="participant-popover-item participant-popover-item-missing">
                <span className="participant-avatar participant-avatar-missing" aria-hidden="true">
                  <Avatar id={entry.id} size={22} kind="system" />
                  {entry.mark && <StatusMark state={entry.mark} />}
                </span>
                <span className="task-member-missing">{entry.role} 成员不可见{detail}</span>
              </li>;
            }
            const name = entry.name ?? (entry.member.name || "成员");
            const statusText = entry.status === entry.role ? "" : entry.status;
            return <li key={entry.id} className="participant-popover-item">
              <MemberProfileTrigger member={entry.member} label={entry.role + " " + name + detail}>
                <span className="participant-avatar">
                  <Avatar id={entry.id} size={22} />
                  {entry.mark && <StatusMark state={entry.mark} />}
                </span>
                <span className="participant-popover-identity">
                  <MemberName id={entry.id}>{name}</MemberName>
                  <span className="participant-popover-meta">
                    <span>{entry.role}</span>
                    {statusText && <span className="participant-popover-status">{statusText}</span>}
                  </span>
                </span>
              </MemberProfileTrigger>
            </li>;
          })}
        </ul>
      </div>,
      document.body,
    )}
  </div>;
}
