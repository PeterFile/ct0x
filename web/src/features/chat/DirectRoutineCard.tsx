import { useEffect, useReducer, useRef, useState } from "react";
import { ApiError, errorText, request } from "../../api/client";
import { directPath, validId } from "../../api/directChats";
import { useQuery } from "../../api/queries";
import { confirmedSchedule, confirmedScheduleEdit, type Schedule, type ScheduleInput, type ScheduleRule } from "../../api/schedules";
import type { DirectChat } from "../../api/types";
import { getLocale } from "../../i18n";
import { t } from "../../i18n/routines";
import { Icon } from "../../Icon";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { pushView } from "../../viewLink";
import { BotPortrait } from "../members/Bots";
import { localZone, ruleSummary } from "../schedules/RuleFields";
import { BotLink, useBotDirectory } from "./BotLink";
import "./direct-routine.css";

type Routine = ScheduleInput & {
  chat_id: string;
  message_id: string;
  source_id: string;
  review_id: string;
  state: "pending" | "created" | "updated" | "dismissed" | "expired";
  suggested?: boolean;
  timezone: string;
  next_at: string;
  expires_at: string;
  previous?: Schedule;
  saved?: Schedule;
  notice_id?: string;
};

type Action = "add" | "update" | "dismiss" | "refresh";

function validRule(rule: ScheduleRule) {
  if (!rule) return false;
  if (rule.kind === "once") return Number.isFinite(Date.parse(rule.at));
  if (rule.kind === "interval") return Number.isInteger(rule.interval_minutes) && rule.interval_minutes >= 5;
  if (!rule.timezone || !/^([01]\d|2[0-3]):[0-5]\d$/.test(rule.time)) return false;
  if (rule.kind === "weekly") return Array.isArray(rule.weekdays) && !!rule.weekdays.length &&
    rule.weekdays.every(day => Number.isInteger(day) && day >= 0 && day < 7);
  return rule.kind === "daily" || rule.kind === "monthly" && Number.isInteger(rule.day) && rule.day >= 1 && rule.day <= 31;
}

function matchesChat(input: ScheduleInput, chat: DirectChat) {
  const target = input.target;
  return target?.kind === "direct_chat" && target.bot_id === chat.bot_id && target.direct_chat_id === chat.id &&
    target.project_id === chat.project_id && typeof target.content === "string" && !!target.content.trim() &&
    typeof input.title === "string" && !!input.title.trim() && validRule(input.rule);
}

function verified(p: Routine, chat: DirectChat, message: string) {
  if (p?.chat_id !== chat.id || p.message_id !== message || !validId(p.review_id) || !validId(p.source_id) ||
      !matchesChat(p, chat) || !p.timezone || !Number.isFinite(Date.parse(p.next_at)) || !Number.isFinite(Date.parse(p.expires_at)) ||
      "timezone" in p.rule && p.rule.timezone !== p.timezone) return false;
  try {
    new Intl.DateTimeFormat(getLocale(), { timeZone: p.timezone });
  } catch {
    return false;
  }
  const { previous, saved } = p;
  if (previous && (!matchesChat(previous, chat) || !validId(previous.id) || !Number.isInteger(previous.version) ||
      previous.executor_bot_id !== chat.bot_id || !["active", "paused", "auto_paused"].includes(previous.state))) return false;
  if (p.state === "pending" || p.state === "expired" || p.state === "dismissed") return !saved && !p.notice_id;
  if (!saved || !validId(p.notice_id) || !matchesChat(saved, chat) || saved.executor_bot_id !== chat.bot_id ||
      (saved.state === "active" ? saved.next_at !== p.next_at : !!saved.next_at)) return false;
  return previous ? p.state === "updated" && confirmedScheduleEdit(previous, p, saved) :
    p.state === "created" && saved.version === 1 && saved.state === "active" && confirmedSchedule(p, saved);
}

function sameTask(p: Routine, next: Routine) {
  if (next.source_id !== p.source_id || next.previous?.id !== p.previous?.id || next.previous?.version !== p.previous?.version ||
      JSON.stringify(next.previous) !== JSON.stringify(p.previous) ||
      next.title !== p.title || next.timezone !== p.timezone || next.suggested !== p.suggested ||
      next.target.kind !== "direct_chat" || p.target.kind !== "direct_chat" || next.target.content !== p.target.content) return false;
  return true;
}

