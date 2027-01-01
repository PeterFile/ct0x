import { getLocale } from "../../i18n";
import { t } from "../../i18n/ui";
import type { AgentRun } from "../../api/types";
import { tokenReading } from "../../ui/format";
import { publicModel } from "./models";
import { duration, type collaborationTrace, type runTrace, type TraceReplayMetrics } from "./trace";

type Trace = ReturnType<typeof runTrace> | ReturnType<typeof collaborationTrace>;
export type { TraceReplayMetrics };

function Metric({ label, value, unit, tone, tick }: { label: string; value: string; unit?: "项" | "人"; tone?: "danger"; tick?: boolean }) {
  const description = value === "≥ 1" && !unit ? t("至少 1 次") :
    value === "≥ 1" && unit === "项" ? t("至少 1 项") :
    value.startsWith("≥ ") ? t("至少 {0} {1}", value.slice(2), t(unit ?? "次")) : undefined;
  return <div>
    <dt>{label}</dt>
    <dd data-tone={tone} aria-label={description}>
      {tick ? <span key={value} className="trace-metric-tick">{value}</span> : value}
    </dd>
  </div>;
}

function TokenMetric({ label, value, incomplete }: { label: string; value?: number; incomplete: boolean }) {
  const { text, hint } = tokenReading(value, incomplete);
  return <div>
    <dt>{label}</dt>
    <dd {...hint}>{text}</dd>
  </div>;
}

function failureCount(trace: Trace, overview: boolean) {
  const { stats } = trace.counts;
  if (stats && (!Number.isSafeInteger(stats.failed_tools) || stats.failed_tools < 0 ||
    !Number.isSafeInteger(stats.failed_runs) || stats.failed_runs < 0)) return t("未知");
  const total = overview ? (stats?.failed_runs ?? 0) + (stats?.failed_tools ?? 0) :
    Math.max(trace.errors.length, stats ? stats.failed_tools + stats.failed_runs : 0);
  if (stats && stats.incomplete_tool_runs > 0) return total > 0 ? "≥ " + total.toLocaleString(getLocale()) : t("未知");
  return total.toLocaleString(getLocale());
}

export function TraceUsage({ trace, run, replay }: { trace: Trace; run?: AgentRun; replay?: TraceReplayMetrics }) {
  const overview = "choices" in trace;
  const measurement = overview ? undefined : trace.measurement;
  const { counts } = trace;
  const { stats } = counts;
  const usage = stats?.usage;
  const incomplete = !!stats?.incomplete_usage_runs || run?.receipt?.accounting?.complete === false;
  const coverage = [
    overview && trace.relationsIncomplete && t("协作范围待核对"),
    incomplete && t("用量缺报"),
    (stats?.incomplete_tool_runs || run?.receipt?.tools_cropped || run?.active_tools_cropped) && t("工具记录缺失"),
    (run?.receipt?.phases_cropped || run?.active_phases_cropped) && t("阶段记录截断"),
    run?.activity_next_cursor && t("另有更早的活动"),
  ].filter(Boolean);
  const timeValue = replay ? duration(replay.elapsed) : trace.time;
  const costsValue = replay?.costs ?? counts.costs;
  const totalValue = replay?.total ?? trace.replaySource.totalTokens;
  const readValue = replay?.read ?? trace.replaySource.cacheRead;
  const callsValue = replay?.calls ?? counts.calls;
  const toolsValue = replay?.tools ?? counts.tools;
  const failedValue = replay ? replay.errors.toLocaleString(getLocale()) : failureCount(trace, overview);
  const membersValue = replay?.members !== undefined ? String(replay.members) : String(overview ? trace.members : 0);
  const failedTone = replay ? (replay.errors > 0 ? "danger" : undefined) :
    (failedValue !== "0" && failedValue !== t("未知") ? "danger" : undefined);
  const hasNotes = !!usage?.aggregates || counts.notes.length > 0 || !!measurement?.usage_calls_cropped ||
    !!trace.partial || coverage.length > 0;
  const live = !!replay;
  return <div className="trace-usage" data-replaying={live || undefined}>
    <dl className="trace-metrics" aria-label={overview ? t("协作全程用量") : t("本轮用量")}>
      <Metric label={overview ? t("全程耗时") : t("本轮耗时")} value={timeValue} />
      <div className="trace-cost" data-multi={counts.costs.length > 1 || undefined}>
        <dt>{t("费用")}</dt>
        <dd>{costsValue.map((cost, index) => <span key={index}>{cost}</span>)}</dd>
      </div>
      <TokenMetric label="Token" value={totalValue} incomplete={incomplete} />
      <TokenMetric label={t("缓存读取")} value={readValue} incomplete={incomplete} />
      <Metric label={t("模型调用")} value={callsValue} tick={live} />
      <Metric label={t("工具调用")} value={toolsValue} tick={live} />
      <Metric label={t("失败")} value={failedValue} unit="项" tone={failedTone} tick={live} />
      {overview && <Metric label={t("成员")} value={membersValue} unit="人" tick={live} />}
    </dl>
    {hasNotes && <div className="trace-usage-notes">
      {!!usage?.aggregates && <p className="trace-note">{overview || usage.calls ?
        t("包含 {0} 条整轮汇总，未推算调用次数。", usage.aggregates) :
        t("{0} 仅有整轮用量，未提供逐次调用记录。", publicModel(measurement?.model))}</p>}
      {counts.notes.map(note => <p key={note} className="trace-note">{note}</p>)}
      {measurement?.usage_calls_cropped && <p className="trace-warning">{t("逐次明细已截断，统计包含本轮全部已记录用量。")}</p>}
      {(trace.partial || !!coverage.length) && <p className="trace-warning">
        <span>{t("记录不完整，统计仅含已记录的内容。")}</span>
        {!!coverage.length && <span>{coverage.join(" ")}</span>}
      </p>}
    </div>}
  </div>;
}
