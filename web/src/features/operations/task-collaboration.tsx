import { useState } from "react";
import { Icon } from "../../Icon";
import { useCatalog } from "../../api/queries";
import type {
  AgentRun, Attempt, DelegationInput, HandbackInput, Member, MemberToolName, Policy, ProviderStatus, RunState, TaskDetails, WorkDelegation, WorkReport,
} from "../../api/types";
import {
  badgeTone, channelPath, Data, Facts, Field, Form, id, memberOptions, RecordAuthor, Select, Submit, TechnicalFacts, usePage, useRead, value, type PanelContext, type Write,
} from "./shared";

const reportKinds = { progress: "进度", question: "提问", blocked: "受阻", delivered: "委派报告", handback: "回交协调员" } as const;
function DelegationState({ item }: { item: WorkDelegation }) {
  const state = item.execution_state;
  if (item.status === "reported") return <span className="ui-badge" data-tone="success">已回报</span>;
  if (item.status === "suppressed") return <span className="ui-badge">未投递</span>;
  const labels: Partial<Record<RunState, string>> = {
    running: "执行中", starting: "正在启动", failed: "执行失败", failed_reconciled: "执行失败",
    aborted: "已终止", aborted_after_crash: "执行中断", not_started: "未启动", truncated: "输出截断",
    unknown: "待核对", cancel_requested: "取消中", succeeded: "执行结束，未回报",
  };
  return <span className="ui-badge" data-tone={badgeTone(state ?? "pending")}>{state ? labels[state] : "待回报"}</span>;
}

function memberAllowsTool(member: Member, tool: MemberToolName) {
  return !member.tools?.length || member.tools.includes(tool);
}

function terminatedDelegationOwnerState(state?: RunState) {
  return state === "aborted" || state === "aborted_after_crash" || state === "failed_reconciled";
}

function DelegationForm({ members, path, write }: { members: Member[]; path: string; write: Write }) {
  const [memberID, setMemberID] = useState("");
  const selected = members.some(member => member.id === memberID) ? memberID : "";
  return <Form onSubmit={data => {
    if (!selected) return;
    const body: DelegationInput = { delegate_member_id: selected, question: value(data, "question") };
    return write.send(path + "/delegations", "POST", body, "委派已登记。");
  }}>
    <Select label="协作成员" name="member" people={members} options={memberOptions(members)} placeholder="选择本任务的协作成员"
      selected={selected} onChange={setMemberID} required />
    <Field label="委派问题" name="question" multiline required />
    <Submit label="委派工作" busy={write.busy} primary />
  </Form>;
}

