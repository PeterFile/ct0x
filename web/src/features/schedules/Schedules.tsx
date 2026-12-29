import { useEffect, useId, useLayoutEffect, useReducer, useRef, useState } from "react";
import { api, channelPath, query, readJournal, request } from "../../api/client";
import { validId } from "../../api/directChats";
import { useCatalog, useQuery } from "../../api/queries";
import {
  confirmedSchedule, matchesInspectionRun, scheduleActions, schedulePath, scheduleResults, scheduleSource, schedulesPath,
  type ChannelScheduleTarget, type Schedule, type ScheduleRun,
} from "../../api/schedules";
import type { InspectionGrant, InspectionReference } from "../../api/suggestions";
import type { Bot, BranchSource, Channel, Member, Page, Task } from "../../api/types";
import { Icon } from "../../Icon";
import { Disclosure } from "../../ui/Accordion";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { formatDateTime, timestamp } from "../../ui/format";
import { PageHeader } from "../../ui/PageHeader";
import { CursorPagination } from "../../ui/Pagination";
import { Data } from "../../ui/ReadState";
import { ScheduleDeadLetters } from "../chat/DeadLetters";
import { recipientNames } from "../chat/mentions";
import { useWrite } from "../operations/shared";
import { channelTargets } from "./ChannelTargets";
import { usePlannedInspection } from "./InspectionTarget";
import { ruleSummary } from "./RuleFields";
import { ScheduleEditor, type ScheduleChoices } from "./ScheduleEditor";
import "./schedules.css";

const states = { active: "已启用", paused: "已暂停", auto_paused: "已自动暂停", completed: "已结束", disabled: "已停用" };

type Destinations = {
  openSource: (source: BranchSource) => void;
  openMemory: (bot: Pick<Bot, "id" | "name">) => void;
  openInspection?: (report: InspectionReference, trigger: HTMLButtonElement) => void;
};

type Props = Destinations & Omit<ScheduleChoices, "bots" | "botError"> & {
  botRevision: number; selected?: string | InspectionGrant; onSelect: (id?: string) => void;
  openSuggestions?: (trigger: HTMLButtonElement) => void;
};

function targetSummary(plan: Schedule, choices: ScheduleChoices) {
  const { target } = plan;
  if (target.kind === "memory") return "整理记忆 · 仅移出完全重复项";
  const project = target.project_id && choices.projects?.find(item => item.id === target.project_id);
  const suffix = target.project_id ? " · " + (project ? project.name : "原项目暂不可用") : "";
  if (target.kind === "inspection") return "只读巡检" + suffix;
  if (target.kind === "new_direct_chat") return "每次新开私聊" + suffix;
  if (target.kind !== "direct_chat") return channelTargets.find(item => item.value === target.kind)?.label + suffix;
  const chat = choices.chats?.find(item => item.id === target.direct_chat_id);
  return "已有私聊 · " + (chat ? chat.title : "原私聊暂不可用") + suffix;
}

function ChannelSummary({ target, revision }: {
  target: Exclude<ChannelScheduleTarget, { kind: "new_channel" }>; revision: number;
}) {
  const path = validId(target.project_id) && validId(target.channel_id) ? channelPath(target) : "";
  const channel = useQuery<Channel>(path, revision);
  const members = useCatalog<Member>(path && path + "/members?include_left=true", revision);
  const taskId = target.kind === "subarea" ? target.task_id : undefined;
  const task = useQuery<Task>(path && validId(taskId) ? path + "/tasks/" + encodeURIComponent(taskId) : "", revision);
  const error = channel.error || members.error || task.error;
  const original = channel.data?.id === target.channel_id && channel.data.project_id === target.project_id && channel.data;
  const inChannel = (item: Member | Task) => item.project_id === target.project_id && item.channel_id === target.channel_id;
  const member = recipientNames(members.data?.filter(inChannel) ?? []).get(target.member_id);
  const area = task.data && inChannel(task.data) && task.data.id === taskId && task.data;
  if (error) return <AlertBanner size="sm" variant="danger" title={`读取原执行目标失败，请刷新计划。${error}`} />;
  if (!path || taskId && !validId(taskId)) return <p role="alert">原执行目标无效。</p>;
  if (!channel.data || !members.data || taskId && !task.data) return <p role="status">正在读取原执行目标…</p>;
  return <p>{original ? "#" + original.name + (original.archived_at ? "（已归档）" : "") : "原频道暂不可用"}
    {taskId && " · " + (area ? area.title : "原任务子区暂不可用")} · {target.kind === "channel" ? "收件人" : "负责人"}
    {member ? "「" + member.recipient + "」" + (member.active ? "" : "（已退出）") : "暂不可用"}</p>;
}

