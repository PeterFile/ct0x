import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { totalTokens, type UsageShare, type UsageSummaryReport } from "../../api/usage";
import { t } from "../../i18n/accounts";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import { EmptyState } from "../../ui/EmptyState";
import { exactTokens, tokenReading } from "../../ui/format";
import { SettingsHeader } from "../../shell/SettingsHeader";
import { Data } from "../../ui/ReadState";
import { SegmentedControl } from "../../ui/SegmentedControl";
import { Select } from "../../ui/Select";
import { StatCard } from "../../ui/StatCard";
import { Treemap } from "../../ui/Treemap";
import { readView } from "../../viewLink";
import { useRead, type PanelContext } from "../operations/shared";
import { Budgets } from "./Budgets";
import { money } from "./costs";
import { count } from "./UsageFacts";
import { linkUsage, presets, readUsageFilters, summaryPath, type Group, type UsageFilters } from "./usageFilters";
import { UsageTrend } from "./UsageTrend";
import "./usage.css";

function Summary({ totals }: Pick<UsageSummaryReport, "totals">) {
  const tokens = tokenReading(totalTokens(totals), totals.incomplete);
  const actual = totals.actual_costs > 0 && Number.isFinite(totals.actual_usd);
  const estimate = totals.estimated_costs > 0 && Number.isFinite(totals.estimated_usd);
  const adjustments = totals.turn_costs;
  const partial = totals.incomplete || totals.unknown_costs > (adjustments?.covered_calls ?? 0) || adjustments?.partial || adjustments?.conflicts || actual && estimate;
  const cost = actual ? totals.actual_usd : estimate ? totals.estimated_usd : undefined;
  const amount = cost === undefined || (partial && cost === 0) ? t("暂不可用") : money(cost);
  const tasks = t("总览按完成的任务去重。多个模型共同完成同一任务时，每个参与最终交付的模型各计一次。");
  return <div role="group" aria-label={t("累计用量")} className="usage-metrics">
    <dl>
      <StatCard as="definition" label={t("总 Token")} value={<span {...tokens.hint}>{tokens.text}</span>} />
      <StatCard as="definition" label={t("完成任务")} value={<span tabIndex={0} aria-description={tasks} data-tip={tasks}
        data-tip-on-click="also">{totals.completed_tasks == null ? t("暂不可用") : count(totals.completed_tasks)}</span>} />
      <StatCard as="definition" label={!actual && estimate ? t("估算费用") : t("费用")} long={amount.length > 9} value={amount} />
    </dl>
    {cost !== undefined && !!partial && <small>{t("部分费用待确认")}</small>}
  </div>;
}

function accountName(row: UsageShare) {
  for (const key of ["本机配置", "历史未分类", "已移除账号"] as const) {
    if (row.name === key || row.name?.endsWith(" · " + key)) return { ...row, name: row.name.slice(0, -key.length) + t(key) };
  }
  return row;
}

function matches(row: UsageShare, { group, selected, provider }: UsageFilters) {
  if (group === "agent") return row.id === selected;
  return (row.model ?? row.name) === selected && (!provider || row.provider_id === provider);
}

function namedShares(rows: UsageShare[] = [], fallback: string) {
  const names = new Map<string, string[]>();
  const shares = rows.map(row => {
    const name = row.name && (row.name !== row.id || !/^[0-9a-f]{32}$/.test(row.name)) ? row.name : fallback;
    const label = [name, row.provider_name, row.project_name, row.channel_name].filter(Boolean).join(" · ");
    const matches = names.get(label) ?? [];
    matches.push(row.id);
    names.set(label, matches);
    return { id: row.id, label, value: totalTokens(row) };
  });
  for (const ids of names.values()) if (ids.length > 1) ids.sort();
  return shares.map(row => {
    const ids = names.get(row.label)!;
    return ids.length > 1 ? { ...row, label: t("{0}（{1}）", row.label, ids.indexOf(row.id) + 1) } : row;
  });
}

