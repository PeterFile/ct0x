import { useState } from "react";
import { useCatalog } from "../../api/queries";
import type {
  AgentRun, ArtifactRef, Attempt, DelegationInput, HandbackInput, Member, MemberToolName, Policy, ProviderStatus, RunState, TaskDetails, Verification, VerificationCandidatePage, VerificationRequestInput, WorkDelegation, WorkReport,
} from "../../api/types";
import {
  channelPath, Data, Facts, Field, Form, id, memberOptions, query, Select, Submit, usePage, useRead, value, type PanelContext, type Write,
} from "./shared";

const reportKinds = { progress: "进度", question: "提问", blocked: "受阻", delivered: "委派报告", handback: "回交协调员" } as const;
export const verificationStates = { pending: "已安排", passed: "验证通过", failed: "验证失败", inconclusive: "结论不明" } as const;
const verificationExecutionStates: Record<RunState, string> = {
  starting: "验证正在启动",
  running: "验证执行中",
  cancel_requested: "已请求取消验证",
  unknown: "验证执行结果未知",
  not_started: "验证未启动",
  succeeded: "验证轮次已结束",
  failed: "验证执行失败",
  aborted: "验证执行已终止",
  truncated: "验证执行输出截断",
  failed_reconciled: "验证执行经对账确认失败",
  aborted_after_crash: "验证执行经对账确认终止",
};

export function verificationRequestStatus(check: Verification) {
  if (check.id !== check.request_id || check.outcome !== "pending") return;
  if (check.verdict_id) return "已收到验证结论";
  return check.execution_state ? `${verificationExecutionStates[check.execution_state]}，尚无验证结论` : "已安排";
}

export function versionNames(artifacts?: ArtifactRef[]) {
  return artifacts?.map(ref => `${ref.artifact_id} / ${ref.version_id}`).join("，");
}

function memberAllowsTool(member: Member, tool: MemberToolName) {
  return !member.tools?.length || member.tools.includes(tool);
}

function terminatedDelegationOwnerState(state?: RunState) {
  return state === "aborted" || state === "aborted_after_crash" || state === "failed_reconciled";
}

function DelegationForm({ members, path, threadID, write }: { members: Member[]; path: string; threadID: string; write: Write }) {
  const [memberID, setMemberID] = useState("");
  const [artifactID, setArtifactID] = useState("");
  const [versionID, setVersionID] = useState("");
  const artifact_id = artifactID.trim();
  const version_id = versionID.trim();
  const ref = artifact_id && version_id ? { artifact_id, version_id } : undefined;
  const incompletePin = !ref && Boolean(artifact_id || version_id);
  const candidates = ref ? members.filter(member => memberAllowsTool(member, "read_artifact")) : members;
  const selected = candidates.some(member => member.id === memberID) ? memberID : "";
  return <Form onSubmit={data => {
    if (!selected || incompletePin) return;
    const body: DelegationInput = { delegate_member_id: selected, question: value(data, "question"), artifacts: ref ? [ref] : undefined };
    return write.send(query(path + "/delegations", { thread_id: threadID }), "POST", body, "委派已登记。");
  }}>
    <Select label="协作成员" name="member" options={memberOptions(candidates)} placeholder="选择本任务的协作成员"
      selected={selected} onChange={setMemberID} required />
    <Field label="委派问题" name="question" multiline required />
    <details><summary>附上委派成果版本</summary>
      <label>成果 ID<input name="artifact_id" value={artifactID} onChange={event => setArtifactID(event.currentTarget.value)} /></label>
      <label>成果版本 ID<input name="version_id" value={versionID} onChange={event => setVersionID(event.currentTarget.value)} /></label>
      {incompletePin && <p role="status">请同时填写成果 ID 和成果版本 ID。</p>}
    </details>
    {ref && !candidates.length && <p role="status">当前没有可读取成果并回交工作的协作成员。</p>}
    <Submit label="委派工作" busy={write.busy || incompletePin || Boolean(ref && !selected)} />
  </Form>;
}

