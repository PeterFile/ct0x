import { useEffect, useRef, useState } from "react";
import type { AgentProfile, Decision, GrantScope, Policy, PolicyInput, PolicyOperation, PolicyPreview, PolicyTier, Scope, Thread, WorkspaceGrant } from "../../api/types";
import { useCatalog } from "../../api/queries";
import { DecisionCard } from "../inbox/Inbox";
import { profileOptions } from "../members/People";
import {
  channelPath, Check, Data, errorText, Facts, Field, Form, id, memberOptions, optional, PickList, query, Select,
  Submit, usePage, useRead, value, type PanelContext, type Write,
} from "./shared";
import { WorkspaceGrantForm } from "./WorkspaceGrantForm";

const tiers: [PolicyTier, string][] = [
  ["chat_only", "仅聊天"], ["read_only_collab", "只读协作"], ["authorized_write", "获准写入"],
];
const previewOperations: [PolicyOperation, string][] = [
  ["text_work", "文本协作"], ["read_only_investigation", "只读调查"], ["workspace_write", "工作区写入"],
];
const allowed = [
  ["enabled", "启用协作策略"],
  ["allow_preparation", "允许准备工作"],
  ["allow_auto_text", "允许自动文本协作"],
  ["allow_workspace_changes", "允许工作区变更"],
  ["allow_zero_member_preset", "空频道允许使用预设"],
  ["allow_zero_member_create", "空频道允许创建成员"],
] as const;
const limits = [
  ["max_admissions", "最大准入数"],
  ["max_invite_hops", "邀请层数上限"],
  ["max_members", "成员数上限"],
  ["discussion_budget", "讨论预算"],
] as const;

type ViewProps = { context: PanelContext; write: Write };

export function PolicySettings({ context, write }: ViewProps) {
  const [selection, setSelection] = useState<{ topic: string; previewTicket?: number }>();
  const topic = selection && selection.previewTicket === context.policyPreviewTicket ? selection.topic : context.scope?.thread_id ?? "";
  const [receipt, setReceipt] = useState<Decision>();
  const [decisionRevision, refreshDecisions] = useState(0);
  const scope = { ...context.scope as Scope, thread_id: topic || undefined };
  const base = channelPath(scope);
  const path = query(base + "/policy", { thread_id: scope.thread_id });
  const topicCatalog = useCatalog<Thread>(context.threads === undefined ? base + "/threads" : "", context.revision, context.request);
  const topics = context.threads ?? topicCatalog.data;
  const profiles = useCatalog<AgentProfile>("/api/v1/agent-profiles", context.revision, context.request);
  const grants = useCatalog<WorkspaceGrant>(base + "/workspace-grants", context.revision, context.request);
  const policy = useRead<Policy>(context, path);
  const channelPolicy = useRead<Policy>(context, topic ? base + "/policy" : undefined);
  const decisions = usePage<Decision>({ ...context, revision: context.revision + decisionRevision }, query("/api/v1/me/pending-decisions", {
    project_id: scope.project_id, channel_id: scope.channel_id, thread_id: scope.thread_id,
  }));
  const authorizations = decisions.data?.items.filter(item => item.status === "open" && item.kind === "authorization" &&
    item.question.action === "authorize_work" && item.id !== receipt?.id) ?? [];
  const preview = context.previewDecision;
  if (preview && preview.id !== receipt?.id && (!topic || preview.thread_id === topic) && !authorizations.some(item => item.id === preview.id)) {
    authorizations.unshift(preview);
  }
  authorizations.sort((a, b) => Number(b.id === context.focusedDecision) - Number(a.id === context.focusedDecision));
  if (receipt && (!topic || receipt.thread_id === topic)) authorizations.unshift(receipt);
  const topicError = context.threadError ?? topicCatalog.error;
  return <>
    <label>策略适用话题<select value={topic} onChange={event => setSelection({ topic: event.target.value, previewTicket: context.policyPreviewTicket })}>
      <option value="">整个频道</option>
      {topic && !topics?.some(item => item.id === topic) && <option value={topic}>来源话题 · {topic}</option>}
      {topics?.map(item => <option key={item.id} value={item.id}>{item.topic_key === "channel" ? "频道主话题" : item.title}</option>)}
    </select></label>
    {topicError && <p role="alert">{topicError}</p>}
    <Data {...policy}>{policy.data && <>
      <Facts rows={[
        ["当前层级", tiers.find(([key]) => key === policy.data?.tier)?.[1]],
        ["生效范围", policy.data.thread_id ? "话题覆盖" : "频道"],
        ["策略版本", policy.data.revision],
        ["频道策略版本", channelPolicy.data?.revision],
      ]} />
      {channelPolicy.error && <p role="alert">{channelPolicy.error}</p>}
      <PolicyForm key={path + ":" + policy.data.revision} policy={policy.data} topic={topic} profiles={profiles.data}
        profilesError={profiles.error} grants={grants.data} grantsError={grants.error} context={context} path={path} write={write} />
      <PolicyPreviewForm key={"preview:" + path + ":" + policy.data.revision} context={context} scope={scope} />
    </>}</Data>
    <section aria-label="越级授权预览"><h3>越级授权预览</h3>
      <Data data={decisions.data ?? (authorizations.length ? authorizations : undefined)} error={decisions.error}>
        {authorizations.length ? authorizations.map(item => <DecisionCard key={`${item.id}:${item.version}`}
          decision={item} members={context.members} focused={item.id === context.focusedDecision} request={context.request}
          onAnswer={result => {
            if (result) setReceipt(result);
            refreshDecisions(previous => previous + 1);
            context.onDecisionChange?.();
          }} />) : <p>当前页没有待确认的越级授权。</p>}
        {decisions.controls}
      </Data>
    </section>
  </>;
}

