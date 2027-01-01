import { useLocale } from "../../i18n";
import { t } from "../../i18n/chat";
import { useCallback, useContext, useLayoutEffect, useMemo, useRef, useState, type ReactNode, type RefObject } from "react";
import { createPortal } from "react-dom";
import { AdminMark, Avatar, MemberName } from "../../Avatar";
import { ActiveAvatar } from "../members/MemberAvatar";
import { MemberWork } from "../members/MemberWork";
import { liveReceipt, liveStatusLabel, phases, statuses } from "./liveStatus";
import { progressKey, useProgressSource, useVisibleProgress } from "./ProgressVisibility";
import { Icon } from "../../Icon";
import { Disclosure } from "../../ui/Accordion";
import { Button } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import { formatShortTime } from "../../ui/format";
import { api, channelPath, errorText, request } from "../../api/client";
import { useQuery } from "../../api/queries";
import { publicTool, type LivePart, type LiveRunActivity, type LiveTool } from "../../api/liveActivity";
import type { AgentRun, Attempt, Member, Message, ReplySteps, RunChanges } from "../../api/types";
import { StreamingMessage } from "./StreamingMessage";
import type { PreviewReference } from "./MessageContent";
import { toolAction } from "../toolAction";
import { chatNames } from "./authorNames";
import { BotLink } from "./BotLink";
import { useDecisionExpiry } from "../inbox/Inbox";
import { duration } from "../trace/trace";
import { OpenTrace } from "../trace/OpenTrace";
import "./live.css";

const icons = { read: "file", write: "write", edit: "edit", command: "terminal", connector: "providers", tool: "settings" } as const;
const toolStatus = { pending: "等待执行", running: "进行中", succeeded: "已完成", failed: "失败" } as const;

type Stop = "pending" | "waiting" | { error: string };
type Segment = {
  slot: number;
  run: LiveRunActivity;
  first: LivePart;
  text: string;
  tools: LiveTool[];
  receipt?: Extract<LivePart, { kind: "receipt" }>;
};

type HistoryRow = { at: number; message?: Message };

function segments(activity: ReadonlyMap<string, LiveRunActivity>, history: readonly HistoryRow[]) {
  const result: Segment[] = [];
  for (const run of activity.values()) {
    const fragments = run.parts.filter(part => part.kind === "text");
    const tools = run.closed && !fragments.length ? run.parts.filter(part => part.kind === "tool") : [];
    const receipt = run.state !== "succeeded" ? run.parts.find(part => part.kind === "receipt") : undefined;
    const first = fragments[0] ?? tools[0] ?? receipt;
    if (!first) continue;
    let slot = 0;
    while (slot < history.length && history[slot].at <= first.at) slot++;
    while (fragments.length && slot < history.length) {
      const message = history[slot].message;
      if (!message?.subarea_entry && !(message?.source_kind === "platform" && message.sender_id !== "platform")) break;
      slot++;
    }
    result.push({ slot, run, first, receipt, text: fragments.map(part => part.value).join(""), tools: tools.map(part => part.tool) });
  }
  return result.sort((a, b) => a.slot - b.slot || a.first.order - b.first.order);
}

function ToolRows({ tools, onLog }: { tools: LiveTool[]; onLog?: () => void }) {
  return tools.map(tool => {
    const { name, detail: target } = toolAction(tool);
    return <Disclosure key={tool.index} variant="plain" className="live-tool" data-state={tool.uncertain ? "uncertain" : tool.state}
      aria-label={t("工具操作 {0} 第 {1} 项", name, tool.index)} chevron={false} label={<>
        <Icon name={icons[tool.kind]} size={16} />
        <span className="live-action">
          <span>{name}</span>
          {target && <span className="live-target">{target}</span>}
        </span>
        <span className="live-tool-status">{tool.uncertain ? t("结果待核对") : t(toolStatus[tool.state])}</span>
        <Icon name="down" size={14} />
      </>}>
      <p>{t("第 {0} 项", tool.index)}
        {tool.state === "failed" && <>{t("。请先检查已有结果和文件，再决定是否重试。")}
          {onLog && <Button type="button" variant="link" onClick={onLog}>{t("查看工作结果")}</Button>}
        </>}
      </p>
    </Disclosure>;
  });
}

