import { useState } from "react";
import { totalTokens, type UsageDimension, type UsageReport, type UsageShare } from "../../api/usage";
import { Data, useRead, type PanelContext } from "../operations/shared";
import { count, UsageRecords, UsageSummary } from "./UsageFacts";
import { Budgets } from "./Budgets";

type Period = { from: string; to: string };
type Selection = Partial<Record<UsageDimension, UsageShare>>;
const labels = { project: "项目", channel: "频道", task: "任务", member: "成员", account: "账号", model: "模型", session: "会话" };
const dimensions = Object.keys(labels) as UsageDimension[];

function recent(length: number): Period {
  function day(offset: number) {
    const now = new Date();
    now.setDate(now.getDate() - offset);
    return [now.getFullYear(), now.getMonth() + 1, now.getDate()].map(n => String(n).padStart(2, "0")).join("-");
  }
  return length ? { from: day(length - 1), to: day(0) } : { from: "", to: "" };
}

function Dates({ period, onChange }: { period: Period; onChange: (period: Period) => void }) {
  const [invalid, setInvalid] = useState(false);
  const [draft, setDraft] = useState(period);
  return <div className="usage-dates">
    <div className="usage-presets">
      {[1, 7, 30, 0].map(n => {
        const value = recent(n);
        return <button type="button" key={n} aria-pressed={value.from === period.from && value.to === period.to}
          onClick={() => { setDraft(value); setInvalid(false); onChange(value); }}>{n === 1 ? "今天" : n ? `近 ${n} 天` : "全部"}</button>;
      })}
    </div>
    <form onSubmit={event => {
      event.preventDefault();
      setInvalid(draft.from > draft.to);
      if (draft.from <= draft.to) onChange(draft);
    }}>
      <input type="date" name="from" aria-label="开始日期" value={draft.from} required
        onChange={event => setDraft({ ...draft, from: event.target.value })} />
      <span>至</span>
      <input type="date" name="to" aria-label="结束日期" value={draft.to} required
        onChange={event => setDraft({ ...draft, to: event.target.value })} />
      <button type="submit" className="primary">查询</button>
    </form>
    {invalid && <p role="alert">开始日期不能晚于结束日期。</p>}
  </div>;
}

const dayMs = 86_400_000;
const isoDate = (day: number) => new Date(day * dayMs).toISOString().slice(0, 10);

function intervals(days: NonNullable<UsageReport["days"]>) {
  if (!days.length) return [];
  const start = Date.parse(days[0].date) / dayMs;
  const end = Date.parse(days[days.length - 1].date) / dayMs;
  const length = Math.ceil((end - start + 1) / 10);
  const periods = [];
  let index = 0;
  for (let first = start; first <= end; first += length) {
    const last = Math.min(first + length - 1, end);
    let tokens = 0;
    while (index < days.length && Date.parse(days[index].date) / dayMs <= last) {
      tokens += totalTokens(days[index++]);
    }
    periods.push({ from: isoDate(first), to: isoDate(last), tokens });
  }
  return periods;
}

function Trend({ days, onChange }: { days: NonNullable<UsageReport["days"]>; onChange: (value: Period) => void }) {
  const bars = intervals(days);
  const peak = Math.max(0, ...bars.map(bar => bar.tokens));
  const [selected, setSelected] = useState<number>();
  const active = bars[selected ?? -1] ?? bars.find(bar => bar.tokens === peak);
  if (!active) return null;
  const label = (bar: typeof active) => bar.from === bar.to ? bar.from : `${bar.from} 至 ${bar.to}`;
  return <section aria-label="用量趋势" className="usage-trend" onMouseLeave={() => setSelected(undefined)}>
    <h3>Token 趋势</h3>
    <p><span>{label(active)}</span> <strong>{count(active.tokens)} Token</strong></p>
    <div className="usage-chart-wrap">
      <span className="usage-peak" aria-hidden="true">{count(peak)}</span>
      <div className="usage-chart">
        {bars.map((bar, index) =>
          <button type="button" key={bar.from} aria-label={`${label(bar)}，${count(bar.tokens)} Token`}
            onMouseEnter={() => setSelected(index)} onFocus={() => setSelected(index)} onBlur={() => setSelected(undefined)}
            data-highlight={bar === active} onClick={() => onChange({ from: bar.from, to: bar.to })}>
            <span style={{ height: `${peak ? bar.tokens / peak * 100 : 0}%` }} data-empty={!bar.tokens} />
          </button>)}
      </div>
    </div>
    <div className="usage-axis"><span>{bars[0].from}</span>{bars.length > 1 && <span>{bars[bars.length - 1].to}</span>}</div>
  </section>;
}

function labelFor(dimension: UsageDimension, row: UsageShare) {
  return dimension === "session" ? `${row.member_name || "会话"} · ${row.id.slice(0, 8)}` :
    row.name || (dimension === "model" ? "未报告模型" : row.id);
}

