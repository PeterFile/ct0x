import { t } from "../../i18n/tasks";
import { useOpenArtifacts } from "../artifacts/ArtifactNavigation";
import { useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import type { TaskDetails } from "../../api/types";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { Facts } from "../../ui/RecordDisplay";
import { DropdownMenu, type DropdownMenuGroup, type DropdownMenuItem } from "../../ui/DropdownMenu";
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
        {expanded ? t("收起{0}全文", label) : t("展开{0}全文", label)}
      </Button>}
    </div>
  </section>;
}

export function TaskRequirements({ task }: { task: TaskDetails }) {
  const description = task.description?.trim() || task.mandate?.description?.trim() || task.mandate?.objective || "";
  const goal = description.split("\n").filter(line => line.trim() !== `目标摘要：${task.title}`).join("\n").trim();
  const constraint = task.requirement?.trim();
  return <>
    {goal && goal !== task.title && <Requirement label={t("目标")} text={goal} />}
    {constraint && constraint !== task.title && !goal.includes(constraint) && <Requirement label={t("约束")} text={constraint} />}
  </>;
}

export type TaskMoreActions = {
  quote?: { label: string; onSelect: () => void };
  changes?: { onSelect: () => void };
  teach?: { onSelect: () => void };
  worktrees?: { onSelect: () => void };
  budget?: { onSelect: () => void };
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
  const created = new Date(task.created_at).getUTCFullYear() > 1 ? t("创建于 {0}", formatDateTime(task.created_at)) : "";
  const actions: DropdownMenuItem[] = [];
  const openArtifacts = useOpenArtifacts();
  const fallbackTrigger = useRef<HTMLButtonElement>(null);
  const trigger = moreTriggerRef ?? fallbackTrigger;
  if (openArtifacts && !context.readOnly) {
    actions.push({ id: "artifacts", label: t("任务产物"), opensDialog: true, icon: <Icon name="file" />,
      onSelect: () => openArtifacts({ project_id: task.project_id, channel_id: task.channel_id, task_id: task.id }, trigger.current) });
  }
  if (moreActions?.quote) {
    actions.push({ id: "quote", label: moreActions.quote.label, icon: <Icon name="reply" />, onSelect: moreActions.quote.onSelect });
  }
  if (moreActions?.changes) {
    actions.push({ id: "changes", label: t("任务变更"), icon: <Icon name="journal" />, onSelect: moreActions.changes.onSelect });
  }
  if (moreActions?.teach) {
    actions.push({ id: "teach", label: t("示教为技能"), opensDialog: true, icon: <Icon name="skills" />, onSelect: moreActions.teach.onSelect });
  }
  if (moreActions?.worktrees) {
    actions.push({ id: "worktrees", label: t("工作树"), opensDialog: true, icon: <Icon name="changes" />, onSelect: moreActions.worktrees.onSelect });
  }
  if (moreActions?.budget) {
    actions.push({ id: "budget", label: t("设置消费上限"), opensDialog: true, icon: <Icon name="usage" />, onSelect: moreActions.budget.onSelect });
  }
  const groups: DropdownMenuGroup[] = [];
  if (actions.length) groups.push({ items: actions });
  if (moreActions?.stop) {
    groups.push({ items: [{ id: "stop", label: t("停止任务"), opensDialog: true, icon: <Icon name="stop" />, tone: "danger", onSelect: moreActions.stop.onSelect }] });
  }

  return <div className="task-overview">
    <div className="task-activity-title">
      <Title key={task.title} title={task.title} />
      {showLatest && <Button type="button" variant="icon" aria-label={t("最新活动")} data-tip={t("到最新")} onClick={showLatest}>
        <Icon name="down" size={16} />
      </Button>}
      {groups.length > 0 && <DropdownMenu key={task.id} portal menuLabel={t("任务操作")} groups={groups}
        trigger={<Button ref={trigger} type="button" variant="icon" className="task-more-trigger"
          aria-label={t("更多任务操作")} data-tip={t("更多")}>
          <Icon name="more" size={16} />
        </Button>} />}
    </div>
    <div className="task-byline">
      <Facts rows={[
        [t("任务状态"), <Badge data-state={state} data-tone={statusTone(state)} icon={<TaskMark task={task} />}>
          {taskStatusLabel(task)}
        </Badge>],
        [t("创建时间"), created && <Button type="button" variant="link" className="task-created" aria-label={created} data-tip={created} data-tip-on-click>
          <time dateTime={task.created_at}>{formatShortDateTime(task.created_at)}</time>
        </Button>],
        [t("工作仓库"), !!task.repository_ids?.length && t("{0} 个", task.repository_ids.length)],
      ]} />
    </div>
    <TaskParticipants activity={activity} context={context} task={task} />
    {dependencies}
  </div>;
}
