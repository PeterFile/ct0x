import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { Icon } from "../../Icon";
import { useCatalog } from "../../api/queries";
import type {
  AgentRun, Attempt, Member, MemberToolName, Policy, ProviderStatus, RunState, TaskDetails, WorkDelegation, WorkReport,
} from "../../api/types";
import {
  channelPath, Data, id, usePage, useRead, type PanelContext, type Write,
} from "./shared";
import { recipientNames } from "../chat/mentions";
import { CollaborationForm } from "./CollaborationForm";
import type { TaskDrafts } from "./task-draft";
import { CollaborationRecord } from "./CollaborationRecord";

function memberAllowsTool(member: Member, tool: MemberToolName) {
  return !member.tools?.length || member.tools.includes(tool);
}

function terminatedDelegationOwnerState(state?: RunState) {
  return state === "aborted" || state === "aborted_after_crash" || state === "failed_reconciled";
}

function useHistoryHeading(cursor?: string) {
  const previous = useRef(cursor);
  const heading = useRef<HTMLHeadingElement>(null);
  useLayoutEffect(() => {
    if (cursor === previous.current) return;
    previous.current = cursor;
    const node = heading.current;
    if (!node || !node.getClientRects().length) return;
    const focused = document.activeElement;
    if (focused !== document.body && !node.parentElement?.querySelector(":scope > .button-row")?.contains(focused)) return;
    node.focus({ preventScroll: true });
    node.scrollIntoView({ block: "start" });
  }, [cursor]);
  return heading;
}

