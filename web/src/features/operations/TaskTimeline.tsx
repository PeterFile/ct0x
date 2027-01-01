import { t } from "../../i18n/tasks";
import { getLocale, useLocale } from "../../i18n";
import { useContext, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { Avatar, MemberName } from "../../Avatar";
import { Icon, type IconName } from "../../Icon";
import type { Member, TaskDetails, TaskEvent } from "../../api/types";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { formatDateTime, formatShortTime } from "../../ui/format";
import { recipientNames } from "../chat/mentions";
import { MemberProfileTrigger } from "../members/MemberAvatar";
import { MemberWork } from "../members/MemberWork";
import type { PanelContext } from "./shared";
import { StatusMark } from "./StatusMark";
import "./task-timeline.css";

export { TaskParticipants } from "./TaskParticipants";

export type TimelineTone = "neutral" | "brand" | "warning" | "danger" | "success";

export type TimelineTriggerEntry = {
  kind: "trigger";
  id: string;
  at: string;
  sourceKind: string;
  icon: IconName;
  actor?: string;
  target?: string;
  previous?: string;
  actionLabel: string;
  subject?: string;
  body?: string;
  tone?: TimelineTone;
};

export type TimelineCardEntry = {
  kind: "card";
  id: string;
  at: string;
  sourceKind: string;
  actor?: string;
  tone: TimelineTone;
  badge: string;
  title?: string;
  body: string;
  replyQuote?: { actor?: string; text: string };
  run?: string;
  reconcilable?: boolean;
  failed?: boolean;
  report?: boolean;
};

export type TimelineEntry = TimelineTriggerEntry | TimelineCardEntry;

export type TimelineDateGroup = {
  dateKey: string;
  label: string;
  entries: TimelineEntry[];
};

const KNOWN_EVENT_KINDS = new Set([
  "created", "assigned", "started", "retry",
  "handover_request", "handover_response",
  "delegated", "input", "question", "answer",
  "failed", "failed_reconciled", "aborted", "aborted_after_crash",
  "truncated", "unknown", "not_started", "cancel_requested",
  "progress", "blocked", "delivered", "handback",
  "outcome_completed", "outcome_partial", "outcome_blocked",
  "outcome_awaiting_review", "delivery", "completed", "stopped",
  "task_reopened", "pause_requested", "resumed",
]);

const execution: Record<string, string> = {
  started: "执行中", failed: "执行失败", aborted: "已终止", aborted_after_crash: "已中断", failed_reconciled: "执行失败",
  truncated: "输出截断", unknown: "待核对", not_started: "未启动", cancel_requested: "取消中", succeeded: "执行结束",
  delivered: "已回报", handback: "已回交", delivery: "已交付", blocked: "受阻",
};

const REPORT_BADGES: Record<string, Parameters<typeof t>[0]> = {
  delivered: "已回报",
  handback: "已回交",
  outcome_partial: "阶段报告",
  outcome_awaiting_review: "待审阅",
};

const CARD_SOURCE_KINDS = new Set([
  "failed", "failed_reconciled", "not_started", "aborted", "aborted_after_crash", "truncated",
  "unknown", "blocked", "outcome_blocked", "question",
  "delivery", "outcome_completed", "delivered", "handback", "outcome_partial", "outcome_awaiting_review",
  "answer", "handover_response", "input", "task_reopened", "stopped",
]);

const PAGE_SIZE = 30;
const QUOTE_MAX_CHARS = 120;

function isMember(id?: string): id is string {
  return !!id && id !== "user" && id !== "platform";
}

function isReportOrDeliveryKind(kind: string) {
  return kind === "delivery" || kind === "delivered" || kind === "handback" || kind.startsWith("outcome_");
}

function firstLineSummary(text?: string): string | undefined {
  if (!text) return undefined;
  for (const line of text.split(/\r?\n/)) {
    const trimmed = line.trim();
    if (trimmed) return trimmed;
  }
  return undefined;
}

function truncateQuote(text?: string, max = QUOTE_MAX_CHARS): string | undefined {
  const trimmed = text?.trim();
  if (!trimmed) return undefined;
  const singleLine = trimmed.replace(/\s+/g, " ");
  const chars = Array.from(singleLine);
  if (chars.length <= max) return singleLine;
  return chars.slice(0, max).join("") + "…";
}

export type ActivityRow = TaskEvent & { previous?: string };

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

export function formatDateDivider(iso?: string, now = new Date()): string {
  const date = validDate(iso);
  if (!date) return t("时间未检测");
  const monthDay = `${pad2(date.getMonth() + 1)}/${pad2(date.getDate())}`;
  if (date.getFullYear() === now.getFullYear()) return monthDay;
  return getLocale() === "en-US" ? `${monthDay}/${date.getFullYear()}` : `${date.getFullYear()}/${monthDay}`;
}

export function buildTimelineEntries(rows: ActivityRow[]): TimelineEntry[] {
  const reportedRuns = new Set<string>();
  for (const row of rows) {
    if (isReportOrDeliveryKind(row.kind) && row.run) reportedRuns.add(row.run);
  }

  function isSkippedSucceeded(index: number) {
    const row = rows[index];
    if (row.kind !== "succeeded") return false;
    const trimmed = row.body?.trim();
    if (!trimmed) return true;
    if (row.run && reportedRuns.has(row.run)) return true;
    const prev = rows[index - 1];
    if (prev && isReportOrDeliveryKind(prev.kind) && prev.actor === row.actor && prev.body?.trim() === trimmed) return true;
    const next = rows[index + 1];
    if (next && isReportOrDeliveryKind(next.kind) && next.actor === row.actor && next.body?.trim() === trimmed) return true;
    return false;
  }

  function isCardProducingRow(row: ActivityRow, index: number) {
    if (row.kind === "succeeded") return !isSkippedSucceeded(index);
    return CARD_SOURCE_KINDS.has(row.kind);
  }

  const entries: TimelineEntry[] = [];
  const consumed = new Set<number>();
  const activeStartedByActor = new Set<string>();
  let hasDeliverySinceReopen = false;
  let lastQuestion: { actor?: string; text: string } | undefined;
  let lastHandoverRequest: { actor?: string; text: string } | undefined;

  function clearActor(actor?: string) {
    if (actor) activeStartedByActor.delete(actor);
  }

  for (let i = 0; i < rows.length; i++) {
    if (consumed.has(i)) continue;
    const row = rows[i];
    const id = [row.at, row.kind, row.actor ?? "", row.target ?? "", row.run ?? "", row.message ?? "", i].join("/");
    const body = row.body?.trim() ?? "";

    switch (row.kind) {
      case "created":
        continue;
      case "assigned":
        if (!row.previous) continue;
        entries.push({
          kind: "trigger",
          id,
          at: row.at,
          sourceKind: "assigned",
          icon: "reconcile",
          tone: "brand",
          previous: row.previous,
          actor: row.actor,
          actionLabel: t("负责人交接"),
        });
        break;
      case "delegated": {
        let matchedIndex = -1;
        if (row.target) {
          for (let j = i + 1; j < rows.length; j++) {
            if (consumed.has(j)) continue;
            const candidate = rows[j];
            if (candidate.actor !== row.target) continue;
            if (candidate.kind === "started") {
              matchedIndex = j;
              break;
            }
            if (isCardProducingRow(candidate, j)) break;
          }
        }
        if (matchedIndex >= 0) {
          consumed.add(matchedIndex);
          if (row.target) activeStartedByActor.add(row.target);
        }
        entries.push({
          kind: "trigger",
          id,
          at: row.at,
          sourceKind: "delegated",
          icon: "send",
          actor: row.actor,
          target: row.target,
          actionLabel: matchedIndex >= 0 ? t("委派并启动") : t("委派"),
          subject: firstLineSummary(row.body),
        });
        break;
      }
      case "started":
        if (row.actor && activeStartedByActor.has(row.actor)) continue;
        if (row.actor) activeStartedByActor.add(row.actor);
        entries.push({
          kind: "trigger",
          id,
          at: row.at,
          sourceKind: "started",
          icon: "resume",
          actor: row.actor,
          actionLabel: t("开始执行"),
        });
        break;
      case "retry":
        if (row.actor) activeStartedByActor.add(row.actor);
        entries.push({
          kind: "trigger",
          id,
          at: row.at,
          sourceKind: "retry",
          icon: "resume",
          actor: row.actor,
          actionLabel: t("重新开始执行"),
        });
        break;
      case "progress":
        entries.push({
          kind: "trigger",
          id,
          at: row.at,
          sourceKind: "progress",
          icon: "runs",
          actor: row.actor,
          actionLabel: t("更新了进度"),
          subject: firstLineSummary(row.body),
        });
        break;
      case "pause_requested":
        entries.push({
          kind: "trigger",
          id,
          at: row.at,
          sourceKind: "pause_requested",
          icon: "pause",
          actor: row.actor,
          actionLabel: t("请求暂停"),
        });
        break;
      case "resumed":
        entries.push({
          kind: "trigger",
          id,
          at: row.at,
          sourceKind: "resumed",
          icon: "resume",
          actor: row.actor,
          actionLabel: t("恢复了任务"),
        });
        break;
      case "cancel_requested":
        entries.push({
          kind: "trigger",
          id,
          at: row.at,
          sourceKind: "cancel_requested",
          icon: "stop",
          actor: row.actor,
          actionLabel: t("收到取消请求"),
          subject: firstLineSummary(row.body),
          tone: "warning",
        });
        break;
      case "handover_request": {
        const quoteText = truncateQuote(row.body);
        if (quoteText) lastHandoverRequest = { actor: row.actor, text: quoteText };
        entries.push({
          kind: "trigger",
          id,
          at: row.at,
          sourceKind: "handover_request",
          icon: "reconcile",
          actor: row.actor,
          actionLabel: t("发起了交接请求"),
          subject: firstLineSummary(row.body),
          tone: "warning",
        });
        break;
      }
      case "completed":
        if (hasDeliverySinceReopen) {
          entries.push({
            kind: "trigger",
            id,
            at: row.at,
            sourceKind: "completed",
            icon: "check",
            actor: row.actor,
            actionLabel: t("任务已完成"),
            tone: "success",
          });
        } else {
          entries.push({
            kind: "card",
            id,
            at: row.at,
            sourceKind: "completed",
            actor: row.actor,
            tone: "success",
            badge: t("已完成"),
            title: t("任务已完成"),
            body: body || t("本轮任务已全部完成。"),
          });
        }
        break;
      case "failed":
      case "failed_reconciled":
        clearActor(row.actor);
        entries.push({
          kind: "card",
          id,
          at: row.at,
          sourceKind: row.kind,
          actor: row.actor,
          tone: "danger",
          badge: t("执行失败"),
          body: body || (row.kind === "failed_reconciled" ? t("已确认本轮执行失败。") : t("本轮执行失败。")),
          run: row.run,
          failed: true,
        });
        break;
      case "not_started":
        clearActor(row.actor);
        entries.push({
          kind: "card",
          id,
          at: row.at,
          sourceKind: "not_started",
          actor: row.actor,
          tone: "danger",
          badge: t("未能启动"),
          body: body || t("本轮未能启动执行。"),
          run: row.run,
          failed: true,
        });
        break;
      case "aborted":
      case "aborted_after_crash":
        clearActor(row.actor);
        entries.push({
          kind: "card",
          id,
          at: row.at,
          sourceKind: row.kind,
          actor: row.actor,
          tone: "danger",
          badge: t("执行中断"),
          body: body || t("本轮执行已中断。"),
          run: row.run,
        });
        break;
      case "truncated":
        clearActor(row.actor);
        entries.push({
          kind: "card",
          id,
          at: row.at,
          sourceKind: "truncated",
          actor: row.actor,
          tone: "danger",
          badge: t("输出截断"),
          body: body || t("本轮输出被截断。"),
          run: row.run,
        });
        break;
      case "unknown":
        clearActor(row.actor);
        entries.push({
          kind: "card",
          id,
          at: row.at,
          sourceKind: "unknown",
          actor: row.actor,
          tone: "warning",
          badge: t("待核对"),
          body: body || t("本轮未返回终态回执，待人工核对。"),
          run: row.run,
          reconcilable: true,
        });
        break;
      case "blocked":
      case "outcome_blocked":
        clearActor(row.actor);
        entries.push({
          kind: "card",
          id,
          at: row.at,
          sourceKind: row.kind,
          actor: row.actor,
          tone: "warning",
          badge: t("已受阻"),
          body: body || t("执行受阻，需要介入处理。"),
          run: row.run,
          report: row.kind === "outcome_blocked",
        });
        break;
      case "question": {
        clearActor(row.actor);
        const quoteText = truncateQuote(row.body);
        if (quoteText) lastQuestion = { actor: row.actor, text: quoteText };
        entries.push({
          kind: "card",
          id,
          at: row.at,
          sourceKind: "question",
          actor: row.actor,
          tone: "warning",
          badge: t("待确认"),
          body: body || t("提出了待确认问题。"),
          run: row.run,
        });
        break;
      }
      case "delivery":
      case "outcome_completed":
        clearActor(row.actor);
        hasDeliverySinceReopen = true;
        entries.push({
          kind: "card",
          id,
          at: row.at,
          sourceKind: row.kind,
          actor: row.actor,
          tone: "success",
          badge: row.kind === "delivery" ? t("最终产出") : t("完成报告"),
          body: body || t("已交回本轮结果。"),
          run: row.run,
          report: true,
        });
        break;
      case "delivered":
      case "handback":
      case "outcome_partial":
      case "outcome_awaiting_review":
        clearActor(row.actor);
        entries.push({
          kind: "card",
          id,
          at: row.at,
          sourceKind: row.kind,
          actor: row.actor,
          tone: "neutral",
          badge: t(REPORT_BADGES[row.kind]),
          body: body || t("已交回阶段产出。"),
          run: row.run,
          report: true,
        });
        break;
      case "succeeded": {
        if (isSkippedSucceeded(i)) continue;
        const prevEntry = entries.at(-1);
        if (prevEntry?.kind === "card" && prevEntry.report && prevEntry.actor === row.actor && prevEntry.body.trim() === body) {
          continue;
        }
        clearActor(row.actor);
        entries.push({
          kind: "card",
          id,
          at: row.at,
          sourceKind: "succeeded",
          actor: row.actor,
          tone: "neutral",
          badge: t("阶段产出"),
          body,
          run: row.run,
          report: false,
        });
        break;
      }
      case "answer": {
        clearActor(row.actor);
        const replyQuote = lastQuestion;
        lastQuestion = undefined;
        entries.push({
          kind: "card",
          id,
          at: row.at,
          sourceKind: "answer",
          actor: row.actor,
          tone: "brand",
          badge: row.actor === "user" ? t("你的答复") : t("已答复"),
          body: body || t("已回复确认。"),
          replyQuote,
        });
        break;
      }
      case "handover_response": {
        clearActor(row.actor);
        const replyQuote = lastHandoverRequest;
        lastHandoverRequest = undefined;
        entries.push({
          kind: "card",
          id,
          at: row.at,
          sourceKind: "handover_response",
          actor: row.actor,
          tone: "brand",
          badge: t("交接决定"),
          body: body || t("已回应交接请求。"),
          replyQuote,
        });
        break;
      }
      case "input":
        clearActor(row.actor);
        entries.push({
          kind: "card",
          id,
          at: row.at,
          sourceKind: "input",
          actor: row.actor,
          tone: "brand",
          badge: t("补充要求"),
          body: body || t("补充了任务要求。"),
        });
        break;
      case "task_reopened":
        hasDeliverySinceReopen = false;
        activeStartedByActor.clear();
        entries.push({
          kind: "card",
          id,
          at: row.at,
          sourceKind: "task_reopened",
          actor: row.actor,
          tone: "brand",
          badge: t("继续工作"),
          body: body || t("要求继续推进任务。"),
        });
        break;
      case "stopped":
        clearActor(row.actor);
        entries.push({
          kind: "card",
          id,
          at: row.at,
          sourceKind: "stopped",
          actor: row.actor,
          tone: "danger",
          badge: t("已停止"),
          title: !row.actor ? t("任务已停止") : undefined,
          body: body || t("任务已手动停止。"),
        });
        break;
    }
  }

  return entries;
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
    if (KNOWN_EVENT_KINDS.has(row.kind) || (row.kind === "succeeded" && !!row.body?.trim())) {
      rows.push(row);
    }
  }
  return { members, rows, ownerRun };
}

