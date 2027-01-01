import { t } from "../../i18n/ops";
import { useState } from "react";
import type { AgentRun } from "../../api/types";
import { totalTokens, type UsageTotals } from "../../api/usage";
import { AlertBanner } from "../../ui/Alert";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { Disclosure } from "../../ui/Accordion";
import { exactTokens, formatShortDateTime, formatTokens, statusTone, tokenHint } from "../../ui/format";
import { Data } from "../../ui/ReadState";
import { TimeHint } from "../../ui/RecordDisplay";
import { query, usePage, type PanelContext } from "./shared";
import { runStates } from "./tasks";
import "./session-logs.css";

const sessionLogsPath = "/api/v1/me/session-logs";

interface SessionLog extends Pick<AgentRun, "id" | "member_id" | "member_name" | "project_id" | "channel_id" |
  "session_id" | "task_id" | "reply_message_id" | "created_at" | "state"> {
  first_run_id: string;
  started_at: string;
  project_name: string;
  channel_name: string;
  task_title?: string;
  native: boolean;
  provider_id: string;
  model?: string;
  preview?: string;
  message_id?: string;
  rounds: number;
  failed_rounds: number;
  failed_tools?: boolean;
  incomplete_usage_runs?: number;
  usage: UsageTotals;
}

function subject(log: SessionLog) {
  return log.task_title || log.preview || (log.task_id ? t("任务会话") : t("频道聊天"));
}

function tokens(log: SessionLog, format = formatTokens) {
  if (!log.usage?.calls && !log.usage?.aggregates) return t("用量暂不可用");
  const total = totalTokens(log.usage);
  if (log.incomplete_usage_runs && !total) return t("用量暂不可用");
  return log.incomplete_usage_runs ? t("至少 {0} Token", format(total)) : t("{0} Token", format(total));
}

function usageHint(log: SessionLog) {
  if (log.usage?.calls || log.usage?.aggregates) return tokenHint(totalTokens(log.usage), tokens(log, exactTokens));
}

function Activity({ log }: { log: SessionLog }) {
  return <span className="log-activity">
    <Badge size="sm" data-tone={statusTone(log.state)}>{runStates[log.state] ?? t("状态未知")}</Badge>
    {log.failed_rounds > 0 && log.rounds > 1 && <Badge size="sm" data-tone="danger">{t("{0} 轮异常", log.failed_rounds)}</Badge>}
    {log.failed_tools && <Badge size="sm" data-tone="danger">{t("有操作失败")}</Badge>}
  </span>;
}

function SessionRow({ log }: { log: SessionLog }) {
  return <span className="log-row">
    <span className="log-copy">
      <strong>{subject(log)}</strong>
      <span className="log-metrics">
        <span>{[!log.native && t("无原生标识"), log.model || log.provider_id].filter(Boolean).join(" ")}</span>
        <span>{t("{0} 轮", log.rounds)} {tokens(log)}</span>
      </span>
    </span>
    <span className="log-end">
      <Activity log={log} />
      <time dateTime={log.created_at}>{formatShortDateTime(log.created_at)}</time>
    </span>
  </span>;
}

type LogProps = { log: SessionLog; context: PanelContext };

function RoundList({ log, context }: LogProps) {
  const grouped = log.rounds > 1;
  const anchor = log.project_id && log.channel_id && log.session_id && log.first_run_id;
  const rounds = usePage<SessionLog>(context, grouped && anchor ? query(sessionLogsPath, {
    project_id: log.project_id, channel_id: log.channel_id, session_id: log.session_id, anchor_run_id: log.first_run_id, limit: "10",
  }) : "", undefined, true, t("更早的轮次"), undefined, t("会话轮次分页"));
  if (grouped && !anchor) return <p role="alert">{t("缺少会话或首轮标识，无法核对轮次。")}</p>;
  const items = grouped ? rounds.data?.items : [log];
  if (items?.some(item => !item.id || item.project_id !== log.project_id || item.channel_id !== log.channel_id ||
      item.member_id !== log.member_id || item.session_id !== log.session_id || item.rounds !== 1)) {
    return <>
      <AlertBanner size="sm" variant="danger" title={t("轮次与当前会话不符。")}
        action={grouped ? { label: t("重新读取会话轮次"), onClick: rounds.retry, disabled: rounds.loading } : undefined} />
      {rounds.firstControl}
    </>;
  }
  if (!items && rounds.before && rounds.error) return <>
    <Data {...rounds} label={t("会话轮次")}>{null}</Data>
    {rounds.controls}
  </>;
  return <Data {...rounds} data={items} label={t("会话轮次")}>
    <ol className="log-rounds" aria-label={t("会话轮次")}>
      {items?.map(item => {
        const { project_id, channel_id } = item;
        const jump = (message_id: string | undefined, text: string) => message_id && channel_id && context.onMessageJump &&
          <Button type="button" variant="link" onClick={() => context.onMessageJump?.({ project_id, channel_id, message_id })}>{text}</Button>;
        const row = <>
          <span className="log-copy">
            <strong>{item.preview || subject(item)}</strong>
            <span className="log-metrics">
              <TimeHint at={item.created_at} className="log-time" empty={t("未记录")} />
              <span {...usageHint(item)}>{tokens(item)}</span>
            </span>
          </span>
          <Activity log={item} />
        </>;
        return <li key={item.id}>
          <div className="log-round">{row}</div>
          <div className="log-links">{jump(item.message_id, t("定位消息"))}{jump(item.reply_message_id, t("查看答复"))}</div>
        </li>;
      })}
    </ol>
    {items && !items.length && <EmptyState compact announce={false} variant="no-results" title={t("暂无可查看的轮次。")} />}
    {rounds.controls}
  </Data>;
}

function SidebarLog({ log, context }: LogProps) {
  const [open, setOpen] = useState(false);
  return <Disclosure variant="plain" className="log-entry" summaryProps={usageHint(log)} open={open} onOpenChange={setOpen} label={<SessionRow log={log} />}>
    {open && <RoundList context={context} log={log} />}
  </Disclosure>;
}

export function SidebarLogs({ context, sessionID, memberID }: { context: PanelContext; sessionID: string; memberID: string }) {
  const logs = usePage<SessionLog>(context, query(sessionLogsPath, { ...context.scope, session_id: sessionID, limit: "5" }),
    undefined, true, t("更早的会话"), undefined, t("会话日志分页"));
  const mismatch = logs.data?.items.some(log => !log.id || log.session_id !== sessionID || log.member_id !== memberID ||
    log.channel_id !== context.scope?.channel_id || log.project_id !== context.scope?.project_id);
  return <section className="session-logs" aria-label={t("会话日志")}>
    <h4>{t("会话日志")}</h4>
    <Data {...logs} label={t("会话日志")} data={mismatch ? undefined : logs.data} error={mismatch ? t("返回的日志与当前会话不符。") : logs.error}>
      {logs.data?.items.map(log => <SidebarLog key={log.first_run_id} context={context} log={log} />)}
      {!logs.data?.items.length && <EmptyState compact announce={false} variant="no-results" className="session-note" title={t("暂无运行记录。")} />}
      {logs.controls}
    </Data>
    {(mismatch || (!logs.data && logs.error)) && logs.firstControl}
  </section>;
}