function sameProposal(p: Routine, next: Routine, action: Action) {
  if (!sameTask(p, next)) return false;
  const refresh = action === "refresh";
  const expected = refresh ? "pending" : action === "dismiss" ? "dismissed" : action === "add" ? "created" : "updated";
  if (next.state !== expected || refresh === (p.review_id === next.review_id)) return false;
  if (refresh && p.rule.kind === "interval") return next.rule.kind === "interval" && next.rule.interval_minutes === p.rule.interval_minutes;
  return (refresh || next.next_at === p.next_at) && JSON.stringify(p.rule) === JSON.stringify(next.rule);
}

function when(iso: string, timeZone: string) {
  return new Intl.DateTimeFormat(getLocale(), { timeZone, month: "short", day: "numeric", weekday: "short",
    year: "numeric", hour: "2-digit", minute: "2-digit", hourCycle: "h23" }).format(new Date(iso));
}

function summary(rule: ScheduleRule) {
  return rule.kind === "weekly" && rule.weekdays.join() === "1,2,3,4,5" ? t("周一至周五 {0}", rule.time) : ruleSummary(rule);
}

function openSchedule(chat: DirectChat, saved: Schedule) {
  pushView(new URLSearchParams({ page: "schedules", direct: chat.id, schedule: saved.id }));
  window.dispatchEvent(new PopStateEvent("popstate"));
}

export function RoutineNotice({ content, chat, message }: { content: string; chat?: DirectChat; message?: string }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const pending = useRef<AbortController | undefined>(undefined);
  useEffect(() => () => pending.current?.abort(), [chat?.id, message]);
  const parts = /^已(创建|更新)定时工作「(.+)」$/.exec(content);
  if (!parts) return <>{content}</>;

  async function open() {
    if (!chat || !message || busy) return;
    const controller = new AbortController();
    pending.current = controller;
    const origin = location.href;
    setError("");
    setBusy(true);
    try {
      const p = await request<Routine>(directPath(chat.id) + "/routines/" + encodeURIComponent(message), { signal: controller.signal });
      if (controller.signal.aborted || origin !== location.href) return;
      if (p?.notice_id !== message || !validId(p.message_id) || !p.saved || !verified(p, chat, p.message_id)) {
        setError(t("定时方案与当前私聊不符。"));
        return;
      }
      openSchedule(chat, p.saved);
    } catch (reason) {
      if (controller.signal.aborted) return;
      if (reason instanceof ApiError && [401, 403].includes(reason.status)) setError(t("你没有查看此计划的权限。"));
      else if (reason instanceof ApiError && reason.status === 404) setError(t("找不到原计划，请到「自动化」查看现有计划。"));
      else setError(t("暂时无法读取计划，请重试。"));
    } finally {
      if (!controller.signal.aborted) setBusy(false);
    }
  }

  return <span className="direct-routine-notice">
    {parts[1] === "创建" ? t("已创建定时工作") : t("已更新定时工作")}
    <Icon name="schedules" size={14} />
    {chat && message ? <Button variant="link" loading={busy} aria-label={t("查看计划「{0}」", parts[2])}
      onClick={() => void open()}>{parts[2]}</Button> : <span>{parts[2]}</span>}
    {error && <span role="alert">{error}</span>}
  </span>;
}