function Tools({ tools, onLog }: { tools: LiveTool[]; onLog?: () => void }) {
  const completed = tools.filter(tool => tool.state === "succeeded");
  return <div className="live-tools" role="group" aria-label={t("工具进度")}>
    {completed.length > 0 && tools.length > 1 ? <>
      <Disclosure variant="plain" className="live-successes" chevron={false} label={<>
        <Icon name="check" size={16} />
        <span>{t("已完成 {0} 项", completed.length)}</span>
        <Icon name="down" size={14} />
      </>}>
        <ToolRows tools={completed} />
      </Disclosure>
      <ToolRows tools={tools.filter(tool => tool.state !== "succeeded")} onLog={onLog} />
    </> : <ToolRows tools={tools} onLog={onLog} />}
  </div>;
}

type ReplyTraceProps = { message: Message; steps: ReplySteps; changes?: RunChanges; memberLabel: string };

function RecentTools({ steps }: { steps: ReplySteps }) {
  const tools = steps.tools?.slice(-12).map(raw => ({
    ...publicTool(raw), uncertain: !!raw.uncertain || raw.state === "running" || raw.state === "pending",
  }));
  if (!tools?.length) return null;
  const routine = (tool: LiveTool) => tool.state === "succeeded" && !tool.uncertain && tool.operation !== "propose_task_decision";
  const completed = tools.filter(routine);
  const visible = tools.filter(tool => !routine(tool));
  const scope = t("最近 {0} 项", tools.length) + (tools.length < steps.count ? t("，共记录 {0} 项", steps.count) : "");
  return <>
    {visible.length > 0 && <div className="live-tools"><ToolRows tools={visible} /></div>}
    {completed.length ? <Disclosure variant="plain" className="reply-recent"
      summaryProps={{ "aria-description": visible.length > 0 ? scope : undefined }}
      label={visible.length > 0 ? t("最近 {0} 项 另 {1} 项已完成", tools.length, completed.length) : scope}>
      <div className="live-tools"><ToolRows tools={completed} /></div>
    </Disclosure> : tools.length < steps.count && <p>{scope}</p>}
  </>;
}

