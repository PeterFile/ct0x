import { createContext, useContext, useRef, useState } from "react";
import { Avatar, MemberName } from "../../Avatar";
import { Icon } from "../../Icon";
import { channelPath, query } from "../../api/client";
import { useQuery } from "../../api/queries";
import type { Decision, Member, MemberWorkItem, Page } from "../../api/types";
import { statusTone } from "../../ui/format";
import { statuses } from "../chat/liveStatus";
import { taskStates } from "../operations/task-status";
import { decisionMember, runAction, useMemberActivity } from "./MemberActivity";

type WorkContext = {
  revision: number;
  readOnly: boolean;
  decisionError?: string;
  onMention: (id: string) => void;
  onQuestion: (decision: Decision) => void;
  onTask: (id: string) => void;
  onRun: (member: Member, turn: string, target: "timeline" | "usage") => void;
};

export const MemberWork = createContext<WorkContext | undefined>(undefined);

const groups = { turns: "当前运行", tasks: "负责和受托的任务", history: "历史记录" } as const;
const date = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" });
const delegationLabels = { active: "已委派", reported: "已回报", suppressed: "已停止" };
const kinds = { turn: "追踪", task: "负责", delegation: "受托" };

function workStatus(item: MemberWorkItem, memberId: string, activity: ReturnType<typeof useMemberActivity>) {
  if (item.kind === "task") return taskStates[item.state];
  if (item.kind === "delegation") return delegationLabels[item.state];
  if (item.section === "turns") {
    if (activity.fallback.mood === "unknown") return "状态未知";
    const run = activity.fresh && activity.runs.get(item.id);
    if (run && run.member_id === memberId && !run.closed) {
      const action = runAction(run);
      return action.detail ?? action.label;
    }
  }
  return item.state === "succeeded" ? "已完成" : statuses[item.state];
}

function WorkRows({ rows, member, context, close }: {
  rows: MemberWorkItem[]; member: Member; context: WorkContext; close: () => void;
}) {
  const activity = useMemberActivity();
  function open(item: MemberWorkItem, target: "timeline" | "usage") {
    close();
    if (item.kind === "turn") context.onRun(member, item.id, target);
    else context.onTask(item.task_id);
  }
  return Object.entries(groups).map(([section, title]) => {
    const items = rows.filter(item => item.section === section);
    if (!items.length) return null;
    return <div key={section} role="group" aria-label={title} className="work-group">
      <strong>{title}</strong>
      {items.map(item => <div key={item.kind + item.id} className="work-row" role="presentation">
        <button type="button" role="menuitem" tabIndex={-1} onClick={() => open(item, "timeline")}>
          <span>{item.title || "频道消息"}</span>
          <small>{kinds[item.kind]} · {workStatus(item, member.id, activity)} · <time dateTime={item.created_at}>{date.format(new Date(item.created_at))}</time></small>
        </button>
        {item.kind === "turn" && <button type="button" role="menuitem" tabIndex={-1} aria-label={"用量 · " + (item.title || "频道消息")}
          onClick={() => open(item, "usage")}>用量</button>}
      </div>)}
    </div>;
  });
}

export function WorkMenu({ member, onRecipient, close }: { member: Member; onRecipient: () => void; close: () => void }) {
  const context = useContext(MemberWork);
  const { actions, fallback, decisions } = useMemberActivity();
  const action = actions.get(member.id) ?? fallback;
  const name = member.name || "成员";
  const questions = decisions.filter(item => decisionMember(item) === member.id);
  const header = useRef<HTMLDivElement>(null);
  const tools = useRef<HTMLDivElement>(null);
  const [before, setBefore] = useState("");
  const [retry, setRetry] = useState(0);
  const path = channelPath(member) + "/members/" + encodeURIComponent(member.id) + "/work";
  const { data, error } = useQuery<Page<MemberWorkItem>>(context ? query(path, { before, limit: 12 }) : "", (context?.revision ?? 0) + retry);
  const rows = data?.items ?? [];
  const recipient = !context?.readOnly && !member.task_id;
  const tone = statusTone(action.mood === "question" ? "waiting" : action.mood);
  function choose(callback: () => void) {
    close();
    callback();
  }
  function showPage(cursor: string) {
    (tools.current?.querySelector("button") ?? header.current?.querySelector("button"))?.focus();
    if (cursor === before) setRetry(value => value + 1);
    else setBefore(cursor);
  }
  return <>
    <div className="member-work-banner" aria-hidden="true" />
    <div ref={header} className="work-identity" role="presentation">
      <Avatar id={member.id} size={48} mood={action.mood} />
      <div>
        <MemberName id={member.id} distinguish>{name}</MemberName>
        {member.role && <p>{member.role}</p>}
        <small className="work-status" data-tone={tone}>{action.mood === "working" && action.detail || action.label}</small>
      </div>
      <button type="button" role="menuitem" tabIndex={-1} className="icon-button work-close" aria-label="关闭成员资料" onClick={close}>
        <Icon name="close" size={16} />
      </button>
    </div>
    <div className="work-meta" role="presentation">
      <span className="ui-badge">{member.lifecycle === "temporary" ? "临时成员" : "固定成员"}</span>
      {member.provider_id && <span className="ui-badge work-mono">{member.provider_id}</span>}
      {member.model && <span className="ui-badge work-mono">{member.model}</span>}
    </div>
    {recipient && <div ref={tools} className="work-tools" role="group" aria-label="成员快捷操作">
      <button type="button" role="menuitem" tabIndex={-1} className="button-secondary" onClick={() => choose(onRecipient)}>
        <Icon name="at" size={16} />设为消息接收者
      </button>
    </div>}
    {context && <>
      {!!questions.length && <div role="group" aria-label="待答问题" className="work-group work-questions">
        <strong>待答问题</strong>
        {questions.map(question => <button type="button" role="menuitem" tabIndex={-1} key={question.id}
          onClick={() => choose(() => context.onQuestion(question))}>
          <Icon name="decisions" size={16} /><span>{question.question.text}</span>
        </button>)}
      </div>}
      {context.decisionError && <p role="alert">待答问题读取失败</p>}
      {error ? <button type="button" role="menuitem" tabIndex={-1} onClick={() => showPage(before)}>工作记录读取失败，重试</button>
        : !data ? <p role="status">正在读取工作记录…</p> : <>
          {!rows.length && <p role="status">{before ? "没有更早的记录" : "暂无工作记录"}</p>}
          <WorkRows rows={rows} member={member} context={context} close={close} />
        </>}
      {before && <button type="button" role="menuitem" tabIndex={-1} onClick={() => showPage("")}>回到最新</button>}
      {!error && data?.next_cursor && data.next_cursor !== before &&
        <button type="button" role="menuitem" tabIndex={-1} onClick={() => showPage(data.next_cursor)}>查看更多</button>}
    </>}
  </>;
}
