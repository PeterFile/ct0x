import { useLayoutEffect, useRef, useState } from "react";
import { Avatar } from "../../Avatar";
import type { RunState, WorkDelegation, WorkReport } from "../../api/types";
import type { RecipientNames } from "../chat/mentions";
import { badgeTone, RecordTime, TechnicalFacts } from "./shared";
import "./collaboration-record.css";

const reportKinds = { progress: "进度", question: "提问", blocked: "受阻", delivered: "委派报告", handback: "已回交" } as const;
function DelegationState({ item }: { item: WorkDelegation }) {
  const state = item.execution_state;
  if (item.status === "reported") return <span className="ui-badge" data-tone="success">已回报</span>;
  if (item.status === "suppressed") return <span className="ui-badge" data-tone="warning">未投递</span>;
  const labels: Record<RunState, string> = {
    running: "执行中", starting: "正在启动", failed: "执行失败", failed_reconciled: "执行失败",
    aborted: "已终止", aborted_after_crash: "执行中断", not_started: "未启动", truncated: "输出截断",
    unknown: "待核对", cancel_requested: "取消中", succeeded: "执行结束，未回报",
  };
  const warning = state === "succeeded" || state === "unknown" || state === "cancel_requested";
  const label = !state ? "待回报" : Object.hasOwn(labels, state) ? labels[state] : "执行状态未知";
  return <span className="ui-badge" data-tone={warning ? "warning" : badgeTone(state ?? "pending")}>{label}</span>;
}

export function RecordText({ text }: { text: string }) {
  const ref = useRef<HTMLParagraphElement>(null);
  const [clipped, setClipped] = useState(false);
  const [open, setOpen] = useState(false);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el || open) return;
    const check = () => setClipped(el.scrollHeight > el.clientHeight + 1);
    check();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(check);
    observer.observe(el);
    return () => observer.disconnect();
  }, [text, open]);
  return <div>
    <p ref={ref} className="ops-prose task-collab-text" data-clamped={!open}>{text}</p>
    {clipped && <button type="button" className="button-link" aria-expanded={open} onClick={() => setOpen(!open)}>
      {open ? "收起全文" : "展开全文"}
    </button>}
  </div>;
}

export function CollaborationRecord({ item, names, revision }: {
  item: WorkReport | WorkDelegation; names: RecipientNames; revision: number;
}) {
  const delegation = "delegate_member_id" in item;
  const person = (id?: string) => !id ? "未记录" : id === "user" ? "本地用户" : names.get(id)?.recipient ?? "成员不可见";
  const actor = delegation ? item.delegate_member_id : item.member_id;
  const author = item.author_id;
  const same = !!author && author === (delegation ? item.owner_member_id : item.member_id);
  const role = delegation ? "协作成员" : reportKinds[item.kind];
  const historical = item.task_revision != null && revision != null && item.task_revision !== revision;
  const name = person(actor);
  const label = name + " · " + role;
  return <article className="task-collab-card" aria-label={label}>
    <header>
      {actor && <Avatar id={actor} kind={actor === "user" ? "user" : "member"} size={20} />}
      <span className="collab-person">
        <strong>{name}</strong>
        <span>{role}{!delegation && same && " · 兼登记人"}</span>
      </span>
      <RecordTime at={item.created_at} />
    </header>
    <div className="collab-meta">
      {delegation && <DelegationState item={item} />}
      <span>任务版本 {item.task_revision ?? "未记录"}{historical && `（当前 ${revision}）`}</span>
    </div>
    <RecordText text={delegation ? item.question : item.report} />
    {(delegation || !same || item.coordinator_member_id) && <div className="collab-meta">
      {delegation && <span>{same ? "负责人兼登记人" : "负责人"} {person(item.owner_member_id)}</span>}
      {!same && <span>登记人 {person(author)}</span>}
      {!delegation && item.coordinator_member_id && <span>该次接收协调员 {person(item.coordinator_member_id)}</span>}
    </div>}
    <TechnicalFacts label={delegation ? "查看委派标识" : "查看报告标识"} description={label + " · " + item.created_at} rows={[
      [delegation ? "委派 ID" : "关联委派", delegation ? item.id : item.delegation_id],
      ["所属分派 ID", item.assignment_id], ["登记人轮次", item.author_turn_id], ["登记人执行", item.author_attempt_id],
      ["通知消息", item.notice_message_id], ["报告 ID", delegation ? undefined : item.id],
    ]} />
  </article>;
}
