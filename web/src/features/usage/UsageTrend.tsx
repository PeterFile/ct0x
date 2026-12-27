import { useState } from "react";
import { totalTokens, type UsageReport } from "../../api/usage";
import { Chart } from "../../ui/Chart";
import { count } from "./UsageFacts";

type Period = { from: string; to: string };
type Interval = Period & { tokens: number; days: number };
const ordinal = (date: string) => Date.parse(date) / 86_400_000;

function intervals(days: UsageReport["days"]) {
  if (!days?.length) return [];
  const start = ordinal(days[0].date);
  const length = Math.ceil((ordinal(days[days.length - 1].date) - start + 1) / 10);
  const groups = new Map<number, Interval>();
  for (const day of days) {
    const key = Math.floor((ordinal(day.date) - start) / length);
    const period = groups.get(key) ?? { from: day.date, to: day.date, tokens: 0, days: 0 };
    period.to = day.date;
    period.tokens += totalTokens(day);
    period.days++;
    groups.set(key, period);
  }
  return [...groups.values()];
}

function intervalLabel({ from, to }: Period) {
  return from === to ? from : from + " 至 " + to;
}

function shortLabel({ from, to }: Period, sameYear: boolean) {
  if (!sameYear) return intervalLabel({ from, to });
  const short = (day: string) => day.slice(5).replace("-", "/");
  return from === to ? short(from) : short(from) + "–" + short(to);
}

function incomplete(period: Interval) {
  return ordinal(period.to) - ordinal(period.from) + 1 > period.days;
}

function coverage(period: Interval) {
  return incomplete(period) ? "仅含 " + period.days + " 天记录" : "";
}

export function UsageTrend({ days, onChange }: { days: UsageReport["days"]; onChange: (value: Period) => void }) {
  const [preview, setPreview] = useState<string>();
  const periods = intervals(days);
  if (!periods.length) return null;
  const peak = periods.reduce((best, period) => period.tokens > best.tokens ? period : best);
  const active = periods.find(period => period.from === preview) ?? peak;
  const first = periods[0].from;
  const last = periods[periods.length - 1].to;
  const sameYear = first.slice(0, 4) === last.slice(0, 4);
  const amount = (period: Interval) => count(period.tokens) + " Token";
  const label = (period: Interval) => [intervalLabel(period), amount(period), coverage(period)].filter(Boolean).join("，");
  if (periods.length === 1) return <section aria-label="用量趋势" className="usage-trend">
    <h3>Token 趋势</h3>
    <button className="usage-day" type="button" aria-label={label(active)} onClick={() => onChange({ from: first, to: last })}>
      <time dateTime={first}>{first}</time>
      <strong>{amount(active)}</strong>
    </button>
  </section>;
  return <Chart aria-label="用量趋势" className="usage-trend" label={<h3>Token 趋势</h3>}
    value={amount(active)} description={<>
      <span>{active === peak ? "峰值区间" : "预览区间"} <span>{intervalLabel(active)}</span></span>
      {coverage(active) && <small>{coverage(active)}</small>}
    </>}
    startLabel={first} endLabel={last}
    format={value => value === peak.tokens ? <span className="usage-peak">{count(value)}</span> : count(value)}
    data={periods.map((period, index) => {
      const previous = periods[index - 1];
      return {
        label: label(period), caption: shortLabel(period, sameYear), value: period.tokens,
        breakBefore: previous && (ordinal(period.from) !== ordinal(previous.to) + 1 || incomplete(previous) || incomplete(period)),
      };
    })}
    selection={{
      active: periods.indexOf(active),
      preview: index => setPreview(index === undefined ? undefined : periods[index].from),
      select: index => onChange({ from: periods[index].from, to: periods[index].to }),
    }}
  />;
}
