import { useId, useState, type ReactNode, type RefObject } from "react";
import { Icon } from "../../Icon";
import { publicTool } from "../../api/liveActivity";
import type { AgentRun, RunActivity } from "../../api/types";
import { formatDateTime } from "../../ui/format";
import { toolAction } from "../toolAction";
import { RecordText } from "./CollaborationRecord";
import { badgeTone, Facts, id, query, useRead, type PanelContext } from "./shared";
import { runStates } from "./tasks";
import "./run-timeline.css";

type Entry = {
  id: string;
  title: string;
  at?: string;
  state?: string;
  stateKey?: string;
  content?: string;
  summary?: string;
  evidence?: ReactNode;
};

const toolStates = { pending: "等待执行", running: "进行中", succeeded: "操作成功", failed: "操作失败" };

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
  const entries: Entry[] = [{ id: "created", title: "运行已登记", at: run.created_at }];
  if (run.trigger) entries.push({ id: "trigger", title: "触发消息", at: run.trigger.created_at, content: run.trigger.content });
  if (run.accepted_at) entries.push({ id: "accepted", title: "执行器已接收输入", at: run.accepted_at });
  if (run.cancel_requested_at) entries.push({ id: "cancel", title: "已请求取消", at: run.cancel_requested_at });
  for (const message of [...(page?.messages ?? [])].reverse()) {
    entries.push({ id: "message-" + message.id, title: "成员发言", at: message.created_at, content: message.content });
  }
  for (const raw of run.receipt?.tools ?? run.active_tools ?? []) {
    const tool = publicTool(raw);
    const platform = tool.source === "platform" || !!tool.operation;
    const { name, detail } = toolAction(tool);
    const title = (platform ? tool.name : name) || "调用工具";
    const identifier = platform ? tool.operation : raw.name;
    entries.push({
      id: "tool-" + tool.index, title, at: raw.pending_at ?? raw.started_at ?? raw.finished_at,
      state: raw.uncertain ? "结果待核对" : toolStates[tool.state],
      stateKey: raw.uncertain ? "uncertain" : tool.state,
      summary: detail !== title ? detail : undefined,
      evidence: <Facts rows={[
        ["来源", platform ? "平台协作" : tool.source === "native" ? "原生工具" : "来源未记录"],
        ["调用序号", tool.index], ["工具标识", identifier && <code>{identifier}</code>],
      ]} />,
    });
  }
  if (run.public_explanation) entries.push({ id: "explanation", title: "可公开说明", at: run.public_explanation_at, content: run.public_explanation });
  if (run.reply) entries.push({ id: "reply", title: "已发送答复", at: run.reply.created_at, content: run.reply.content });
  const receipt = run.receipt;
  if (receipt) {
    const text = receipt.text !== run.reply?.content ? receipt.text : undefined;
    const inspect = !!text && receipt.state === "succeeded";
    entries.push({ id: "receipt", title: "执行回执", at: receipt.finished_at,
      state: runStates[receipt.state], stateKey: receipt.state, content: inspect ? undefined : text,
      evidence: inspect ? <pre>{text}</pre> : undefined });
  }
  if (run.reconciliation) {
    const { audit_id, mode, created_at, process } = run.reconciliation;
    entries.push({
      id: "reconciled", title: "执行对账", at: created_at, state: runStates[run.state], stateKey: run.state, content: run.reason,
      evidence: <Facts rows={[
        ["审计 ID", <code>{audit_id}</code>],
        ["对账方式", mode === "secondary_write_hash_confirmed" ? "二级对账 · 核对原生执行变更" : "一级对账 · 核验进程"],
        ["PID", process.pid], ["PGID", process.pgid], ["Boot ID", <code>{process.boot_id}</code>],
      ]} />,
    });
  } else if (run.state === "aborted_after_crash") {
    entries.push({ id: "recovery", title: "重启恢复（未启动）", at: run.updated_at,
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
      {stamp ? <button type="button" className="run-time" aria-label={"发生于 " + stamp.full}
        data-tip={entry.at} data-tip-on-click>
        <time dateTime={entry.at}>{showDay ? stamp.full : stamp.time}</time>
      </button> : <span className="run-time">未记录时间</span>}
      {entry.state && <span className="run-result" data-state={entry.stateKey} data-tone={badgeTone(entry.stateKey)}>{entry.state}</span>}
      {entry.evidence ? <button type="button" className="run-evidence" aria-expanded={open} aria-controls={evidence}
        onClick={() => setOpen(previous => !previous)}>
        {entry.title}<Icon name="down" size={14} />
      </button> : <strong>{entry.title}</strong>}
      {entry.summary && <span className="run-tool-summary">{entry.summary}</span>}
    </div>
    {entry.evidence && <div id={evidence} className="run-evidence-body" hidden={!open}>{entry.evidence}</div>}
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
      <h4 ref={heading} tabIndex={-1}>运行时间线</h4>
      {before && <button type="button" className="button-link"
        onClick={() => change(cursors.slice(0, -1))}>较新的成员发言</button>}
      {next && <button type="button" className="button-link"
        onClick={() => change([...cursors, next])}>更早的成员发言</button>}
    </div>
    {!!run.active_tools?.length && <p className="muted">操作状态截至上次读取。</p>}
    {cropped && <p className="run-cutoff">操作记录仅保留前 {tools?.length ?? 0} 项。</p>}
    {before && earlier.loading ? <p role="status">正在读取较早的成员发言…</p> :
      before && earlier.error && <div role="alert" className="button-row">
        <span>成员发言读取失败：{earlier.error}</span>
        <button type="button" className="button-link" onClick={earlier.retry}>重新读取成员发言</button>
      </div>}
    {before && page && !page.messages?.length && <p role="status">这一页没有成员发言。</p>}
    <ol aria-label="运行时间线" className="ops-timeline">
      {entries.map((entry, index) => <EventRow key={entry.id} entry={entry}
        showDay={index === 0 || entries[index - 1].stamp?.day !== entry.stamp?.day} />)}
    </ol>
  </div>;
}