type Props = {
  task: TaskDetails;
  context: PanelContext;
  activity: ReturnType<typeof taskActivity>;
};

function TimeButton({ at }: { at: string }) {
  const when = validDate(at);
  const stamp = when ? formatDateTime(at) : "";
  const short = when ? formatShortTime(at) : "";
  if (!stamp) return <small className="task-event-time-missing">{t("时间未检测")}</small>;
  return <Button type="button" variant="link" className="task-event-time" aria-label={t("发生于 {0}", stamp)} data-tip={stamp} data-tip-on-click>
    <time dateTime={at}>{short}</time>
  </Button>;
}

function TriggerRow({ entry, roster, names }: {
  entry: TimelineTriggerEntry;
  roster: Map<string, Member>;
  names: ReturnType<typeof recipientNames>;
}) {
  function inlinePerson(id: string) {
    if (!isMember(id)) return <span className="task-trigger-actor">{id === "user" ? t("你") : t("系统")}</span>;
    const person = roster.get(id);
    if (!person) return <span className="task-trigger-actor">{t("成员不可见")}</span>;
    const name = names.get(id)?.recipient;
    return <MemberProfileTrigger member={person} label={t("查看成员 {0}", name)}>
      <MemberName id={id}>{name}</MemberName>
    </MemberProfileTrigger>;
  }

  return <li data-entry="trigger" data-kind={entry.sourceKind} data-tone={entry.tone}>
    <div className="task-trigger-mark" aria-hidden="true">
      <Icon name={entry.icon} size={13} />
    </div>
    <div className="task-trigger-main">
      <div className="task-trigger-line">
        <div className="task-trigger-copy">
          {entry.previous && entry.actor ? <span className="owner-transfer">
            {t("负责人交接")} {inlinePerson(entry.previous)} <span aria-hidden="true">→</span><span className="sr-only">{t("交给")}</span> {inlinePerson(entry.actor)}
          </span> : <>
            {entry.actor && inlinePerson(entry.actor)}
            <span className="task-trigger-action">{entry.actionLabel}</span>
            {entry.target && inlinePerson(entry.target)}
            {entry.subject && <span className="task-trigger-subject">{entry.subject}</span>}
          </>}
        </div>
        <TimeButton at={entry.at} />
      </div>
    </div>
  </li>;
}