function PolicyPreviewForm({ context, scope }: { context: PanelContext; scope: Scope }) {
  const pending = useRef<AbortController | undefined>(undefined);
  const [result, setResult] = useState<PolicyPreview>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => () => pending.current?.abort(), []);
  const members = context.members.filter(member => member.project_id === scope.project_id && member.channel_id === scope.channel_id &&
    !member.task_id && (!member.thread_id || member.thread_id === scope.thread_id));
  function clearPreview() {
    pending.current?.abort();
    pending.current = undefined;
    setResult(undefined);
    setError("");
    setBusy(false);
  }
  async function preview(data: FormData) {
    if (pending.current) return;
    const controller = new AbortController();
    pending.current = controller;
    setBusy(true);
    setResult(undefined);
    setError("");
    try {
      const response = await context.request<PolicyPreview>(query(channelPath(scope) + "/policy/preview", { thread_id: scope.thread_id }), {
        method: "POST", body: { operation: value(data, "operation"), member_id: optional(data, "preview_member") }, signal: controller.signal,
      });
      if (!controller.signal.aborted) setResult(response);
    } catch (cause) {
      if (!controller.signal.aborted) setError(errorText(cause));
    } finally {
      if (pending.current === controller) pending.current = undefined;
      if (!controller.signal.aborted) setBusy(false);
    }
  }
  return <section aria-label="策略预览">
    <h3>策略预览</h3>
    <Form onSubmit={preview}>
      <Select label="预览操作" name="operation" options={previewOperations} onChange={clearPreview} />
      <Select label="预览成员" name="preview_member" options={memberOptions(members)} placeholder="由策略选择" onChange={clearPreview} />
      <Submit label="检查当前策略" busy={busy} />
    </Form>
    {busy && <p role="status">正在检查策略…</p>}
    {error && <p role="alert">{error}</p>}
    {result && <div role="status">
      <p>{result.eligible ? "当前策略允许此操作。" : result.reason || "当前策略暂不允许此操作。"}</p>
      <Facts rows={[
        ["预览使用的版本", result.policy_revision],
        ["适用成员", members.find(member => member.id === result.member_id)?.name],
        ["适用目录授权数", result.grant_ids?.length ?? 0],
      ]} />
    </div>}
  </section>;
}

