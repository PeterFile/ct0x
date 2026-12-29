import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { totalTokens, type UsageDimension, type UsageReport, type UsageShare } from "../../api/usage";
import { useRead, type PanelContext } from "../operations/shared";
import { pushView, readView, viewLink, viewParams } from "../../viewLink";
import { Button } from "../../ui/Button";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Icon } from "../../Icon";
import { DateRangePicker, localDay, validDay, type DateRange as Period } from "../../ui/DateRangePicker";
import { Data } from "../../ui/ReadState";
import { SegmentedControl } from "../../ui/SegmentedControl";
import { Select } from "../../ui/Select";
import { Tabs } from "../../ui/Tabs";
import { Treemap } from "../../ui/Treemap";
import { count, UsageRecords, UsageSummary } from "./UsageFacts";
import { CursorPagination } from "../../ui/Pagination";
import { Budgets } from "./Budgets";
import { UsageTrend } from "./UsageTrend";

type UsageTab = "usage" | "budgets";
type RankedShare = Pick<UsageShare, "id" | "name" | "project_id" | "project_name" | "channel_name" | "member_name"> & { shortID?: string };
type Selection = Partial<Record<UsageDimension, RankedShare>>;
const labels = { project: "项目", channel: "频道", task: "任务", member: "成员", account: "账号", model: "模型", session: "会话" };
const dimensions = Object.keys(labels) as UsageDimension[];

function recent(length: number): Period {
  return length ? { from: localDay(1 - length), to: localDay() } : { from: "", to: "" };
}

function filterParam(params: URLSearchParams, key: UsageDimension) {
  if (!params.has(key)) return undefined;
  const raw = params.get(key) ?? "";
  if (key === "model") return raw;
  const trimmed = raw.trim();
  return trimmed || undefined;
}

function readFilters() {
  const params = readView().page === "usage" ? viewParams() : new URLSearchParams();
  const tab: UsageTab = params.get("tab") === "budgets" ? "budgets" : "usage";
  const from = params.get("from");
  const to = params.get("to");
  const period = validDay(from) && validDay(to) && from <= to ? { from, to } : recent(params.get("range") === "all" ? 0 : 7);
  const dimension = dimensions.find(key => key === params.get("rank")) ?? "member";
  const selection: Selection = {};
  for (const key of dimensions) {
    const id = filterParam(params, key);
    if (id === undefined) continue;
    const owner = key === "channel" ? params.get("owner")?.trim() || undefined : undefined;
    selection[key] = { id, name: key === "model" ? id : "", project_id: owner };
  }
  return { tab, period, dimension, selection };
}

function linkFilters(period: Period, dimension: UsageDimension, selection: Selection, tab: UsageTab, replace = false) {
  if (readView().page !== "usage") return;
  const params = new URLSearchParams({ page: "usage" });
  if (tab !== "usage") params.set("tab", tab);
  if (period.from) {
    params.set("from", period.from);
    params.set("to", period.to);
  } else params.set("range", "all");
  if (dimension !== "member") params.set("rank", dimension);
  for (const key of dimensions) {
    const entry = selection[key];
    if (!entry) continue;
    if (key === "model" || entry.id) params.set(key, entry.id);
  }
  const owner = selection.channel?.project_id?.trim();
  if (params.has("channel") && owner) params.set("owner", owner);
  if (replace) window.history.replaceState(window.history.state, "", viewLink(params));
  else pushView(params);
}

function dateLabel({ from, to }: Period) {
  return !from ? "全部日期" : from === to ? from : from + " 至 " + to;
}

const periods = [
  { value: 1, label: "今天" },
  { value: 7, label: "近 7 天" },
  { value: 30, label: "近 30 天" },
  { value: 0, label: "全部日期" },
];

function Dates({ period, onChange }: { period: Period; onChange: (period: Period) => void }) {
  const selected = periods.find(item => {
    const value = recent(item.value);
    return value.from === period.from && value.to === period.to;
  });
  return <div className="usage-dates">
    <SegmentedControl compact label="日期范围" className="usage-presets" items={periods} value={selected?.value}
      onChange={days => onChange(recent(days))} />
    <DateRangePicker mode="range" label="日历选取" value={period} onChange={onChange} />
  </div>;
}

function labelFor(dimension: UsageDimension, row: RankedShare) {
  return dimension === "session" ? `${row.member_name || "会话"} ${row.id.slice(0, 8)}` :
    row.name || (dimension === "model" ? "未报告模型" : row.id);
}