export function ReplyProgress({ message, steps, changes, memberLabel, waitingUntil, onQuestion, children }: ReplyTraceProps & {
  waitingUntil: number; onQuestion: boolean; children: ReactNode;
}) {
  const waiting = !useDecisionExpiry(waitingUntil);
  const trigger = useRef<HTMLButtonElement>(null);
  const [attempt, setAttempt] = useState(0);
  const [settled, setSettled] = useState(0);
  const loading = attempt > 0 && settled !== attempt;
  const close = useCallback(() => {
    setAttempt(0);
    setSettled(0);
  }, []);
  const settle = useCallback(() => setSettled(attempt), [attempt]);
  const inline = waiting || steps.state !== "succeeded" || !!steps.failed || !!steps.uncertain;
  const ms = steps.elapsed_ms;
  const elapsed = ms !== undefined && Number.isFinite(ms) && ms >= 0 ? duration(ms) : undefined;
  const long = steps.cropped || steps.count >= 100 || (elapsed?.length ?? 0) > 7;
  const progress = <div className="reply-progress" role="group" aria-label={t("回复步骤")}>
    <button type="button" ref={trigger} className="reply-trace" aria-haspopup="dialog" data-long={long}
      aria-disabled={attempt > 0 || undefined} aria-busy={loading || undefined}
      onClick={() => { if (!attempt) setAttempt(1); }}
      onKeyDown={event => {
        if (!attempt || event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 || event.defaultPrevented) return;
        event.preventDefault();
        event.stopPropagation();
        close();
      }}>
      <span className="sr-only">{t("查看追踪")}</span>
      <span aria-hidden="true">{t("追踪")}</span>
      <span>{steps.cropped ? t("已记录 {0} 个步骤，部分省略", steps.count) : t("{0} 个步骤", steps.count)}</span>
      {!!steps.failed && <span className="reply-failed">{t("{0} 个失败", steps.failed)}</span>}
      {!!steps.uncertain && <span className="reply-uncertain">{t("{0} 个待核对", steps.uncertain)}</span>}
      {elapsed && <span>{elapsed}</span>}
      {statuses[steps.state] && <span>{statuses[steps.state]}</span>}
      {waiting && !onQuestion && <span>{t("等待回答")}</span>}
      {inline && <Icon name="down" size={14} />}
    </button>
    {waiting && <RecentTools steps={steps} />}
    {attempt > 0 && <ReplyTrace key={attempt} message={message} steps={steps} changes={changes} memberLabel={memberLabel}
      trigger={trigger} onSettled={settle}
      onRetry={() => {
        trigger.current?.focus({ preventScroll: true });
        setAttempt(value => value + 1);
      }} onClose={close} />}
  </div>;
  return <div className={inline ? "message-footer" : "message-actions"}>
    {progress}
    <div className={inline ? "message-actions" : "message-buttons"}>{children}</div>
  </div>;
}

function ReplyTrace({ message, steps, changes, memberLabel, trigger, onClose, onRetry, onSettled }: ReplyTraceProps & {
  trigger: RefObject<HTMLButtonElement | null>;
  onClose: () => void; onRetry: () => void; onSettled: () => void;
}) {
  const { data, error } = useQuery<AgentRun>(`${api}/me/agent-runs/${encodeURIComponent(steps.turn_id)}`, 0);
  useLayoutEffect(() => {
    if (data !== undefined || error !== undefined) onSettled();
  }, [data, error, onSettled]);
  const reply = data?.reply_message_id ?? data?.reply?.id ?? data?.messages?.[0]?.id ??
    (data?.task_id === message.task_id && !data?.activity_next_cursor ? steps.question_message_id : undefined);
  const matched = data && !error && data.id === steps.turn_id && data.member_id === message.sender_id &&
    (!steps.task_id || steps.task_id === data.task_id) && (!message.task_id || message.task_id === data.task_id) &&
    (!data.reply || (data.reply.id === message.id && data.reply.sender_id === message.sender_id &&
      data.reply.source_kind === "member" && channelPath(data.reply) === channelPath(message))) &&
    channelPath(data) === channelPath(message) && reply === message.id;
  const run = matched && data.receipt?.tools?.length === steps.count ? data : undefined;
  if (!run && (error || data)) return <p role="alert">
    {t("无法核对本轮步骤。")}<Button type="button" variant="link" aria-label={t("重试读取追踪")} onClick={onRetry}>{t("重试")}</Button>
  </p>;
  return run ? <OpenTrace trigger={trigger} run={run} files={{ record: changes }} memberLabel={memberLabel} onClose={onClose} /> : null;
}

function StoppedReply({ run, path }: { run: LiveRunActivity; path: string }) {
  const { data, error } = useQuery<AgentRun>(`${api}/me/agent-runs/${encodeURIComponent(run.turn_id)}`, run.sequence);
  if (error || !data || data.id !== run.turn_id || data.member_id !== run.member_id || data.state !== run.state ||
      channelPath(data) !== path) return statuses.aborted;
  if (data.reply_message_id || data.reply || data.messages?.length) return t("已停止，本轮已有消息发出");
  return data.activity_next_cursor ? statuses.aborted : t("已停止，未完成的回复未发送");
}

type RunProps = {
  activity?: ReadonlyMap<string, LiveRunActivity>;
  path: string;
  names: ReadonlyMap<string, Member>;
};