function Distribution({ filters, rows, incomplete, changeGroup, select }: {
  filters: UsageFilters; rows?: UsageShare[]; incomplete?: boolean; changeGroup: (group: Group) => void; select: (row?: UsageShare) => void;
}) {
  const { group, selected } = filters;
  const entries = namedShares(rows, group === "model" ? t("未报告模型") : t("未归属"));
  const positive = entries.filter(row => row.value > 0);
  const zeroCount = entries.length - positive.length;
  const height = positive.length === 1 ? 48 : Math.min(276, 28 + positive.length * 36);
  const matching = rows?.filter(row => matches(row, filters) && totalTokens(row) > 0);
  const chosen = matching?.length === 1 ? positive.find(row => row.id === matching[0].id) : undefined;
  const caption = matching?.length ? chosen?.label ?? (selected || t("未报告模型")) : undefined;
  const selector = useRef<HTMLButtonElement>(null);
  return <section className="usage-ranking" aria-label={t("用量分布")}>
    <header>
      <h3>{t("用量分布")}</h3>
      <SegmentedControl compact label={t("分组")} value={group} activeRef={selector} onChange={changeGroup}
        items={[{ value: "model", label: t("按模型") }, { value: "agent", label: t("按 Agent") }]} />
    </header>
    {selected !== undefined && <div className="usage-selection">
      <span>{caption ? t("已筛选 {0}", caption) : rows ? t("当前范围内没有所选分类的用量。") : t("正在刷新用量…")}</span>
      <Button variant="link" onClick={() => { selector.current?.focus(); select(); }}>{t("清除筛选")}</Button>
    </div>}
    {rows && (positive.length ? <>
      <div style={{ height }}>
        <Treemap key={group} aria-label={t("{0} Token 占比", group === "model" ? t("模型") : "Agent")} data={positive}
          labelMode="share" valueLabel="Token" shareLabel={t("占比")} format={exactTokens}
          selection={{ selected: chosen?.id, select: id => select(id === chosen?.id ? undefined : rows.find(row => row.id === id)) }} />
      </div>
      {zeroCount > 0 && <p className="usage-zero-note">{t("另有 {0} 项无消耗", count(zeroCount))}</p>}
    </> : <EmptyState compact variant="no-results" announce={false} title={incomplete ? t("暂不可用") : t("当前范围没有 Token 消耗。")} />)}
  </section>;
}

