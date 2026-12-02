import { useState } from "react";
import { useCatalog } from "../../api/queries";
import type {
  AgentRun, ArtifactRef, Attempt, DelegationInput, HandbackInput, ProviderStatus, TaskDetails, Verification, VerificationRequestInput, WorkDelegation, WorkReport,
} from "../../api/types";
import {
  artifactRef, ArtifactFields, Data, Facts, Field, Form, id, memberOptions, Select, Submit, usePage, useRead, value, type PanelContext, type Write,
} from "./shared";

const reportKinds = { progress: "进度", question: "提问", blocked: "受阻", delivered: "委派报告", handback: "回交协调员" } as const;
const verificationStates = { pending: "已安排", passed: "验证通过", failed: "验证失败", inconclusive: "结论不明" } as const;

function versionNames(artifacts?: ArtifactRef[]) {
  return artifacts?.map(ref => `${ref.artifact_id} / ${ref.version_id}`).join("，");
}

function reportedArtifacts(data: FormData) {
  const ref = artifactRef(data);
  return ref ? [ref] : undefined;
}

export function TaskCollaboration({ context, write, path, task }: {
  context: PanelContext; write: Write; path: string; task: TaskDetails;
}) {
  const [loaded, setLoaded] = useState(false);
  const delegations = usePage<WorkDelegation>(context, loaded ? path + "/delegations" : "");
  const reports = usePage<WorkReport>(context, loaded ? path + "/reports" : "");
  const verifications = usePage<Verification>(context, loaded ? path + "/verifications" : "");
  const owner = task.assignment?.member_id ?? task.assignee_member_id;
  const eligible = context.members.filter(member => member.status === "active" &&
    member.id !== owner && (!member.task_id || member.task_id === task.id));
  const currentSubmission = task.status === "submitted" ? task.current_submission_id : undefined;
  const providers = useRead<ProviderStatus[]>(context, loaded && currentSubmission ? "/api/v1/providers" : undefined);
  const verifierProviderIDs = new Set(providers.data?.filter(provider => provider.verifier_tools).map(provider => provider.id));
  const canHandBack = !!task.assignment && !!task.mandate && !!task.active_attempt_id && (task.status === "open" || !!currentSubmission);
  const canDelegate = task.status === "open" && canHandBack;
  const delegateMembers = canDelegate ? eligible.filter(member => !member.tools?.length || member.tools.includes("handback_work")) : [];
  const needsAttemptThread = loaded && (currentSubmission ? eligible : delegateMembers).some(member => member.thread_id);
  const attempts = useCatalog<Attempt>(needsAttemptThread ? path + "/attempts" : "", context.revision, context.request);
  const currentAttempt = attempts.data?.find(attempt => attempt.id === task.active_attempt_id);
  const turnID = currentAttempt?.turn_id;
  const currentTurn = useRead<Pick<AgentRun, "thread_id">>(context, turnID ? "/api/v1/me/agent-runs/" + id(turnID) : undefined);
  const executionThread = currentTurn.data?.thread_id;
  const submittedThread = currentAttempt && !turnID ? task.thread_id : executionThread;
  const delegateOptions = memberOptions(delegateMembers.filter(member => !member.thread_id || member.thread_id === executionThread));
  const verifierOptions = memberOptions(eligible.filter(member => verifierProviderIDs.has(member.provider_id ?? "") &&
    (!member.thread_id || member.thread_id === submittedThread)));
  const scopeError = attempts.error || currentTurn.error;
  const scopeLoading = needsAttemptThread && (!attempts.data || (!!turnID && !currentTurn.data));
  const scopeStatus = scopeError ? <p role="alert">{scopeError}</p> : scopeLoading ? <p role="status">正在读取当前执行话题…</p> : null;
  const checks = verifications.data?.items.filter(item => item.request_id) ?? [];
  const memberName = (id?: string) => id === "user" ? "本地用户" : context.members.find(member => member.id === id)?.name ?? id;

  return <details onToggle={event => { if (event.currentTarget.open) setLoaded(true); }}>
    <summary>任务内协作</summary>
    {loaded && <>
      <section aria-label="任务委派">
        <h4>委派</h4>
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
        {canDelegate && scopeStatus}
        {delegateOptions.length > 0 && <Form onSubmit={data => {
          const body: DelegationInput = { delegate_member_id: value(data, "member"), question: value(data, "question"), artifacts: reportedArtifacts(data) };
          return write.send(path + "/delegations", "POST", body, "委派已登记。");
        }}>
          <Select label="协作成员" name="member" options={delegateOptions} placeholder="选择本任务的协作成员" required />
          <Field label="委派问题" name="question" multiline required />
          <details><summary>附上委派成果版本</summary><ArtifactFields /></details>
          <Submit label="委派工作" busy={write.busy} />
        </Form>}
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
        {canHandBack && <Form onSubmit={data => {
          const body: HandbackInput = { report: value(data, "report"), artifacts: reportedArtifacts(data) };
          return write.send(path + "/handbacks", "POST", body, "工作已回交。");
        }}>
          <Field label="回交说明" name="report" multiline required />
          <details><summary>附上回交成果版本</summary><ArtifactFields /></details>
          <Submit label="回交协调员" busy={write.busy} />
        </Form>}
        {task.status === "open" && !canHandBack && <p>负责人开始执行当前版本后可委派或回交。</p>}
      </section>
      <section aria-label="成员独立验证">
        <h4>成员独立验证</h4>
        <Data {...verifications}>
          {checks.length ? checks.map(item => <article key={item.id}>
            <p>{verificationStates[item.outcome]}</p>
            {item.evidence && <p>{item.evidence}</p>}
            <Facts rows={[
              ["验证成员", memberName(item.verifier_id)], ["对应提交", item.submission_id], ["任务版本", item.task_revision],
              ["验证请求", item.request_id], ["验证轮次", item.turn_id], ["验证执行", item.attempt_id],
              ["成果版本", versionNames(item.artifacts)],
            ]} />
          </article>) : <p>没有成员独立验证记录。</p>}
          {verifications.controls}
        </Data>
        {currentSubmission && scopeStatus}
        {currentSubmission && <Data {...providers}>
          {verifierOptions.length > 0 ? <Form key={currentSubmission} onSubmit={data => {
            const body: VerificationRequestInput = { verifier_member_id: value(data, "verifier"), submission_id: currentSubmission };
            return write.send(path + "/verification-requests", "POST", body, "独立验证已排队。");
          }}>
            <Select label="独立验证成员" name="verifier" options={verifierOptions} placeholder="选择当前提交的验证成员" required />
            <Submit label="安排独立验证" busy={write.busy} />
          </Form> : !scopeError && !scopeLoading && <p>没有可用的独立验证成员。</p>}
        </Data>}
      </section>
    </>}
  </details>;
}
