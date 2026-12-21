import { totalTokens, type UsageRow, type UsageTokens, type UsageTotals } from "../../api/usage";
import { formatDateTime } from "../../ui/format";
import type { PanelContext } from "../operations/shared";
import { money, turnCostNotes } from "./costs";
import "./usage.css";

const number = new Intl.NumberFormat("zh-CN");
const kinds = { call: "模型调用", turn: "整轮汇总", compaction: "会话压缩" };
const bases = { actual: "实际", estimated: "估算", subscription: "订阅等价", unknown: "费用未知" };

export const count = number.format;

export function TokenBreakdown({ value, unknownWrites = 0, bar = false }: { value: UsageTokens; unknownWrites?: number; bar?: boolean }) {
  const total = totalTokens(value);
  const segments = [value.input, value.output, value.cache_read, value.cache_write];
  return <>
    {bar && total > 0 && <div className="usage-bar" aria-hidden="true">
      {segments.map((amount, index) => amount > 0 && <span key={index} data-segment={index} style={{ flexGrow: amount }} />)}
    </div>}
    <dl className="usage-numbers">
      <div className="ui-card usage-kpi"><dt>输入</dt><dd>{count(value.input)}</dd></div>
      <div className="ui-card usage-kpi"><dt>输出</dt><dd>{count(value.output)}</dd></div>
      <div className="ui-card usage-kpi"><dt>缓存读取</dt><dd>{count(value.cache_read)}</dd></div>
      <div className="ui-card usage-kpi"><dt>缓存写入</dt><dd>{unknownWrites && !value.cache_write ? "未知" : count(value.cache_write)}</dd></div>
    </dl>
  </>;
}

export function UsageSummary({ totals, showTotal = true }: { totals: UsageTotals; showTotal?: boolean }) {
  return <div className="usage-summary" role="group" aria-label="累计用量">
    <div className="ui-card usage-overview">
      {showTotal && <div><strong>{count(totalTokens(totals))}</strong> Token</div>}
      <span>{count(totals.calls)} 次调用 · {count(totals.aggregates)} 条汇总</span>
    </div>
    <TokenBreakdown value={totals} unknownWrites={totals.unknown_cache_writes} bar />
    {!!totals.unknown_cache_writes && <small>{count(totals.unknown_cache_writes)} 条记录未拆分缓存写入，已计入输入。</small>}
    <dl className="usage-numbers usage-costs">
      <div className="ui-card usage-kpi"><dt>实际费用</dt><dd>{totals.actual_costs ? money(totals.actual_usd) : "未提供"}</dd></div>
      <div className="ui-card usage-kpi"><dt>估算费用</dt><dd>{totals.estimated_costs ? money(totals.estimated_usd) : "未提供"}</dd></div>
      <div className="ui-card usage-kpi"><dt>订阅等价</dt><dd>{totals.subscription_costs ? money(totals.subscription_usd) : "未提供"}</dd></div>
      <div className="ui-card usage-kpi"><dt>费用未知</dt><dd>{count(totals.unknown_costs)} 条</dd></div>
    </dl>
    {turnCostNotes(totals.turn_costs).map(note => <small key={note}>{note}</small>)}
  </div>;
}

export function UsageRecords({ rows, onMessageJump }: { rows: UsageRow[]; onMessageJump?: PanelContext["onMessageJump"] }) {
  return <div className="usage-records">
    {rows.map(row => {
      const jump = (id: string, label: string) => onMessageJump && <button type="button" className="usage-link"
        onClick={() => onMessageJump({ project_id: row.project_id, channel_id: row.channel_id, message_id: id })}>{label}</button>;
      return <div key={row.id} className="usage-record">
        <details>
          <summary>
            <span className="usage-subject">
              <strong>{row.member_name} · {row.model || "未报告模型"}</strong>
              <small>{row.project_name} / #{row.channel_name} · {kinds[row.kind]}</small>
            </span>
            <span className="usage-amount">
              <strong>{count(totalTokens(row))} Token</strong>
              <small>{bases[row.cost_basis]}{row.cost_usd !== undefined && " " + money(row.cost_usd)}</small>
            </span>
          </summary>
          <div className="usage-detail">
            <TokenBreakdown value={row} unknownWrites={row.cache_write_unknown ? 1 : 0} />
            {row.cache_write_unknown && <small>缓存写入未拆分，已计入输入。</small>}
            <p><time dateTime={row.time} title={row.time}>{formatDateTime(row.time)}</time> · {row.provider_id}</p>
            {row.account_name && <p>账号 · {row.account_name}</p>}
            {row.task_id && <p>任务 · {row.task_title || row.task_id}</p>}
            <p>会话 · <code>{row.session_id}</code></p>
            {row.run_id && <p>运行 · <code>{row.run_id}</code></p>}
            {row.reply_message_id && jump(row.reply_message_id, "查看答复")}
          </div>
        </details>
        {row.message_id && jump(row.message_id, "定位消息")}
      </div>;
    })}
  </div>;
}
