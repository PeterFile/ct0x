import { useEffect, useId, useMemo, useReducer, useRef, useState } from "react";
import { errorText, request } from "../../api/client";
import { schedulesPath, type ScheduleRule } from "../../api/schedules";
import { AlertBanner } from "../../ui/Alert";
import { Input } from "../../ui/Input";
import { Select } from "../../ui/Select";
import { formatDateTime } from "../../ui/format";

const localZone = new Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
const weekdays = ["日", "一", "二", "三", "四", "五", "六"];
const frequencies = [
  { value: "once", label: "仅一次" }, { value: "interval", label: "固定间隔" },
  { value: "daily", label: "每天" }, { value: "weekly", label: "每周" }, { value: "monthly", label: "每月" },
] as const;

export function ruleSummary(rule: ScheduleRule) {
  switch (rule.kind) {
    case "once": return "仅一次 · " + formatDateTime(rule.at);
    case "interval": return "每 " + rule.interval_minutes + " 分钟";
    case "daily": return "每天 " + rule.time + " · " + rule.timezone;
    case "weekly": return "每周" + rule.weekdays.map(day => weekdays[day]).join("、") + " " + rule.time + " · " + rule.timezone;
    case "monthly": return "每月 " + rule.day + " 日 " + rule.time + " · " + rule.timezone;
  }
}

export const initialRule = {
  kind: "daily" as ScheduleRule["kind"], at: "", interval: "60", time: "09:00", timezone: localZone, weekdays: [1], day: "1",
};

type RuleDraft = typeof initialRule;

export function buildRule(draft: RuleDraft): ScheduleRule | string {
  const { kind, time, weekdays } = draft;
  if (kind === "once" || kind === "interval") {
    const date = draft.at ? new Date(draft.at) : undefined;
    if (date && (!Number.isFinite(date.getTime()) ||
      new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 16) !== draft.at.slice(0, 16))) {
      return "该时间在本地时区不存在，请调整。";
    }
    if (date && date.getTime() <= Date.now()) return "请选择未来的时间。";
    if (kind === "once") return date ? { kind, at: date.toISOString() } : "请选择执行时间。";
    const minutes = Number(draft.interval);
    if (!Number.isInteger(minutes) || minutes < 1 || minutes > 525600) return "间隔请输入 1 到 525600 之间的整数。";
    return { kind, interval_minutes: minutes, at: date?.toISOString() };
  }
  const timezone = draft.timezone.trim();
  if (!time || !timezone) return "请填写执行时间和时区。";
  if (kind === "daily") return { kind, time, timezone };
  if (kind === "weekly") return weekdays.length ? { kind, time, timezone, weekdays } : "请选择每周执行的日期。";
  const day = Number(draft.day);
  if (!Number.isInteger(day) || day < 1 || day > 31) return "每月日期请输入 1 到 31 之间的整数。";
  return { kind, time, timezone, day };
}

function Preview({ rule }: { rule: ScheduleRule }) {
  const preview = useRef<HTMLDivElement>(null);
  const issue = useId();
  const [refresh, retry] = useReducer(n => n + 1, 0);
  const [times, setTimes] = useState<string[]>();
  const [error, setError] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    const timer = window.setTimeout(async () => {
      try {
        const result = await request<{ times: string[] }>(schedulesPath + "/preview", {
          method: "POST", body: rule, signal: controller.signal,
        });
        if (!controller.signal.aborted) {
          if (result?.times?.length) setTimes(result.times);
          else setError("未找到下一次执行时间。");
        }
      } catch (reason) {
        if (!controller.signal.aborted) setError(errorText(reason));
      }
    }, 250);
    return () => { window.clearTimeout(timer); controller.abort(); };
  }, [rule, refresh]);
  return <div ref={preview} tabIndex={-1} role="group" aria-label="执行时间预览">
    {error ? <AlertBanner size="sm" variant="danger" title={<span id={issue}>无法预览，{error}</span>}
      action={{ label: "重新预览", describedBy: issue, onClick: () => {
        preview.current?.focus({ preventScroll: true });
        setError("");
        retry();
      } }} /> : <div className="schedule-preview" role="status">
        {times ? <>
          <span>预计执行时间 · 本地 {localZone}</span>
          <div>{times.map(at => <time key={at} dateTime={at}>{formatDateTime(at)}</time>)}</div>
        </> : "正在预览执行时间…"}
      </div>}
  </div>;
}

export function RuleFields({ draft, change, rule }: {
  draft: RuleDraft; change: (next: RuleDraft) => void; rule: ScheduleRule | string;
}) {
  const { kind } = draft;
  const zones = useMemo(() => ["UTC", ...Intl.supportedValuesOf?.("timeZone") ?? []].map(zone =>
    <option key={zone} value={zone} />), []);
  const update = (fields: Partial<RuleDraft>) => change({ ...draft, ...fields });
  return <>
    <div className="schedule-fields">
      <label>重复方式<Select options={frequencies} value={kind} onChange={event => {
        const next = frequencies.find(item => item.value === event.target.value);
        if (next) update({ kind: next.value });
      }} /></label>
      {kind === "interval" && <Input label="间隔分钟数" type="number" min={1} max={525600} value={draft.interval}
        onValueChange={interval => update({ interval })} />}
      {kind === "interval" || kind === "once" ?
        <Input type="datetime-local" className={kind === "interval" ? "schedule-full" : ""}
          label={kind === "once" ? "执行时间" : "首次执行时间（可选）"} value={draft.at}
          hint={"本地时区 " + localZone + (kind === "interval" ? "，留空则从创建起等待一个间隔。" : "")}
          onValueChange={at => update({ at })} /> : <>
        <Input label="执行时间" type="time" value={draft.time} onValueChange={time => update({ time })} />
        <Input label="时区" value={draft.timezone} list="schedule-zones" autoComplete="off"
          className={kind === "monthly" ? "" : "schedule-full"} placeholder="例如 Asia/Shanghai"
          onValueChange={timezone => update({ timezone })} />
        <datalist id="schedule-zones">{zones}</datalist>
        {kind === "monthly" && <Input label="每月几日" type="number" min={1} max={31}
          value={draft.day} onValueChange={day => update({ day })} />}
      </>}
    </div>
    {kind === "weekly" && <fieldset className="schedule-week">
      <legend>执行日</legend>
      {[1, 2, 3, 4, 5, 6, 0].map(day => <label key={day}>
        <input type="checkbox" checked={draft.weekdays.includes(day)} onChange={event => update({
          weekdays: event.target.checked ? [...draft.weekdays, day].sort() : draft.weekdays.filter(d => d !== day),
        })} />周{weekdays[day]}
      </label>)}
    </fieldset>}
    {kind !== "interval" && kind !== "once" && <p className="muted">
      {kind === "monthly" && "当月没有该日期时跳过。"}夏令时跳过不存在的时间，重复时间只执行较早的一次。
    </p>}
    {typeof rule === "string" ? <p role="status">{rule}</p> : <Preview key={JSON.stringify(rule)} rule={rule} />}
  </>;
}