export function TaskCollaboration({ context, write, path, task, assigned }: {
  context: PanelContext; write: Write; path: string; task: TaskDetails; assigned: boolean;
}) {
  const [loaded, setLoaded] = useState(false);
  const delegations = usePage<WorkDelegation>(context, loaded ? path + "/delegations" : "");
  const reports = usePage<WorkReport>(context, loaded ? path + "/reports" : "");
  const providers = useRead<Pick<ProviderStatus, "id" | "mcp_tool_route">[]>(context,
    loaded && assigned ? "/api/v1/providers" : undefined);
  const attemptPath = loaded && assigned && task.active_attempt_id ? path + "/attempts" : "";
  const attempts = useCatalog<Attempt>(attemptPath, context.revision, context.request);
  const currentAttempt = attempts.data?.find(attempt => attempt.id === task.active_attempt_id &&
    attempt.task_revision === task.revision && attempt.assignment_id === task.assignment?.id);
  const turnID = currentAttempt?.turn_id;
  const ownerTurn = useRead<Pick<AgentRun, "member_id" | "task_id" | "state">>(context, turnID ? "/api/v1/me/agent-runs/" + id(turnID) : undefined);
  const owner = task.assignment?.member_id;
  const scopeError = attempts.error || ownerTurn.error;
  const scopeLoading = !!attemptPath && (!attempts.data || (!!turnID && !ownerTurn.data));
  const hasOwnerTurn = assigned && Boolean(turnID) && ownerTurn.data?.task_id === task.id && ownerTurn.data.member_id === owner && !scopeError;
  const ownerFrozen = currentAttempt?.state === "unknown" || currentAttempt?.state === "cancel_requested" ||
    ownerTurn.data?.state === "unknown" || ownerTurn.data?.state === "cancel_requested";
  const delegationNeedsNewAttempt = assigned && !ownerFrozen &&
    (terminatedDelegationOwnerState(currentAttempt?.state) || (hasOwnerTurn && terminatedDelegationOwnerState(ownerTurn.data?.state)));
  const policy = useRead<Pick<Policy, "coordinator_member_id" | "enabled" | "allow_preparation" | "discussion_budget">>(context,
    hasOwnerTurn ? channelPath(task) + "/policy" : undefined);
  const coordinatorID = policy.data?.coordinator_member_id;
  const canHandBack = hasOwnerTurn && !ownerFrozen && !!coordinatorID && coordinatorID !== owner && context.members.some(member =>
    member.id === coordinatorID && member.status === "active" && !member.task_id);
  const canDelegate = hasOwnerTurn && !ownerFrozen && !delegationNeedsNewAttempt && policy.data?.enabled === true &&
    policy.data.allow_preparation === true && policy.data.discussion_budget > 0;
  const providersWithMCP = new Set<string>();
  for (const provider of providers.data ?? []) {
    if (provider.mcp_tool_route) providersWithMCP.add(provider.id);
  }
  const delegateMembers = canDelegate ? context.members.filter(member => member.status === "active" && member.id !== owner &&
    member.provider_id && providersWithMCP.has(member.provider_id) &&
    (!member.task_id || member.task_id === task.id) &&
    memberAllowsTool(member, "handback_work")) : [];
  const memberName = (id?: string) => id === "user" ? "本地用户" :
    id && (context.members.find(member => member.id === id)?.name || "成员不可见");

  return <details onToggle={event => { if (event.currentTarget.open) setLoaded(true); }}>
    <summary><Icon name="members" size={16} />任务内协作</summary>
    {loaded && <div className="task-collab-body">
      {!hasOwnerTurn && assigned && (
        scopeError ? <p role="alert">{scopeError}</p> :
        scopeLoading ? <p role="status">正在读取负责人的执行轮次…</p> :
        !delegationNeedsNewAttempt && (task.status === "queued" || task.status === "running") &&
          <p className="ui-callout" role="status">等待负责人开始执行。</p>
      )}
      {hasOwnerTurn && ownerFrozen && <p className="ui-callout" data-tone="warning" role="status">负责人当前执行处于待对账或取消中，完成对账前不能发起委派或回交。</p>}
      <section aria-label="任务委派">
        <h4>委派</h4>
        {delegationNeedsNewAttempt && <p className="ui-callout" data-tone="warning" role="status">负责人当前执行已结束，需开始新的执行才能发起委派。</p>}
        <Data {...delegations} label="委派记录">
          {delegations.data?.items.length ? delegations.data.items.map(item => <article key={item.id} className="task-collab-card">
            <RecordAuthor members={context.members} id={item.delegate_member_id} at={item.created_at} label="协作成员" />
            <p className="ops-prose task-collab-text">{item.question}</p>
            <Facts rows={[
              ["状态", <DelegationState item={item} />],
              ["负责人", memberName(item.owner_member_id)],
              ["登记人", memberName(item.author_id)], ["任务版本", item.task_revision],
            ]} />
            <TechnicalFacts rows={[
              ["委派 ID", item.id], ["分派 ID", item.assignment_id],
              ["关联轮次", item.author_turn_id], ["关联执行", item.author_attempt_id], ["通知消息", item.notice_message_id],
            ]} />
          </article>) : <p className="muted">没有委派记录。</p>}
          {delegations.controls}
        </Data>
        {canDelegate && providers.error && <p role="alert">{providers.error}</p>}
        {delegateMembers.length > 0 &&
          <DelegationForm key={turnID} members={delegateMembers} path={path} write={write} />}
      </section>
      <section aria-label="报告与回交">
        <h4>报告与回交</h4>
        <Data {...reports} label="任务报告">
          {reports.data?.items.length ? reports.data.items.map(item => <article key={item.id} className="task-collab-card">
            <RecordAuthor members={context.members} id={item.member_id} at={item.created_at} label={reportKinds[item.kind]} />
            <p className="ops-prose task-collab-text">{item.report}</p>
            <Facts rows={[
              ["登记人", memberName(item.author_id)],
              ["接收协调员", memberName(item.coordinator_member_id)], ["任务版本", item.task_revision],
            ]} />
            <TechnicalFacts rows={[
              ["关联委派", item.delegation_id], ["分派 ID", item.assignment_id],
              ["关联轮次", item.author_turn_id], ["关联执行", item.author_attempt_id],
              ["通知消息", item.notice_message_id], ["报告 ID", item.id],
            ]} />
          </article>) : <p className="muted">没有报告或回交记录。</p>}
          {reports.controls}
        </Data>
        {policy.error && <p role="alert">{policy.error}</p>}
        {canHandBack && <Form key={turnID} onSubmit={data => {
          const body: HandbackInput = { report: value(data, "report") };
          return write.send(path + "/handbacks", "POST", body, "工作已回交。");
        }}>
          <Field label="回交说明" name="report" multiline required />
          <Submit label="回交协调员" busy={write.busy} primary />
        </Form>}
      </section>
    </div>}
  </details>;
}