export function Schedules({ selected, onSelect, openSource, openMemory, openSuggestions, openInspection, botRevision, refresh: refreshTargets, ...targets }: Props) {
  const [revision, refresh] = useReducer(n => n + 1, 0);
  const [botRefresh, refreshBots] = useReducer(n => n + 1, 0);
  const [editing, setEditing] = useState<boolean | InspectionGrant>(false);
  const plans = useCatalog<Schedule>(schedulesPath, revision);
  const bots = useCatalog<Bot>(api + "/bots", botRevision + botRefresh);
  const choices: ScheduleChoices = {
    ...targets, bots: bots.data, botError: bots.error,
    refresh: () => { refreshTargets(); refreshBots(); },
  };
  const list = useRef<HTMLDivElement>(null);
  const botError = useId();
  const create = useRef<HTMLButtonElement>(null);
  const focused = useRef<HTMLButtonElement>(null);
  const pendingFocus = useRef<"plan" | "create" | undefined>(selected ? "plan" : undefined);
  const active = plans.data?.some(plan => plan.active_run_id);
  const loading = plans.revision !== revision;

  useLayoutEffect(() => {
    if (typeof selected !== "object") return;
    setEditing(selected);
    onSelect(undefined);
  }, [selected, onSelect]);

  useEffect(() => {
    if (editing || loading) return;
    function check() {
      if (!document.hidden) refresh();
    }
    const timer = window.setTimeout(check, active ? 2500 : 30000);
    window.addEventListener("focus", check);
    document.addEventListener("visibilitychange", check);
    return () => {
      window.clearTimeout(timer);
      window.removeEventListener("focus", check);
      document.removeEventListener("visibilitychange", check);
    };
  }, [active, editing, loading]);

  useLayoutEffect(() => {
    if (editing || !pendingFocus.current) return;
    const button = pendingFocus.current === "create" ? create.current : focused.current;
    if (!button) return;
    pendingFocus.current = undefined;
    button.focus();
    button.scrollIntoView?.({ block: "nearest" });
  });

  function showPlan(id: string) {
    pendingFocus.current = "plan";
    onSelect(id);
    setEditing(false);
    refresh();
  }

  if (editing) return <ScheduleEditor choices={choices} created={plan => showPlan(plan.id)}
    initialInspection={typeof editing === "object" ? editing : undefined}
    close={() => { pendingFocus.current = "create"; setEditing(false); }} />;

  return <div ref={list} tabIndex={-1} role="group" aria-label="计划与执行历史" className="workspace-page ws-stack schedules">
    <PageHeader rowClassName="page-heading" title={<h1>定时工作</h1>} actions={<>
      <Button variant="ghost" size="sm" aria-label="刷新计划" disabled={loading}
        onClick={() => { refresh(); choices.refresh(); }}><Icon name="refresh" size={15} />刷新</Button>
      <ScheduleDeadLetters onPlan={showPlan} />
      {openSuggestions && <Button variant="secondary" size="sm" aria-haspopup="dialog"
        onClick={event => openSuggestions(event.currentTarget)}>主动建议</Button>}
      <Button variant="primary" ref={create} onClick={() => setEditing(true)}><Icon name="plus" size={15} />新建计划</Button>
    </>} />
    {bots.error && <AlertBanner size="sm" variant="danger" title={<span id={botError}>Bot 列表读取失败，{bots.error}</span>}
      action={{ label: "重新读取 Bot", describedBy: botError, onClick: () => {
        list.current?.focus({ preventScroll: true });
        refreshBots();
      } }} />}
    <Data label="计划" data={plans.data} loading={loading} error={plans.error} retry={refresh}
      empty={<EmptyState compact align="center" announce={false} title="暂无计划。可安排私聊、频道消息、任务子区、记忆整理或只读巡检。" />}>
      {selected && !loading && !plans.error && !plans.data?.some(plan => plan.id === selected) && <p role="alert">原计划暂不可用，请刷新计划。</p>}
      <div className="schedule-list">
        {plans.data?.map(plan => {
          const expanded = selected === plan.id;
          const bot = bots.data?.find(item => item.id === plan.target.bot_id);
          const target = targetSummary(plan, choices);
          const summary = ("channel_id" in plan.target ? target : bot?.name ?? (bots.data ? "原 Bot 暂不可用" : "Bot")) +
            " · " + ruleSummary(plan.rule);
          const state = states[plan.state] + (plan.active_run_id && !expanded ? " · 有进行中的工作" : "");
          return <article key={plan.id} aria-label={plan.title} data-state={plan.state}>
            <button className="schedule-summary" type="button" aria-label={plan.title} aria-expanded={expanded}
              aria-description={summary + " · " + state + (plan.next_at ? " · 下次 " + formatDateTime(plan.next_at) : "")}
              ref={expanded ? focused : undefined} onClick={() => onSelect(expanded ? undefined : plan.id)}>
              <Icon name={expanded ? "down" : "chevronRight"} size={15} />
              <span className="schedule-subject">
                <strong>{plan.title}</strong>
                <span>{summary}</span>
              </span>
              <span className="schedule-state">
                <span>{state}</span>
                {plan.next_at && <span>下次（本地）{timestamp(plan.next_at)}</span>}
              </span>
            </button>
            {expanded && <Details key={plan.id} plan={plan} bot={bot} target={target} targetRevision={botRefresh}
              disabled={!!plans.error || loading} revision={revision} refresh={() => { pendingFocus.current = "plan"; refresh(); }}
              openSource={openSource} openMemory={openMemory} openInspection={openInspection} />}
          </article>;
        })}
      </div>
    </Data>
  </div>;
}