function PolicyForm({ policy, context, path, write, topic, profiles, profilesError, grants, grantsError }: ViewProps & {
  policy: Policy; path: string; topic: string; profiles?: AgentProfile[]; profilesError?: string;
  grants?: WorkspaceGrant[]; grantsError?: string;
}) {
  const [investigation, setInvestigation] = useState<{ configured: boolean; memberId: string; grantIds?: string[]; keywords?: string }>(() => ({
    configured: !!policy.investigation,
    memberId: policy.investigation?.member_id ?? "",
    grantIds: policy.investigation?.read_grant_ids,
  }));
  const investigationMembers = memberOptions(context.members.filter(member =>
    member.project_id === context.scope?.project_id && member.channel_id === context.scope?.channel_id &&
    !member.task_id && (!member.thread_id || member.thread_id === topic)));
  const hasInvestigator = investigationMembers.some(([key]) => key === investigation.memberId);
  const readableGrants = grants?.filter(grant => grant.member_id === investigation.memberId && grant.status === "active") ?? [];
  const readableIds = new Set(readableGrants.map(grant => grant.id));
  const staleGrants = investigation.grantIds?.some(key => !readableIds.has(key));

  function save(data: FormData) {
    const body: PolicyInput = {
      tier: value(data, "tier") as PolicyTier,
      enabled: data.has("enabled"),
      allow_preparation: data.has("allow_preparation"),
      allow_auto_text: data.has("allow_auto_text"),
      allow_workspace_changes: data.has("allow_workspace_changes"),
      allow_zero_member_preset: data.has("allow_zero_member_preset"),
      allow_zero_member_create: data.has("allow_zero_member_create"),
      preferred_profile_id: optional(data, "preferred_profile_id"),
      default_provider_id: optional(data, "default_provider_id"),
      default_model: optional(data, "default_model"),
      coordinator_member_id: optional(data, "coordinator_member_id"),
      auto_verifier_member_id: optional(data, "auto_verifier_member_id"),
      allowed_worker_ids: data.getAll("allowed_worker_ids").map(String),
      max_admissions: Number(value(data, "max_admissions")),
      max_invite_hops: Number(value(data, "max_invite_hops")),
      max_members: Number(value(data, "max_members")),
      discussion_budget: Number(value(data, "discussion_budget")),
      investigation: investigation.configured ? {
        keywords: investigation.keywords?.split("\n").map(keyword => keyword.trim()).filter(Boolean) ?? policy.investigation?.keywords ?? [],
        member_id: investigation.memberId,
        read_grant_ids: investigation.grantIds,
      } : undefined,
    };
    return write.send<Policy>(path, "PUT", body, result => `已保存策略版本 ${result.revision}。`);
  }
  const members = memberOptions(context.members);
  const coordinator = policy.coordinator_member_id;
  const workerIds = policy.allowed_worker_ids ?? [];
  const listed = new Set(members.map(([key]) => key));
  const coordinatorOptions = coordinator && !listed.has(coordinator) ? [...members, [coordinator, coordinator] as const] : members;
  const workers = [...members, ...workerIds.filter(key => !listed.has(key)).map(key => [key, key] as const)];
  const verifier = policy.auto_verifier_member_id;
  const verifiers = verifier && !investigationMembers.some(([key]) => key === verifier)
    ? [...investigationMembers, [verifier, "原验证成员不可用"] as const]
    : investigationMembers;
  const preferred = policy.preferred_profile_id;
  const presets = profileOptions(profiles);
  if (preferred && !presets.some(([key]) => key === preferred)) {
    presets.push([preferred, profiles?.find(profile => profile.id === preferred)?.name ?? preferred]);
  }
  return <Form onSubmit={save}>
    <Select label="策略层级" name="tier" options={tiers} initial={policy.tier} />
    <div className="ops-actions">{allowed.map(([key, title]) => <Check key={key} name={key} label={title} initial={policy[key]} />)}</div>
    <Select label="提交后自动验证成员" name="auto_verifier_member_id" options={verifiers} initial={verifier} placeholder="关闭自动验证" />
    <details><summary>默认配置与容量</summary>
      <Select label="首选预设" name="preferred_profile_id" options={presets} initial={preferred} placeholder="未指定" />
      {profilesError && <p role="alert">{profilesError}</p>}
      <Field label="默认运行器 ID" name="default_provider_id" initial={policy.default_provider_id} />
      <Field label="默认模型" name="default_model" initial={policy.default_model} />
      <Select label="协调成员" name="coordinator_member_id" options={coordinatorOptions} initial={coordinator} placeholder="未指定" />
      <label>可选执行成员<select name="allowed_worker_ids" multiple defaultValue={workerIds}>
        {workers.map(([key, title]) => <option key={key} value={key}>{title}</option>)}
      </select></label>
      {limits.map(([key, title]) => <label key={key}>{title}<input name={key} type="number" min="0" required defaultValue={policy[key]} /></label>)}
    </details>
    <label className="ops-check"><input type="checkbox" checked={investigation.configured} onChange={event => {
      const configured = event.currentTarget.checked;
      setInvestigation(previous => ({ ...previous, configured }));
    }} />配置只读调查规则</label>
    {investigation.configured && <>
      <label>调查条件（每行一个）<textarea required value={investigation.keywords ?? policy.investigation?.keywords.join("\n") ?? ""}
        onChange={event => {
          const keywords = event.currentTarget.value;
          setInvestigation(previous => ({ ...previous, keywords }));
        }} /></label>
      <Select label="调查成员" name="investigation_member" options={investigationMembers} selected={investigation.memberId}
        placeholder="选择调查成员" required={!investigation.memberId}
        onChange={memberId => setInvestigation(previous => ({ ...previous, memberId, grantIds: undefined }))} />
      {investigation.memberId && !hasInvestigator && <p role="alert">已选的调查成员不可用，请重新选择。</p>}
      {hasInvestigator && <Data data={grants} error={grantsError}>
        {readableGrants.length ? <>
          <label>调查目录授权<select multiple value={investigation.grantIds ?? []} onChange={event => {
            const grantIds = Array.from(event.currentTarget.selectedOptions, option => option.value);
            setInvestigation(previous => ({ ...previous, grantIds }));
          }}>
            {readableGrants.map(grant => <option key={grant.id} value={grant.id}>
              {grant.root} · {access.find(([key]) => key === grant.scope)?.[1]}
            </option>)}
          </select></label>
          <p>可不选目录。调查仅使用所选目录的读取权限。</p>
        </> : <p>该成员没有可用的目录授权。</p>}
        {staleGrants && <div className="ops-actions">
          <p role="alert">规则引用了失效的目录授权。</p>
          <button type="button" onClick={() => setInvestigation(previous => ({
            ...previous, grantIds: previous.grantIds?.filter(key => readableIds.has(key)),
          }))}>移除失效授权</button>
        </div>}
      </Data>}
    </>}
    <Submit label={topic ? "保存话题覆盖" : "保存频道策略"} busy={write.busy} />
  </Form>;
}