export function runTarget(run: LiveRunActivity, member: string, parallel: boolean) {
  return parallel ? `${member} ${run.attempt_id ? t("任务 ") + run.attempt_id : t("聊天")}` : member;
}

export function LiveStep({ run, target, member, fresh, waiting = false, roster = false, parallel = false }: {
  run: LiveRunActivity; target: string; member?: Member; fresh: boolean; waiting?: boolean;
  roster?: boolean; parallel?: boolean;
}) {
  const work = useContext(MemberWork);
  const [open, setOpen] = useState<boolean>();
  const dialog = useRef<HTMLDialogElement>(null);
  const title = t("{0}的实时步骤", target);
  const status = liveStatusLabel(run, fresh, waiting);
  const tools = run.parts.flatMap(part => part.kind === "tool" ? [part.tool] : []);
  const current = status === phases.working || status === statuses.running
    ? tools.filter(tool => tool.state === "running").at(-1) ?? tools.filter(tool => tool.state === "pending").at(-1) ?? tools.at(-1)
    : undefined;
  const action = current && toolAction(current);
  const label = current ? t(toolStatus[current.state]) : status;
  const failures = tools.filter(tool => tool.state === "failed").length;
  const warning = fresh && failures && current?.state !== "failed" ? t("{0} 项失败", failures) : undefined;
  const turn = progressKey(run);
  const step = fresh && !parallel && current && action?.detail
    ? JSON.stringify([turn, current.index, current.kind, current.state, action.name, action.detail]) : undefined;
  const source = useProgressSource(!roster && fresh ? turn : undefined, step);
  const brief = useVisibleProgress(roster ? step : undefined);
  const onLog = member?.id === run.member_id && work && !work.readOnly ? () => {
    setOpen(false);
    dialog.current?.close();
    work.onRun(member, run.turn_id, "timeline");
  } : undefined;

  return <>
    <button type="button" ref={source} className="live-step" aria-haspopup="dialog"
      aria-label={[title, action?.name, action?.detail, label, warning].filter(Boolean).join(" ")}
      disabled={!fresh} onClick={() => setOpen(true)}>
      <span role="status" className="live-status" data-state={current?.state}>
        {current && <Icon name={icons[current.kind]} size={14} />}
        {action && <span className="live-step-action">{action.name}{!brief && action.detail && <span>{action.detail}</span>}</span>}
        <span>{label}</span>
        {warning && <span className="live-failures">{warning}</span>}
      </span>
      <Icon name="down" size={14} />
    </button>
    {open !== undefined && createPortal(<Dialog className="live-dialog" ref={dialog} title={title}
      open={open} onDismiss={() => setOpen(false)} onExitComplete={() => setOpen(undefined)}
      icon={<Avatar id={run.member_id} size={24} />} closeLabel={t("关闭实时步骤")}>
      <p role="status">{t("本轮")} {status}
        {fresh && tools.length > 0 && <span className={tools.length === 1 && !run.cropped ? "sr-only" : undefined}>
          {run.cropped ? t(" 最近 {0} 个步骤", tools.length) : t(" {0} 个步骤", tools.length)}</span>}
        {fresh && failures > 0 && <span className="live-failures">{t("{0} 项失败", failures)}</span>}
      </p>
      {fresh && tools.length > 0 && <Tools tools={tools} onLog={onLog} />}
    </Dialog>, document.body)}
  </>;
}

export function useRunStops(path: string, activity: RunProps["activity"]) {
  const [stops, setStops] = useState(new Map<string, Stop>());
  async function stop(run: LiveRunActivity) {
    const project = path.slice(0, path.lastIndexOf("/channels/"));
    setStops(previous => {
      const next = new Map([...previous].filter(([id]) => activity?.has(id) && !activity.get(id)?.closed));
      return next.set(run.turn_id, "pending");
    });
    try {
      await request<Attempt>(`${project}/attempts/${encodeURIComponent(run.attempt_id || run.turn_id)}/cancel`, { method: "POST", body: null });
      setStops(previous => new Map(previous).set(run.turn_id, "waiting"));
    } catch (failure) {
      setStops(previous => new Map(previous).set(run.turn_id, { error: errorText(failure) }));
    }
  }

  return { stops, stop };
}