function CardRow({ entry, roster, names, taskId }: {
  entry: TimelineCardEntry;
  taskId: string;
  roster: Map<string, Member>;
  names: ReturnType<typeof recipientNames>;
}) {
  const work = useContext(MemberWork);
  const [expanded, setExpanded] = useState(false);
  const description = useId();
  const { actor, run } = entry;
  const member = actor ? roster.get(actor) : undefined;
  const openRun = run && member && work ? () => work.onRun(member, run, "timeline", taskId) : undefined;
  const reconcileRun = run && member && work ? () => work.onRun(member, run, "reconcile", taskId) : undefined;
  const toggleable = !!entry.report || entry.body.length > 100 || entry.body.split("\n").length > 2;
  const showAbnormalRecord = !entry.reconcilable && !entry.failed && (
    entry.sourceKind === "aborted" || entry.sourceKind === "aborted_after_crash" || entry.sourceKind === "truncated"
  );
  const hasActions = toggleable
    || (!!entry.reconcilable && !!reconcileRun && !!openRun)
    || (!!entry.failed && !!openRun)
    || (showAbnormalRecord && !!openRun)
    || (!!entry.report && expanded && !!openRun);

  function actorText(id: string) {
    if (id === "user") return t("你");
    if (!isMember(id)) return t("系统");
    return names.get(id)?.recipient ?? t("成员不可见");
  }

  function cardIdentity() {
    if (isMember(actor)) {
      if (member) {
        const name = names.get(actor)?.recipient;
        return <MemberProfileTrigger member={member} label={t("查看成员 {0}", name)}>
          <Avatar id={actor} size={20} />
          <MemberName id={actor}>{name}</MemberName>
        </MemberProfileTrigger>;
      }
      return <span className="task-timeline-card-actor">
        <Avatar id={actor} size={20} kind="system" />
        <strong className="task-timeline-card-title">{t("成员不可见")}</strong>
      </span>;
    }
    if (actor === "user") {
      return <span className="task-timeline-card-actor">
        <Avatar id="user" size={20} kind="user" />
        <strong className="task-timeline-card-title">{t("你")}</strong>
      </span>;
    }
    const iconName: IconName = entry.sourceKind === "completed" ? "check"
      : entry.sourceKind === "stopped" ? "stop" : "tasks";
    return <span className="task-timeline-card-actor">
      <span className="task-timeline-card-icon" aria-hidden="true">
        <Icon name={iconName} size={15} />
      </span>
      <strong className="task-timeline-card-title">{entry.title ?? t("系统")}</strong>
    </span>;
  }

  return <li data-entry="card" data-kind={entry.sourceKind} data-failed={entry.failed || undefined}
    data-card={entry.reconcilable ? "review" : undefined}>
    <div className="task-timeline-card" data-card-tone={entry.tone}>
      <div className="task-timeline-card-head">
        <div className="task-timeline-card-identity" id={description}>
          {cardIdentity()}
          <Badge data-tone={entry.tone === "neutral" ? undefined : entry.tone}
            icon={entry.tone === "danger" && <StatusMark state={entry.sourceKind === "stopped" ? "stopped" : "failed"} />}>
            {entry.badge}
          </Badge>
        </div>
        <TimeButton at={entry.at} />
      </div>
      {entry.replyQuote && <blockquote className="task-timeline-quote">
        {entry.replyQuote.actor && <span className="task-timeline-quote-actor">{t("{0}：", actorText(entry.replyQuote.actor))}</span>}
        <span>{entry.replyQuote.text}</span>
      </blockquote>}
      <p className="task-timeline-card-body" data-clamped={toggleable ? String(!expanded) : undefined}>
        {entry.body}
      </p>
      {hasActions && <div className="task-timeline-card-actions">
        {toggleable && <Button type="button" variant="link" className="task-event-action" aria-expanded={expanded}
          aria-describedby={description} onClick={() => setExpanded(current => !current)}>
          {expanded ? t("收起") : entry.report ? t("查看报告") : t("展开全文")}
        </Button>}
        {entry.reconcilable && reconcileRun && openRun && <>
          <Button type="button" variant="link" className="task-event-action" aria-describedby={description} onClick={reconcileRun}>
            {t("核对")}
          </Button>
          <Button type="button" variant="link" className="task-event-action" aria-describedby={description} onClick={openRun}>
            {t("查看记录")}
          </Button>
        </>}
        {entry.failed && openRun && <Button type="button" variant="link" className="task-event-action"
          aria-describedby={description} onClick={openRun}>{t("查看失败详情")}</Button>}
        {showAbnormalRecord && openRun && <Button type="button" variant="link" className="task-event-action"
          aria-describedby={description} onClick={openRun}>{t("查看记录")}</Button>}
        {entry.report && expanded && openRun && <Button type="button" variant="link" className="task-event-action"
          aria-describedby={description} onClick={openRun}>{t("查看记录")}</Button>}
      </div>}
    </div>
  </li>;
}

