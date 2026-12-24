import { useState } from "react";
import { totalTokens, type UsageReport } from "../../api/usage";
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
  const percent = (period: Interval) => peak.tokens ? period.tokens / peak.tokens * 100 : 0;
  if (periods.length === 1) return <section aria-label="用量趋势" className="usage-trend">
    <h3>Token 趋势</h3>
    <button className="usage-day" type="button" aria-label={label(active)} onClick={() => onChange({ from: first, to: last })}>
      <time dateTime={first}>{first}</time>
      <strong>{amount(active)}</strong>
    </button>
  </section>;
  return <section aria-label="用量趋势" className="usage-trend" onMouseLeave={() => setPreview(undefined)}>
    <h3>Token 趋势</h3>
    <p>
      <span>{active === peak ? "峰值区间" : "预览区间"} <span>{intervalLabel(active)}</span></span>
      <strong>{amount(active)}</strong>
      {coverage(active) && <small>{coverage(active)}</small>}
    </p>
    <div className="usage-chart-wrap">
      <span className="usage-peak" aria-hidden="true">{count(peak.tokens)}</span>
      <div className="usage-chart">
        {periods.map((period, index) => {
          const next = periods[index + 1];
          const connected = next && ordinal(next.from) === ordinal(period.to) + 1 && !incomplete(period) && !incomplete(next);
          const y = (100 - percent(period)) + "%";
          return <button type="button" key={period.from} aria-label={label(period)}
            onMouseEnter={() => setPreview(period.from)} onFocus={() => setPreview(period.from)} onBlur={() => setPreview(undefined)}
            data-highlight={period === active} onClick={() => onChange({ from: period.from, to: period.to })}>
            <svg aria-hidden="true">
              {connected && <line x1="50%" y1={y} x2="150%" y2={(100 - percent(next)) + "%"} />}
              <rect x="50%" y={y} width="8" height="8" transform="translate(-4 -4)" />
            </svg>
            <span className="usage-period">
              {shortLabel(period, sameYear)}
              <strong>{count(period.tokens)}</strong>
              <i style={{ width: percent(period) + "%" }} />
            </span>
          </button>;
        })}
      </div>
    </div>
    <div className="usage-axis"><span>{first}</span><span>{last}</span></div>
  </section>;
}
