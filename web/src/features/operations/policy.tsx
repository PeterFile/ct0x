import { useState } from "react";
import { Icon } from "../../Icon";
import type { Decision, GrantScope, Policy, PolicyInput, PolicyTier, Scope, WorkspaceGrant } from "../../api/types";
import { useCatalog } from "../../api/queries";
import { DecisionCard } from "../inbox/Inbox";
import {
  channelPath, Data, Facts, Form, id, memberOptions, PickList, query, RecordView, Select,
  Submit, usePage, useRead, type PanelContext, type Write,
} from "./shared";
import { WorkspaceGrantForm } from "./WorkspaceGrantForm";

const tiers: [PolicyTier, string][] = [
  ["chat_only", "仅聊天"], ["read_only_collab", "只读协作"], ["authorized_write", "获准写入"],
];
type ViewProps = { context: PanelContext; write: Write };

export function PolicySettings({ context, write }: ViewProps) {
  const [receipt, setReceipt] = useState<Decision>();
  const [decisionRevision, refreshDecisions] = useState(0);
  const scope = context.scope as Scope;
  const base = channelPath(scope);
  const path = base + "/policy";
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
    <Data {...policy}>{policy.data && <>
      <div className="ops-policy-summary">
        <Facts rows={[
          ["当前层级", tiers.find(([key]) => key === policy.data?.tier)?.[1]],
          ["生效范围", "频道"],
          ["策略版本", policy.data.revision],
        ]} />
      </div>
      <PolicyForm key={path + ":" + policy.data.revision} policy={policy.data}
        grants={grants.data} grantsError={grants.error} context={context} path={path} write={write} />
    </>}</Data>
  </>;
}

function PolicyForm({ policy, context, path, write, grants, grantsError }: ViewProps & {
  policy: Policy; path: string;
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

  function save() {
    const body: PolicyInput = {
      tier: policy.tier,
      enabled: policy.enabled,
      allow_preparation: policy.allow_preparation,
      allow_auto_text: policy.allow_auto_text,
      allow_workspace_changes: policy.allow_workspace_changes,
      allow_zero_member_preset: policy.allow_zero_member_preset,
      allow_zero_member_create: policy.allow_zero_member_create,
      preferred_profile_id: policy.preferred_profile_id,
      default_provider_id: policy.default_provider_id,
      default_model: policy.default_model,
      auto_verifier_member_id: policy.auto_verifier_member_id,
      allowed_worker_ids: policy.allowed_worker_ids,
      max_admissions: policy.max_admissions,
      max_invite_hops: policy.max_invite_hops,
      max_members: policy.max_members,
      discussion_budget: policy.discussion_budget,
      investigation: investigation.configured ? {
        keywords: investigation.keywords?.split("\n").map(keyword => keyword.trim()).filter(Boolean) ?? policy.investigation?.keywords ?? [],
        member_id: investigation.memberId,
        read_grant_ids: investigation.grantIds,
      } : undefined,
    };
    return write.send<Policy>(path, "PUT", body, result => `已保存策略版本 ${result.revision}。`);
  }
  return <Form onSubmit={save}>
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
    <Submit label="保存频道策略" busy={write.busy} />
  </Form>;
}

const access: [GrantScope, string][] = [["read_only", "只读"], ["read_write", "读写"]];

export function Grants({ context, write }: ViewProps) {
  const path = channelPath(context.scope as Scope) + "/workspace-grants";
  const page = usePage<WorkspaceGrant>(context, path);
  const [selected, setSelected] = useState<string | null>();
  const grant = page.data?.items.find(item => item.id === selected);
  const members = memberOptions(context.members);
  const grantMembers = grant && !members.some(([key]) => key === grant.member_id) ?
    [...members, [grant.member_id, grant.member_id] as const] : members;

  return <RecordView listLabel="已登记的目录" detailLabel={selected ? "目录授权详情" : "新增授权"} createLabel="新增目录授权"
    selected={selected} onSelect={setSelected} list={<Data {...page}>
      <PickList icon="folder" items={page.data?.items ?? []} selected={selected} onPick={item => setSelected(item.id)}
        render={item => <>
          {item.root} <small>· {item.status === "revoked" ? "已撤销" : access.find(([key]) => key === item.scope)?.[1]}
          {" · "}{context.members.find(member => member.id === item.member_id)?.name ?? "成员不可见"}</small>
        </>} empty="当前频道没有目录授权。" />
      {page.controls}
    </Data>}>
    {grant && <>
      <h3 className="ops-subject"><Icon name="folder" size={24} />{grant.root}</h3>
      <Facts rows={[
        ["成员", grantMembers.find(([key]) => key === grant.member_id)?.[1]],
        ["访问范围", access.find(([key]) => key === grant.scope)?.[1]], ["解析路径", grant.resolved_root],
        ["物理资源", grant.resource_key], ["撤销时间", grant.revoked_at],
      ]} />
    </>}
    {selected && !grant && <Data {...page}><p>当前页没有此授权，请返回列表重新选择。</p></Data>}
    {(selected === null || grant?.status === "active") && <WorkspaceGrantForm key={JSON.stringify(grant ?? null)} grant={grant}
      members={grantMembers} access={access} path={path} read={context.request} write={write} onSaved={result => {
        if (!grant) page.first();
        setSelected(result.id);
      }} />}
    {grant?.status === "active" && <details><summary className="danger">撤销授权</summary>
      <Form onSubmit={() => write.send(`${path}/${id(grant.id)}`, "DELETE", null, "目录授权已撤销。")}>
        <p>撤销后，该授权不可恢复。</p>
        <Submit label="确认撤销授权" busy={write.busy} tone="danger" />
      </Form>
    </details>}
  </RecordView>;
}