function rankingLabel(key: UsageDimension, row: RankedShare) {
  const label = labelFor(key, row);
  return key === "session" && row.shortID ? label + row.shortID.slice(8) : label;
}

function filterLabel(key: UsageDimension, row: RankedShare) {
  const project = key === "project" ? undefined : row.project_name || row.project_id;
  const channel = key === "channel" ? undefined : row.channel_name;
  const name = [rankingLabel(key, row), key !== "session" && row.shortID].filter(Boolean).join(" ");
  return labels[key] + " " + [project, channel, name].filter(Boolean).join(" ");
}

function identifiers(dimension: UsageDimension, entries: UsageShare[]) {
  const names = new Map<string, string[]>();
  for (const row of entries) {
    const name = labelFor(dimension, row);
    const ids = names.get(name) ?? [];
    ids.push(row.id);
    names.set(name, ids);
  }
  const result = new Map<string, string>();
  for (const ids of names.values()) {
    if (ids.length < 2) continue;
    ids.sort();
    ids.forEach((id, index) => {
      let length = 8;
      while (length < id.length) {
        const prefix = id.slice(0, length);
        if (!ids[index - 1]?.startsWith(prefix) && !ids[index + 1]?.startsWith(prefix)) break;
        length++;
      }
      result.set(id, id.slice(0, length));
    });
  }
  return result;
}

const compactCount = new Intl.NumberFormat("zh-CN", { notation: "compact", maximumFractionDigits: 1 }).format;

