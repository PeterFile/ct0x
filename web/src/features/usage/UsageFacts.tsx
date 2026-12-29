import { useState, type ReactNode } from "react";
import { totalTokens, type UsageRow, type UsageTokens, type UsageTotals } from "../../api/usage";
import { Disclosure } from "../../ui/Accordion";
import { Button } from "../../ui/Button";
import { TechnicalFacts, TimeHint } from "../../ui/RecordDisplay";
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

export function TokenBreakdown({ value, unknownWrites = 0 }: { value: UsageTokens; unknownWrites?: number }) {
  const segments = tokenParts(value, unknownWrites);
  return <dl className="usage-numbers" aria-label="Token 构成">
    {segments.map(({ name: label, value: part }) => {
      const amount = part === undefined ? "未知" : count(part);
      return <div key={label} data-long={amount.length > 14 || undefined}>
        <dt>{label}</dt>
        <dd>{amount}</dd>
      </div>;
    })}
  </dl>;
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
  if (!supplied.length) return null;
  return <dl className="usage-costs" aria-label="费用">
    {supplied.map(([label, , amount]) => {
      const text = money(amount);
      return <div key={label} data-long={text.length > 14 || undefined}>
        <dt>{label}</dt>
        <dd>{text}</dd>
      </div>;
    })}
    {totals.unknown_costs > 0 && <div className="usage-unknown">
      <dt>费用未知</dt>
      <dd>{count(totals.unknown_costs)} 条</dd>
    </div>}
  </dl>;
}

export function UsageSummary({ totals, showTotal = true, breakdown }: { totals: UsageTotals; showTotal?: boolean; breakdown?: ReactNode }) {
  const amount = count(totalTokens(totals));
  const callsText = [
    totals.calls > 0 && `${count(totals.calls)} 次调用`,
    totals.aggregates > 0 && `${count(totals.aggregates)} 条汇总`,
  ].filter(Boolean).join(" ") || "0 次调用";
  const notes = [
    totals.unknown_cache_writes > 0 ? `${count(totals.unknown_cache_writes)} 条记录未拆分缓存写入，已计入输入。` : "",
    ...turnCostNotes(totals.turn_costs),
  ].filter(Boolean);
  if (breakdown) {
    return <div className="usage-summary" role="group" aria-label="累计用量">
      <div className="usage-overview">
        {showTotal && <dl><div data-long={amount.length > 14 || undefined}><dt>总 Token</dt><dd>{amount}</dd></div></dl>}
        <span>{callsText}</span>
      </div>
      {breakdown}
      <Costs totals={totals} />
      {notes.map(note => <small key={note}>{note}</small>)}
    </div>;
  }
  return <div className="usage-summary" role="group" aria-label="累计用量">
    <div className="usage-strip">
      {showTotal ? <div className="usage-total" data-long={amount.length > 14 || undefined}>
        <span className="usage-metric-label">总 Token</span>
        <strong className="usage-total-value">{amount}</strong>
        <span className="usage-calls">{callsText}</span>
      </div> : <div className="usage-overview">
        <span>{callsText}</span>
      </div>}
      <TokenBreakdown value={totals} unknownWrites={totals.unknown_cache_writes} />
      <Costs totals={totals} />
    </div>
    {notes.length > 0 && <div className="usage-notes">
      {notes.map(note => <small key={note}>{note}</small>)}
    </div>}
  </div>;
}

export function UsageRecords({ rows, onMessageJump, defaultLimit }: {
  rows: UsageRow[];
  onMessageJump?: PanelContext["onMessageJump"];
  defaultLimit?: number;
}) {
  const [expandedFor, setExpandedFor] = useState<readonly UsageRow[]>();
  const showAll = expandedFor === rows;
  const visible = defaultLimit && !showAll ? rows.slice(0, defaultLimit) : rows;
  const hidden = rows.length - visible.length;
  return <div className="usage-records">
    {visible.map(row => {
      const origin = row.direct_chat_id ? { direct_chat_id: row.direct_chat_id } :
        row.project_id && row.channel_id ? { project_id: row.project_id, channel_id: row.channel_id } : undefined;
      const project = row.project_name || row.project_id;
      const place = row.direct_chat_id ? `私聊 ${row.channel_name || row.direct_chat_id}` :
        row.channel_id ? `#${row.channel_name || row.channel_id}` : "";
      const kindLabel = row.kind === "call" ? "" : kinds[row.kind];
      const costText = row.cost_basis === "unknown"
        ? ""
        : `${bases[row.cost_basis]} ${Number.isFinite(row.cost_usd) ? money(row.cost_usd) : "未提供"}`;
      const jump = (id: string, label: string) => origin && onMessageJump && <Button type="button" variant="link" className="usage-link"
        onClick={() => onMessageJump({ ...origin, message_id: id })}>{label}</Button>;
      const hasMeta = Boolean(project || place || kindLabel);
      const hasActions = Boolean((row.message_id || row.reply_message_id) && origin && onMessageJump);
      return <div key={row.id} className="usage-record">
        <Disclosure variant="plain" label={<>
          <span className="usage-subject">
            <strong>{row.member_name || row.bot_id || row.member_id} {row.model || "未报告模型"}</strong>
            {hasMeta && <small className="usage-meta">
              {project && <span>{project}</span>}
              {place && <span>{place}</span>}
              {kindLabel && <span>{kindLabel}</span>}
            </small>}
          </span>
          <span className="usage-amount">
            <strong>{count(totalTokens(row))} Token</strong>
            {costText && <small>{costText}</small>}
          </span>
        </>}>
          <div className="usage-detail">
            <TokenBreakdown value={row} unknownWrites={row.cache_write_unknown ? 1 : 0} />
            {row.cache_write_unknown && <small>缓存写入未拆分，已计入输入。</small>}
            <div className="usage-detail-meta">
              <TimeHint at={row.time} className="usage-time" />
              {row.provider_id && <span>{row.provider_id}</span>}
              {row.account_name && <span>账号 {row.account_name}</span>}
              {row.task_id && <span>任务 {row.task_title || row.task_id}</span>}
            </div>
            {hasActions && <div className="usage-record-actions">
              {row.message_id && jump(row.message_id, "定位消息")}
              {row.reply_message_id && jump(row.reply_message_id, "查看答复")}
            </div>}
            <TechnicalFacts rows={[
              ["会话 ID", row.session_id],
              ["运行 ID", row.run_id],
            ]} />
          </div>
        </Disclosure>
      </div>;
    })}
    {hidden > 0 && <div className="usage-records-more">
      <Button type="button" variant="secondary" size="sm" onClick={() => setExpandedFor(rows)}>显示更多</Button>
    </div>}
  </div>;
}
