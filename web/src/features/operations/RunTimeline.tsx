import { t } from "../../i18n/ops";
import { useId, useState, type ReactNode, type RefObject } from "react";
import { Icon } from "../../Icon";
import { publicTool } from "../../api/liveActivity";
import type { AgentRun, RunActivity } from "../../api/types";
import { AlertBanner } from "../../ui/Alert";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { formatDateTime, statusTone } from "../../ui/format";
import { CursorPagination } from "../../ui/Pagination";
import { Facts } from "../../ui/RecordDisplay";
import { toolAction } from "../toolAction";
import { RecordText } from "./CollaborationRecord";
import { id, query, useRead, type PanelContext } from "./shared";
import { runStates } from "./tasks";
import "./run-timeline.css";

type Entry = {
  id: string;
  title: string;
  at?: string;
  state?: string;
  stateKey?: string;
  content?: string;
  preview?: string;
  summary?: string;
  evidence?: ReactNode;
};

const toolStates = {
  get pending() { return t("等待执行"); },
  get running() { return t("进行中"); },
  get succeeded() { return t("操作成功"); },
  get failed() { return t("操作失败"); },
};

const firstReview = "整体交付尚未确认。请对照用户原始需求和已有报告，补派或接手遗漏的工作，集成并验证。已完成的部分无需重做。交回完整结果或说明阻塞原因。";
const reviewTasks = "请核对未交付部分，重新分派或直接接手，完成集成验证后交回整体结果。";

function triggerPreview(run: AgentRun, source: NonNullable<AgentRun["trigger"]>) {
  if (!run.task_id || source.task_id !== run.task_id || source.project_id !== run.project_id ||
      source.channel_id !== run.channel_id || !source.content) return;
  if (source.source_kind === "member") {
    const text = Array.from(source.content);
    return text.length > 100 ? text.slice(0, 100).join("") + "…" : undefined;
  }
  if (source.source_kind !== "platform" || source.sender_id !== "platform" || source.subarea_id !== run.task_id) return;
  if (source.content === firstReview && /^delivery-followup:[^:]+:[1-9]\d*$/.test(run.wakeup_id)) {
    return t("整体交付未确认，已发起首次核对。");
  }
  if (!/^delegation-batch-.+$/.test(run.wakeup_id)) return;
  const match = source.content.match(/^委派结果已汇总，已交回 (0|[1-9]\d*) 项，共 ([1-9]\d*) 项。(至少一项执行失败。)?(有执行结束后缺少正式交回。)?([\s\S]*)$/);
  if (!match) return;
  const [, count, total, failed, missing, next] = match;
  if (!Number.isSafeInteger(Number(total)) || Number(count) > Number(total)) return;
  const summary = t("本批委派已交回 {0} 项，共 {1} 项。", count, total);
  if (!failed && !missing) return !next && total === count ? summary : undefined;
  if (!next.startsWith(reviewTasks)) return;
  const questions = next.slice(reviewTasks.length);
  const marker = "\n尚未交回：";
  if (questions && (!questions.startsWith(marker) || questions.split(marker).length - 1 !== Number(total) - Number(count))) return;
  return summary + (failed ? t("\n至少一项执行失败。") : "") + (missing ? t("\n有分工已结束，尚未正式交回报告。") : "") +
    questions.replaceAll(marker, t("\n尚未交回 "));
}

function timed(entry: Entry) {
  const at = entry.at;
  const date = at && new Date(at);
  if (!at || !date || !(date.getUTCFullYear() > 1)) return { ...entry, ms: Infinity, fraction: 0, stamp: undefined };
  const full = formatDateTime(at);
  const split = full.lastIndexOf(" ");
  const fraction = at.match(/\.(\d+)/)?.[1].padEnd(9, "0").slice(3, 9);
  return {
    ...entry, ms: date.getTime(), fraction: Number(fraction ?? 0),
    stamp: { full, day: full.slice(0, split), time: full.slice(split + 1) },
  };
}