function Ranking({ rankings, dimension, selected, onSwitch, onSelect }: {
  rankings: UsageReport["rankings"]; dimension: UsageDimension; selected?: string;
  onSwitch: (value: UsageDimension) => void; onSelect: (row: RankedShare) => void;
}) {
  const entries = rankings[dimension] ?? [];
  const shortIDs = identifiers(dimension, entries);
  const rows = entries.map(item => {
    const row = { ...item, shortID: shortIDs.get(item.id) };
    const name = rankingLabel(dimension, row);
    const detail = [row.project_name || row.project_id, row.channel_name, dimension !== "session" && row.shortID].filter(Boolean).join(" ");
    return { id: row.id, label: name, value: totalTokens(row), detail, row };
  });
  const positive = rows.filter(entry => entry.value > 0);
  const zeroCount = rows.length - positive.length;
  return <section className="usage-ranking" aria-label="Token 分布">
    <header>
      <h3>Token 分布</h3>
      <Select aria-label="排行维度" value={dimension} onChange={event => onSwitch(event.target.value as UsageDimension)}
        options={dimensions.map(value => ({ value, label: labels[value] }))} />
    </header>
    {positive.length > 0 ? <>
      <Treemap key={dimension} aria-label={labels[dimension] + " Token 占比"} data={positive}
        valueLabel="Token" shareLabel="占比" format={count} compact={compactCount}
        selection={{
          selected,
          select: id => {
            const entry = positive.find(item => item.id === id);
            if (entry) onSelect(entry.row);
          },
        }} />
      {zeroCount > 0 && <p className="usage-zero-note">另有 {count(zeroCount)} 项无消耗</p>}
    </> : <EmptyState compact variant="no-results" announce={false}
      title={!entries.length ? `当前范围没有关联${labels[dimension]}。` : `当前范围的${labels[dimension]}均无 Token 消耗。`} />}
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
  const [initial] = useState(readFilters);
  const [tab, setTab] = useState<UsageTab>(initial.tab);
  const [period, setPeriod] = useState(initial.period);
  const [selection, setSelection] = useState(initial.selection);
  const [dimension, setDimension] = useState(initial.dimension);
  const [history, setHistory] = useState<string[]>([]);
  const [lastPage, setLastPage] = useState<UsageReport>();
  const [scrolled, setScrolled] = useState(false);
  const controls = useRef<HTMLDivElement>(null);
  const report = useRef<HTMLDivElement>(null);
  const focus = useRef<UsageDimension | "ranking" | undefined>(undefined);
  useEffect(() => {
    linkFilters(initial.period, initial.dimension, initial.selection, initial.tab, true);
    function restore() {
      if (readView().page !== "usage") return;
      const next = readFilters();
      setTab(next.tab);
      setPeriod(next.period);
      setDimension(next.dimension);
      setSelection(current => {
        const updated: Selection = {};
        for (const key of dimensions) {
          const target = next.selection[key];
          if (!target) continue;
          updated[key] = current[key]?.id === target.id && current[key]?.project_id === target.project_id
            ? current[key] : target;
        }
        return updated;
      });
      setLastPage(undefined);
      setHistory([]);
    }
    window.addEventListener("popstate", restore);
    return () => window.removeEventListener("popstate", restore);
  }, [initial]);
  const [readWhileConnecting, setReadWhileConnecting] = useState(false);
  const waiting = context.usageConnecting && !readWhileConnecting;
  useEffect(() => {
    if (!waiting) return;
    const timer = setTimeout(() => setReadWhileConnecting(true), 500);
    return () => clearTimeout(timer);
  }, [waiting]);
  const before = history.at(-1);
  const basePath = ledgerPath(period, selection) + (before ? "&before=" + encodeURIComponent(before) : "");
  const path = tab === "usage" && !waiting ? basePath : "";
  const { data: reportData, error: readError, loading: reading, retry } = useRead<UsageReport>(context, path);
  const loading = waiting || reading;
  const mismatch = reportData?.items?.some(row => row.direct_chat_id && (row.channel_id || row.member_id || row.task_id ||
    selection.channel || selection.member || selection.task || selection.project && selection.project.id !== row.project_id));
  const data = mismatch ? undefined : reportData;
  const error = mismatch ? "用量明细与当前筛选范围不符。" : readError;
  const current = data ?? lastPage;
  const countAll = current ? current.totals.calls + current.totals.aggregates : 0;
  const active = dimensions.filter(key => selection[key]);
  function selected(key: UsageDimension) {
    const value = selection[key]!;
    return value.name ? value : current?.rankings[key]?.find(row => row.id === value.id) ?? value;
  }
  const filters = active.map(key => filterLabel(key, selected(key)));
  const applied = [dateLabel(period), ...filters].join(" ");
  const member = selection.member && selected("member");
  const sourceParts = member ? [member.project_name || member.project_id, member.channel_name].filter((part): part is string => Boolean(part)) : [];
  const pinned = member ? labelFor("member", member) : filters[0] || "全部对象";
  const total = current && countAll ? count(totalTokens(current.totals)) + " Token" : "";
  useEffect(() => {
    if (tab !== "usage") {
      setScrolled(false);
      return;
    }
    const node = controls.current;
    const root = node?.closest(".ws-global");
    if (!root || !node || typeof IntersectionObserver === "undefined") return;
    const observer = new IntersectionObserver(([entry]) => {
      setScrolled(!entry.isIntersecting && entry.boundingClientRect.bottom <= root.getBoundingClientRect().top);
    }, { root });
    observer.observe(node);
    return () => observer.disconnect();
  }, [tab]);
  useLayoutEffect(() => {
    if (!focus.current || tab !== "usage") return;
    const target = focus.current === "ranking" ? report.current?.querySelector<HTMLElement>(".usage-ranking select") :
      controls.current?.querySelector<HTMLElement>(`[data-filter="${focus.current}"]`);
    if (!target && loading) return;
    focus.current = undefined;
    const button = target
      ?? controls.current?.querySelector<HTMLElement>(".ui-date-trigger")
      ?? controls.current?.querySelector<HTMLElement>('[aria-pressed="true"], button');
    button?.focus({ preventScroll: true });
    button?.scrollIntoView?.({ block: "nearest" });
  }, [selection, loading, data, tab]);
  function goToControls() {
    const target = controls.current?.querySelector<HTMLElement>(".ui-date-trigger")
      ?? controls.current?.querySelector<HTMLElement>('[aria-pressed="true"], button');
    target?.focus({ preventScroll: true });
    controls.current?.scrollIntoView?.({ block: "start" });
  }
  function changeTab(next: UsageTab) {
    linkFilters(period, dimension, selection, next);
    setTab(next);
  }
  function changePeriod(next: Period) {
    linkFilters(next, dimension, selection, tab);
    setPeriod(next);
    setLastPage(undefined);
    setHistory([]);
    if (!before && next.from === period.from && next.to === period.to && error) retry();
  }
  function changeSelection(next: Selection, to: UsageDimension | "ranking") {
    linkFilters(period, dimension, next, tab);
    focus.current = to;
    setSelection(next);
    setLastPage(undefined);
    setHistory([]);
  }
  function page(next: string[]) {
    setLastPage(current);
    setHistory(next);
  }
  const next = data?.next_cursor && !history.includes(data.next_cursor) ? data.next_cursor : undefined;
  const changingPage = !data && !!lastPage && countAll > 0;
  const visibleRows = data?.items ?? lastPage?.items;
  const refreshFeedback = current && !changingPage && (loading ? <p role="status" className="muted">正在刷新用量…</p> :
    error && <AlertBanner className="usage-error" variant="danger" size="sm"
      title={`${dateLabel(period)} 更新失败，显示上次结果：${error}`}
      action={{ label: "重试", onClick: retry }} />);
  const pageFeedback = changingPage && (loading ? <p role="status" className="muted">正在读取用量明细…</p> :
    error && <AlertBanner className="usage-error" variant="danger" size="sm"
      title={`${dateLabel(period)} 用量明细读取失败：${error}`}
      action={{ label: "重试", onClick: retry }} />);
  const emptyPrimaryAction = before ? undefined : active.length > 0
    ? { label: "清除筛选", onClick: () => changeSelection({}, "ranking") }
    : period.from ? { label: "查看全部日期", onClick: () => changePeriod(recent(0)) } : undefined;
  const emptySecondaryAction = !before && active.length > 0 && period.from
    ? { label: "查看全部日期", onClick: () => changePeriod(recent(0)) } : undefined;
  const usageView = <div className="usage-panel">
    <div className="usage-query" ref={controls}>
      <Dates period={period} onChange={changePeriod} />
      <span className="sr-only" aria-live="polite">当前用量范围 {applied}</span>
      {!!active.length && <div className="usage-filters" role="group" aria-label="已生效的维度筛选">
        {active.map((key, index) => <button type="button" key={key} data-filter={key} onClick={() =>
          changeSelection({ ...selection, [key]: undefined }, active[index + 1] ?? active[index - 1] ?? "ranking")}>
          <span><span className="sr-only">移除</span>{filters[index]}</span><Icon name="close" size={13} />
        </button>)}
        {active.length > 1 && <Button type="button" variant="link" onClick={() => changeSelection({}, "ranking")}>清除维度筛选</Button>}
      </div>}
    </div>
    <div className="usage-report" ref={report}>
      {scrolled && <button className="usage-current" type="button"
        aria-label={["返回用量筛选", applied, total, "查看范围"].filter(Boolean).join("，")} onClick={goToControls}>
        <span><span>{dateLabel(period)}</span><span className="usage-back">查看范围</span></span>
        <span>
          <span className="usage-scope">
            {sourceParts.map((part, idx) => <span key={idx} className="usage-scope-context">{part}</span>)}
            <span>{pinned}</span>
          </span>
          {active.length > 1 && <span>另 {active.length - 1} 项</span>}
          {total && <strong>{total}</strong>}
        </span>
      </button>}
      {refreshFeedback}
      <Data data={current} error={current ? undefined : error} loading={loading} retry={retry} label="用量" skeleton="usage">
        {current && (countAll ? <>
          <UsageSummary totals={current.totals} />
          <div className="usage-analysis">
            <Ranking rankings={current.rankings} dimension={dimension} onSwitch={value => {
              linkFilters(period, value, selection, tab);
              setDimension(value);
            }}
              selected={selection[dimension]?.id}
              onSelect={row => selection[dimension]?.id === row.id
                ? changeSelection({ ...selection, [dimension]: undefined }, "ranking")
                : changeSelection({ ...selection, [dimension]: row }, dimension)} />
            <UsageTrend days={current.days} onChange={value => { changePeriod(value); goToControls(); }} />
          </div>
          <section aria-label="用量明细" className="usage-list" aria-busy={changingPage && loading || undefined}>
            <h3>用量明细 <small>共 {count(countAll)} 条</small></h3>
            {pageFeedback}
            {!!visibleRows?.length && <UsageRecords rows={visibleRows} defaultLimit={10} onMessageJump={context.onMessageJump} />}
            {data && !data.items.length && <EmptyState compact announce={false} variant="no-results" title="此页已无记录。" />}
          </section>
        </> : <EmptyState compact align="center" variant="no-results" announce={false}
          title={before ? "此页已无记录。" : "当前范围没有用量记录。"}
          primaryAction={emptyPrimaryAction} secondaryAction={emptySecondaryAction} />)}
      </Data>
      <CursorPagination aria-label="用量明细分页"
        previous={before ? { onClick: () => page(history.slice(0, -1)) } : undefined}
        next={next ? { onClick: () => page([...history, next]) } : undefined} />
    </div>
  </div>;
  return <div className="usage">
    <Tabs label="工作区用量" size="sm" value={tab} onValueChange={changeTab} focusPanel={false} items={[
      { value: "usage", label: "用量统计", content: usageView },
      { value: "budgets", label: "预算与价格", content: <Budgets context={context} /> },
    ]} />
  </div>;
}