export function RunControls({ activity, fresh, names, onSteer, steerMember, steerEnabled, stops, stop }: Omit<RunProps, "path"> & ReturnType<typeof useRunStops> & {
  fresh: boolean;
  onSteer?: (run: LiveRunActivity) => void;
  steerMember?: string;
  steerEnabled?: boolean;
}) {
  const locale = useLocale();
  const { recipients, authors } = useMemo(() => chatNames([...names.values()]), [names, locale]);
  const active = [...activity?.values() ?? []].filter(run => !run.closed);
  if (!active.length) return null;
  return <section className="live-controls" aria-label={t("回复进度")}>
    {active.map(run => {
      const record = names.get(run.member_id);
      const author = authors.get(run.member_id);
      const member = author?.name ?? recipients.get(run.member_id)?.recipient ?? t("成员");
      const parallel = active.some(other => other !== run && other.member_id === run.member_id);
      const target = runTarget(run, member, parallel);
      const assignment = run.attempt_id;
      const ambiguous = assignment && parallel && active.some(other => other !== run && other.member_id === run.member_id &&
        other.attempt_id?.slice(-4) === assignment.slice(-4));
      const scope = assignment ? t("任务 ") + (assignment.length > 6 && !ambiguous ? "…" + assignment.slice(-4) : assignment) : t("聊天");
      const identity = <MemberName id={run.member_id}>{parallel ?
        <><span>{member}</span><span className="live-scope" data-full={ambiguous}>{scope}</span></> : member}</MemberName>;
      const stopping = stops.get(run.turn_id);
      const stopLabel = stopping === "pending" ? t("正在请求停止…") : t("停止运行");
      const ongoing = stopping !== "waiting" && (run.state === "starting" || run.state === "running");
      return <div key={run.turn_id} className="live-progress" role="group" aria-label={target}>
        <ActiveAvatar member={record} author={author} id={run.member_id} name={member} size={22} />
        <BotLink member={record} author={author} plain>{identity}</BotLink>
        <LiveStep run={run} target={target} member={record} fresh={fresh} parallel={parallel} waiting={stopping === "waiting"} />
        {ongoing && <div className="live-actions">
          <Button type="button" variant="ghost" size="xs" aria-label={stopLabel} aria-description={target}
            aria-busy={stopping === "pending"} disabled={stopping === "pending" || !fresh}
            onClick={() => void stop(run)}>
            <Icon name="stop" size={15} /><span className="live-action-full">{stopLabel}</span>
            <span className="live-action-short">{stopping === "pending" ? t("请求中…") : t("停止")}</span>
          </Button>
          {fresh && run.steerable && onSteer && (!steerMember || steerMember === run.member_id) &&
            <Button type="button" variant="ghost" size="xs" className="live-steer" aria-label={t("补充到{0}的当前回复", target)}
              disabled={!steerEnabled || stopping === "pending"}
              onClick={() => onSteer(run)}>
              <span className="live-action-full">{t("补充到{0}的当前回复", target)}</span>
              <span className="live-action-short">{t("补充本轮")}</span>
            </Button>}
        </div>}
        {ongoing && typeof stopping === "object" && <p role="alert">{stopping.error}</p>}
      </div>;
    })}
  </section>;
}

