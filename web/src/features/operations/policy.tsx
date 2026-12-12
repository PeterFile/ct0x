import { useState } from "react";
import { Icon } from "../../Icon";
import type { AgentProfile, Decision, GrantScope, Policy, PolicyInput, PolicyTier, Scope, WorkspaceGrant } from "../../api/types";
import { useCatalog } from "../../api/queries";
import { DecisionCard } from "../inbox/Inbox";
import { profileOptions } from "../members/People";
import {
  channelPath, Check, Data, Facts, Field, Form, id, memberOptions, optional, PickList, query, RecordView, Select,
  Submit, usePage, useRead, value, type PanelContext, type Write,
} from "./shared";

const tiers: [PolicyTier, string][] = [
  ["chat_only", "仅聊天"], ["read_only_collab", "只读协作"], ["authorized_write", "获准写入"],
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
  const [receipt, setReceipt] = useState<Decision>();
  const [decisionRevision, refreshDecisions] = useState(0);
  const scope = context.scope as Scope;
  const base = channelPath(scope);
  const path = base + "/policy";
  const profiles = useCatalog<AgentProfile>("/api/v1/agent-profiles", context.revision, context.request);
  const grants = useCatalog<WorkspaceGrant>(base + "/workspace-grants", context.revision, context.request);
  const policy = useRead<Policy>(context, path);
  const decisions = usePage<Decision>({ ...context, revision: context.revision + decisionRevision }, query("/api/v1/me/pending-decisions", {
    project_id: scope.project_id, channel_id: scope.channel_id,
  }));
  const authorizations = decisions.data?.items.filter(item => item.status === "open" && item.kind === "authorization" &&
    item.question.action === "authorize_work" && item.id !== receipt?.id) ?? [];
  const preview = context.previewDecision;
  if (preview && preview.id !== receipt?.id && !authorizations.some(item => item.id === preview.id)) {
    authorizations.unshift(preview);
  }
  authorizations.sort((a, b) => Number(b.id === context.focusedDecision) - Number(a.id === context.focusedDecision));
  if (receipt) authorizations.unshift(receipt);
  return <>
    <section aria-label="越级授权预览" className={authorizations.length ? undefined : "ops-inactive-preview"}>
      <h3>越级授权预览</h3>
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
    {grants.data && <WorkspaceAccess grants={grants.data} context={context} write={write} />}
    <Data {...policy}>{policy.data && <>
      <div className="ops-policy-summary">
        <Facts rows={[
          ["当前层级", tiers.find(([key]) => key === policy.data?.tier)?.[1]],
          ["生效范围", "频道"],
          ["策略版本", policy.data.revision],
        ]} />
      </div>
      <PolicyForm key={path + ":" + policy.data.revision} policy={policy.data} profiles={profiles.data}
        profilesError={profiles.error} grants={grants.data} grantsError={grants.error} context={context} path={path} write={write} />
    </>}</Data>
  </>;
}

function PolicyForm({ policy, context, path, write, profiles, profilesError, grants, grantsError }: ViewProps & {
  policy: Policy; path: string; profiles?: AgentProfile[]; profilesError?: string;
  grants?: WorkspaceGrant[]; grantsError?: string;
}) {
  const [investigation, setInvestigation] = useState<{ configured: boolean; memberId: string; grantIds?: string[]; keywords?: string }>(() => ({
    configured: !!policy.investigation,
    memberId: policy.investigation?.member_id ?? "",
    grantIds: policy.investigation?.read_grant_ids,
  }));
  const investigationMembers = memberOptions(context.members.filter(member =>
    member.project_id === context.scope?.project_id && member.channel_id === context.scope?.channel_id &&
    !member.task_id));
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
    <div className="ops-permissions">
      {allowed.map(([key, title]) => <Check key={key} name={key} label={title} initial={policy[key]} />)}
    </div>
    <Select label="提交后自动验证成员" name="auto_verifier_member_id" options={verifiers} initial={verifier} placeholder="关闭自动验证" />
    <details><summary><Icon name="settings" size={18} />默认配置与容量</summary>
      <Select label="首选预设" name="preferred_profile_id" options={presets} initial={preferred} placeholder="未指定" />
      {profilesError && <p role="alert">{profilesError}</p>}
      <Field label="默认运行器 ID" name="default_provider_id" initial={policy.default_provider_id} />
      <Field label="默认模型" name="default_model" initial={policy.default_model} />
      <Select label="协调成员" name="coordinator_member_id" options={coordinatorOptions} initial={coordinator} placeholder="未指定" />
      <label>可选执行成员<select name="allowed_worker_ids" multiple defaultValue={workerIds}>
        {workers.map(([key, title]) => <option key={key} value={key}>{title}</option>)}
      </select></label>
      {limits.map(([key, title]) => <label className="ops-limit" key={key}>{title}
        <input name={key} type="number" min="0" required defaultValue={policy[key]} />
      </label>)}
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
      {grants && staleGrants && <div className="ops-actions">
        <p role="alert">调查所需的工作区访问已失效。</p>
        <button type="button" onClick={() => setInvestigation(previous => ({
          ...previous, grantIds: previous.grantIds?.filter(key => readableIds.has(key)),
        }))}>移除失效授权</button>
      </div>}
    </>}
    {grantsError && <p role="alert">{grantsError}</p>}
    <Submit label="保存频道策略" busy={write.busy} />
  </Form>;
}

const access: [GrantScope, string][] = [["read_only", "只读"], ["read_write", "读写"]];

function WorkspaceAccess({ context, write, grants }: ViewProps & { grants: WorkspaceGrant[] }) {
  const [selected, setSelected] = useState<string | null>();
  const active = grants.filter(grant => grant.status === "active");
  const grant = active.find(item => item.id === selected);
  if (!active.length) return null;
  return <details>
    <summary><Icon name="folder" size={18} />工作区访问</summary>
    <RecordView listLabel="生效中的访问权限" detailLabel="撤销访问" selected={grant?.id} onSelect={setSelected}
      list={<PickList items={active} selected={grant?.id} onPick={item => setSelected(item.id)} icon="folder" empty="暂无工作区访问权限"
        render={item => <>
          {context.members.find(member => member.id === item.member_id)?.name ?? "已退出成员"} · {access.find(([key]) => key === item.scope)?.[1]}
          <small>{item.root} · {item.task_only ? "仅限已确认的任务" : "既有授权"}</small>
        </>} />}>
      {grant && <Form onSubmit={() => write.send(channelPath(context.scope as Scope) + "/workspace-grants/" + id(grant.id),
        "DELETE", null, "工作区访问已撤销。")}>
        <p>撤销后，使用该权限的任务将无法继续访问项目。未决写入仍需对账。</p>
        <Submit label="确认撤销访问" busy={write.busy} tone="danger" />
      </Form>}
    </RecordView>
  </details>;
}