const access: [GrantScope, string][] = [["read_only", "只读"], ["read_write", "读写"]];

export function Grants({ context, write }: ViewProps) {
  const path = channelPath(context.scope as Scope) + "/workspace-grants";
  const page = usePage<WorkspaceGrant>(context, path);
  const [selected, setSelected] = useState<string>();
  const grant = page.data?.items.find(item => item.id === selected);
  const members = memberOptions(context.members);
  const grantMembers = grant && !members.some(([key]) => key === grant.member_id) ?
    [...members, [grant.member_id, grant.member_id] as const] : members;

  return <div className="ops-split">
    <section aria-label="已登记的目录">
      <Data {...page}>
        <PickList items={page.data?.items ?? []} selected={selected} onPick={item => setSelected(item.id)}
          render={item => `${item.root} · ${item.status === "revoked" ? "已撤销" : access.find(([key]) => key === item.scope)?.[1]}`}
          empty="当前频道没有目录授权。" />
        {page.controls}
      </Data>
      <button type="button" onClick={() => setSelected(undefined)}>新增目录授权</button>
    </section>
    <section aria-label={grant ? "目录授权详情" : "新增授权"}>
      {grant && <Facts rows={[
        ["成员", grantMembers.find(([key]) => key === grant.member_id)?.[1]],
        ["原路径", grant.root], ["解析路径", grant.resolved_root], ["物理资源", grant.resource_key],
        ["撤销时间", grant.revoked_at],
      ]} />}
      {grant?.status !== "revoked" && <WorkspaceGrantForm key={JSON.stringify(grant ?? null)} grant={grant}
        members={grantMembers} access={access} path={path} read={context.request} write={write} onSaved={result => setSelected(result.id)} />}
      {grant?.status === "active" && <details><summary>撤销授权</summary>
        <Form onSubmit={() => write.send(`${path}/${id(grant.id)}`, "DELETE", null, "目录授权已撤销。")}>
          <p>撤销后，该授权不可恢复。</p>
          <Submit label="确认撤销授权" busy={write.busy} />
        </Form>
      </details>}
    </section>
  </div>;
}
