import { useState } from "react";
import { Icon } from "../../Icon";
import { useCatalog } from "../../api/queries";
import type {
  AgentRun, ArtifactRef, Attempt, DelegationInput, HandbackInput, Member, MemberToolName, Policy, ProviderStatus, RunState, Scope, TaskDetails, WorkDelegation, WorkReport,
} from "../../api/types";
import {
  artifactRef, channelPath, Data, Facts, Field, Form, id, memberOptions, RecordAuthor, Select, Submit, TechnicalFacts, usePage, useRead, value, type PanelContext, type Write,
} from "./shared";
import { ArtifactVersionPicker, type ArtifactVersionSelection } from "./ArtifactVersionPicker";

const reportKinds = { progress: "进度", question: "提问", blocked: "受阻", delivered: "委派报告", handback: "回交协调员" } as const;
export function versionNames(artifacts?: ArtifactRef[]) {
  return artifacts?.map(ref => `${ref.artifact_id} / ${ref.version_id}`).join("，");
}

function memberAllowsTool(member: Member, tool: MemberToolName) {
  return !member.tools?.length || member.tools.includes(tool);
}

function terminatedDelegationOwnerState(state?: RunState) {
  return state === "aborted" || state === "aborted_after_crash" || state === "failed_reconciled";
}

type CollaborationFormProps = { context: PanelContext; scope: Scope; path: string; write: Write };

function DelegationForm({ context, scope, members, path, write }: CollaborationFormProps & { members: Member[] }) {
  const [memberID, setMemberID] = useState("");
  const [selection, setSelection] = useState<ArtifactVersionSelection>();
  const incompletePin = !!selection && !selection.version;
  const candidates = selection?.version ? members.filter(member => memberAllowsTool(member, "read_artifact")) : members;
  const selected = candidates.some(member => member.id === memberID) ? memberID : "";
  return <Form onSubmit={data => {
    const ref = artifactRef(data);
    if (!selected || (selection && !ref)) return;
    const body: DelegationInput = { delegate_member_id: selected, question: value(data, "question"), artifacts: ref ? [ref] : undefined };
    return write.send(path + "/delegations", "POST", body, "委派已登记。");
  }}>
    <Select label="协作成员" name="member" people={candidates} options={memberOptions(candidates)} placeholder="选择本任务的协作成员"
      selected={selected} onChange={setMemberID} required />
    <Field label="委派问题" name="question" multiline required />
    <ArtifactVersionPicker context={context} scope={scope} summary="附上委派成果版本" selection={selection} onSelect={setSelection} />
    {selection?.version && !candidates.length && <p role="status">当前没有可读取成果并回交工作的协作成员。</p>}
    <Submit label="委派工作" busy={write.busy || incompletePin || Boolean(selection?.version && !selected)} />
  </Form>;
}

function HandbackForm({ context, scope, path, write }: CollaborationFormProps) {
  const [selection, setSelection] = useState<ArtifactVersionSelection>();
  return <Form onSubmit={data => {
    const ref = artifactRef(data);
    if (selection && !ref) return;
    const body: HandbackInput = { report: value(data, "report"), artifacts: ref ? [ref] : undefined };
    return write.send(path + "/handbacks", "POST", body, "工作已回交。");
  }}>
    <Field label="回交说明" name="report" multiline required />
    <ArtifactVersionPicker context={context} scope={scope} summary="附上回交成果版本" selection={selection} onSelect={setSelection} />
    <Submit label="回交协调员" busy={write.busy || Boolean(selection && !selection.version)} />
  </Form>;
}