function HandbackForm({ path, threadID, write }: { path: string; threadID: string; write: Write }) {
  const [artifactID, setArtifactID] = useState("");
  const [versionID, setVersionID] = useState("");
  const artifact_id = artifactID.trim();
  const version_id = versionID.trim();
  const ref = artifact_id && version_id ? { artifact_id, version_id } : undefined;
  const incompletePin = !ref && Boolean(artifact_id || version_id);
  return <Form onSubmit={data => {
    if (incompletePin) return;
    const body: HandbackInput = { report: value(data, "report"), artifacts: ref ? [ref] : undefined };
    return write.send(query(path + "/handbacks", { thread_id: threadID }), "POST", body, "工作已回交。");
  }}>
    <Field label="回交说明" name="report" multiline required />
    <details><summary>附上回交成果版本</summary>
      <label>成果 ID<input name="artifact_id" value={artifactID} onChange={event => setArtifactID(event.currentTarget.value)} /></label>
      <label>成果版本 ID<input name="version_id" value={versionID} onChange={event => setVersionID(event.currentTarget.value)} /></label>
      {incompletePin && <p role="status">请同时填写成果 ID 和成果版本 ID。</p>}
    </details>
    <Submit label="回交协调员" busy={write.busy || incompletePin} />
  </Form>;
}

