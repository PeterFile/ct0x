import type { Write } from "./client";
import { validId } from "./directChats";

export const schedulesPath = "/api/v1/schedules";
export const failuresPath = "/api/v1/schedule-failures";
export const schedulePath = (id: string) => schedulesPath + "/" + encodeURIComponent(id);

type Calendar = { time: string; timezone: string };
export type ScheduleRule =
  | { kind: "once"; at: string }
  | { kind: "interval"; interval_minutes: number; at?: string }
  | Calendar & ({ kind: "daily" } | { kind: "weekly"; weekdays: number[] } | { kind: "monthly"; day: number });

export type ScheduleTarget = { bot_id: string } & (
  | { kind: "direct_chat"; direct_chat_id: string; project_id?: string; content: string }
  | { kind: "new_direct_chat"; project_id?: string; content: string }
  | { kind: "memory"; allow_duplicate_removal: true }
);

export type ScheduleInput = { title: string; rule: ScheduleRule; target: ScheduleTarget };
export type Schedule = ScheduleInput & {
  id: string;
  version: number;
  state: "active" | "paused" | "auto_paused" | "completed" | "disabled";
  next_at?: string;
  consecutive_failures: number;
  active_run_id?: string;
};

export type ScheduleRun = {
  id: string;
  schedule_id: string;
  version: number;
  trigger: "scheduled" | "manual";
  state: "running" | "unknown" | "succeeded" | "failed" | "skipped";
  scheduled_at: string;
  started_at: string;
  finished_at?: string;
  missed: number;
  reason?: string;
  direct_chat_id?: string;
  message_id?: string;
  turn_id?: string;
  removed_count: number;
};

export type ScheduleFailure = { run: ScheduleRun; schedule: Schedule; archived_at?: string };
export const scheduleActions = { pause: "暂停", resume: "恢复", disable: "停用" };
export const scheduleResults = { running: "执行中", unknown: "结果待核对", failed: "执行失败", succeeded: "已完成", skipped: "已跳过" };

function matchesRule(rule: ScheduleRule, saved: ScheduleRule) {
  if (rule.kind !== saved?.kind) return false;
  switch (rule.kind) {
    case "once": return saved.kind === "once" && Date.parse(saved.at) === Date.parse(rule.at);
    case "interval": return saved.kind === "interval" && rule.interval_minutes === saved.interval_minutes &&
      (!rule.at || !!saved.at && Date.parse(rule.at) === Date.parse(saved.at));
    default:
      if (!("time" in saved) || saved.time !== rule.time || saved.timezone !== rule.timezone) return false;
      if (rule.kind === "monthly") return saved.kind === "monthly" && saved.day === rule.day;
      if (rule.kind === "weekly") return saved.kind === "weekly" && saved.weekdays?.length === rule.weekdays.length &&
        rule.weekdays.every(day => saved.weekdays.includes(day));
      return true;
  }
}

export function confirmedSchedule(input: ScheduleInput, saved: Schedule) {
  if (!validId(saved?.id) || !Number.isSafeInteger(saved.version) || saved.title !== input.title ||
      !matchesRule(input.rule, saved.rule)) return false;
  const { target } = input;
  const result = saved.target;
  if (result?.bot_id !== target.bot_id || result.kind !== target.kind) return false;
  if (target.kind === "memory") return result.kind === "memory" && result.allow_duplicate_removal === true;
  if (result.kind === "memory" || result.content !== target.content) return false;
  return target.kind === "direct_chat" ? result.kind === "direct_chat" && result.direct_chat_id === target.direct_chat_id :
    target.project_id === result.project_id;
}

export function confirmedScheduleAction({ path, body, method }: Write, value: unknown) {
  if (method !== "POST") return true;
  if (path.startsWith(failuresPath + "/")) {
    const failure = value as ScheduleFailure;
    return validId(failure?.run?.id) && path === failuresPath + "/" + failure.run.id + "/archive" &&
      validId(failure.run.schedule_id) && failure.run.schedule_id === failure.schedule?.id &&
      !!failure.archived_at && Number.isFinite(Date.parse(failure.archived_at));
  }
  if (!path.startsWith(schedulesPath + "/")) return true;
  if (path.endsWith("/runs")) {
    const run = value as ScheduleRun;
    return validId(run?.id) && validId(run.schedule_id) && path === schedulePath(run.schedule_id) + "/runs" &&
      (run.trigger === "manual" || run.trigger === "scheduled") && Object.hasOwn(scheduleResults, run.state);
  }
  const saved = value as Schedule;
  const change = body as { action?: keyof typeof scheduleActions; version: number };
  return validId(saved?.id) && path === schedulePath(saved.id) + "/actions" && saved.version > change?.version &&
    !!change.action && saved.state === ({ pause: "paused", resume: "active", disable: "disabled" })[change.action];
}
