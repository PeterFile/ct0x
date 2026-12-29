import type { Member, TaskDetails, WorkDelegation } from "../../api/types";
import { Disclosure } from "../../ui/Accordion";
import { Progress } from "../../ui/Progress";
import { recipientNames } from "../chat/mentions";

const states = {
  queued: "待执行",
  running: "执行中",
  waiting_dependencies: "等待依赖",
  waiting_for_children: "等待子委派",
  reported: "已回报",
  failed: "执行失败",
  missing_handback: "未交回",
  awaiting_reconciliation: "待核对",
  suppressed: "已停止",
} satisfies Record<NonNullable<WorkDelegation["state"]>, string>;

export function delegationState(item: WorkDelegation) {
  if (item.execution_state === "cancel_requested") return "取消中";
  if (item.status === "waiting_dependencies") return states.waiting_dependencies;
  if (item.state) return states[item.state];
  if (item.status === "suppressed") return states.suppressed;
  if (item.status === "reported") return states.reported;
  return item.execution_state === "running" ? states.running : states.queued;
}

export function DelegationProgress({ task, members, items }: {
  task: TaskDetails;
  members: Member[];
  items: WorkDelegation[];
}) {
  const names = recipientNames(members);
  const name = (id?: string) => id && names.get(id)?.recipient;
  const prior = new Map(items.map(item => [item.id, item.delegate_member_id]));
  const reported = items.filter(item => delegationState(item) === states.reported).length;
  const rows = <ul className="delegation-progress" aria-label="委派进度">
    {items.map(item => {
      const label = delegationState(item);
      const waiting = label === states.waiting_dependencies && item.depends_on?.map(id =>
        id === "owner" ? name(task.assignee_member_id) || "负责人" : name(prior.get(id)) || "前序成员").join("、");
      const reason = waiting ? `等待${waiting}交回` : item.attention_reason || item.notice;
      return <li key={item.id} data-state={item.state}>
        <span>{name(item.delegate_member_id) || "协作成员"} <strong>{label}</strong></span>
        {reason && <span>{reason}</span>}
        {!!item.artifacts?.length && <Disclosure label={`已交回 ${item.artifacts.length} 个文件`}>
          {item.artifacts.map(file => <div key={file.path}>{file.path}</div>)}
        </Disclosure>}
      </li>;
    })}
  </ul>;
  return items.length > 1 ? <>
    <Progress label="委派回报" size="sm" value={reported} max={items.length} valueText={`已回报 ${reported} / ${items.length}`} />
    {rows}
  </> : rows;
}