export function LiveActivity<T extends HistoryRow>({ activity, path, names, fresh = true, administratorId, onPreview, history = [], reviewing, children, stops }: RunProps & {
  stops: ReadonlyMap<string, Stop>;
  fresh?: boolean;
  history?: readonly T[];
  reviewing?: ReadonlySet<string>;
  children?: (row: T, interrupted: boolean) => ReactNode;
  administratorId?: string;
  onPreview: (reference: PreviewReference) => void;
}) {
  const work = useContext(MemberWork);
  const locale = useLocale();
  const { recipients, authors } = useMemo(() => chatNames([...names.values()]), [names, locale]);
  function renderRun({ run, first, text, tools, receipt }: Segment) {
    const record = names.get(run.member_id);
    const author = authors.get(run.member_id);
    const member = author?.name ?? recipients.get(run.member_id)?.recipient ?? t("成员");
    const identity = text ? <MemberName id={run.member_id} tinted>{member}</MemberName> : member;
    const stopped = receipt?.discardedText && (run.state === "aborted" || run.state === "aborted_after_crash");
    const result = receipt && liveReceipt(run, receipt.reason);
    const generating = fresh && !run.closed && run.state === "running" && typeof stops.get(run.turn_id) !== "string"
      && run.phase !== "awaiting_receipt" && run.phase !== "checking_receipt";
    const failed = tools.filter(tool => tool.state === "failed").length;
    return <article className="live-run" data-state={run.state} data-turn={run.turn_id} data-part={first.order} data-compact={!text}
      key={run.turn_id}>
      <div>
        <header>
          <span className="message-heading">
            {text && !run.closed && <ActiveAvatar member={record} author={author} id={run.member_id} name={member} size={32} bodyTurn={progressKey(run)} />}
            <span className="message-author">
              <BotLink member={record} author={author} plain={!!text}>
                {text && run.closed ? <span className="live-sender"><Avatar id={run.member_id} size={32} />{identity}</span> : identity}
              </BotLink>
              {text && administratorId === run.member_id && <AdminMark />}
              {text && generating && <small className="live-generating">{t("生成中")}</small>}
              {failed > 0 && <span className="live-failures">{t("{0} 项失败", failed)}</span>}
            </span>
          </span>
          <time dateTime={new Date(first.at).toISOString()}>{formatShortTime(new Date(first.at).toISOString())}</time>
        </header>
        {run.cropped && <small>{t("仅显示最新片段")}</small>}
        {text && <StreamingMessage key={`${path}:${run.turn_id}:${first.order}`} active={generating} content={text} path={path} onPreview={onPreview} />}
        {tools.length > 0 && <Tools tools={tools} onLog={record && work && !work.readOnly ?
          () => work.onRun(record, run.turn_id, "timeline") : undefined} />}
        {result && <div className="live-progress live-receipt">
          <span className="live-status" role="status">{stopped ? <StoppedReply run={run} path={path} /> : result.label}</span>
          {result.reason && <span className="live-reason">{result.reason}</span>}
          {run.state === "unknown" && fresh && record && work && !work.readOnly &&
            <Button type="button" variant="link" className="live-review" onClick={() => work.onRun(record, run.turn_id, "reconcile")}>
              {t("核对原运行")}
            </Button>}
        </div>}
      </div>
    </article>;
  }

  const runs = activity ? segments(activity, history).filter(({ run }) => run.state !== "unknown" || !reviewing?.has(run.turn_id)) : [];
  const timeline: ReactNode[] = [];
  let next = 0;
  for (let slot = 0; slot <= history.length; slot++) {
    const start = next;
    while (next < runs.length && runs[next].slot === slot) next++;
    if (next > start) {
      const first = runs[start];
      timeline.push(<section className="live-activity" aria-label={t("当前运行")} key={`live:${first.run.turn_id}`}>
        {runs.slice(start, next).map(renderRun)}
      </section>);
    }
    if (children && slot < history.length) {
      const row = history[slot];
      const interrupted = runs.slice(start, next).some(segment => segment.receipt ||
        (segment.text && (row.message?.source_kind !== "member" || row.message.sender_id !== segment.run.member_id)));
      timeline.push(children(row, interrupted));
    }
  }
  return timeline;
}
