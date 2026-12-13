import { useEffect, useState } from "react";
import type { Decision, DecisionOption, Member } from "../../api/types";

export function usePermissionExpiry(deadline: number) {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    if (!Number.isFinite(deadline) || deadline <= now) return;
    const timer = setTimeout(() => setNow(Date.now()), Math.min(deadline - Date.now(), 2147483647));
    return () => clearTimeout(timer);
  }, [deadline, now]);
  return !(deadline > now);
}

export function permissionLabel(option: DecisionOption, members?: Member[], inline?: { single: boolean; write: boolean }) {
  if (inline && option.effect === "dismiss") return "拒绝并继续讨论";
  if (inline?.single && option.effect === "authorize_project") return inline.write ? "允许修改并测试" : "允许只读调查";
  const member = members?.find(item => item.id === option.member_id);
  if (!member || !members?.some(item => item.id !== member.id && item.name === member.name)) return option.label;
  return [option.label, member.role, member.id.slice(0, 6)].filter(Boolean).join(" · ");
}

export function PermissionFacts({ decision, members, selected }: {
  decision: Decision; members?: Member[]; selected?: number;
}) {
  const { question, unavailable_option_indices: unavailable } = decision;
  const task = question.requested_task;
  if (!task) return null;
  const options = (question.options ?? []).filter((option, index) =>
    option.effect !== "dismiss" && !unavailable?.includes(index));
  const choice = selected === undefined || unavailable?.includes(selected) ? undefined : question.options?.[selected];
  const targets = choice && choice.effect !== "dismiss" ? [choice] : options;
  const ids = new Set(targets.map(option => option.member_id ?? task.assignee_member_id).filter(Boolean));
  const names = Array.from(ids, id => {
    const member = members?.find(m => m.id === id);
    return member ? [member.name, member.role].filter(Boolean).join(" · ") : id;
  });
  const operation = task.workspace_write ? "workspace_write" : question.policy_operation;
  const action = operation === "workspace_write" ? "修改并测试" :
    operation === "read_only_investigation" ? "只读调查" : "";
  const project = targets.some(option => option.effect === "authorize_project");
  const scope = project ? "当前项目" : "所选目录";
  const persistent = targets.some(option => option.effect === "authorize_permanent");
  const duration = targets.length === 1 ? "持续至撤销频道策略" : "仅本任务，或持续至撤销频道策略";
  return <dl className="permission-facts">
    <dt>申请任务</dt><dd>{task.title}</dd>
    {task.description && task.description !== task.title && !question.facts?.includes(task.description) &&
      <><dt>工作范围</dt><dd>{task.description}</dd></>}
    {task.acceptance && <><dt>补充要求</dt><dd>{task.acceptance}</dd></>}
    {options.length > 0 && <>
      <dt>执行成员</dt><dd>{names.join("、") || "确认时核对唯一可用成员"}</dd>
      {project && <><dt>项目</dt><dd title={decision.project_id}>{decision.project_name
        ? decision.project_name + " · " + decision.project_id.slice(0, 8) : decision.project_id}</dd></>}
      <dt>范围</dt><dd>{action ? scope + " · " + action : "文字工作，不授予目录访问权限"}</dd>
      <dt>期限</dt><dd>{persistent ? duration : "仅本任务，可随时撤销"}</dd>
    </>}
    {question.options?.some(option => option.effect === "dismiss") && <><dt>拒绝后</dt><dd>继续讨论，不授权开工</dd></>}
    {decision.expires_at && Number.isFinite(Date.parse(decision.expires_at)) &&
      <><dt>答复截止</dt><dd><time dateTime={decision.expires_at}>{new Date(decision.expires_at).toLocaleString("zh-CN")}</time></dd></>}
  </dl>;
}
