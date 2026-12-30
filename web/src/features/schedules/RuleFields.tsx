import { t } from "../../i18n/schedules";
import { byLocale, getLocale } from "../../i18n";
import { useEffect, useId, useMemo, useReducer, useRef, useState } from "react";
import { errorText, request } from "../../api/client";
import { schedulesPath, type Schedule, type SchedulePreview, type SchedulePreviewInput, type ScheduleRule } from "../../api/schedules";
import { Icon } from "../../Icon";
import { AlertBanner } from "../../ui/Alert";
import { Input } from "../../ui/Input";
import { NumberInput } from "../../ui/NumberInput";
import { Select } from "../../ui/Select";
import { formatDateTime, formatShortDateTime, formatShortTime } from "../../ui/format";

export const localZone = new Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
const weekdays = ["周日", "周一", "周二", "周三", "周四", "周五", "周六"] as const;
const shortDays = ["日", "一", "二", "三", "四", "五", "六"];
const frequencies = [
  { value: "once", label: "仅一次" }, { value: "interval", label: "固定间隔" },
  { value: "daily", label: "每天" }, { value: "weekly", label: "每周" }, { value: "monthly", label: "每月" },
] as const;

const fullMinuteFormatter = byLocale(locale => new Intl.DateTimeFormat(locale, {
  year: "numeric",
  month: "2-digit",
  day: "2-digit",
  hour: "2-digit",
  minute: "2-digit",
  hour12: false,
}));

export function formatPlanTime(iso?: string | null) {
  if (!iso) return "";
  const date = new Date(iso);
  if (!Number.isFinite(date.getTime())) return iso;
  const now = new Date();
  if (date.toDateString() === now.toDateString()) return formatShortTime(iso);
  if (date.getFullYear() === now.getFullYear()) return formatShortDateTime(iso);
  return fullMinuteFormatter().format(date);
}

export function ruleTimezone(rule: ScheduleRule) {
  return "timezone" in rule ? rule.timezone : localZone;
}

export function ruleSummary(rule: ScheduleRule) {
  switch (rule.kind) {
    case "once": return t("仅一次 {0}", formatPlanTime(rule.at));
    case "interval": return rule.interval_minutes === 1 ? t("每 1 分钟") : t("每 {0} 分钟", rule.interval_minutes);
    case "daily": return t("每天 {0}", rule.time);
    case "weekly": return t("每周{0} {1}", rule.weekdays.map(day => getLocale() === "zh-CN" ? shortDays[day] : t(weekdays[day])).join(t("、")), rule.time);
    case "monthly": return t("每月 {0} 日 {1}", rule.day, rule.time);
  }
}

export function LabelTip({ label, tip }: { label: string; tip: string }) {
  return <span className="schedule-label-tip" title={tip}>
    <span>{label}</span>
    <span className="schedule-tip-icon" aria-hidden="true">
      <Icon name="decisions" size={13} />
    </span>
  </span>;
}

export const initialRule = {
  kind: "daily" as ScheduleRule["kind"], at: "", interval: 60, time: "09:00", timezone: localZone, weekdays: [1], day: 1,
};

export type RuleDraft = typeof initialRule;

export function scheduleDraft({ rule }: Schedule): RuleDraft {
  switch (rule.kind) {
    case "interval": return { ...initialRule, kind: rule.kind, interval: Math.max(5, rule.interval_minutes) };
    case "once": {
      const date = new Date(rule.at);
      const at = new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 16);
      return { ...initialRule, kind: rule.kind, at };
    }
    default: return { ...initialRule, ...rule };
  }
}

export function buildRule(draft: RuleDraft, minimum: number, plan?: Schedule): ScheduleRule | string {
  const { kind, time, weekdays } = draft;
  if (kind === "once" || kind === "interval") {
    const original = kind === "once" && plan?.rule.kind === "once" && scheduleDraft(plan).at === draft.at ? plan.rule.at : draft.at;
    const date = original ? new Date(original) : undefined;
    if (date && (!Number.isFinite(date.getTime()) ||
      new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 16) !== draft.at.slice(0, 16))) {
      return t("该时间在本地时区不存在，请调整。");
    }
    if (date && date.getTime() <= Date.now()) return t("请选择未来的时间。");
    if (kind === "once") return date ? { kind, at: date.toISOString() } : t("请选择执行时间。");
    const minutes = draft.interval;
    if (!Number.isInteger(minutes) || minutes < minimum || minutes > 525600) return t("间隔请输入 {0} 到 525600 之间的整数。", minimum);
    const anchor = plan?.rule.kind === "interval" && minutes === plan.rule.interval_minutes ? plan.rule.at : undefined;
    return { kind, interval_minutes: minutes, at: date?.toISOString() ?? anchor };
  }
  const timezone = draft.timezone.trim();
  if (!time || !timezone) return t("请填写执行时间和时区。");
  if (kind === "daily") return { kind, time, timezone };
  if (kind === "weekly") return weekdays.length ? { kind, time, timezone, weekdays } : t("请选择每周执行的日期。");
  const day = draft.day;
  if (!Number.isInteger(day) || day < 1 || day > 31) return t("每月日期请输入 1 到 31 之间的整数。");
  return { kind, time, timezone, day };
}

