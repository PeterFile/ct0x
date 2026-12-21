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
    const bar = groups.get(key) ?? { from: day.date, to: day.date, tokens: 0, days: 0 };
    bar.to = day.date;
    bar.tokens += totalTokens(day);
    bar.days++;
    groups.set(key, bar);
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

function coverage(bar: Interval) {
  return ordinal(bar.to) - ordinal(bar.from) + 1 > bar.days ? "仅含 " + bar.days + " 天记录" : "";
}

export function UsageTrend({ days, onChange }: { days: UsageReport["days"]; onChange: (value: Period) => void }) {
  const [preview, setPreview] = useState<string>();
  const bars = intervals(days);
  if (!bars.length) return null;
  const peak = bars.reduce((best, bar) => bar.tokens > best.tokens ? bar : best);
  const active = bars.find(bar => bar.from === preview) ?? peak;
  const first = bars[0].from;
  const last = bars[bars.length - 1].to;
  const sameYear = first.slice(0, 4) === last.slice(0, 4);
  const amount = (bar: Interval) => count(bar.tokens) + " Token";
  const label = (bar: Interval) => [intervalLabel(bar), amount(bar), coverage(bar)].filter(Boolean).join("，");
  if (bars.length === 1) return <section aria-label="用量趋势" className="usage-trend">
    <h3>Token 趋势</h3>
    <button className="usage-day" type="button" aria-label={label(active)} onClick={() => onChange({ from: first, to: last })}>
      <time dateTime={first}>{first}</time>
      <strong>{amount(active)}</strong>
    </button>
  </section>;
  return <section aria-label="用量趋势" className="usage-trend" onMouseLeave={() => setPreview(undefined)}>
    <h3>Token 趋势</h3>
    <p>
      <span>{active === peak ? "峰值区间" : "预览区间"} · {intervalLabel(active)}</span>
      <strong>{amount(active)}</strong>
      {coverage(active) && <small>{coverage(active)}</small>}
    </p>
    <div className="usage-chart-wrap">
      <span className="usage-peak" aria-hidden="true">{count(peak.tokens)}</span>
      <div className="usage-chart">
        {bars.map(bar => {
          const size = (peak.tokens ? bar.tokens / peak.tokens * 100 : 0) + "%";
          return <button type="button" key={bar.from} aria-label={label(bar)}
            onMouseEnter={() => setPreview(bar.from)} onFocus={() => setPreview(bar.from)} onBlur={() => setPreview(undefined)}
            data-highlight={bar === active} data-empty={!bar.tokens} onClick={() => onChange({ from: bar.from, to: bar.to })}>
            <span className="usage-column" style={{ height: size }} />
            <span className="usage-period">
              {shortLabel(bar, sameYear)}
              <strong>{count(bar.tokens)}</strong>
              <i style={{ width: size }} />
            </span>
          </button>;
        })}
      </div>
    </div>
    <div className="usage-axis"><span>{first}</span><span>{last}</span></div>
  </section>;
}
