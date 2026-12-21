import { useContext, useId, useLayoutEffect, useRef, useState, type Ref } from "react";
import { Avatar, MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import type { Member, TaskDetails, TaskEvent } from "../../api/types";
import { formatDateTime, formatShortDateTime, formatShortTime } from "../../ui/format";
import { recipientNames } from "../chat/mentions";
import { MemberProfileTrigger } from "../members/MemberAvatar";
import { MemberWork } from "../members/MemberWork";
import type { PanelContext } from "./shared";
import { StatusMark, type MarkState } from "./StatusMark";
import "./task-timeline.css";

const actions: Record<string, string> = {
  created: "创建了任务", assigned: "成为负责人", started: "开始执行", retry: "重新开始执行",
  handover_request: "发起了交接请求", handover_response: "回应了交接请求",
  delegated: "委派了", input: "补充了需求", question: "提出了问题", answer: "回答了问题",
  failed: "执行失败", failed_reconciled: "确认执行失败", aborted: "已终止执行", aborted_after_crash: "执行中断",
  truncated: "输出被截断", unknown: "执行结果待核对", not_started: "未能启动", cancel_requested: "收到取消请求",
  progress: "更新了进度", blocked: "报告了阻碍", delivered: "交回了报告", handback: "交回了工作",
  outcome_completed: "提交了完成报告", outcome_partial: "提交了阶段报告", outcome_blocked: "报告了阻碍",
  outcome_awaiting_review: "交回了阶段结果", delivery: "提交了最终结果", completed: "任务已完成", stopped: "任务已停止",
  task_reopened: "要求继续工作", pause_requested: "请求暂停", resumed: "恢复了任务",
};

const execution: Record<string, string> = {
  started: "执行中", failed: "执行失败", aborted: "已终止", aborted_after_crash: "已中断", failed_reconciled: "执行失败",
  truncated: "输出截断", unknown: "待核对", not_started: "未启动", cancel_requested: "取消中", succeeded: "执行结束",
  delivered: "已回报", handback: "已回交", delivery: "已交付", blocked: "受阻",
};

function isMember(id?: string): id is string {
  return !!id && id !== "user" && id !== "platform";
}

type ActivityRow = TaskEvent & { previous?: string };

export function taskActivity(task: TaskDetails) {
  const members = new Map<string, string>();
  const rows: ActivityRow[] = [];
  const retrying = new Set<string>();
  let owner: string | undefined;
  let ownerRun: string | undefined;
  if (task.assignee_member_id) members.set(task.assignee_member_id, "负责人");
  for (const event of task.activity ?? []) {
    const { actor, target, kind } = event;
    const row: ActivityRow = { ...event };
    if (kind === "assigned" && actor) {
      if (owner === actor) continue;
      row.previous = owner;
      if (owner) members.set(owner, "已交接");
      owner = actor;
      members.set(actor, "已接手");
    }
    if (kind === "task_reopened") retrying.clear();
    if (kind === "delegated" && target && members.get(target) !== "执行中") members.set(target, "待执行");
    if (event.run && kind === "started" && actor === task.assignee_member_id) ownerRun = event.run;
    if (isMember(actor)) {
      const last = members.get(actor);
      if (kind === "started" && retrying.delete(actor)) row.kind = "retry";
      if (execution[kind] === "执行失败" || kind === "not_started") retrying.add(actor);
      if (execution[kind] && !(kind === "succeeded" && last && ["已回报", "已回交", "已交付", "受阻", "已交接"].includes(last))) {
        members.set(actor, execution[kind]);
      }
    }
    if (Object.hasOwn(actions, row.kind)) rows.push(row);
  }
  return { members, rows, ownerRun };
}

type Props = { task: TaskDetails; context: PanelContext; activity: ReturnType<typeof taskActivity> };

const participantStates: Partial<Record<string, MarkState>> = {
  执行中: "running", 执行失败: "failed", 待执行: "queued", 已接手: "queued", 已交接: "transferred",
  已回报: "completed", 已交付: "completed", 已回交: "transferred", 受阻: "blocked", 待核对: "awaiting_review",
  已终止: "stopped", 已中断: "stopped", 未启动: "queued", 输出截断: "partial", 取消中: "stopped",
};

export function TaskParticipants({ activity, context, task }: Props) {
  if (!activity.members.size) return null;
  const names = recipientNames(context.members);
  return <div className="task-participants" role="group" aria-label="参与成员">
    {Array.from(activity.members, ([id, status]) => {
      const member = context.members.find(item => item.id === id);
      const role = id === task.assignee_member_id ? "负责人" : "协作成员";
      const mark = participantStates[status];
      const detail = status === role ? "" : " · " + status;
      if (!member) return <span key={id} className="task-member-missing">{role} 成员不可见{detail}</span>;
      const name = names.get(id)?.recipient;
      return <MemberProfileTrigger key={id} member={member} label={role + " " + name + detail}>
        <span className="participant-avatar">
          <Avatar id={id} size={19} />
          {mark && <StatusMark state={mark} />}
        </span>
        <MemberName id={id}>{name}</MemberName>
        <span>{role}</span>
        {detail && <span>{status}</span>}
      </MemberProfileTrigger>;
    })}
  </div>;
}

function EventRow({ row, roster, names }: {
  row: ActivityRow; roster: Map<string, Member>; names: ReturnType<typeof recipientNames>;
}) {
  const work = useContext(MemberWork);
  const [expanded, setExpanded] = useState(false);
  const description = useId();
  const { actor, kind, run, body, at } = row;
  const member = actor ? roster.get(actor) : undefined;
  const openRun = run && member && work ? () => work.onRun(member, run, "timeline") : undefined;
  const failed = execution[kind] === "执行失败" || kind === "not_started";
  const report = ["delivered", "handback", "delivery"].includes(kind) || kind.startsWith("outcome_");
  const toggle = report || (body && (body.length > 42 || body.includes("\n")));
  const when = new Date(at);
  const stamp = when.getUTCFullYear() > 1 && formatDateTime(at);
  const short = when.toDateString() === new Date().toDateString() ? formatShortTime(at) : formatShortDateTime(at);
  const full = report && expanded;
  function person(id: string, showActor = false) {
    if (!isMember(id)) return id === "user" ? "你" : "系统";
    const person = roster.get(id);
    if (!person) return "成员不可见";
    const name = names.get(id)?.recipient;
    return <MemberProfileTrigger member={person} label={`查看成员 ${name}`}>
      {showActor && <span className="task-event-mark"><Avatar id={id} size={18} /></span>}
      <MemberName id={id}>{name}</MemberName>
    </MemberProfileTrigger>;
  }
  return <li data-kind={kind} data-failed={failed}>
    {!member && <div className="task-event-mark">
      {actor ? <Avatar id={actor} size={18} kind={actor === "user" ? "user" : isMember(actor) ? "member" : "system"} />
        : <Icon name="tasks" size={16} />}
    </div>}
    <div className="task-event-main">
      <div className="task-event-line">
        <div id={description}>{row.previous && actor ? <span className="owner-transfer">
            负责人交接 {person(row.previous)} <span aria-hidden="true">→</span><span className="sr-only">交给</span> {person(actor, true)}
          </span> : <>{actor && person(actor, true)}
            <span>{actions[kind]}</span>
          </>}
          {row.target && person(row.target)}
        </div>
        {stamp ? <button type="button" className="task-event-time" aria-label={`发生于 ${stamp}`} data-tip={stamp} data-tip-on-click>
          <time dateTime={at}>{full ? stamp : short}</time>
        </button> : <small>时间未检测</small>}
      </div>
      {body && <div className="task-event-body">
        {toggle && <button type="button" className="button-link" aria-expanded={expanded}
          aria-describedby={description} onClick={() => setExpanded(!expanded)}>
          {expanded ? "收起" : report ? "查看报告" : "展开全文"}
        </button>}
        {(!toggle || expanded) && <p>{body}</p>}
        {full && openRun && <button type="button" className="button-link" onClick={openRun}
          aria-description="切换到这次执行的运行日志">查看本次执行<Icon name="runs" size={13} /></button>}
      </div>}
      {failed && openRun && <button type="button" className="button-link"
        aria-describedby={description} onClick={openRun}>查看失败详情</button>}
    </div>
  </li>;
}

export function TaskTimeline({ activity, context, list }: Props & { list?: Ref<HTMLOListElement> }) {
  const [start, setStart] = useState(() => Math.max(0, activity.rows.length - 30));
  const anchor = useRef<{ row: Element; y: number; panel: Element } | null>(null);
  useLayoutEffect(() => {
    const saved = anchor.current;
    anchor.current = null;
    if (saved?.row.isConnected) saved.panel.scrollTop += saved.row.getBoundingClientRect().top - saved.y;
  }, [start]);
  if (!activity.rows.length) return null;
  const roster = new Map(context.members.map(member => [member.id, member]));
  const names = recipientNames(context.members);
  const first = Math.min(start, Math.max(0, activity.rows.length - 30));
  return <div className="task-timeline" role="region" aria-label="任务活动">
    <h4 className="task-activity-heading">活动 <span>{activity.rows.length}</span>
      {first > 0 && <span>· 近期 {activity.rows.length - first} 条</span>}
    </h4>
    {first > 0 && <button type="button" className="button-link" onClick={event => {
      const panel = event.currentTarget.closest(".task-body");
      const row = event.currentTarget.nextElementSibling?.firstElementChild;
      if (panel && row) anchor.current = { row, panel, y: row.getBoundingClientRect().top };
      setStart(Math.max(0, first - 30));
    }}>查看更早的活动</button>}
    <ol ref={list}>{activity.rows.slice(first).map((row, index) =>
      <EventRow key={[row.at, row.kind, row.actor, row.run, row.message, first + index].join("/")} row={row} roster={roster} names={names} />)}
    </ol>
  </div>;
}