export function DirectRoutineCard({ chat, message, revision, refresh }: {
  chat: DirectChat; message: string; revision: number; refresh?: () => void;
}) {
  const path = directPath(chat.id) + "/routines/" + encodeURIComponent(message);
  const bot = useBotDirectory()?.byID.get(chat.bot_id);
  const [attempt, reload] = useReducer(n => n + 1, 0);
  const [busy, setBusy] = useState<Action>();
  const [failure, fail] = useState("");
  const [uncertain, check] = useState<{ plan: Routine; action: Action }>();
  const [receipt, save] = useState<Routine>();
  const card = useRef<HTMLElement>(null);
  const [tick, updateTime] = useReducer(n => n + 1, 0);
  const result = useQuery<Routine>(receipt ? "" : path, revision + attempt);
  const p = receipt ?? result.data;
  const unknown = uncertain && p && uncertain.plan.review_id === p.review_id && (p.state === "pending" || p.state === "expired");
  const mismatch = p && (!verified(p, chat, message) || uncertain && (unknown ?
    !sameTask(uncertain.plan, p) || p.next_at !== uncertain.plan.next_at || JSON.stringify(p.rule) !== JSON.stringify(uncertain.plan.rule) :
    !sameProposal(uncertain.plan, p, uncertain.action)));
  const issue = !receipt && result.error || (mismatch ? t("定时方案与当前私聊不符。") : "");
  const expires = p?.state === "pending" && !issue ? Date.parse(p.expires_at) : 0;

  useEffect(() => {
    if (expires <= Date.now()) return;
    const timer = window.setTimeout(updateTime, Math.min(expires - Date.now() + 1, 2147483647));
    return () => window.clearTimeout(timer);
  }, [expires, tick]);

  async function decide(plan: Routine, action: Action) {
    if (busy || issue || chat.read_only || unknown || result.revision !== revision + attempt) return;
    check(undefined);
    setBusy(action);
    fail("");
    try {
      const next = await request<Routine>(path, { method: "POST", body: { action, review_id: plan.review_id } });
      if (!verified(next, chat, message) || !sameProposal(plan, next, action)) {
        check({ plan, action });
        reload();
        return;
      }
      if (action === "refresh") reload();
      else save(next);
      refresh?.();
    } catch (error) {
      if (error instanceof ApiError && error.status >= 400 && error.status < 500) fail(errorText(error));
      else check({ plan, action });
      reload();
    } finally {
      setBusy(undefined);
      card.current?.focus({ preventScroll: true });
    }
  }

  if (issue) return <AlertBanner variant="danger" size="sm" title={issue} action={{ label: t("重新读取"), onClick: reload }} />;
  if (!p || p.target.kind !== "direct_chat") return <span role="status">{t("正在读取定时方案…")}</span>;
  const expired = p.state === "expired" || p.state === "pending" && expires <= Date.now();
  const open = p.state === "pending" || p.state === "expired";
  const saved = p.saved;
  const action = expired ? "refresh" : p.previous ? "update" : "add";
  const locked = !!busy || result.revision !== revision + attempt;
  const paused = p.previous && p.previous.state !== "active";
  const missed = expired && p.rule.kind === "once" && Date.parse(p.rule.at) <= Date.now();
  const status = p.state === "dismissed" ? t("已忽略") : expired ? t("已过期") : !open ? t("已确认") :
    p.suggested ? t("建议定时接手") : p.previous ? t("修改定时工作") : t("添加定时工作");
  const target = <><BotPortrait bot={{ id: chat.bot_id, avatar: chat.bot_avatar }} size={22} />{chat.bot_name}</>;

  return <section ref={card} className="direct-routine" aria-label={t("定时工作方案")} tabIndex={-1}>
    <div className="direct-routine-heading">
      <Icon name="schedules" size={16} />
      <strong>{p.title}</strong>
      <span role="status">{status}</span>
    </div>
    {saved && <div className="direct-routine-actions">
      <Button variant="link" onClick={() => openSchedule(chat, saved)}>{t("查看计划")}</Button>
    </div>}
    {open && <>
      <p>{p.target.content}</p>
      <dl>
        <dt>{t("发送至")}</dt>
        <dd>
          {bot?.name === chat.bot_name ? <BotLink botId={chat.bot_id} plain>{target}</BotLink> : target}
          {" · "}{chat.title}{chat.project_name && " · " + chat.project_name}
        </dd>
        {p.previous && <><dt>{t("当前")}</dt><dd>{summary(p.previous.rule)}{"timezone" in p.previous.rule && " · " + p.previous.rule.timezone}</dd></>}
        <dt>{p.previous ? t("改为") : t("执行规则")}</dt><dd>{summary(p.rule)}</dd>
        <dt>{t("目标时间")}</dt><dd><time dateTime={p.next_at}>{when(p.next_at, p.timezone)}</time><small>{p.timezone}</small></dd>
        <dt>{t("本地时间")}</dt><dd><time dateTime={p.next_at}>{when(p.next_at, localZone)}</time><small>{localZone}</small></dd>
      </dl>
      <small>{missed ? t("执行时刻已过，请重新指定将来的时间。") : expired ? t("预览已过期，重新预览后仍需确认。") : paused ? t("计划仍将暂停。上方为恢复后可执行的下一次时间。") :
        p.suggested ? t("已完成三次相同工作。添加后从上方时间开始。") : t("确认后按上方时间执行下一次任务。")}</small>
      {unknown ? <AlertBanner variant="warning" size="sm" title={t("提交结果待核对，请重新读取原方案。")}
        action={{ label: t("重新读取"), onClick: reload }} /> :
        <div className="direct-routine-actions">
          {!missed && <Button type="button" size="sm" shape="pill" disabled={locked} loading={busy === action}
            onClick={() => void decide(p, action)}>{expired ? t("重新预览") : p.previous ? t("确认修改") : t("添加")}</Button>}
          <Button type="button" size="sm" shape="pill" variant="ghost" disabled={locked} loading={busy === "dismiss"}
            onClick={() => void decide(p, "dismiss")}>{t("忽略")}</Button>
        </div>}
      {failure && <AlertBanner variant="danger" size="sm" title={failure} />}
    </>}
  </section>;
}