function Preview({ rule, plan }: { rule: ScheduleRule; plan?: Schedule }) {
  const preview = useRef<HTMLDivElement>(null);
  const issue = useId();
  const [refresh, retry] = useReducer(n => n + 1, 0);
  const [times, setTimes] = useState<string[]>();
  const [updating, setUpdating] = useState(true);
  const [error, setError] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    setUpdating(true);
    setError("");
    const timer = window.setTimeout(async () => {
      try {
        const body: SchedulePreviewInput = plan ? { ...rule, schedule_id: plan.id, version: plan.version } : rule;
        const result = await request<SchedulePreview>(schedulesPath + "/preview", {
          method: "POST", body, signal: controller.signal,
        });
        if (!controller.signal.aborted) {
          if (result?.times?.length) {
            setTimes(result.times);
            setError("");
          } else setError(t("未找到下一次执行时间。"));
          setUpdating(false);
        }
      } catch (reason) {
        if (!controller.signal.aborted) {
          setError(errorText(reason));
          setUpdating(false);
        }
      }
    }, 250);
    return () => { window.clearTimeout(timer); controller.abort(); };
  }, [rule, plan, refresh]);
  return <div ref={preview} tabIndex={-1} role="group" aria-label={t("执行时间预览")} className="schedule-preview-box">
    {error ? <AlertBanner size="sm" variant="danger" title={<span id={issue}>{t("无法预览，{0}", error)}</span>}
      action={{ label: t("重新预览"), describedBy: issue, onClick: () => {
        preview.current?.focus({ preventScroll: true });
        setError("");
        retry();
      } }} /> : <div className="schedule-preview" role="status" data-updating={updating || undefined}>
        {times ? <>
          <span className="schedule-preview-head">
            <span>{t("预计执行时间")}</span>
            <span className="schedule-preview-zone">{localZone}</span>
          </span>
          <div>{times.map(at => <time key={at} dateTime={at} title={t("{0}（{1}）", formatDateTime(at), localZone)}>{formatPlanTime(at)}</time>)}</div>
        </> : t("正在预览执行时间…")}
      </div>}
  </div>;
}

export function RuleFields({ draft, change, rule, minimum, plan }: {
  draft: RuleDraft; change: (next: RuleDraft) => void; rule: ScheduleRule | string;
  minimum: number; plan?: Schedule;
}) {
  const { kind } = draft;
  const zones = useMemo(() => ["UTC", ...Intl.supportedValuesOf?.("timeZone") ?? []].map(zone =>
    <option key={zone} value={zone} />), []);
  const update = (fields: Partial<RuleDraft>) => change({ ...draft, ...fields });
  const dstTip = (kind === "monthly" ? t("当月没有该日期时跳过。") : "") + t("夏令时跳过不存在的时间，重复时间只执行较早的一次。");
  const localTip = t("本地时区 {0}", localZone) + (kind !== "interval" ? "" : plan
    ? t("，留空时沿用原执行节奏，修改间隔后重新计时。") : t("，留空则从创建起等待一个间隔。"));
  return <>
    <div className="schedule-fields">
      <label>{t("重复方式")}<Select options={frequencies.map(({ value, label }) => ({ value, label: t(label) }))} value={kind} onChange={event => {
        const next = frequencies.find(item => item.value === event.target.value);
        if (next) update({ kind: next.value });
      }} /></label>
      {kind === "interval" && <NumberInput size="sm" label={t("间隔分钟数")} min={minimum} max={525600} step={1} unit={t("分钟")}
        value={draft.interval} onValueChange={interval => update({ interval })} />}
      {kind === "interval" || kind === "once" ?
        <Input size="sm" type="datetime-local" className={kind === "interval" ? "schedule-full" : ""}
          label={<LabelTip label={kind === "once" ? t("执行时间") : plan ? t("下次执行时间") : t("首次执行时间")} tip={localTip} />}
          aria-description={localTip} value={draft.at}
          onValueChange={at => update({ at })} /> : <>
        <Input size="sm" label={t("执行时间")} type="time" value={draft.time} onValueChange={time => update({ time })} />
        <Input size="sm" label={<LabelTip label={t("时区")} tip={dstTip} />} aria-description={dstTip}
          value={draft.timezone} list="schedule-zones" autoComplete="off"
          className={kind === "monthly" ? "" : "schedule-full"} placeholder={t("例如 Asia/Shanghai")}
          onValueChange={timezone => update({ timezone })} />
        <datalist id="schedule-zones">{zones}</datalist>
        {kind === "monthly" && <NumberInput size="sm" label={t("每月几日")} min={1} max={31} step={1} unit={t("日")}
          value={draft.day} onValueChange={day => update({ day })} />}
      </>}
    </div>
    {kind === "weekly" && <fieldset className="schedule-week">
      <legend>{t("执行日")}</legend>
      {[1, 2, 3, 4, 5, 6, 0].map(day => <label key={day}>
        <input type="checkbox" checked={draft.weekdays.includes(day)} onChange={event => update({
          weekdays: event.target.checked ? [...draft.weekdays, day].sort() : draft.weekdays.filter(d => d !== day),
        })} />{t(weekdays[day])}
      </label>)}
    </fieldset>}
    {typeof rule === "string" ? <div className="schedule-preview-box"><p className="schedule-preview-message" role="status">{rule}</p></div> :
      <Preview rule={rule} plan={plan} />}
  </>;
}