function Ranking({ rankings, dimension, onSwitch, onSelect }: {
  rankings: UsageReport["rankings"]; dimension: UsageDimension;
  onSwitch: (value: UsageDimension) => void; onSelect: (row: UsageShare) => void;
}) {
  const entries = rankings[dimension] ?? [];
  const max = entries.length && totalTokens(entries[0]);
  const names = new Map<string, number>();
  for (const row of entries) names.set(row.name, (names.get(row.name) ?? 0) + 1);
  return <section className="usage-ranking" aria-label="用量排行">
    <div>
      <h3>Token 排行</h3>
      <select aria-label="排行维度" value={dimension} onChange={event => onSwitch(event.target.value as UsageDimension)}>
        {dimensions.map(key => <option key={key} value={key}>{labels[key]}</option>)}
      </select>
    </div>
    {!entries.length ? <p className="muted">当前范围没有关联{labels[dimension]}。</p> :
      <ol key={dimension}>{entries.map((row, index) => {
        const name = labelFor(dimension, row);
        const source = [row.project_name, row.channel_name, (names.get(row.name) ?? 0) > 1 ? row.id.slice(0, 8) : ""].filter(Boolean).join(" · ");
        return <li key={row.id}>
          <button type="button" title={row.id} onClick={() => onSelect(row)}>
            <span>{index + 1}</span>
            <span>{name}{source && <small>{source}</small>}</span>
            <strong>{count(totalTokens(row))}</strong>
            <span className="usage-track" aria-hidden="true"><i style={{ width: `${max ? totalTokens(row) / max * 100 : 0}%` }} /></span>
          </button>
        </li>;
      })}</ol>}
  </section>;
}

function ledgerPath(period: Period, selection: Selection) {
  const params = new URLSearchParams({ limit: "20" });
  if (period.from) params.set("from", period.from);
  if (period.to) params.set("to", period.to);
  for (const key of dimensions) {
    const entry = selection[key];
    if (!entry) continue;
    params.set(key === "model" ? key : key + "_id", entry.id);
    if (key === "channel" && entry.project_id) params.set("project_id", entry.project_id);
  }
  return "/api/v1/me/usage?" + params;
}

export default function WorkspaceUsage({ context }: { context: PanelContext }) {
  const [period, setPeriod] = useState(() => recent(7));
  const [selection, setSelection] = useState<Selection>({});
  const [dimension, setDimension] = useState<UsageDimension>("member");
  const [history, setHistory] = useState<string[]>([]);
  const [refresh, setRefresh] = useState(0);
  const before = history.at(-1);
  const path = ledgerPath(period, selection) + (before ? "&before=" + encodeURIComponent(before) : "");
  const { data, error } = useRead<UsageReport>({ ...context, revision: context.revision + refresh }, path);
  const active = dimensions.filter(key => selection[key]);
  function changePeriod(next: Period) {
    setPeriod(next);
    setHistory([]);
  }
  function changeSelection(next: Selection) {
    setSelection(next);
    setHistory([]);
  }
  return <div className="usage">
    <Budgets context={context} />
    <Dates key={period.from + period.to} period={period} onChange={changePeriod} />
    {!!active.length && <div className="usage-filters">
      {active.map(key => <button type="button" key={key} onClick={() => changeSelection({ ...selection, [key]: undefined })}>
        <span className="sr-only">移除</span>{labels[key]} · {[selection[key]?.project_name, selection[key]?.channel_name,
          labelFor(key, selection[key]!)].filter(Boolean).join(" / ")} <span aria-hidden="true">×</span>
      </button>)}
      {active.length > 1 && <button type="button" onClick={() => changeSelection({})}>清除筛选</button>}
    </div>}
    {error && <button type="button" onClick={() => setRefresh(n => n + 1)}>重试</button>}
    <Data data={data} error={error}>
      {data && (data.totals.calls + data.totals.aggregates ? <>
        <UsageSummary totals={data.totals} />
        <div className="usage-analysis">
          <Trend days={data.days ?? []} onChange={changePeriod} />
          <Ranking rankings={data.rankings} dimension={dimension} onSwitch={setDimension}
            onSelect={row => changeSelection({ ...selection, [dimension]: row })} />
        </div>
        <section aria-label="用量明细" className="usage-list">
          <h3>用量明细 <small>共 {count(data.totals.calls + data.totals.aggregates)} 条</small></h3>
          <UsageRecords rows={data.items} onMessageJump={context.onMessageJump} />
          {!data.items.length && <p>此页已无记录。</p>}
        </section>
      </> : <p className="ops-empty">当前范围没有用量记录。</p>)}
    </Data>
    {(before || data?.next_cursor) && <div className="button-row">
      {before && <button type="button" onClick={() => setHistory(history.slice(0, -1))}>上一页</button>}
      {data?.next_cursor && data.next_cursor !== before &&
        <button type="button" onClick={() => setHistory([...history, data.next_cursor])}>下一页</button>}
    </div>}
  </div>;
}
