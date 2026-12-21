import { useContext, useState, type Ref } from "react";
import { Avatar, MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import type { TaskDetails, TaskEvent } from "../../api/types";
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

function EventBody({ row, onRun }: { row: ActivityRow; onRun?: () => void }) {
  const [expanded, setExpanded] = useState(false);
  if (!row.body) return null;
  const report = ["delivered", "handback", "delivery"].includes(row.kind) || row.kind.startsWith("outcome_");
  const toggle = report || row.body.length > 42 || row.body.includes("\n");
  return <div className="task-event-body">
    {toggle && <button type="button" className="button-link" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
      {expanded ? "收起" : report ? "查看报告" : "展开全文"}
    </button>}
    {expanded && report && <small>报告正文 · {formatDateTime(row.at)}</small>}
    {(!toggle || expanded) && <p>{row.body}</p>}
    {expanded && report && onRun && <button type="button" className="button-link" onClick={onRun}>查看执行</button>}
  </div>;
}

export function TaskTimeline({ activity, context, list }: Props & { list?: Ref<HTMLOListElement> }) {
  const work = useContext(MemberWork);
  const [start, setStart] = useState(() => Math.max(0, activity.rows.length - 30));
  const today = new Date().toDateString();
  const roster = new Map(context.members.map(member => [member.id, member]));
  function person(id: string) {
    if (!isMember(id)) return id === "user" ? "你" : "系统";
    const member = roster.get(id);
    const name = <MemberName id={id} distinguish>{member?.name || "成员不可见"}</MemberName>;
    return member ? <MemberProfileTrigger member={member}>{name}</MemberProfileTrigger> : name;
  }
  if (!activity.rows.length) return null;
  const first = Math.min(start, Math.max(0, activity.rows.length - 30));
  return <div className="task-timeline" role="region" aria-label="任务活动">
    <h4 className="task-activity-heading">活动 <span>{activity.rows.length}</span></h4>
    {first > 0 && <button type="button" className="button-link" onClick={() => setStart(Math.max(0, first - 30))}>查看更早的活动</button>}
    <ol ref={list}>{activity.rows.slice(first).map(row => {
      const { actor, kind, run, message } = row;
      const member = actor ? roster.get(actor) : undefined;
      const when = new Date(row.at);
      const openRun = run && member && work ? () => work.onRun(member, run, "timeline") : undefined;
      const failed = execution[kind] === "执行失败" || kind === "not_started";
      return <li key={[row.at, kind, actor, run, message].join("/")} data-kind={kind} data-failed={failed}>
        <div className="task-event-mark">
          {member ? <MemberProfileTrigger member={member}><Avatar id={member.id} size={18} /></MemberProfileTrigger>
            : actor ? <Avatar id={actor} size={18} kind={actor === "user" ? "user" : isMember(actor) ? "member" : "system"} />
            : <Icon name="tasks" size={16} />}
        </div>
        <div className="task-event-main">
          <div className="task-event-line">
            <div>{row.previous && actor ? <span className="owner-transfer">
                负责人交接 {person(row.previous)} <span aria-hidden="true">→</span><span className="sr-only">交给</span> {person(actor)}
              </span> : <>{actor && person(actor)}
                <span>{actions[kind]}</span>
              </>}
              {row.target && person(row.target)}
            </div>
            <div className="task-event-tools">
              <time dateTime={row.at} title={formatDateTime(row.at)}>
                {when.toDateString() === today ? formatShortTime(row.at) : formatShortDateTime(row.at)}
              </time>
            </div>
          </div>
          <EventBody row={row} onRun={openRun} />
          {failed && openRun && <button type="button" className="button-link"
            onClick={openRun}>查看失败详情</button>}
        </div>
      </li>;
    })}</ol>
  </div>;
}