function records(run: AgentRun, page?: RunActivity) {
  const entries: Entry[] = [{ id: "created", title: t("运行已登记"), at: run.created_at }];
  if (run.trigger) {
    const preview = triggerPreview(run, run.trigger);
    entries.push({ id: "trigger", title: t("触发消息"), at: run.trigger.created_at, preview,
      content: preview ? undefined : run.trigger.content,
      evidence: preview && <p className="ops-prose">{run.trigger.content}</p> });
  }
  if (run.accepted_at) entries.push({ id: "accepted", title: t("执行器已接收输入"), at: run.accepted_at });
  if (run.cancel_requested_at) entries.push({ id: "cancel", title: t("已请求取消"), at: run.cancel_requested_at });
  for (const message of [...(page?.messages ?? [])].reverse()) {
    entries.push({ id: "message-" + message.id, title: t("成员发言"), at: message.created_at, content: message.content });
  }
  for (const raw of run.receipt?.tools ?? run.active_tools ?? []) {
    const tool = publicTool(raw);
    const platform = tool.source === "platform" || !!tool.operation;
    const { name, detail } = toolAction(tool);
    const title = (platform ? tool.name : name) || t("调用工具");
    const identifier = platform ? tool.operation : raw.name;
    entries.push({
      id: "tool-" + tool.index, title, at: raw.pending_at ?? raw.started_at ?? raw.finished_at,
      state: raw.uncertain ? t("结果待核对") : toolStates[tool.state],
      stateKey: raw.uncertain ? "uncertain" : tool.state,
      summary: detail !== title ? detail : undefined,
      evidence: <Facts rows={[
        [t("来源"), platform ? t("平台协作") : tool.source === "native" ? t("原生工具") : t("来源未记录")],
        [t("调用序号"), tool.index], [t("工具标识"), identifier && <code>{identifier}</code>],
      ]} />,
    });
  }
  if (run.public_explanation) entries.push({ id: "explanation", title: t("可公开说明"), at: run.public_explanation_at, content: run.public_explanation });
  if (run.reply) entries.push({ id: "reply", title: t("已发送答复"), at: run.reply.created_at, content: run.reply.content });
  const receipt = run.receipt;
  if (receipt) {
    const text = receipt.text !== run.reply?.content ? receipt.text : undefined;
    const inspect = !!text && receipt.state === "succeeded";
    entries.push({ id: "receipt", title: t("执行回执"), at: receipt.finished_at,
      state: runStates[receipt.state], stateKey: receipt.state, content: inspect ? undefined : text,
      evidence: inspect ? <pre>{text}</pre> : undefined });
  }
  if (run.reconciliation) {
    const { audit_id, mode, created_at, process } = run.reconciliation;
    entries.push({
      id: "reconciled", title: t("执行对账"), at: created_at, state: runStates[run.state], stateKey: run.state, content: run.reason,
      evidence: <Facts rows={[
        [t("审计 ID"), <code>{audit_id}</code>],
        [t("对账方式"), mode === "secondary_write_hash_confirmed" ? t("二级对账 核对原生执行变更") : t("一级对账 核验进程")],
        ["PID", process.pid], ["PGID", process.pgid], ["Boot ID", <code>{process.boot_id}</code>],
      ]} />,
    });
  } else if (run.state === "aborted_after_crash") {
    entries.push({ id: "recovery", title: t("重启恢复（未启动）"), at: run.updated_at,
      state: runStates[run.state], stateKey: run.state, content: run.reason });
  }
  return entries.map(timed).sort((a, b) => a.ms - b.ms || a.fraction - b.fraction);
}

function EventRow({ entry, showDay }: { entry: ReturnType<typeof timed>; showDay: boolean }) {
  const [open, setOpen] = useState(false);
  const evidence = useId();
  const { stamp, content } = entry;
  return <li>
    <div className="run-event">
      {stamp ? <Button type="button" variant="link" className="run-time" aria-label={t("发生于 {0}", stamp.full)}
        data-tip={entry.at} data-tip-on-click>
        <time dateTime={entry.at}>{showDay ? stamp.full : stamp.time}</time>
      </Button> : <span className="run-time">{t("未记录时间")}</span>}
      {entry.state && <Badge className="run-result" size="sm" data-state={entry.stateKey} data-tone={statusTone(entry.stateKey)}>{entry.state}</Badge>}
      {entry.evidence ? <Button type="button" variant="link" className="run-evidence" aria-expanded={open} aria-controls={evidence}
        onClick={() => setOpen(previous => !previous)}>
        {entry.title}<Icon name="down" size={14} />
      </Button> : <strong>{entry.title}</strong>}
      {entry.summary && <span className="run-tool-summary">{entry.summary}</span>}
    </div>
    {entry.evidence && <div id={evidence} className="run-evidence-body" hidden={!open}>{entry.evidence}</div>}
    {entry.preview && !open && <p className="ops-prose run-trigger-preview">{entry.preview}</p>}
    {content && (content.length > 100 || content.split("\n", 7).length > 6 ?
      <RecordText text={content} /> : <p className="ops-prose">{content}</p>)}
  </li>;
}

export function RunTimeline({ run, context, heading }: {
  run: AgentRun; context: PanelContext; heading: RefObject<HTMLHeadingElement | null>;
}) {
  const [cursors, setCursors] = useState<string[]>([]);
  const before = cursors.at(-1);
  const earlier = useRead<RunActivity>(context, before ?
    query(`/api/v1/me/agent-runs/${id(run.id)}/activity`, { before, limit: "200" }) : undefined, true);
  const page = before ? earlier.data : run;
  const next = page?.activity_next_cursor;
  const entries = records(run, page);
  const tools = run.receipt?.tools ?? run.active_tools;
  const cropped = run.receipt?.tools_cropped || run.active_tools_cropped;
  function change(nextPage: string[]) {
    setCursors(nextPage);
    heading.current?.focus({ preventScroll: true });
    heading.current?.scrollIntoView?.({ block: "nearest" });
  }
  return <div className="run-timeline">
    <div className="run-timeline-head">
      <h4 ref={heading} tabIndex={-1}>{t("运行时间线")}</h4>
      <CursorPagination aria-label={t("成员发言分页")}
        previous={before ? { label: t("较新的成员发言"), onClick: () => change(cursors.slice(0, -1)) } : undefined}
        next={next ? { label: t("更早的成员发言"), onClick: () => change([...cursors, next]) } : undefined} />
    </div>
    {!!run.active_tools?.length && <p className="muted">{t("操作状态截至上次读取。")}</p>}
    {cropped && <p className="run-cutoff">{t("操作记录仅保留前 {0} 项。", tools?.length ?? 0)}</p>}
    {before && earlier.loading ? <p role="status">{t("正在读取较早的成员发言…")}</p> :
      before && earlier.error && <AlertBanner size="sm" variant="danger" title={t("成员发言读取失败：{0}", earlier.error)}
        action={{ label: t("重新读取成员发言"), onClick: earlier.retry }} />}
    {before && page && !page.messages?.length && <EmptyState compact variant="no-results" title={t("这一页没有成员发言。")} />}
    <ol aria-label={t("运行时间线")} className="ops-timeline">
      {entries.map((entry, index) => <EventRow key={entry.id} entry={entry}
        showDay={index === 0 || entries[index - 1].stamp?.day !== entry.stamp?.day} />)}
    </ol>
  </div>;
}