export function TaskCollaboration({ context, write, path, task, assigned, drafts, refreshing }: {
  drafts: TaskDrafts; refreshing: boolean;
  context: PanelContext; write: Write; path: string; task: TaskDetails; assigned: boolean;
}) {
  const [loaded, setLoaded] = useState(false);
  const delegations = usePage<WorkDelegation>(context, loaded ? path + "/delegations" : "", undefined, false, "下一页委派", "回到委派首页");
  const reports = usePage<WorkReport>(context, loaded ? path + "/reports" : "", undefined, false, "下一页报告", "回到报告首页");
  const delegationHeading = useHistoryHeading(delegations.before);
  const reportHeading = useHistoryHeading(reports.before);
  const providers = useRead<Pick<ProviderStatus, "id" | "mcp_tool_route">[]>(context,
    loaded && assigned ? "/api/v1/providers" : undefined);
  const attemptPath = loaded && assigned && task.active_attempt_id ? path + "/attempts" : "";
  const attempts = useCatalog<Attempt>(attemptPath, context.revision, context.request);
  const currentAttempt = attempts.data?.find(attempt => attempt.id === task.active_attempt_id &&
    attempt.project_id === task.project_id && attempt.channel_id === task.channel_id && attempt.task_id === task.id &&
    attempt.task_revision === task.revision && attempt.assignment_id === task.assignment?.id);
  const turnID = currentAttempt?.turn_id;
  const ownerTurn = useRead<Pick<AgentRun, "id" | "project_id" | "channel_id" | "member_id" | "task_id" | "state">>(context, turnID ? "/api/v1/me/agent-runs/" + id(turnID) : undefined);
  const owner = task.assignment?.member_id;
  const turn = ownerTurn.data;
  const mismatched = turn && (turn.task_id !== task.id || turn.member_id !== owner || turn.id !== turnID ||
    turn.project_id !== task.project_id || turn.channel_id !== task.channel_id);
  const scopeError = attempts.error ? "负责人执行记录读取失败：" + attempts.error :
    ownerTurn.error ? "负责人轮次读取失败：" + ownerTurn.error : mismatched ? "轮次与当前任务或负责人不符。" : "";
  const scopeLoading = !!attemptPath && (!attempts.data || (!!turnID && !ownerTurn.data));
  const hasOwnerTurn = assigned && !!turnID && !!turn && !scopeError &&
    task.assignee_member_id === owner && context.members.some(member => member.id === owner && member.status === "active");
  const ownerFrozen = currentAttempt?.state === "unknown" || currentAttempt?.state === "cancel_requested" ||
    ownerTurn.data?.state === "unknown" || ownerTurn.data?.state === "cancel_requested";
  const delegationNeedsNewAttempt = assigned && !ownerFrozen &&
    (terminatedDelegationOwnerState(currentAttempt?.state) || (hasOwnerTurn && terminatedDelegationOwnerState(ownerTurn.data?.state)));
  const policy = useRead<Policy>(context,
    hasOwnerTurn ? channelPath(task) + "/policy" : undefined);
  const coordinatorID = policy.data?.coordinator_member_id;
  const allowed = policy.data?.allowed_worker_ids;
  const permitted = (target: string) => !allowed?.length || allowed.includes(target);
  const explicit = !!policy.data && !policy.data.id && task.mandate?.authority_kind === "local_user_explicit";
  const canHandBack = !context.readOnly && hasOwnerTurn && !ownerFrozen && !!coordinatorID && coordinatorID !== owner && context.members.some(member =>
    member.id === coordinatorID && member.status === "active" && !member.task_id);
  const canDelegate = !context.readOnly && hasOwnerTurn && !ownerFrozen && !delegationNeedsNewAttempt && (explicit ||
    policy.data?.enabled === true && policy.data.allow_preparation === true && policy.data.discussion_budget > 0);
  const providersWithMCP = new Set<string>();
  for (const provider of providers.data ?? []) {
    if (provider.mcp_tool_route) providersWithMCP.add(provider.id);
  }
  const delegateMembers = canDelegate ? context.members.filter(member => member.status === "active" && member.id !== owner &&
    permitted(member.id) &&
    member.provider_id && providersWithMCP.has(member.provider_id) &&
    (!member.task_id || member.task_id === task.id) &&
    memberAllowsTool(member, "handback_work")) : [];
  const frozen = currentAttempt?.state === "unknown" || turn?.state === "unknown" ? "待核对" : "取消中";
  const checking = refreshing || (assigned && (scopeLoading || attempts.revision !== context.revision ||
    ownerTurn.loading || policy.loading));
  const authority = JSON.stringify([task.revision, task.mandate?.id, task.assignment?.id, owner, currentAttempt?.id, turnID]);
  const eligibility = hasOwnerTurn && !context.readOnly && !ownerFrozen && !delegationNeedsNewAttempt && policy.data;
  const restriction = !eligibility ? "" : !explicit && !eligibility.enabled ? "当前策略未开启协作委派。" :
    !explicit && !eligibility.allow_preparation ? "当前策略不允许发起委派。" :
    !explicit && eligibility.discussion_budget <= 0 ? "讨论预算已用尽，不能发起委派。" :
    providers.data && !delegateMembers.length ? "暂无具备回交能力的可用协作成员。" : "";
  const names = useMemo(() => recipientNames(context.members), [context.members]);

  return <details onToggle={event => { if (event.currentTarget.open) setLoaded(true); }}>
    <summary><Icon name="members" size={16} /><span>任务内协作</span>
      {ownerFrozen && <small className="collab-alert">{frozen}</small>}
    </summary>
    {loaded && <div className="task-collab-body">
      {!hasOwnerTurn && assigned && !ownerFrozen && (
        scopeError ? <p role="alert">{scopeError} 仅可查阅历史记录。</p> :
        scopeLoading ? <p role="status">正在读取负责人的本轮执行…</p> :
        !delegationNeedsNewAttempt && (turnID || (attemptPath && !currentAttempt) ?
          <p role="alert">无法核对当前分派或负责人，暂不能委派或回交。</p> :
          (task.status === "queued" || task.status === "running") && <p role="status">等待负责人开始执行。</p>)
      )}
      {ownerFrozen && <p role="status" className="collab-alert">负责人本轮执行{frozen}，暂不能委派或回交。</p>}
      {policy.error && <p role="alert">未能核对委派和回交资格：{policy.error}</p>}
      <section aria-label="任务委派">
        <h4 ref={delegationHeading} tabIndex={-1}>委派</h4>
        {delegationNeedsNewAttempt && <p className="ui-callout" data-tone="warning" role="status">负责人当前执行已结束，需在「执行记录与工作树」开始新的执行才能发起委派。</p>}
        <Data {...delegations} label="委派记录">
          {delegations.data?.items.length ? delegations.data.items.map(item =>
            <CollaborationRecord key={item.id} item={item} names={names} revision={task.revision} />) :
            <p className="muted">本页没有委派记录</p>}
          {delegations.controls}
        </Data>
        {canDelegate && providers.error && <p role="alert">暂时无法核对协作成员：{providers.error}</p>}
        {restriction && <p className="muted">{restriction}</p>}
        <CollaborationForm members={delegateMembers} path={path} names={names} drafts={drafts} write={write}
          authority={authority} checking={checking || providers.loading} onSent={delegations.first} />
      </section>
      <section aria-label="报告与回交">
        <h4 ref={reportHeading} tabIndex={-1}>报告与回交</h4>
        <Data {...reports} label="任务报告">
          {reports.data?.items.length ? reports.data.items.map(item =>
            <CollaborationRecord key={item.id} item={item} names={names} revision={task.revision} />) :
            <p className="muted">本页没有报告或回交记录</p>}
          {reports.controls}
        </Data>
        {canHandBack && !permitted(coordinatorID) && <p className="muted">
          当前协调员 {names.get(coordinatorID)?.recipient} 不在频道允许的成员中，暂不能回交。
        </p>}
        <CollaborationForm coordinator={canHandBack && permitted(coordinatorID) ? coordinatorID : ""} path={path} names={names} drafts={drafts} write={write}
          authority={JSON.stringify([authority, coordinatorID])} checking={checking} onSent={reports.first} />
      </section>
    </div>}
  </details>;
}
