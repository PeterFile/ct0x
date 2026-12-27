import { useEffect, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import type { TaskDetails } from "../../api/types";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { ContextMenu, type ContextMenuGroup } from "../../ui/ContextMenu";
import { formatDateTime, formatShortDateTime, statusTone } from "../../ui/format";
import { Icon } from "../../Icon";
import type { PanelContext } from "./shared";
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
      {clipped && <Button type="button" variant="link" aria-expanded={expanded} onClick={toggle}>
        {expanded ? "收起" : "展开"}{label}全文
      </Button>}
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
  worktrees?: { onSelect: () => void };
  stop?: { onSelect: () => void };
};

type Props = {
  task: TaskDetails;
  activity: ReturnType<typeof taskActivity>;
  context: PanelContext;
  moreActions?: TaskMoreActions;
  moreTriggerRef?: RefObject<HTMLButtonElement | null>;
  showLatest?: () => void;
  dependencies?: ReactNode;
};

export function TaskOverview({ task, activity, context, moreActions, moreTriggerRef, showLatest, dependencies }: Props) {
  const state = taskStatusState(task);
  const created = new Date(task.created_at).getUTCFullYear() > 1 ? "创建于 " + formatDateTime(task.created_at) : "";
  const internalMoreRef = useRef<HTMLButtonElement>(null);
  const more = moreTriggerRef ?? internalMoreRef;
  const closingMenu = useRef(false);
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null);
  const hasMore = !!(moreActions?.quote || moreActions?.worktrees || moreActions?.stop);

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
  groups.push([
    ...(moreActions?.quote ? [{
      id: "quote", label: moreActions.quote.label, icon: "reply" as const, onSelect: moreActions.quote.onSelect,
    }] : []),
    ...(moreActions?.worktrees ? [{
      id: "worktrees", label: "工作树", icon: "changes" as const, onSelect: moreActions.worktrees.onSelect,
    }] : []),
  ]);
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
        {showLatest && <Button type="button" variant="link" onClick={showLatest}>
          最新活动<Icon name="down" size={14} />
        </Button>}
        {hasMore && <Button ref={more} type="button" variant="icon" className="task-more-trigger"
          aria-label="更多任务操作" data-tip="更多" aria-haspopup="menu" aria-expanded={!!menu}
          onClick={toggleMenu}>
          <Icon name="more" size={16} />
        </Button>}
      </div>
      <div className="task-byline">
        <Badge className="ui-badge" data-state={state} data-tone={statusTone(state)} icon={<TaskMark task={task} />}>
          {taskStatusLabel(task)}
        </Badge>
        {!!task.repository_ids?.length && <span>已选 {task.repository_ids.length} 个仓库</span>}
        {created && <Button type="button" variant="link" className="task-created" aria-label={created} data-tip={created} data-tip-on-click>
          <time dateTime={task.created_at}>创建于 {formatShortDateTime(task.created_at)}</time>
        </Button>}
      </div>
      <TaskParticipants activity={activity} context={context} task={task} />
      {dependencies}
    </div>
    {menu && hasMore && <ContextMenu x={menu.x} y={menu.y} label="任务操作" groups={groups} onClose={reason => {
      setMenu(null);
      if (reason === "escape") more.current?.focus({ preventScroll: true });
    }} />}
  </>;
}