export function TaskCollaboration({ context, write, path, task }: {
  context: PanelContext; write: Write; path: string; task: TaskDetails;
}) {
  const [loaded, setLoaded] = useState(false);
  const delegations = usePage<WorkDelegation>(context, loaded ? path + "/delegations" : "");
  const reports = usePage<WorkReport>(context, loaded ? path + "/reports" : "");
  const providers = useRead<Pick<ProviderStatus, "id" | "mcp_tool_route">[]>(context,
    loaded && task.status === "open" ? "/api/v1/providers" : undefined);
  const attemptPath = loaded && task.active_attempt_id && task.mandate && task.assignment?.mandate_id === task.mandate.id &&
    (task.status === "open" || task.status === "submitted") ? path + "/attempts" : "";
  const attempts = useCatalog<Attempt>(attemptPath, context.revision, context.request);
  const currentAttempt = attempts.data?.find(attempt => attempt.id === task.active_attempt_id &&
    attempt.task_revision === task.revision && attempt.assignment_id === task.assignment?.id);
  const turnID = currentAttempt?.turn_id;
  const ownerTurn = useRead<Pick<AgentRun, "member_id" | "task_id" | "state">>(context, turnID ? "/api/v1/me/agent-runs/" + id(turnID) : undefined);
  const owner = task.assignment?.member_id;
  const scopeError = attempts.error || ownerTurn.error;
  const scopeLoading = !!attemptPath && (!attempts.data || (!!turnID && !ownerTurn.data));
  const hasOwnerTurn = Boolean(turnID) && ownerTurn.data?.task_id === task.id && ownerTurn.data.member_id === owner && !scopeError;
  const ownerFrozen = currentAttempt?.state === "unknown" || currentAttempt?.state === "cancel_requested" ||
    ownerTurn.data?.state === "unknown" || ownerTurn.data?.state === "cancel_requested";
  const delegationNeedsNewAttempt = task.status === "open" && !ownerFrozen &&
    (terminatedDelegationOwnerState(currentAttempt?.state) || (hasOwnerTurn && terminatedDelegationOwnerState(ownerTurn.data?.state)));
  const policy = useRead<Pick<Policy, "coordinator_member_id" | "enabled" | "allow_preparation" | "discussion_budget">>(context,
    hasOwnerTurn ? channelPath(task) + "/policy" : undefined);
  const coordinatorID = policy.data?.coordinator_member_id;
  const canHandBack = hasOwnerTurn && !ownerFrozen && !!coordinatorID && coordinatorID !== owner && context.members.some(member =>
    member.id === coordinatorID && member.status === "active" && !member.task_id);
  const canDelegate = task.status === "open" && hasOwnerTurn && !ownerFrozen && !delegationNeedsNewAttempt && policy.data?.enabled === true &&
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
    <summary><Icon name="members" />任务内协作</summary>
    {loaded && <>
      {!hasOwnerTurn && (task.status === "open" || attemptPath) && (
        scopeError ? <p role="alert">{scopeError}</p> :
        scopeLoading ? <p role="status">正在读取负责人的执行轮次…</p> :
        delegationNeedsNewAttempt ? null : <p role="status">等待负责人开始执行。</p>
      )}
      {hasOwnerTurn && ownerFrozen && <p role="status">负责人当前执行处于待对账或取消中，完成对账前不能发起委派或回交。</p>}
      <section aria-label="任务委派">
        <h4>委派</h4>
        {delegationNeedsNewAttempt && <p role="status">负责人当前执行已结束，需开始新的执行才能发起委派。</p>}
        <Data {...delegations}>
          {delegations.data?.items.length ? delegations.data.items.map(item => <article key={item.id}>
            <RecordAuthor members={context.members} id={item.delegate_member_id} at={item.created_at} label="协作成员" />
            <p className="ops-prose">{item.question}</p>
            <Facts rows={[
              ["状态", item.status === "reported" ? "已回报" : "待回报"],
              ["负责人", memberName(item.owner_member_id)],
              ["登记人", memberName(item.author_id)], ["任务版本", item.task_revision], ["固定成果版本数", item.artifacts?.length],
            ]} />
            <TechnicalFacts rows={[
              ["委派 ID", item.id], ["分派 ID", item.assignment_id], ["授权 ID", item.mandate_id], ["授权代次", item.authority_generation],
              ["关联轮次", item.author_turn_id], ["关联执行", item.author_attempt_id], ["通知消息", item.notice_message_id],
              ["成果版本", versionNames(item.artifacts)],
            ]} />
          </article>) : <p>没有委派记录。</p>}
          {delegations.controls}
        </Data>
        {canDelegate && providers.error && <p role="alert">{providers.error}</p>}
        {delegateMembers.length > 0 &&
          <DelegationForm key={turnID} context={context} scope={task} members={delegateMembers} path={path} write={write} />}
      </section>
      <section aria-label="报告与回交">
        <h4>报告与回交</h4>
        <Data {...reports}>
          {reports.data?.items.length ? reports.data.items.map(item => <article key={item.id}>
            <RecordAuthor members={context.members} id={item.member_id} at={item.created_at} label={reportKinds[item.kind]} />
            <p className="ops-prose">{item.report}</p>
            <Facts rows={[
              ["登记人", memberName(item.author_id)],
              ["接收协调员", memberName(item.coordinator_member_id)], ["任务版本", item.task_revision], ["固定成果版本数", item.artifacts?.length],
            ]} />
            <TechnicalFacts rows={[
              ["关联委派", item.delegation_id], ["分派 ID", item.assignment_id], ["授权 ID", item.mandate_id],
              ["授权代次", item.authority_generation], ["关联轮次", item.author_turn_id], ["关联执行", item.author_attempt_id],
              ["通知消息", item.notice_message_id], ["成果版本", versionNames(item.artifacts)],
            ]} />
          </article>) : <p>没有报告或回交记录。</p>}
          {reports.controls}
        </Data>
        {policy.error && <p role="alert">{policy.error}</p>}
        {canHandBack && <HandbackForm key={turnID} context={context} scope={task} path={path} write={write} />}
      </section>
    </>}
  </details>;
}
