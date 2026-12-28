import type { ReactNode } from "react";
import { totalTokens, type UsageRow, type UsageTokens, type UsageTotals } from "../../api/usage";
import { Disclosure } from "../../ui/Accordion";
import { Button } from "../../ui/Button";
import { StatCard } from "../../ui/StatCard";
import { formatDateTime } from "../../ui/format";
import type { PanelContext } from "../operations/shared";
import { money, turnCostNotes } from "./costs";
import "./usage.css";

const number = new Intl.NumberFormat("zh-CN");
const kinds = { call: "模型调用", turn: "整轮汇总", compaction: "会话压缩" };
const bases = { actual: "实际", estimated: "估算", subscription: "订阅等价", unknown: "费用未知" };

export const count = number.format;

export function tokenParts(value: UsageTokens, unknownWrites = 0) {
  return [
    { name: "输入", value: value.input },
    { name: "输出", value: value.output },
    { name: "缓存读取", value: value.cache_read },
    { name: "缓存写入", value: unknownWrites && !value.cache_write ? undefined : value.cache_write },
  ];
}

export function TokenBreakdown({ value, unknownWrites = 0, bar = false }: { value: UsageTokens; unknownWrites?: number; bar?: boolean }) {
  const total = totalTokens(value);
  const segments = tokenParts(value, unknownWrites);
  return <>
    {bar && total > 0 && <div className="usage-bar" aria-hidden="true">
      {segments.map(({ value: amount }, index) => amount !== undefined && amount > 0 && <span key={index} data-segment={index} style={{ flexGrow: amount }} />)}
    </div>}
    <dl className="usage-numbers" aria-label="Token 构成">
      {segments.map(({ name: label, value }) => {
        const amount = value === undefined ? "未知" : count(value);
        return <StatCard key={label} as="definition" label={label} value={amount} long={amount.length > 14} />;
      })}
    </dl>
  </>;
}

export function CostLimits({ totals }: { totals: UsageTotals }) {
  const costs = totals.turn_costs;
  const limits = [costs?.conflicts && "费用冲突", costs?.partial && "部分覆盖"].filter(Boolean);
  return limits.length ? <span className="usage-limits">{limits.join(" ")}</span> : null;
}

function Costs({ totals }: { totals: UsageTotals }) {
  const amounts = [
    ["实际费用", totals.actual_costs, totals.actual_usd],
    ["估算费用", totals.estimated_costs, totals.estimated_usd],
    ["订阅等价", totals.subscription_costs, totals.subscription_usd],
  ] as const;
  const supplied = amounts.filter(([, entries, amount]) => entries > 0 && Number.isFinite(amount));
  const missing = amounts.filter(item => !supplied.includes(item)).map(([label]) => label);
  return <dl className="usage-costs" aria-label="费用">
    {supplied.map(([label, , amount]) => {
      const text = money(amount);
      return <StatCard key={label} as="definition" label={label} value={text} long={text.length > 14} />;
    })}
    <StatCard as="definition" label="费用未知" value={count(totals.unknown_costs) + " 条"}
      className={totals.unknown_costs ? "usage-unknown" : undefined} />
    {!!missing.length && <StatCard as="definition" className="usage-unreported" label={missing.join("、")} value="未提供" />}
  </dl>;
}

export function UsageSummary({ totals, showTotal = true, breakdown }: { totals: UsageTotals; showTotal?: boolean; breakdown?: ReactNode }) {
  const amount = count(totalTokens(totals));
  return <div className="usage-summary" role="group" aria-label="累计用量">
    <div className="usage-overview">
      {showTotal && <dl><StatCard as="definition" label="Token" value={amount} long={amount.length > 14} /></dl>}
      <span>{count(totals.calls)} 次调用 {count(totals.aggregates)} 条汇总</span>
    </div>
    {breakdown ?? <TokenBreakdown value={totals} unknownWrites={totals.unknown_cache_writes} bar />}
    {!!totals.unknown_cache_writes && <small>{count(totals.unknown_cache_writes)} 条记录未拆分缓存写入，已计入输入。</small>}
    <Costs totals={totals} />
    {turnCostNotes(totals.turn_costs).map(note => <small key={note}>{note}</small>)}
  </div>;
}

export function UsageRecords({ rows, onMessageJump }: { rows: UsageRow[]; onMessageJump?: PanelContext["onMessageJump"] }) {
  return <div className="usage-records">
    {rows.map(row => {
      const origin = row.direct_chat_id ? { direct_chat_id: row.direct_chat_id } :
        row.project_id && row.channel_id ? { project_id: row.project_id, channel_id: row.channel_id } : undefined;
      const place = row.direct_chat_id ? `私聊 ${row.channel_name || row.direct_chat_id}` :
        row.channel_id && `#${row.channel_name || row.channel_id}`;
      const source = [row.project_name || row.project_id, place].filter(Boolean).join(" / ");
      const jump = (id: string, label: string) => origin && onMessageJump && <Button type="button" variant="link" className="usage-link"
        onClick={() => onMessageJump({ ...origin, message_id: id })}>{label}</Button>;
      return <div key={row.id} className="usage-record">
        <Disclosure variant="plain" label={<>
          <span className="usage-subject">
            <strong>{row.member_name || row.bot_id || row.member_id} {row.model || "未报告模型"}</strong>
            <small>{source} {kinds[row.kind]}</small>
          </span>
          <span className="usage-amount">
            <strong>{count(totalTokens(row))} Token</strong>
            <small>{bases[row.cost_basis]}{row.cost_basis !== "unknown" &&
              (Number.isFinite(row.cost_usd) ? " " + money(row.cost_usd) : " 未提供")}</small>
          </span>
        </>}>
          <div className="usage-detail">
            <TokenBreakdown value={row} unknownWrites={row.cache_write_unknown ? 1 : 0} />
            {row.cache_write_unknown && <small>缓存写入未拆分，已计入输入。</small>}
            <p><Button type="button" variant="link" className="usage-time" data-tip={row.time} data-tip-on-click aria-description={row.time}>
              <time dateTime={row.time}>{formatDateTime(row.time)}</time>
            </Button> {row.provider_id}</p>
            {row.account_name && <p>账号 {row.account_name}</p>}
            {row.task_id && <p>任务 {row.task_title || row.task_id}</p>}
            <p>会话 <code>{row.session_id}</code></p>
            {row.run_id && <p>运行 <code>{row.run_id}</code></p>}
            {row.reply_message_id && jump(row.reply_message_id, "查看答复")}
          </div>
        </Disclosure>
        {row.message_id && jump(row.message_id, "定位消息")}
      </div>;
    })}
  </div>;
}
