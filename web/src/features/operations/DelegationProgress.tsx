import { t } from "../../i18n/tasks";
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
} as const satisfies Record<NonNullable<WorkDelegation["state"]>, string>;

export function delegationState(item: WorkDelegation) {
  if (item.execution_state === "cancel_requested") return "取消中" as const;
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
  const rows = <ul className="delegation-progress" aria-label={t("委派进度")}>
    {items.map(item => {
      const label = delegationState(item);
      const waiting = label === states.waiting_dependencies && item.depends_on?.map(id =>
        id === "owner" ? name(task.assignee_member_id) || t("负责人") : name(prior.get(id)) || t("前序成员")).join(t("、"));
      const reason = waiting ? t("等待{0}交回", waiting) : item.attention_reason || item.notice;
      return <li key={item.id} data-state={item.state}>
        <span>{name(item.delegate_member_id) || t("协作成员")} <strong>{t(label)}</strong></span>
        {reason && <span>{reason}</span>}
        {!!item.artifacts?.length && <Disclosure label={t("已交回 {0} 个文件", item.artifacts.length)}>
          {item.artifacts.map(file => <div key={file.path}>{file.path}</div>)}
        </Disclosure>}
      </li>;
    })}
  </ul>;
  return items.length > 1 ? <>
    <Progress label={t("委派回报")} size="sm" value={reported} max={items.length} valueText={t("已回报 {0} / {1}", reported, items.length)} />
    {rows}
  </> : rows;
}