function Details({ plan, bot, target, targetRevision, disabled, revision, refresh, openSource, openMemory, openInspection }: Destinations & {
  plan: Schedule; bot?: Bot; target: string; targetRevision: number; disabled: boolean; revision: number; refresh: () => void;
}) {
  const path = schedulePath(plan.id);
  const inspection = usePlannedInspection(plan.target, revision);
  const [cursors, setCursors] = useState<string[]>([]);
  const [confirm, setConfirm] = useState<number>();
  const [review, setReview] = useState(false);
  const stop = useRef<HTMLButtonElement>(null);
  const cancel = useRef<HTMLButtonElement>(null);
  const write = useWrite(request, refresh);
  const page = useQuery<Page<ScheduleRun>>(query(path + "/runs", { limit: 15, before: cursors.at(-1) }), revision);
  const loading = !("revision" in page) || page.revision !== revision;
  const items = page.data?.items ?? [];
  const wrong = items.some(item => item.schedule_id !== plan.id || !matchesInspectionRun(plan.target, item));
  const error = wrong ? "记录与当前计划不符。" : page.error;
  const next = page.data?.next_cursor;
  const once = plan.rule.kind === "once";
  const inProgress = !!plan.active_run_id || items.some(run => run.state === "unknown" || run.state === "running");
  const expired = plan.state === "paused" && plan.rule.kind === "once" && Date.parse(plan.rule.at) <= Date.now();
  const canResume = plan.state === "paused" && !expired || plan.state === "auto_paused" && !once;
  const canRun = plan.state !== "auto_paused" || once;
  const journal = readJournal();
  const unconfirmed = !journal || journal.some(entry => entry.path.startsWith(path + "/"));
  const locked = disabled || write.busy || unconfirmed;
  const confirming = confirm === plan.version;

  useLayoutEffect(() => {
    if (confirming) cancel.current?.focus();
  }, [confirming]);

  async function change(action: keyof typeof scheduleActions) {
    const saved = await write.send<Schedule>(path + "/actions", "POST", { version: plan.version, action }, {
      action: scheduleActions[action], target: plan.title, receipt: value => states[value.state],
      confirmReceipt: value => confirmedSchedule(plan, value as Schedule),
    });
    if (saved) setConfirm(undefined);
  }

  async function run() {
    const result = await write.send<ScheduleRun>(path + "/runs", "POST", { version: plan.version }, {
      action: "立即执行", target: plan.title, receipt: "已提交执行请求",
      confirmReceipt: value => {
        const run = value as ScheduleRun;
        return matchesInspectionRun(plan.target, run) && (!run.channel_result && !run.direct_chat_id || !!scheduleSource(plan.target, run));
      },
    });
    if (result) setCursors([]);
  }

  function cancelDisable() {
    setConfirm(undefined);
    requestAnimationFrame(() => stop.current?.focus());
  }

  return <section className="schedule-detail ws-stack" aria-label="计划详情" onKeyDown={event => {
    if (confirming && event.key === "Escape" && !event.nativeEvent.isComposing) {
      event.preventDefault();
      cancelDisable();
    }
  }}>
    {"channel_id" in plan.target ? <ChannelSummary target={plan.target} revision={targetRevision} /> : <p>{target}</p>}
    {inspection.details}
    {"content" in plan.target && <Disclosure variant="plain" label="查看计划消息" open={review} onOpenChange={setReview}>
      {review && <p className="schedule-content">{plan.target.content}</p>}
    </Disclosure>}
    {expired && !inspection.blocked && <p>单次计划的时间已过，可手动执行一次。</p>}
    {plan.consecutive_failures > 0 && <p className="schedule-warning">
      已连续失败 {plan.consecutive_failures} 次。{!inspection.blocked && plan.state === "auto_paused" && (once ? "请核对原因后手动执行。" : "恢复后只执行未来的计划。")}
    </p>}
    {plan.state !== "disabled" && (confirming ? <div className="ws-stack">
      <p role="alert">停用「{plan.title}」后将无法恢复或手动执行，仍保留执行历史。</p>
      <div className="button-row">
        <Button variant="secondary" ref={cancel} onClick={cancelDisable} disabled={write.busy}>取消</Button>
        <Button variant="destructive" disabled={locked} onClick={() => void change("disable")}>确认停用</Button>
      </div>
    </div> : <div className="button-row">
      {canRun && !inspection.blocked && <Button size="sm" variant="secondary" disabled={locked || inProgress || !!error || loading}
        aria-description="手动执行一次，不改变原计划时间"
        onClick={() => void run()}><Icon name="resume" size={14} />立即执行</Button>}
      {plan.state === "active" && <Button size="sm" variant="secondary" disabled={locked}
        onClick={() => void change("pause")}><Icon name="pause" size={14} />暂停</Button>}
      {canResume && !inspection.blocked && <Button size="sm" variant="secondary" disabled={locked || inProgress}
        onClick={() => void change("resume")}>恢复</Button>}
      <Button size="sm" variant="ghost" ref={stop} disabled={locked} onClick={() => setConfirm(plan.version)}>停用</Button>
    </div>)}
    {unconfirmed && !write.busy && <p role="alert">操作尚未确认，请先到「写入待确认」核对原请求。</p>}
    {write.feedback}
    <h3>执行历史</h3>
    <Data label="执行历史" data={page.data && items} error={error} loading={loading} retry={refresh}
      empty={<EmptyState compact variant="no-results" announce={false} title="暂无执行记录" />}>
      {!wrong && items.map(run => {
        const report: InspectionReference | undefined = plan.target.kind === "inspection" && run.inspection_id ?
          { id: run.inspection_id, project_id: plan.target.project_id, bot_id: plan.target.bot_id, grant_id: plan.target.grant_id } : undefined;
        const source = scheduleSource(plan.target, run);
        const channel = !!run.channel_result;
        const mismatch = !source && (channel || !!run.direct_chat_id && !!run.message_id);
        return <div key={run.id} className="schedule-result">
          <div>
            <p>{timestamp(run.started_at)} · {run.trigger === "manual" ? "手动" : "定时"} · {plan.target.kind === "inspection" &&
              !run.inspection_id && run.state === "running" ? "等待巡检" : scheduleResults[run.state]}</p>
            {plan.target.kind === "inspection" && Date.parse(run.scheduled_at) > Date.parse(run.started_at) &&
              <p>排队期间合并至 {timestamp(run.scheduled_at)}</p>}
            {run.missed > 0 && <p>错过 {run.missed} 次</p>}
            {run.reason && <p>{run.reason}</p>}
            {run.state === "unknown" && !run.reason && <p>请核对原运行，避免重复执行。</p>}
            {mismatch ? <p role="alert">消息位置与计划不符，请刷新计划。</p> :
              !source && "content" in plan.target && run.state === "succeeded" &&
              <p>{plan.target.kind === "direct_chat" || plan.target.kind === "new_direct_chat" ? "原私聊" : "原消息"}暂不可用。</p>}
            {plan.target.kind === "memory" && run.state === "succeeded" && <p>移出 {run.removed_count} 条完全重复的记忆</p>}
          </div>
          {source && <Button variant="link" onClick={() => openSource(source)}>
            {channel ? run.channel_result?.reply_message_id ? "查看回复" : "查看原消息" :
              run.state === "succeeded" ? "查看回复" : "查看私聊"}
          </Button>}
          {report && openInspection && <Button variant="link" aria-haspopup="dialog"
            onClick={event => openInspection(report, event.currentTarget)}>查看巡检结果</Button>}
          {plan.target.kind === "memory" && bot && <Button variant="link" onClick={() => openMemory(bot)}>管理记忆</Button>}
        </div>;
      })}
    </Data>
    {(!!cursors.length || !!next) && <CursorPagination aria-label="执行历史分页"
      previous={{ disabled: !cursors.length, onClick: () => setCursors(cursors.slice(0, -1)) }}
      next={{ disabled: loading || !!error || !next || cursors.includes(next), onClick: () => next && setCursors([...cursors, next]) }} />}
  </section>;
}