export function TaskCollaboration({ context, write, path, task }: {
  context: PanelContext; write: Write; path: string; task: TaskDetails;
}) {
  const [loaded, setLoaded] = useState(false);
  const delegations = usePage<WorkDelegation>(context, loaded ? path + "/delegations" : "");
  const reports = usePage<WorkReport>(context, loaded ? path + "/reports" : "");
  const verifications = usePage<Verification>(context, loaded ? path + "/verifications" : "");
  const currentSubmission = task.status === "submitted" ? task.current_submission_id : undefined;
  const [candidateRetry, setCandidateRetry] = useState(0);
  const candidates = usePage<Member, VerificationCandidatePage>({ ...context, revision: context.revision + candidateRetry },
    loaded && currentSubmission ? path + "/verification-candidates?submission_id=" + id(currentSubmission) : "");
  const verifierOptions = [
    ...memberOptions(candidates.data?.items ?? []),
    ...memberOptions(candidates.data?.pending_items ?? []).map(([id, name]) => [id, `${name}（安排时核验）`] as const),
  ];
  const providers = useRead<Pick<ProviderStatus, "id" | "verifier_tools">[]>(context,
    loaded && task.status === "open" ? "/api/v1/providers" : undefined);
  const attemptPath = loaded && task.active_attempt_id && task.mandate && task.assignment?.mandate_id === task.mandate.id &&
    (task.status === "open" || task.status === "submitted") ? path + "/attempts" : "";
  const attempts = useCatalog<Attempt>(attemptPath, context.revision, context.request);
  const currentAttempt = attempts.data?.find(attempt => attempt.id === task.active_attempt_id &&
    attempt.task_revision === task.revision && attempt.assignment_id === task.assignment?.id);
  const turnID = currentAttempt?.turn_id;
  const ownerTurn = useRead<Pick<AgentRun, "member_id" | "thread_id" | "state">>(context, turnID ? "/api/v1/me/agent-runs/" + id(turnID) : undefined);
  const executionThread = ownerTurn.data?.thread_id;
  const owner = task.assignment?.member_id;
  const scopeError = attempts.error || ownerTurn.error;
  const scopeLoading = !!attemptPath && (!attempts.data || (!!turnID && !ownerTurn.data));
  const hasOwnerTurn = !!executionThread && ownerTurn.data?.member_id === owner && !scopeError;
  const ownerFrozen = currentAttempt?.state === "unknown" || currentAttempt?.state === "cancel_requested" ||
    ownerTurn.data?.state === "unknown" || ownerTurn.data?.state === "cancel_requested";
  const delegationNeedsNewAttempt = task.status === "open" && !ownerFrozen &&
    (terminatedDelegationOwnerState(currentAttempt?.state) || (hasOwnerTurn && terminatedDelegationOwnerState(ownerTurn.data?.state)));
  const policy = useRead<Pick<Policy, "coordinator_member_id" | "enabled" | "allow_preparation" | "discussion_budget">>(context,
    hasOwnerTurn ? query(channelPath(task) + "/policy", { thread_id: executionThread }) : undefined);
  const coordinatorID = policy.data?.coordinator_member_id;
  const canHandBack = hasOwnerTurn && !ownerFrozen && !!coordinatorID && coordinatorID !== owner && context.members.some(member =>
    member.id === coordinatorID && member.status === "active" && !member.task_id &&
    (!member.thread_id || member.thread_id === executionThread));
  const canDelegate = task.status === "open" && hasOwnerTurn && !ownerFrozen && !delegationNeedsNewAttempt && policy.data?.enabled === true &&
    policy.data.allow_preparation === true && policy.data.discussion_budget > 0;
  const providersWithMCP = new Set<string>();
  for (const provider of providers.data ?? []) {
    if (provider.verifier_tools) providersWithMCP.add(provider.id);
  }
  const delegateMembers = canDelegate ? context.members.filter(member => member.status === "active" && member.id !== owner &&
    member.provider_id && providersWithMCP.has(member.provider_id) &&
    (!member.task_id || member.task_id === task.id) && (!member.thread_id || member.thread_id === executionThread) &&
    memberAllowsTool(member, "handback_work")) : [];
  const checks = verifications.data?.items.filter(item => item.request_id) ?? [];
  const memberName = (id?: string) => id === "user" ? "本地用户" : context.members.find(member => member.id === id)?.name ?? id;

  return <details onToggle={event => { if (event.currentTarget.open) setLoaded(true); }}>
    <summary>任务内协作</summary>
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
            <p>{item.question}</p>
            <Facts rows={[
              ["状态", item.status === "reported" ? "已回报" : "待回报"],
              ["协作成员", memberName(item.delegate_member_id)], ["负责人", memberName(item.owner_member_id)],
              ["登记人", memberName(item.author_id)], ["委派 ID", item.id], ["任务版本", item.task_revision],
              ["分派 ID", item.assignment_id], ["授权 ID", item.mandate_id], ["授权代次", item.authority_generation],
              ["关联轮次", item.author_turn_id], ["关联执行", item.author_attempt_id], ["通知消息", item.notice_message_id],
              ["成果版本", versionNames(item.artifacts)],
            ]} />
          </article>) : <p>没有委派记录。</p>}
          {delegations.controls}
        </Data>
        {canDelegate && providers.error && <p role="alert">{providers.error}</p>}
        {delegateMembers.length > 0 && executionThread &&
          <DelegationForm key={executionThread} members={delegateMembers} path={path} threadID={executionThread} write={write} />}
      </section>
      <section aria-label="报告与回交">
        <h4>报告与回交</h4>
        <Data {...reports}>
          {reports.data?.items.length ? reports.data.items.map(item => <article key={item.id}>
            <p>{item.report}</p>
            <Facts rows={[
              ["记录类型", reportKinds[item.kind]], ["登记人", memberName(item.author_id)], ["成员", memberName(item.member_id)],
              ["接收协调员", memberName(item.coordinator_member_id)], ["关联委派", item.delegation_id], ["任务版本", item.task_revision],
              ["分派 ID", item.assignment_id], ["授权 ID", item.mandate_id], ["授权代次", item.authority_generation],
              ["关联轮次", item.author_turn_id], ["关联执行", item.author_attempt_id], ["通知消息", item.notice_message_id],
              ["成果版本", versionNames(item.artifacts)],
            ]} />
          </article>) : <p>没有报告或回交记录。</p>}
          {reports.controls}
        </Data>
        {policy.error && <p role="alert">{policy.error}</p>}
        {canHandBack && executionThread && <HandbackForm key={executionThread} path={path} threadID={executionThread} write={write} />}
      </section>
      <section aria-label="成员独立验证">
        <h4>成员独立验证</h4>
        <Data {...verifications}>
          {checks.length ? checks.map(item => <article key={item.id}>
            <p>{verificationRequestStatus(item) ?? verificationStates[item.outcome]}</p>
            {item.evidence && <p>{item.evidence}</p>}
            <Facts rows={[
              ["验证成员", memberName(item.verifier_id)], ["对应提交", item.submission_id], ["任务版本", item.task_revision],
              ["验证请求", item.request_id], ["验证轮次", item.turn_id], ["验证执行", item.attempt_id],
              ["执行状态", item.verdict_id && item.execution_state ? verificationExecutionStates[item.execution_state] : undefined],
              ["成果版本", versionNames(item.artifacts)],
            ]} />
          </article>) : <p>没有成员独立验证记录。</p>}
          {verifications.controls}
        </Data>
        {currentSubmission && <Data error={candidates.error} data={candidates.error ? undefined : candidates.data}>
          {candidates.data?.checks_incomplete && <p role="status">本页部分成员尚未完成核验。</p>}
          {verifierOptions.length ? <Form key={currentSubmission} onSubmit={data => {
            const body: VerificationRequestInput = { verifier_member_id: value(data, "verifier"), submission_id: currentSubmission };
            return write.send(path + "/verification-requests", "POST", body, "独立验证已排队。");
          }}>
            <Select label="独立验证成员" name="verifier" options={verifierOptions} placeholder="选择当前提交的验证成员" required />
            <Submit label="安排独立验证" busy={write.busy} />
          </Form> : !candidates.data?.checks_incomplete && <p>本页没有可用的独立验证成员。</p>}
          {candidates.data?.checks_incomplete && <button type="button" onClick={() => setCandidateRetry(retry => retry + 1)}>重试核验</button>}
          {candidates.controls}
        </Data>}
      </section>
    </>}
  </details>;
}