export default function WorkspaceUsage({ context }: { context: PanelContext }) {
  const [filters, setFilters] = useState(readUsageFilters);
  const [readWhileConnecting, setReadWhileConnecting] = useState(false);
  const [previous, setPrevious] = useState<{ base: string; rankings: UsageSummaryReport["rankings"] }>();
  const [cleared, setCleared] = useState(false);
  const changedPeriod = useRef<UsageFilters["period"]>(undefined);
  const budgetButton = useRef<HTMLButtonElement>(null);
  const { period, group, account, member, selected, budgets, invalid } = filters;
  useEffect(() => {
    function restore() {
      if (readView().page !== "usage") return;
      setCleared(false);
      setFilters(readUsageFilters());
    }
    window.addEventListener("popstate", restore);
    return () => window.removeEventListener("popstate", restore);
  }, []);
  useEffect(() => linkUsage(filters, true), [filters]);

  const waiting = context.usageConnecting && !readWhileConnecting;
  useEffect(() => {
    if (!waiting) return;
    const timer = setTimeout(() => setReadWhileConnecting(true), 500);
    return () => clearTimeout(timer);
  }, [waiting]);
  const path = !invalid && !waiting ? summaryPath(filters) : "";
  const { data, error, status, loading, retry } = useRead<UsageSummaryReport>(context, path, "retain");
  const base = JSON.stringify([period, group, account, member]);
  useLayoutEffect(() => {
    if (data) setPrevious({ base, rankings: data.rankings });
    else if (!loading) setPrevious(undefined);
  }, [base, data, loading]);
  const rankings = data?.rankings ?? (loading && previous?.base === base ? previous.rankings : undefined);
  useEffect(() => {
    if (!data || changedPeriod.current !== period) return;
    changedPeriod.current = undefined;
    if (selected === undefined || data.totals.incomplete || data.rankings[group]?.some(row => matches(row, filters) && totalTokens(row) > 0)) return;
    setCleared(true);
    setFilters({ ...filters, selected: undefined, provider: undefined });
  }, [data, filters, group, period, selected]);
  const accounts = namedShares(rankings?.account?.map(accountName), t("未归属"));
  const currentMember = namedShares(rankings?.member, t("成员")).find(row => row.id === member);
  const dates = presets();
  const applicable = dates.filter(item => item.period.from === period.from && item.period.to === period.to);
  const preset = applicable.find(item => item.value === filters.preset) ?? applicable[0];
  const range = period.from ? t("{0} 至 {1}", period.from, period.to) : t("全部日期");
  const denied = status === 401 || status === 403;
  function update(patch: Partial<UsageFilters>) {
    setCleared(false);
    changedPeriod.current = patch.period;
    const next = { ...filters, ...patch };
    if (next.selected === undefined || next.group !== "model") next.provider = undefined;
    linkUsage(next);
    setFilters(next);
    if (error && !next.invalid && summaryPath(next) === path) retry();
  }

  return <div className="usage">
    <SettingsHeader title={t("用量分析")} actions={
      <Button ref={budgetButton} variant="secondary" size="sm" onClick={() => update({ budgets: true })}>{t("设置消费上限")}</Button>
    } />
    {budgets && <Dialog open title={t("设置消费上限")} className="usage-budget-dialog"
      trigger={budgetButton.current} onDismiss={() => update({ budgets: false })}>
      <Budgets context={context} />
    </Dialog>}
    {invalid ? <AlertBanner variant="warning" title={t("链接中的以下筛选条件已失效：{0}。", invalid.join(t("、")))}
      action={{ label: t("清除失效条件"), onClick: () => update({ invalid: undefined }) }} /> : <>
      <div className="usage-query">
        <SegmentedControl compact label={t("日期范围")} className="usage-presets" items={dates} value={preset?.value}
          onChange={value => update({ period: dates.find(date => date.value === value)!.period, preset: value })} />
        <Select aria-label={t("账号")} value={account ?? ""} onChange={event => update({ account: event.target.value || undefined, selected: undefined })}>
          <option value="">{t("全部账号")}</option>
          {account && !accounts.some(row => row.id === account) && <option value={account}>{t("所选账号")}</option>}
          {accounts.map(row => <option key={row.id} value={row.id}>{row.label}</option>)}
        </Select>
        <span className={preset ? "sr-only" : "usage-range"}>{range}</span>
        {member && <Button variant="link" onClick={() => update({ member: undefined })}>
          {t("清除成员筛选 {0}", currentMember?.label ?? "")}
        </Button>}
      </div>
      {cleared && <p role="status" className="muted">{t("当前日期内没有所选分类的用量，已清除该分类筛选。")}</p>}
      {data && ((account && !accounts.some(row => row.id === account)) || (member && !currentMember)) &&
        <AlertBanner variant="info" title={t("所选账号或成员在当前范围内没有用量。")}
          action={{ label: t("清除筛选"), onClick: () => update({ account: undefined, member: undefined, selected: undefined }) }} />}
      {data && loading && <p role="status" className="muted">{t("正在刷新用量…")}</p>}
      <Data data={data} error={denied ? t("没有权限查看用量。") : error ? t("暂时无法读取用量，请检查连接后重试。") : undefined}
        loading={waiting || loading} retry={retry} label={t("用量")} skeleton="usage">
        {data && <>
          <Summary totals={data.totals} />
          <UsageTrend days={data.days} />
        </>}
      </Data>
      {!denied && (rankings || selected !== undefined || loading && previous) && <Distribution filters={filters} incomplete={data?.totals.incomplete}
        rows={rankings && (rankings[group] ?? [])} changeGroup={next => { if (group !== next) update({ group: next, selected: undefined }); }}
        select={row => update(group === "model" ? { selected: row?.model ?? row?.name, provider: row?.provider_id } : { selected: row?.id })} />}
    </>}
  </div>;
}
