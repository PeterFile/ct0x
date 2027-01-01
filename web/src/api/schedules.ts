import { t } from "../i18n/remote";
import type { Write } from "./client";
import { validBranchSource, validId } from "./directChats";
import type { BranchSource, ID, Page, Timestamp } from "./types";

export const schedulesPath = "/api/v1/schedules";
export const failuresPath = "/api/v1/schedule-failures";
export const schedulePath = (id: string) => schedulesPath + "/" + encodeURIComponent(id);
export const botSchedulesPath = (id: string) => "/api/v1/bots/" + encodeURIComponent(id) + "/schedules";

type Calendar = { time: string; timezone: string };
export type ScheduleRule =
  | { kind: "once"; at: string }
  | { kind: "interval"; interval_minutes: number; at?: string }
  | Calendar & ({ kind: "daily" } | { kind: "weekly"; weekdays: number[] } | { kind: "monthly"; day: number });

export type SchedulePreviewInput = ScheduleRule & (
  | { schedule_id: ID; version: number }
  | { schedule_id?: never; version?: never }
);
export type SchedulePreview = { times: Timestamp[] };

export type ChannelScheduleTarget = { project_id: string; content: string } & (
  | { kind: "new_channel"; bot_id: string }
  | { channel_id: string; member_id: string; bot_id?: "" } & (
    | { kind: "channel" | "new_subarea" }
    | { kind: "subarea"; task_id: string; assignment_id: string }
  )
);

export type ScheduleTarget = ChannelScheduleTarget
  | { kind: "direct_chat"; bot_id: string; direct_chat_id: string; project_id?: string; content: string }
  | { kind: "new_direct_chat"; bot_id: string; project_id?: string; content: string }
  | { kind: "memory"; bot_id: string; allow_duplicate_removal: true }
  | { kind: "inspection"; bot_id: string; project_id: string; grant_id: string };

export type ScheduleChannelResult = {
  project_id: string;
  channel_id: string;
  member_id: string;
  message_id: string;
  delivery_id: string;
  task_id?: string;
  turn_id?: string;
  reply_message_id?: string;
};

export type ScheduleInput = { title: string; rule: ScheduleRule; target: ScheduleTarget };
export type ScheduleEdit = { version: number; title: string; rule: ScheduleRule; content?: string; allow_duplicate_removal?: true };
export type Schedule = ScheduleInput & {
  id: string;
  executor_bot_id?: string;
  version: number;
  state: "active" | "paused" | "auto_paused" | "completed" | "disabled";
  next_at?: string;
  consecutive_failures: number;
  active_run_id?: string;
  last_run_state?: ScheduleRun["state"];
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
  channel_result?: ScheduleChannelResult;
  direct_chat_id?: string;
  message_id?: string;
  turn_id?: string;
  removed_count: number;
  inspection_id?: string;
};

export type ScheduleRunPage = Page<ScheduleRun> & { active_run?: ScheduleRun };
export type ScheduleFailure = { run: ScheduleRun; schedule: Schedule; archived_at?: string };
export const scheduleActions = {
  get pause() { return t("暂停"); },
  get resume() { return t("恢复"); },
  get disable() { return t("停用"); },
};
export const scheduleResults = {
  get running() { return t("执行中"); },
  get unknown() { return t("结果待核对"); },
  get failed() { return t("执行失败"); },
  get succeeded() { return t("已完成"); },
  get skipped() { return t("已跳过"); },
};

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

export function confirmedSchedule(input: ScheduleInput & Pick<Schedule, "executor_bot_id">, saved: Schedule) {
  if (!validId(saved?.id) || !Number.isSafeInteger(saved.version) || saved.title !== input.title ||
      !matchesRule(input.rule, saved.rule)) return false;
  const { target } = input;
  const result = saved.target;
  if (result?.kind !== target.kind || (result.bot_id ?? "") !== (target.bot_id ?? "")) return false;
  const executor = input.executor_bot_id || target.bot_id;
  if (executor && (saved.executor_bot_id || result.bot_id) !== executor) return false;
  if (Object.keys(result).some(field => !Object.hasOwn(target, field) && field !== "bot_id" &&
      !(target.kind === "direct_chat" && field === "project_id"))) return false;
  if (target.kind === "inspection") return result.kind === "inspection" && validId(result.grant_id) &&
    result.grant_id === target.grant_id && result.project_id === target.project_id;
  if (result.kind === "inspection") return false;
  if (target.kind === "memory") return result.kind === "memory" && result.allow_duplicate_removal === true;
  if (result.kind === "memory" || result.content !== target.content) return false;
  if (target.kind === "direct_chat") return result.kind === "direct_chat" && result.direct_chat_id === target.direct_chat_id &&
    (!target.project_id || result.project_id === target.project_id);
  if (target.project_id !== result.project_id) return false;
  if (!("channel_id" in target)) return true;
  if (!("channel_id" in result) || target.channel_id !== result.channel_id || target.member_id !== result.member_id) return false;
  return target.kind !== "subarea" || result.kind === "subarea" && target.task_id === result.task_id &&
    validId(result.assignment_id) && result.assignment_id === target.assignment_id;
}

export function confirmedScheduleEdit(plan: Schedule, input: ScheduleInput, saved: Schedule) {
  if (!confirmedSchedule(input, saved) || saved.id !== plan.id || saved.version !== plan.version + 1) return false;
  const state = plan.state === "auto_paused" && input.rule.kind === "once" ? "paused" : plan.state;
  if (saved.state !== state || (saved.executor_bot_id ?? saved.target.bot_id) !== (plan.executor_bot_id ?? plan.target.bot_id)) return false;
  return plan.target.kind !== "direct_chat" || saved.target.kind === "direct_chat" && saved.target.project_id === plan.target.project_id;
}

export function scheduleSource(target: ScheduleTarget, run: ScheduleRun): BranchSource | undefined {
  const result = run.channel_result;
  if (target.kind === "memory" || target.kind === "inspection" || run.inspection_id !== undefined) return;
  if (target.kind === "direct_chat" || target.kind === "new_direct_chat") {
    if (result || target.kind === "direct_chat" && target.direct_chat_id !== run.direct_chat_id) return;
    const source = { direct_chat_id: run.direct_chat_id, message_id: run.message_id };
    if (validBranchSource(source)) return source;
    return;
  }
  if (!result || run.direct_chat_id || run.message_id || run.turn_id || result.project_id !== target.project_id ||
      !validId(result.member_id) || !validId(result.delivery_id) || result.turn_id !== undefined && !validId(result.turn_id)) return;
  if (target.kind !== "new_channel" && (result.channel_id !== target.channel_id || result.member_id !== target.member_id)) return;
  if (target.kind === "subarea" ? !validId(result.task_id) || result.task_id !== target.task_id :
    target.kind === "new_subarea" ? !validId(result.task_id) : result.task_id !== undefined) return;
  const source = { project_id: result.project_id, channel_id: result.channel_id, subarea_id: result.task_id, message_id: result.message_id };
  if (!validBranchSource(source)) return;
  if (result.reply_message_id === undefined) return source;
  const reply = { ...source, message_id: result.reply_message_id };
  if (validBranchSource(reply)) return reply;
}

export function matchesInspectionRun(target: ScheduleTarget, run: ScheduleRun) {
  if (target.kind !== "inspection") return run.inspection_id === undefined;
  return !run.direct_chat_id && !run.message_id && !run.turn_id && !("channel_result" in run) &&
    (run.inspection_id === undefined ? run.state !== "succeeded" : validId(run.inspection_id));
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