export function TaskTimeline({ task, activity, context }: Props) {
  const [visibleCount, setVisibleCount] = useState(PAGE_SIZE);
  const container = useRef<HTMLDivElement>(null);
  const anchor = useRef<{ row: Element; y: number; panel: Element } | null>(null);

  useLayoutEffect(() => {
    const saved = anchor.current;
    anchor.current = null;
    if (saved?.row.isConnected) saved.panel.scrollTop += saved.row.getBoundingClientRect().top - saved.y;
  }, [visibleCount]);

  const locale = useLocale();
  const entries = useMemo(() => buildTimelineEntries(activity.rows), [activity.rows, locale]);

  if (!entries.length) return null;

  const roster = new Map(context.members.map(member => [member.id, member]));
  const names = recipientNames(context.members);
  const hasMore = entries.length > visibleCount;
  const visibleEntries = entries.slice(Math.max(0, entries.length - visibleCount));
  const groups = groupEntriesByDate(visibleEntries);

  function loadMore() {
    const panel = container.current?.closest(".task-body");
    const row = container.current?.querySelector(".task-timeline-list > li");
    if (panel && row) anchor.current = { row, panel, y: row.getBoundingClientRect().top };
    setVisibleCount(count => count + PAGE_SIZE);
  }

  return <div ref={container} className="task-timeline" role="region" aria-label={t("任务活动")}>
    <div className="task-timeline-header">
      <h4 className="task-activity-heading">{t("活动")} <span>{entries.length}</span></h4>
    </div>
    {hasMore && <Button type="button" variant="link" className="task-timeline-more" onClick={loadMore}>
      {t("查看更早的活动")}
    </Button>}
    {groups.map(group => <div key={group.dateKey} className="task-timeline-day">
      <div className="task-timeline-date" role="heading" aria-level={5}>
        <span>{group.label}</span>
      </div>
      <ol className="task-timeline-list">
        {group.entries.map(entry => entry.kind === "trigger"
          ? <TriggerRow key={entry.id} entry={entry} roster={roster} names={names} />
          : <CardRow key={entry.id} entry={entry} roster={roster} names={names} taskId={task.id} />)}
      </ol>
    </div>)}
  </div>;
}
