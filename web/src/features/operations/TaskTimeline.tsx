import { Fragment, useContext, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { Avatar, MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import type { Member, TaskDetails, TaskEvent } from "../../api/types";
import { formatDateTime, formatShortTime, type StatusTone } from "../../ui/format";
import { recipientNames } from "../chat/mentions";
import { MemberProfileTrigger } from "../members/MemberAvatar";
import { MemberWork } from "../members/MemberWork";
import type { PanelContext } from "./shared";
import "./task-timeline.css";

export { TaskParticipants } from "./TaskParticipants";

export type TimelineWeight = "key" | "process";
export type TimelineFilter = "all" | "key";
export type TimelineOrder = "desc" | "asc";

const actions: Record<string, string> = {
  created: "创建了任务", assigned: "成为负责人", started: "开始执行", retry: "重新开始执行",
  handover_request: "发起了交接请求", handover_response: "回应了交接请求",
  delegated: "委派了", input: "补充了需求", question: "提出了问题", answer: "回答了问题",
  failed: "执行失败", failed_reconciled: "确认执行失败", aborted: "已终止执行", aborted_after_crash: "执行中断",
  truncated: "输出被截断", unknown: "执行结果待核对", not_started: "未能启动", cancel_requested: "收到取消请求",
  progress: "更新了进度", blocked: "报告了阻碍", delivered: "交回了报告", handback: "交回了工作",
  outcome_completed: "提交了完成报告", outcome_partial: "提交了阶段报告", outcome_blocked: "报告了阻碍",
  outcome_awaiting_review: "交回了阶段结果", delivery: "提交了最终结果", completed: "任务已完成", stopped: "任务已停止",
  task_reopened: "要求继续工作", pause_requested: "请求暂停", resumed: "恢复了任务",
};

const execution: Record<string, string> = {
  started: "执行中", failed: "执行失败", aborted: "已终止", aborted_after_crash: "已中断", failed_reconciled: "执行失败",
  truncated: "输出截断", unknown: "待核对", not_started: "未启动", cancel_requested: "取消中", succeeded: "执行结束",
  delivered: "已回报", handback: "已回交", delivery: "已交付", blocked: "受阻",
};

const PROCESS_KINDS = new Set(["created", "assigned", "started", "retry", "progress"]);
const INIT_NOISE_KINDS = new Set(["created", "assigned", "started", "retry", "delegated"]);
const PAGE_SIZE = 30;

function isMember(id?: string): id is string {
  return !!id && id !== "user" && id !== "platform";
}

function actorKind(id: string) {
  return id === "user" ? "user" : isMember(id) ? "member" : "system";
}

type ActivityRow = TaskEvent & { previous?: string };

export type IndexedRow = { row: ActivityRow; key: string };

export type TimelineEntry =
  | { kind: "event"; id: string; item: IndexedRow; at: string; weight: TimelineWeight }
  | { kind: "init_group"; id: string; items: IndexedRow[]; at: string; delegatedTargets: ReadonlySet<string> };

export type TimelineDateGroup = {
  dateKey: string;
  label: string;
  entries: TimelineEntry[];
};

export function eventWeight(row: ActivityRow): TimelineWeight {
  if (row.kind === "assigned" && row.previous) return "key";
  return PROCESS_KINDS.has(row.kind) ? "process" : "key";
}

function validDate(iso?: string): Date | undefined {
  if (!iso) return undefined;
  const parsed = Date.parse(iso);
  if (!Number.isFinite(parsed)) return undefined;
  const date = new Date(parsed);
  return date.getUTCFullYear() > 1 ? date : undefined;
}

function pad2(value: number) {
  return String(value).padStart(2, "0");
}

export function localDateKey(iso?: string): string {
  const date = validDate(iso);
  if (!date) return "unknown";
  return `${date.getFullYear()}-${pad2(date.getMonth() + 1)}-${pad2(date.getDate())}`;
}

export function localMinuteKey(iso?: string): string {
  const date = validDate(iso);
  if (!date) return "";
  return `${date.getFullYear()}-${pad2(date.getMonth() + 1)}-${pad2(date.getDate())} ${pad2(date.getHours())}:${pad2(date.getMinutes())}`;
}

export function formatDateDivider(iso?: string, now = new Date()): string {
  const date = validDate(iso);
  if (!date) return "时间未检测";
  const monthDay = `${pad2(date.getMonth() + 1)}/${pad2(date.getDate())}`;
  return date.getFullYear() === now.getFullYear() ? monthDay : `${date.getFullYear()}/${monthDay}`;
}

function isInitNoise(row: ActivityRow) {
  return INIT_NOISE_KINDS.has(row.kind) && !(row.kind === "assigned" && row.previous);
}

export function buildTimelineEntries(rows: ActivityRow[], filter: TimelineFilter, order: TimelineOrder): TimelineEntry[] {
  const indexed: IndexedRow[] = rows.map((row, index) => ({
    row,
    key: [row.at, row.kind, row.actor ?? "", row.target ?? "", row.run ?? "", row.message ?? "", index].join("/"),
  }));
  const entries: TimelineEntry[] = [];
  if (filter === "key") {
    for (const item of indexed) {
      if (eventWeight(item.row) === "key") {
        entries.push({ kind: "event", id: item.key, item, at: item.row.at, weight: "key" });
      }
    }
  } else {
    let i = 0;
    while (i < indexed.length) {
      const current = indexed[i];
      if (isInitNoise(current.row)) {
        const minute = localMinuteKey(current.row.at);
        if (minute) {
          let j = i + 1;
          while (j < indexed.length && isInitNoise(indexed[j].row) && localMinuteKey(indexed[j].row.at) === minute) j++;
          if (j - i >= 3) {
            const run = indexed.slice(i, j);
            const delegatedTargets = new Set<string>();
            for (const member of run) {
              if (member.row.kind === "delegated" && member.row.target) delegatedTargets.add(member.row.target);
            }
            entries.push({
              kind: "init_group",
              id: `init:${run[0].key}:${run.length}`,
              items: run,
              at: run[0].row.at,
              delegatedTargets,
            });
            i = j;
            continue;
          }
        }
      }
      entries.push({ kind: "event", id: current.key, item: current, at: current.row.at, weight: eventWeight(current.row) });
      i++;
    }
  }
  return order === "desc" ? entries.reverse() : entries;
}

export function groupEntriesByDate(entries: TimelineEntry[], now = new Date()): TimelineDateGroup[] {
  const groups: TimelineDateGroup[] = [];
  for (const entry of entries) {
    const dateKey = localDateKey(entry.at);
    const last = groups.at(-1);
    if (last && last.dateKey === dateKey) last.entries.push(entry);
    else groups.push({ dateKey, label: formatDateDivider(entry.at, now), entries: [entry] });
  }
  return groups;
}

function noticeSpec(warning: string): { tone: StatusTone; badge: string; body: string } {
  if (warning === "有执行待核对") return { tone: "warning", badge: "待核对", body: "执行结果尚未确认，请核对本轮执行记录。" };
  if (warning === "有执行取消中") return { tone: "warning", badge: "取消中", body: "取消请求已发出，正在等待执行终态回执。" };
  if (warning === "执行记录读取失败") return { tone: "danger", badge: "读取失败", body: "暂时无法读取执行记录，请打开执行记录重试。" };
  return { tone: "warning", badge: "待核对", body: warning };
}

export function taskActivity(task: TaskDetails) {
  const members = new Map<string, string>();
  const rows: ActivityRow[] = [];
  const retrying = new Set<string>();
  let owner: string | undefined;
  let ownerRun: string | undefined;
  if (task.assignee_member_id) members.set(task.assignee_member_id, "负责人");
  for (const event of task.activity ?? []) {
    const { actor, target, kind } = event;
    const row: ActivityRow = { ...event };
    if (kind === "assigned" && actor) {
      if (owner === actor) continue;
      row.previous = owner;
      if (owner) members.set(owner, "已交接");
      owner = actor;
      members.set(actor, "已接手");
    }
    if (kind === "task_reopened") retrying.clear();
    if (kind === "delegated" && target && members.get(target) !== "执行中") members.set(target, "待执行");
    if (event.run && kind === "started" && actor === task.assignee_member_id) ownerRun = event.run;
    if (isMember(actor)) {
      const last = members.get(actor);
      if (kind === "started" && retrying.delete(actor)) row.kind = "retry";
      if (execution[kind] === "执行失败" || kind === "not_started") retrying.add(actor);
      if (execution[kind] && !(kind === "succeeded" && last && ["已回报", "已回交", "已交付", "受阻", "已交接"].includes(last))) {
        members.set(actor, execution[kind]);
      }
    }
    if (Object.hasOwn(actions, row.kind)) rows.push(row);
  }
  return { members, rows, ownerRun };
}

type Props = {
  task: TaskDetails;
  context: PanelContext;
  activity: ReturnType<typeof taskActivity>;
  attemptWarning?: string;
  onOpenAttempts?: () => void;
  toolsOpen?: boolean;
};

function TimeButton({ at, full }: { at: string; full?: boolean }) {
  const when = validDate(at);
  const stamp = when ? formatDateTime(at) : "";
  const short = when ? formatShortTime(at) : "";
  if (!stamp) return <small className="task-event-time-missing">时间未检测</small>;
  return <button type="button" className="task-event-time" aria-label={`发生于 ${stamp}`} data-tip={stamp} data-tip-on-click>
    <time dateTime={at}>{full ? stamp : short}</time>
  </button>;
}

function EventRow({ row, roster, names, onOpenAttempts, initChild }: {
  row: ActivityRow;
  roster: Map<string, Member>;
  names: ReturnType<typeof recipientNames>;
  onOpenAttempts?: () => void;
  initChild?: boolean;
}) {
  const work = useContext(MemberWork);
  const [expanded, setExpanded] = useState(false);
  const description = useId();
  const { actor, kind, run, body, at } = row;
  const weight = eventWeight(row);
  const member = actor ? roster.get(actor) : undefined;
  const openRun = run && member && work ? () => work.onRun(member, run, "timeline") : undefined;
  const failed = execution[kind] === "执行失败" || kind === "not_started";
  const report = ["delivered", "handback", "delivery"].includes(kind) || kind.startsWith("outcome_");
  const toggle = report || (!!body && (body.length > 42 || body.includes("\n")));
  const full = report && expanded;

  function person(id: string, showActor = false) {
    if (!isMember(id)) return id === "user" ? "你" : "系统";
    const person = roster.get(id);
    if (!person) return "成员不可见";
    const name = names.get(id)?.recipient;
    return <MemberProfileTrigger member={person} label={`查看成员 ${name}`}>
      {showActor && <span className="task-event-mark"><Avatar id={id} size={20} /></span>}
      <MemberName id={id}>{name}</MemberName>
    </MemberProfileTrigger>;
  }

  if (kind === "unknown") {
    return <li data-kind={kind} data-weight="key" data-card="review">
      {!member && <div className="task-event-mark">
        {actor ? <Avatar id={actor} size={20} kind={actorKind(actor)} /> : <Icon name="tasks" size={16} />}
      </div>}
      <div className="task-event-main">
        <div className="task-timeline-card" data-card-tone="warning">
          <div className="task-timeline-card-head">
            <div className="task-timeline-card-identity" id={description}>
              {actor ? person(actor, true) : <strong className="task-timeline-card-title">执行结果待核对</strong>}
              <span className="ui-badge" data-tone="warning">待核对</span>
            </div>
            <TimeButton at={at} />
          </div>
          <p className="task-timeline-card-body">{body || "执行结果尚未确认，请核对本轮执行记录。"}</p>
          {(openRun || onOpenAttempts) && <div className="task-timeline-card-actions">
            {openRun && <button type="button" className="button-link task-event-action" aria-describedby={description} onClick={openRun}>
              核对本次执行
            </button>}
            {onOpenAttempts && <button type="button" className="button-link task-event-action" aria-describedby={description} onClick={onOpenAttempts}>
              查看执行记录
            </button>}
          </div>}
        </div>
      </div>
    </li>;
  }

  const showAvatar = weight === "key";
  const showActions = (!!body && toggle) || (failed && !!openRun);

  return <li data-kind={kind} data-weight={weight} data-failed={failed} data-init-child={initChild || undefined}>
    {showAvatar ? (!member && <div className="task-event-mark">
      {actor ? <Avatar id={actor} size={20} kind={actorKind(actor)} /> : <Icon name="tasks" size={16} />}
    </div>) : <div className="task-event-mark task-event-mark-process" aria-hidden="true">
      <span className="task-event-dot" />
    </div>}
    <div className="task-event-main">
      <div className="task-event-line">
        <div id={description}>{row.previous && actor ? <span className="owner-transfer">
            负责人交接 {person(row.previous)} <span aria-hidden="true">→</span><span className="sr-only">交给</span> {person(actor, showAvatar)}
          </span> : <>{actor && person(actor, showAvatar)}
            <span>{actions[kind]}</span>
          </>}
          {row.target && person(row.target)}
        </div>
        <TimeButton at={at} full={full} />
      </div>
      {body && <div className="task-event-body">
        {toggle && !expanded ? <p className="task-event-preview" data-expanded="false">{body}</p>
          : <p className="task-event-full" data-expanded={toggle ? "true" : undefined}>{body}</p>}
      </div>}
      {showActions && <div className="task-event-actions">
        {body && toggle && <button type="button" className="button-link task-event-action" aria-expanded={expanded}
          aria-describedby={description} onClick={() => setExpanded(!expanded)}>
          {expanded ? "收起" : report ? "查看报告" : "展开全文"}
        </button>}
        {full && openRun && <button type="button" className="button-link task-event-action" onClick={openRun}
          aria-description="切换到这次执行的运行日志">查看本次执行<Icon name="runs" size={13} /></button>}
        {failed && openRun && <button type="button" className="button-link task-event-action"
          aria-describedby={description} onClick={openRun}>查看失败详情</button>}
      </div>}
    </div>
  </li>;
}

function InitGroupRow({ entry, expanded, onToggle }: {
  entry: Extract<TimelineEntry, { kind: "init_group" }>;
  expanded: boolean;
  onToggle: () => void;
}) {
  const description = useId();
  const count = entry.items.length;
  const summary = entry.delegatedTargets.size > 0
    ? `系统已完成初始化并委派 ${entry.delegatedTargets.size} 位成员`
    : "已完成初始化并启动执行";
  return <li data-kind="init_group" data-weight="process">
    <div className="task-event-mark task-event-mark-process" aria-hidden="true">
      <span className="task-event-dot-group" />
    </div>
    <div className="task-event-main">
      <div className="task-event-line">
        <div id={description}><span>{summary}</span></div>
        <TimeButton at={entry.at} />
      </div>
      <div className="task-event-actions">
        <button type="button" className="button-link task-event-action" aria-expanded={expanded}
          aria-describedby={description} onClick={onToggle}>
          {expanded ? `收起 ${count} 条` : `展开 ${count} 条`}
        </button>
      </div>
    </div>
  </li>;
}

export function TaskTimeline({ activity, context, attemptWarning, onOpenAttempts, toolsOpen }: Props) {
  const [filter, setFilter] = useState<TimelineFilter>("all");
  const [order, setOrder] = useState<TimelineOrder>("desc");
  const [visibleCount, setVisibleCount] = useState(PAGE_SIZE);
  const [expandedGroups, setExpandedGroups] = useState<ReadonlySet<string>>(() => new Set());
  const container = useRef<HTMLDivElement>(null);
  const anchor = useRef<{ row: Element; y: number; panel: Element } | null>(null);

  useLayoutEffect(() => {
    const saved = anchor.current;
    anchor.current = null;
    if (saved?.row.isConnected) saved.panel.scrollTop += saved.row.getBoundingClientRect().top - saved.y;
  }, [visibleCount]);

  const hasUnknownRow = activity.rows.some(row => row.kind === "unknown");
  const showStandaloneNotice = !!attemptWarning && !toolsOpen && !(attemptWarning === "有执行待核对" && hasUnknownRow);
  const entries = useMemo(() => buildTimelineEntries(activity.rows, filter, order), [activity.rows, filter, order]);

  if (!activity.rows.length && !showStandaloneNotice) return null;

  const roster = new Map(context.members.map(member => [member.id, member]));
  const names = recipientNames(context.members);
  const hasMore = entries.length > visibleCount;
  const visibleEntries = order === "desc"
    ? entries.slice(0, visibleCount)
    : entries.slice(Math.max(0, entries.length - visibleCount));
  const groups = groupEntriesByDate(visibleEntries);
  const notice = showStandaloneNotice && attemptWarning ? noticeSpec(attemptWarning) : undefined;

  function loadMore(preserveScroll: boolean) {
    if (preserveScroll) {
      const panel = container.current?.closest(".task-body");
      const row = container.current?.querySelector(".task-timeline-list > li");
      if (panel && row) anchor.current = { row, panel, y: row.getBoundingClientRect().top };
    }
    setVisibleCount(count => count + PAGE_SIZE);
  }

  function toggleGroup(id: string) {
    setExpandedGroups(current => {
      const next = new Set(current);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }

  return <div ref={container} className="task-timeline" role="region" aria-label="任务活动">
    {activity.rows.length > 0 && <div className="task-timeline-header">
      <h4 className="task-activity-heading">活动 <span>{activity.rows.length}</span></h4>
      <div className="task-timeline-controls">
        <div className="task-timeline-filter" role="group" aria-label="活动筛选">
          <button type="button" aria-pressed={filter === "all"} onClick={() => setFilter("all")}>全部</button>
          <button type="button" aria-label="仅看关键节点" aria-pressed={filter === "key"} onClick={() => setFilter("key")}>关键</button>
        </div>
        <button type="button" className="task-timeline-sort"
          aria-label={order === "desc" ? "当前最新优先，点击切换为最早优先" : "当前最早优先，点击切换为最新优先"}
          onClick={() => setOrder(current => current === "desc" ? "asc" : "desc")}>
          {order === "desc" ? "最新优先" : "最早优先"}
        </button>
      </div>
    </div>}
    {notice && attemptWarning && <div className="task-timeline-card task-timeline-notice" data-card-tone={notice.tone}>
      <div className="task-timeline-card-head">
        <div className="task-timeline-card-identity">
          <strong className="task-timeline-card-title">{attemptWarning}</strong>
          <span className="ui-badge" data-tone={notice.tone}>{notice.badge}</span>
        </div>
      </div>
      <p className="task-timeline-card-body">{notice.body}</p>
      {onOpenAttempts && <div className="task-timeline-card-actions">
        <button type="button" className="button-link task-event-action"
          aria-label={`${attemptWarning} · 查看执行记录`} onClick={onOpenAttempts}>
          查看执行记录
        </button>
      </div>}
    </div>}
    {order === "asc" && hasMore && <button type="button" className="button-link task-timeline-more"
      onClick={() => loadMore(true)}>查看更早的活动</button>}
    {activity.rows.length > 0 && !groups.length && <p className="task-timeline-empty muted">暂无关键节点，可切换查看全部活动</p>}
    {groups.map(group => <div key={group.dateKey} className="task-timeline-day">
      <div className="task-timeline-date" role="heading" aria-level={5}>
        <span>{group.label}</span>
      </div>
      <ol className="task-timeline-list">
        {group.entries.map(entry => {
          if (entry.kind === "event") {
            return <EventRow key={entry.id} row={entry.item.row} roster={roster} names={names} onOpenAttempts={onOpenAttempts} />;
          }
          const open = expandedGroups.has(entry.id);
          const children = open ? (order === "desc" ? [...entry.items].reverse() : entry.items) : [];
          return <Fragment key={entry.id}>
            <InitGroupRow entry={entry} expanded={open} onToggle={() => toggleGroup(entry.id)} />
            {children.map(child => <EventRow key={child.key} row={child.row} roster={roster} names={names}
              onOpenAttempts={onOpenAttempts} initChild />)}
          </Fragment>;
        })}
      </ol>
    </div>)}
    {order === "desc" && hasMore && <button type="button" className="button-link task-timeline-more"
      onClick={() => loadMore(false)}>查看更早的活动</button>}
  </div>;
}
