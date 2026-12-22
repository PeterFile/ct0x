import { useId, useState } from "react";
import { Icon } from "../../Icon";
import type { AgentRun } from "../../api/types";
import { publicModel } from "./models";
import type { collaborationTrace, runTrace } from "./trace";

type Trace = ReturnType<typeof runTrace> | ReturnType<typeof collaborationTrace>;

function Metric({ label, value, unit = "次" }: { label: string; value: string; unit?: string }) {
  return <div><dt>{label}</dt>
    <dd aria-label={value.startsWith("≥ ") ? "至少 " + value.slice(2) + " " + unit : undefined}>{value}</dd>
  </div>;
}

export function TraceUsage({ trace, run }: { trace: Trace; run?: AgentRun }) {
  const [expanded, setExpanded] = useState(false);
  const breakdown = useId();
  const overview = "choices" in trace;
  const measurement = overview ? undefined : trace.measurement;
  const { counts } = trace;
  const { stats } = counts;
  const usage = stats?.usage;
  const coverage = [
    overview && trace.relationsIncomplete && "协作范围待核对",
    (stats?.incomplete_usage_runs || run?.receipt?.accounting?.complete === false) && "用量缺报",
    (stats?.incomplete_tool_runs || run?.receipt?.tools_cropped || run?.active_tools_cropped) && "工具记录缺失",
    (run?.receipt?.phases_cropped || run?.active_phases_cropped) && "阶段记录截断",
    run?.activity_next_cursor && "另有更早的活动",
  ].filter(Boolean);
  const incomplete = !!trace.partial || !!measurement?.usage_calls_cropped || coverage.length > 0;
  const allZero = stats && !incomplete && stats.incomplete_tool_runs === 0 && stats.incomplete_usage_runs === 0 &&
    stats.failed_runs === 0 && stats.failed_tools === 0 && !trace.errors.length;
  const failures = <>
    {stats && <Metric label="工具失败" value={counts.failedTools} />}
    {stats && <Metric label={overview ? "失败轮次" : "运行失败"} value={counts.failedRuns} unit="轮" />}
    {!overview && <Metric label="失败步骤" value={String(trace.errors.length)} unit="项" />}
  </>;
  return <div className="trace-usage">
    <dl className="trace-metrics" aria-label={overview ? "协作全程用量" : "本轮用量"}>
      <Metric label={overview ? "全程耗时" : "本轮耗时"} value={trace.time} />
      <div className="trace-total" data-long={counts.total.length > 7}>
        <dt>Token</dt><dd>{counts.total}</dd>
        <dd><button type="button" className="button-link" aria-controls={breakdown} aria-expanded={expanded}
          onClick={() => setExpanded(value => !value)}>用量构成<Icon name="down" size={12} /></button></dd>
      </div>
      <Metric label="模型调用" value={counts.calls} />
      <Metric label="工具调用" value={counts.tools} />
    </dl>
    <dl className="trace-parts" id={breakdown} aria-label="用量构成" hidden={!expanded}>
      <Metric label="输入" value={counts.input} unit="Token" />
      <Metric label="输出" value={counts.output} unit="Token" />
      <Metric label="缓存读取" value={counts.read} unit="Token" />
      <Metric label="缓存写入" value={counts.write} unit="Token" />
    </dl>
    {(usage?.unknown_cache_writes || (!stats && counts.total !== "未知" && run?.receipt?.accounting?.cache_write_tokens == null)) ?
      <p className="trace-note">未拆分的缓存写入已计入输入。</p> : null}
    {counts.write === "未知" && counts.total !== "未知" && !usage?.unknown_cache_writes &&
      (stats || run?.receipt?.accounting?.cache_write_tokens != null) && <p className="trace-note">缓存写入量未知。</p>}
    {!!usage?.aggregates && <p className="trace-note">{overview || usage.calls ?
      "包含 " + usage.aggregates + " 条整轮汇总，未推算调用次数。" :
      publicModel(measurement?.model) + " · 仅有整轮用量，未提供逐次调用记录。"}</p>}
    <div className="trace-billing-row">
      <dl className="trace-billing">
        <div><dt>费用</dt><dd>{counts.costs.map((cost, index) => <span key={index}>{cost}</span>)}</dd></div>
        {overview && <Metric label="成员" value={String(trace.members)} unit="人" />}
        {!allZero && failures}
      </dl>
      {allZero && <details className="trace-success">
        <summary>未记录失败</summary>
        <dl>{failures}</dl>
      </details>}
    </div>
    {counts.notes.map(note => <p key={note} className="trace-note">{note}</p>)}
    {measurement?.usage_calls_cropped && <p className="trace-warning">逐次明细已截断，统计包含本轮全部已记录用量。</p>}
    {(trace.partial || !!coverage.length) && <p className="trace-warning">
      <span>记录不完整，统计仅含已记录的内容。</span>
      {!!coverage.length && <span>{coverage.join(" · ")}</span>}
    </p>}
  </div>;
}
