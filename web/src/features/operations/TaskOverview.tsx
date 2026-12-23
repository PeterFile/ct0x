import { useEffect, useLayoutEffect, useRef, useState, type RefObject } from "react";
import { Avatar, MemberName } from "../../Avatar";
import type { TaskDetails } from "../../api/types";
import { ContextMenu, type ContextMenuGroup } from "../../ui/ContextMenu";
import { formatDateTime, formatShortDateTime } from "../../ui/format";
import { Icon } from "../../Icon";
import { recipientNames } from "../chat/mentions";
import { MemberProfileTrigger } from "../members/MemberAvatar";
import { badgeTone, type PanelContext } from "./shared";
import { TaskMark } from "./StatusMark";
import { taskStatusLabel, taskStatusState } from "./task-status";
import { type taskActivity, TaskParticipants } from "./TaskTimeline";

function useClampedText(text: string) {
  const ref = useRef<HTMLSpanElement>(null);
  const [expanded, setExpanded] = useState(false);
  const [clipped, setClipped] = useState(false);
  useLayoutEffect(() => {
    const element = ref.current;
    if (!element || expanded) return;
    const measure = () => setClipped(element.scrollHeight > element.clientHeight + 1);
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const resize = new ResizeObserver(measure);
    resize.observe(element);
    return () => resize.disconnect();
  }, [expanded, text]);
  return { ref, expanded, clipped, toggle: () => setExpanded(open => !open) };
}

function Title({ title }: { title: string }) {
  const { ref, expanded, clipped, toggle } = useClampedText(title);
  return <h3>
    <span ref={ref} className="task-title-text" data-expanded={expanded}
      role={clipped ? "button" : undefined} tabIndex={clipped ? 0 : undefined}
      aria-expanded={clipped ? expanded : undefined}
      onFocus={event => {
        if (clipped && !expanded && event.currentTarget.matches(":focus-visible")) toggle();
      }}
      onClick={clipped ? toggle : undefined}
      onKeyDown={event => {
        if (!clipped || (event.key !== "Enter" && event.key !== " ")) return;
        event.preventDefault();
        toggle();
      }}>{title}</span>
  </h3>;
}

function Requirement({ label, text }: { label: string; text: string }) {
  const { ref, expanded, clipped, toggle } = useClampedText(text);
  return <section className="task-requirements" aria-label={label}>
    <span className="task-requirements-label">{label}</span>
    <div className="task-requirements-content">
      <span ref={ref} className="ops-prose" data-expanded={expanded}>{text}</span>
      {clipped && <button type="button" className="button-link" aria-expanded={expanded} onClick={toggle}>
        {expanded ? "收起" : "展开"}{label}全文
      </button>}
    </div>
  </section>;
}

export function TaskRequirements({ task }: { task: TaskDetails }) {
  const description = task.description?.trim() || task.mandate?.description?.trim() || task.mandate?.objective || "";
  const goal = description.split("\n").filter(line => line.trim() !== `目标摘要：${task.title}`).join("\n").trim();
  const constraint = task.requirement?.trim();
  return <>
    {goal && goal !== task.title && <Requirement label="目标" text={goal} />}
    {constraint && constraint !== task.title && !goal.includes(constraint) && <Requirement label="约束" text={constraint} />}
  </>;
}

export type TaskMoreActions = {
  quote?: { label: string; onSelect: () => void };
  stop?: { onSelect: () => void };
};

type Props = {
  task: TaskDetails;
  activity: ReturnType<typeof taskActivity>;
  context: PanelContext;
  moreActions?: TaskMoreActions;
  moreTriggerRef?: RefObject<HTMLButtonElement | null>;
  showLatest?: () => void;
};

export function TaskOverview({ task, activity, context, moreActions, moreTriggerRef, showLatest }: Props) {
  const state = taskStatusState(task);
  const owner = context.members.find(member => member.id === task.assignee_member_id);
  const name = owner && recipientNames(context.members).get(owner.id)?.recipient;
  const created = new Date(task.created_at).getUTCFullYear() > 1 ? "创建于 " + formatDateTime(task.created_at) : "";
  const merged = !!task.assignee_member_id && activity.members.size === 1 && activity.members.get(task.assignee_member_id) === "负责人";
  const internalMoreRef = useRef<HTMLButtonElement>(null);
  const more = moreTriggerRef ?? internalMoreRef;
  const closingMenu = useRef(false);
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null);
  const hasMore = !!(moreActions?.quote || moreActions?.stop);

  useEffect(() => {
    if (!hasMore) setMenu(null);
  }, [hasMore]);

  useEffect(() => {
    const onPointerDown = (event: PointerEvent) => {
      closingMenu.current = !!more.current && event.target instanceof Node && more.current.contains(event.target) &&
        more.current.getAttribute("aria-expanded") === "true";
    };
    window.addEventListener("pointerdown", onPointerDown, true);
    return () => window.removeEventListener("pointerdown", onPointerDown, true);
  }, [more]);

  const groups: ContextMenuGroup[] = [];
  if (moreActions?.quote) {
    groups.push([{
      id: "quote",
      label: moreActions.quote.label,
      icon: "reply",
      onSelect: moreActions.quote.onSelect,
    }]);
  }
  if (moreActions?.stop) {
    groups.push([{
      id: "stop",
      label: "停止任务",
      icon: "stop",
      danger: true,
      onSelect: moreActions.stop.onSelect,
    }]);
  }

  function toggleMenu() {
    if (closingMenu.current) {
      closingMenu.current = false;
      return;
    }
    if (menu) {
      setMenu(null);
      return;
    }
    const rect = more.current?.getBoundingClientRect();
    setMenu(rect ? { x: rect.right, y: rect.bottom + 4 } : { x: 0, y: 0 });
  }

  return <>
    <div className="task-overview">
      <div className="task-activity-title">
        <Title key={task.title} title={task.title} />
        {showLatest && <button type="button" className="button-link" onClick={showLatest}>
          最新活动<Icon name="down" size={14} />
        </button>}
        {hasMore && <button ref={more} type="button" className="icon-button task-more-trigger"
          aria-label="更多任务操作" data-tip="更多" aria-haspopup="menu" aria-expanded={!!menu}
          onClick={toggleMenu}>
          <Icon name="more" size={16} />
        </button>}
      </div>
      <div className="task-byline">
        <span className="ui-badge" data-state={state} data-tone={badgeTone(state)}><TaskMark task={task} />{taskStatusLabel(task)}</span>
        <span className="task-owner">负责人 {owner ? <MemberProfileTrigger member={owner} label={`负责人 ${name}`}>
          {merged && <Avatar id={owner.id} size={18} />}
          <MemberName id={owner.id}>{name}</MemberName>
        </MemberProfileTrigger> : task.assignee_member_id ? "成员不可见" : "待分派"}</span>
        {created && <button type="button" className="button-link task-created" aria-label={created} data-tip={created} data-tip-on-click>
          <time dateTime={task.created_at}>创建于 {formatShortDateTime(task.created_at)}</time>
        </button>}
      </div>
      {!merged && <TaskParticipants activity={activity} context={context} task={task} />}
    </div>
    {menu && hasMore && <ContextMenu x={menu.x} y={menu.y} label="任务操作" groups={groups} onClose={reason => {
      setMenu(null);
      if (reason === "escape") more.current?.focus({ preventScroll: true });
    }} />}
  </>;
}
